# Step 20 — Video Engine — Remove Launcher API and migrate to Cloud Run Jobs

> Historical migration plan and implementation record. The launcher was removed in commit `983a9b3`. [Step 22](22_gcs_terraform_and_hardening_roadmap.md) records infrastructure and recovery work; [Step 23](23_distributed_transcoding.md) replaced job-level worker ownership with task ownership.

**Original plan (December 9, 2026).** This replaced the local launcher described in [Step 17](17_local_worker_launcher.md). The original database reliability requirements were carried forward into Steps 22 and 23.

## 1. Target architecture

```mermaid
flowchart TD
    A[Go API] -->|Complete upload and commit job| P[(PostgreSQL)]
    A -->|Async invoke| L[Lambda dispatcher]
    L -->|RunJob REST v2| E{Environment}
    E -->|Development| F[Floci GCP]
    E -->|Production| G[Google Cloud Run Jobs]
    F --> W[One-shot Go worker]
    G --> W
    W -->|Claim one eligible job and update state| P
    W --> S[Backblaze B2 and FFmpeg HLS pipeline]
    R[Scheduled recovery Lambda] -->|Find due work| P
    R -->|Bounded redispatch| L
```

The dispatcher requests compute, not transcoding. Each execution contains one task, and each task claims at most one eligible PostgreSQL job, processes it, cleans up and exits. No job ID is required in the dispatch payload. A job definition is provisioned once; each dispatch runs that existing definition rather than creating a new definition. Floci starts actual local Docker containers; Cloud Run provisions managed execution environments in production.

### Change inventory

| Component | Action |
|---|---|
| Main Go API | Retain upload completion, committed job creation and asynchronous Lambda invocation |
| PostgreSQL jobs | Retain; finish leases, ownership fencing and retries |
| Lambda dispatcher | Replace launcher HTTP call with Cloud Run v2 RunJob |
| Launcher API | Delete only after end-to-end cutover |
| Launcher semaphore, goroutines and Docker client | Remove with launcher, not with worker |
| Floci AWS / existing Lambda emulator | Retain if currently used |
| Floci GCP | Add locally with Docker-backed execution |
| Worker binary, Dockerfile and FFmpeg pipeline | Retain; adapt runtime configuration and shutdown if required |
| Cloud Run job definition | Create local and production definitions |
| Recovery Lambda / schedule | Implement; required for unattended recovery |
| SQS | Do not reintroduce; remove any residual unused integration after checking consumers |
| Secrets | Supply worker and dispatcher separately; Vault/Infisical selection remains a separate task |

Repository paths below are proposed, not inspected. Do not delete a shared dependency simply because the launcher uses it.

## 2. Phase 0 — Baseline and migration safety

- [ ] Create a migration branch and capture a working upload-to-worker test with the current launcher.
- [ ] Inventory launcher entrypoint, Dockerfile, HTTP client, route configuration, environment variables, Compose services, scripts, IAM and CI workflows.
- [ ] Record current job schema and worker claim/finalization behavior. Reuse existing schema and status names rather than creating a second queue.
- [ ] Keep the launcher working during migration. Switch only one dispatch backend on at a time.
- [ ] Use development data, storage prefixes and separate credentials for emulator testing.

**Done when:** the existing behavior is reproducible and rollback configuration is recorded.

## 3. Phase 1 — Add Floci GCP locally

- [ ] Pin a tested Floci GCP image tag/digest, rather than using `latest` indefinitely.
- [ ] Add a `floci-gcp` service to the existing local Compose setup. Its documented default port is 4588; enable Docker-backed Cloud Run execution (do not enable mock mode).
- [ ] Mount the Docker socket into the emulator only. This is effectively privileged host access; keep the emulator private, never expose it publicly and never replicate this socket mount in production.
- [ ] Connect the emulator and Lambda runtime to a reachable Docker network. If using a local AWS Lambda emulator, verify the *spawned Lambda container* can resolve and reach `floci-gcp:4588`, not just the host or emulator parent container.
- [ ] Configure the spawned Cloud Run task network according to the pinned Floci release. `FLOCI_GCP_SERVICES_DOCKER_NETWORK` is documented in the project; verify the exact network name and release configuration.
- [ ] Verify spawned workers can reach PostgreSQL, any required Redis instance and object storage. Inside a container, `localhost` is that container, not the host. Use service DNS or a deliberate host gateway as appropriate.
- [ ] Restrict local testing to one execution at a time initially; removing the semaphore does not remove local machine resource limits.

Illustrative Compose fragment (merge into existing Compose, pin image before use):

```yaml
services:
  floci-gcp:
    image: floci/floci-gcp:${FLOCI_GCP_VERSION}
    ports:
      - "127.0.0.1:4588:4588"
    environment:
      FLOCI_GCP_SERVICES_CLOUDRUN_MOCK: "false"
      FLOCI_GCP_SERVICES_DOCKER_NETWORK: video-engine-dev
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
    networks:
      - dev
networks:
  dev:
    name: video-engine-dev
```

Confirm socket path on your Docker/OrbStack setup. Integrate existing networks rather than duplicating them. The configuration is illustrative and not execution-tested.

**Done when:** local Cloud Run API is reachable from both host tooling and the Lambda runtime.

## 4. Phase 2 — Register and manually execute the worker job

- [ ] Build the existing worker image using the worker Dockerfile; verify that FFmpeg and the required architecture are present.
- [ ] Make the image accessible to the emulator's Docker daemon (local tag or reachable registry, depending on the pinned emulator behavior).
- [ ] Create a Cloud Run job named `video-worker` using Floci's documented Cloud Run API or `gcplocal` CLI. The exact image reference, project and region are configuration values.
- [ ] Configure one task, parallelism one, max task retries zero initially, appropriate timeout, and worker bootstrap configuration.
- [ ] Inject worker configuration via the job template or supported local secret mechanism. Do not put real credentials in committed YAML or image layers.
- [ ] Create a test pending job in PostgreSQL. Invoke the registered Cloud Run job manually. Observe execution/task status, real Docker container logs, and DB state.
- [ ] Test no pending job: worker should exit successfully without performing transcoding.

Conceptual CLI (use the Floci-compatible CLI wrapper for local calls; verify flags against pinned version):

```sh
gcplocal run jobs create video-worker \
  --image video-worker:dev --region asia-south1 \
  --tasks 1 --parallelism 1 --max-retries 0

gcplocal run jobs execute video-worker --region asia-south1
```

Set the local project and emulator endpoint using documented `gcplocal` configuration first. Supply the actual worker runtime configuration separately. If CLI flags or local image resolution differ, use the v2 REST API.

**Done when:** Floci starts a real worker container and a small test video reaches the completed state without the Launcher API.

## 5. Phase 3 — Refactor Lambda dispatcher

### Create or adapt

Suggested layout (map to actual repository):

```text
cmd/dispatcher/main.go
internal/dispatcher/handler.go
internal/dispatcher/cloudrun.go
internal/config/dispatcher.go
deploy/cloudrun/               # job definition and provisioning scripts
```

- [ ] Add the Go Cloud Run v2 client (`cloud.google.com/go/run/apiv2`) and pin dependencies through go.mod/go.sum.
- [ ] Use REST/HTTP JSON transport for compatibility with Floci. Production may use the same REST client with Google authentication.
- [ ] Initialize/reuse the client outside the invocation handler where practical; respect invocation context deadlines.
- [ ] Build the fully qualified resource name: `projects/{project}/locations/{region}/jobs/{job}`.
- [ ] Call `RunJob` once per dispatch. Return success when the provider accepts the request and returns an operation; do not wait for FFmpeg or the execution to finish.
- [ ] Log operation name, resource name, dispatch correlation ID, latency and outcome; never log credentials. Acceptance is not completion.
- [ ] Return errors for transient dispatch failure, including network errors, quota errors and provider 5xx; configure bounded async Lambda retries. Alert on persistent authentication/configuration errors rather than retrying indefinitely.
- [ ] Treat timeout or lost response as ambiguous: the execution may already have started. Duplicate launches are possible. PostgreSQL atomic claims prevent duplicate valid ownership; extra containers may still cost money.
- [ ] Keep existing Lambda handler event shape compatible with API invocation. Optional dispatch correlation ID is useful, but no job ID is needed for selecting a job.

Illustrative client logic (adapt constructor and shutdown to application wiring; compile against pinned SDK):

```go
import (
    "context"
    "fmt"
    run "cloud.google.com/go/run/apiv2"
    runpb "cloud.google.com/go/run/apiv2/runpb"
    "google.golang.org/api/option"
)

// Called once during initialization. Validate config before calling.
func newClient(ctx context.Context, local bool, endpoint string) (*run.JobsClient, error) {
    if local {
        return run.NewJobsRESTClient(ctx,
            option.WithEndpoint(endpoint),
            option.WithoutAuthentication(),
        )
    }
    return run.NewJobsRESTClient(ctx) // authenticated ADC
}

func dispatch(ctx context.Context, client *run.JobsClient, project, region, job string) (string, error) {
    name := fmt.Sprintf("projects/%s/locations/%s/jobs/%s", project, region, job)
    op, err := client.RunJob(ctx, &runpb.RunJobRequest{Name: name})
    if err != nil {
        return "", err
    }
    return op.Name(), nil // no op.Wait()
}
```

Configuration example:

| Key | Local Lambda | Production Lambda |
|---|---|---|
| ENV | development | production |
| GCP_ENDPOINT | http://floci-gcp:4588 | unset (official endpoint) |
| GCP_PROJECT_ID | local project | actual GCP project |
| GCP_REGION | asia-south1 | selected supported region |
| GCP_JOB_NAME | video-worker | video-worker |
| GOOGLE_APPLICATION_CREDENTIALS | unset | optional path to WIF external-account config |

Fail closed: production must not use an unauthenticated or arbitrary emulator endpoint. Development should not silently fall back to real GCP. A real AWS Lambda cannot reach a private local emulator without network connectivity; use the existing local Lambda runtime for normal development.

**Done when:** dispatcher tests verify correct resource name, REST endpoint, operation acceptance, timeout and error handling. No transcoding logic enters Lambda.

## 6. Phase 4 — Complete database job reliability

This is outstanding work from the previous plan and is not optional for unattended production.

- [ ] Verify atomic job claiming using a short transaction with `FOR UPDATE SKIP LOCKED` or equivalent. Never keep a DB transaction open during FFmpeg.
- [ ] Add missing lease expiry, heartbeat timestamp, unique execution token, attempt counter, max attempts, next retry time and error details using versioned migrations.
- [ ] Claim increments attempt count and creates a fresh execution token. Select oldest eligible job; do not select completed or terminal failed jobs.
- [ ] Renew lease periodically using conditional updates matching job ID, PROCESSING status, token and unexpired lease. Stop processing if ownership is lost; cancel FFmpeg and clean up.
- [ ] Guard completion/failure writes with the same ownership checks. Expired or superseded attempts must not finalize a job.
- [ ] Upload HLS output into attempt-specific object prefixes. Publish only the winning manifest pointer and playback-ready state atomically in PostgreSQL. Do not let stale workers overwrite a shared final path; clean orphan outputs later.
- [ ] On retryable error, record error, schedule backoff and exit nonzero after cleanup. On permanent failure or exhausted attempts, mark FAILED. No job available is a normal exit zero.
- [ ] On unexpected death, recover after lease expiry. Ensure expired final attempts become terminal FAILED rather than getting stuck forever.
- [ ] Set explicit job runtime deadlines; handle SIGTERM and context cancellation. Ensure lease renewal spans downloads, FFmpeg and upload.

Example initial settings (tune): lease 60s, heartbeat 15s, max attempts 3, exponential backoff. See the prior PostgreSQL migration plan for detailed schema and repository guidance.

**Done when:** two concurrent workers cannot hold the same valid lease; a killed worker can be reclaimed; stale worker cannot publish results; retries eventually stop.

## 7. Phase 5 — Recovery dispatcher and scheduling

- [ ] Create recovery handler (separate Lambda or separate entrypoint using shared dispatch package).
- [ ] Schedule via EventBridge Scheduler in production; local equivalent can be a manual invocation or supported emulator schedule.
- [ ] Query pending jobs, due retry jobs and expired processing leases. Reconcile expired jobs and terminal attempts atomically before redispatch.
- [ ] Invoke dispatcher for a bounded number of eligible jobs per sweep; do not launch one execution per entire backlog without limits.
- [ ] Avoid repeated launches while accepted executions are still starting. Start with a conservative dispatch cooldown and bounded sweep; for stronger guarantees, add persistent dispatch reservations with expiry and reconciliation of provider operation/execution state. A cooldown alone is not an exact global concurrency cap.
- [ ] Ensure overlapping sweeps do not continually launch duplicates; use a short DB advisory lock or durable scheduler reservation plus per-dispatch tracking as appropriate. Do not hold DB transaction open across long provider calls.
- [ ] Keep PostgreSQL authoritative. Handle API crash after DB commit but before Lambda invocation, rejected dispatch, worker launch failure and worker death.
- [ ] Configure alerting for overdue jobs, repeated dispatch failures and exhausted attempts.

**Retry ownership:** initially set Cloud Run task retries to zero so retry scheduling belongs to the database and recovery handler. An automatic task retry could claim an unrelated job in the current pull-based model. Lambda async retries concern dispatch only, not successful transcoding.

**Done when:** a job left pending without any successful initial dispatch eventually completes via scheduled recovery; a crashed worker is redispatched safely.

## 8. Phase 6 — Local integration and cutover

- [ ] Switch existing API's dispatcher Lambda to the new implementation; API still commits the job before asynchronous invocation.
- [ ] Verify complete multipart upload -> DB job -> Lambda -> Floci -> real Docker worker -> HLS -> DB completion.
- [ ] Verify duplicate upload completion does not create duplicate logical jobs; test duplicate Lambda events and simultaneous workers.
- [ ] Stop Floci during dispatch, restore it, and verify recovery. Kill worker mid-transcode, verify recovery and cleanup. Simulate storage and database failures.
- [ ] Test no-work execution, exhausted retries, malformed configuration and unavailable credentials.
- [ ] Confirm worker logs and operation/execution IDs are traceable; confirm dispatch latency is independent of video processing duration.
- [ ] Run a representative large video test; measure peak CPU, RAM, working storage and runtime.

**Cutover gate:** local end-to-end path works without launcher, recovery tests pass, and rollback path is documented.

## 9. Phase 7 — Remove Launcher API and dead code

Only after Phase 6 passes:

- [ ] Delete launcher entrypoint, dedicated HTTP routes/health endpoint, Dockerfile and launcher-only tests.
- [ ] Delete launcher-specific Docker Engine client, semaphore, goroutine-based launch logic, and HTTP request/response types (202/429 contract).
- [ ] Delete dispatcher HTTP launcher adapter and launcher URL/token configuration; rotate or revoke retired credentials.
- [ ] Remove launcher Compose service, ports, volumes, build scripts, deployment manifests, CI jobs and health probes.
- [ ] Remove launcher tunnel/DNS/API authentication if exclusively used by launcher. Do not expose Docker socket remotely.
- [ ] Remove stale SQS code/config only if no remaining consumer needs it. Do not remove shared AWS SDK dependencies still used for storage or Lambda.
- [ ] Remove unused imports/dependencies (`go mod tidy`), update README/architecture diagrams, run `go test ./...`, build all remaining binaries.
- [ ] Keep worker Dockerfile, FFmpeg tooling, local Docker daemon and Floci socket integration.

**Done when:** no runtime component references the old launcher and local tests pass from a clean environment.

## 10. Phase 8 — Production Cloud Run deployment

- [ ] Create GCP project, billing configuration, Cloud Run and Artifact Registry APIs, registry repository and dedicated worker runtime service account.
- [ ] Build a Cloud Run-compatible worker image (verify required Linux architecture); publish immutable image tag/digest to Artifact Registry using CI. Do not bake secrets into images.
- [ ] Deploy/update a Cloud Run Job referencing the image digest; one task, parallelism one, max retries zero initially. Set CPU/memory and timeout based on measured workloads, not example values.
- [ ] **Large-video blocker:** Cloud Run's default writable filesystem is memory-backed. Raw 4–5 GB video plus multiple HLS renditions and FFmpeg overhead may exceed an 8 GiB allocation. Measure peak usage; choose sufficient resources or redesign scratch storage/streaming. Do not assume VM-style 20 GB disk. Verify current volume and resource limits before committing to a compute profile.
- [ ] Verify outbound connectivity to PostgreSQL and Backblaze B2, TLS and DB connection limits, storage egress/latency and job execution cost.
- [ ] Configure worker secrets independently of Lambda. For centralized Vault/Infisical later, prefer workload identity and least privilege; validate access, token lifetime and availability. No need to block dispatcher migration on choosing a secret manager, but production requires secure bootstrap credentials.
- [ ] Configure AWS-to-GCP Workload Identity Federation for the dispatcher Lambda execution role, using a narrowly scoped GCP identity (service account impersonation if chosen). Grant only permission to execute the designated job; no overrides are needed in the current model. Validate actual Lambda credential discovery with the external-account configuration and pinned Go auth library; do not assume local ADC tests prove AWS federation works.
- [ ] Set Lambda production config, deploy and smoke-test against actual GCP. Verify denied access to unrelated jobs and no insecure local endpoint settings.
- [ ] Deploy scheduled recovery Lambda, alerts and dashboards. Monitor accepted dispatches, execution/task outcomes, lease expiry, retry counts, pending age and costs.
- [ ] Set budgets/alerts and review quotas. Budget alerts are not hard spending caps. A single-task execution does not limit concurrent *executions*. No custom global semaphore initially; add durable concurrency reservations if cost or shared dependencies require them.

**Production gate:** actual cloud execution succeeds on a representative file, secure authentication works, recovery works after simulated crash, and resource usage/cost are acceptable.

## 11. Rollback and final acceptance

Before deleting the launcher, retain its working configuration in git. Roll back by switching dispatcher to the old launcher and disabling the new recovery dispatch path if necessary. Do not send both paths simultaneously. Do not roll back durable job schema blindly or delete pending rows. Stop new dispatches and reconcile in-flight executions before changing backend. Preserve successful output pointers and job history.

- [ ] No separate Launcher API deployment, URL or auth token needed.
- [ ] Same dispatcher code uses Floci locally and authenticated Cloud Run in production.
- [ ] Same worker image behavior across environments, one job per execution.
- [ ] No SQS dependence; PostgreSQL is durable job authority.
- [ ] Crash recovery, ownership fencing and retries validated.
- [ ] Production sizing, security and cost reviewed.

## References and verification notes

- Floci GCP repository: https://github.com/floci-io/floci-gcp
- Floci installation: https://floci.io/floci-gcp/getting-started/installation/
- Floci Cloud Run service docs: https://github.com/floci-io/floci-gcp/blob/main/docs/services/cloud-run.md
- Floci Docker network configuration: https://github.com/floci-io/floci-gcp/blob/main/docs/configuration/docker-compose.md
- Cloud Run job creation: https://docs.cloud.google.com/run/docs/create-jobs
- Cloud Run job execution: https://docs.cloud.google.com/run/docs/execute/jobs
- Cloud Run job service identity: https://docs.cloud.google.com/run/docs/configuring/jobs/service-identity
- Workload Identity Federation with other clouds: https://cloud.google.com/iam/docs/workload-identity-federation-with-other-clouds
- Cloud Run container contract: https://cloud.google.com/run/docs/container-contract

Floci's documented REST and Docker-backed job support and Google's job execution model were checked on December 9, 2026. The repository itself was not inspected, and examples were not compiled or executed. Verify emulator image/tag, networking, CLI syntax, SDK compatibility, authentication and resource requirements with the actual environment. The existing database plan was used as the baseline; this file focuses on the launcher replacement and outstanding reliability work rather than rebuilding the application.
