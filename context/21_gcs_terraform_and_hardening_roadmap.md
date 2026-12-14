# Roadmap: Terraform IaC → GCS (`us-central1`) Migration → Phase 4/5 Hardening

## Current Live State & Handoff Context (Dec 14, 2026)

- **GCP Project:** `video-worker-prod-517319` (project number `304393630497`), all regional resources in **`us-central1`**:
  - **GCS Bucket:** `stillroom-files` (`us-central1`, Always Free 5 GB + 100 GB/mo egress, CORS enabled, 3-day auto-delete lifecycle rule).
  - **Artifact Registry:** `us-central1-docker.pkg.dev/video-worker-prod-517319/video-engine` (3-version / 4-day cleanup policy).
  - **Cloud Run Job:** `video-worker` (`us-central1`, `tasks=1`, `parallelism=1`, `max_retries=0`, `4Gi` RAM, `STORAGE_PROVIDER=gcs`, `AWS_BUCKET=stillroom-files`, SA `video-worker-runtime`).
- **Storage & CDN Architecture (Verified E2E):**
  - **`cmd/worker`:** Native `internal/storage/gcs` (`cloud.google.com/go/storage`) using `video-worker-runtime` SA (no HMAC keys needed).
  - **`cmd/api`:** Uses `internal/storage/s3` pointed at `https://storage.googleapis.com` with `api-storage` HMAC keys for multipart uploads.
  - **Playback CDN:** Cloudflare Worker in `deploy/cdn-worker/` (`stillroom-cdn`, `aws4fetch` SigV4) proxies `/hls/*` from private `stillroom-files` using `cdn-reader` (`roles/storage.objectViewer`) HMAC keys.
- **AWS Lambda Dispatcher:** `video-worker-dispatcher` (`ap-south-1`, `arm64`, `ENV=production`, `GCP_REGION=us-central1`) authenticates to GCP via `aws-oidc-pool` / `aws-provider` WIF (`build/gcp-wif-config.json`).
- **Terraform (`infra/`):** `main.tf`, `variables.tf`, `outputs.tf`, `github-actions.tf`, `cloudrun.tf`, `lambda.tf`, `gcs.tf` (local state in `infra/terraform.tfstate`).
- **Next Session Priorities:**
  1. Test a 3–4 GB movie (bump `worker_run_job` memory to `8Gi`–`16Gi` in `infra/cloudrun.tf`).
  2. Clean up unused `worker-s3-access-key` / `worker-s3-secret-key` secrets & unused `storage_provider` variable in `infra/`.
  3. Complete **Stage 4** (Phase 4 & 5 reliability: retryable backoff + `os.Exit(1)` in `cmd/worker/main.go`, `RecoverExpiredJobs` + `CountEligibleJobs` in `job_repo.go`, partial indexes, and `cmd/recovery` + EventBridge Scheduler).
  4. Optional **Stage 1.3**: Move `terraform.tfstate` to a `backend "gcs"` bucket + GitHub Actions CI/CD.

---

## Stage 1 — Learn Terraform & Move GCP Setup into IaC (`infra/`)

### 1.1 Learn the Core Concepts

- [x] Complete [Terraform Get Started — Google Cloud](https://developer.hashicorp.com/terraform/tutorials/gcp-get-started) (bucket, variables, `for_each`, `depends_on`, `destroy`).
- [x] Read and apply core language concepts (`variables`, `outputs`, `dynamic` blocks, `locals`).

### 1.2 Initialize `infra/` & Provision `video-worker-prod-517319` via `tf`

- [x] Create `infra/` (`main.tf`, `variables.tf`, `outputs.tf`, `github-actions.tf`, `cloudrun.tf`, `lambda.tf`, `gcs.tf`; keep `*.tfstate*` and `*.tfvars` gitignored).
- [x] Define the GCP project resources declaratively:
  - Enabled APIs (`run`, `artifactregistry`, `iam`, `iamcredentials`, `sts`, `secretmanager`)
  - Artifact Registry Docker repository (`video-engine`) + 3-version / 4-day cleanup policy
  - Secret Manager secret resources (`worker-db-url`, `worker-redis-url`, `worker-s3-access-key`, `worker-s3-secret-key`) — **values added manually/out-of-band, never in `.tf` files**
  - Worker runtime Service Account (`video-worker-runtime`) + least-privilege Secret Manager IAM
  - Cloud Run Job (`video-worker`, `tasks=1`, `parallelism=1`, `max_retries=0`, `4Gi` RAM)
  - AWS-to-GCP Workload Identity Federation (`aws-oidc-pool`, `aws-provider`, `lambda` SA + `roles/run.invoker`)
  - GitHub Actions CI WIF (`github-oidc-pool`, `github-provider`, `github-ci` + `roles/artifactregistry.writer`)
- [x] Clean up manual `asia-south1` resources, apply `infra/` cleanly, rebuild `build/dispatcher.zip`, and verify full UI upload → Lambda → Cloud Run → B2 → Postgres `COMPLETED`.

### 1.3 Move Terraform into GitHub Actions CI/CD (Future)

- [ ] **Move `terraform.tfstate` off your Mac into a GCS Remote Backend:**
  - Add a `backend "gcs"` block in [infra/main.tf](file:///Users/sudarshanavsharma/Downloads/coding/video-engine/infra/main.tf) pointing to a dedicated GCS bucket (with versioning enabled) so both your Mac and CI share one state file.
- [ ] **Pass `terraform.tfvars` values via GitHub Secrets/Vars:**
  - Use `TF_VAR_*` environment variables in the workflow (e.g., `TF_VAR_aws_account_id`, `TF_VAR_gcp_project`, `TF_VAR_lambda_role_name`) since `*.tfvars` stays out of Git.
- [ ] **Grant `github-ci` Terraform permissions & add a workflow:**
  - Give `github-ci` permission to manage those GCP resources, then run `terraform plan` on Pull Requests and `terraform apply -auto-approve` on merge to `main`.

---

## Stage 2 — Move Object Storage to GCS (`us-central1` Always Free)

> [!NOTE]
> **Why `us-central1`:** GCS Always Free (**5 GB storage + 100 GB/month worldwide egress**) applies to `us-central1`, `us-east1`, and `us-west1` (not `asia-south1`). Running both Cloud Run `video-worker` and the GCS bucket in `us-central1` keeps storage, worker transfer, compute, and ~50 GB/month streaming at **₹0/month** post-trial.

### 2.1 Provision Bucket & Safety Lifecycle (via Terraform)

- [x] Create GCS bucket (`stillroom-files`, Uniform bucket-level access) with CORS (`ETag`, `Range`, `PUT`/`GET`) and 3-day auto-delete lifecycle rule in [infra/gcs.tf](file:///Users/sudarshanavsharma/Downloads/coding/video-engine/infra/gcs.tf).
- [x] Grant `video-worker-runtime` `roles/storage.objectAdmin` scoped **only** to `stillroom-files`.
- [x] Switch `gcp_region` in `infra/terraform.tfvars` from `asia-south1` to **`us-central1`** (bump to `8Gi`–`16Gi` RAM before 3–4 GB movie tests).

### 2.2 Storage Integration (`internal/storage/`) & Cloudflare CDN Proxy

- [x] Implement native `internal/storage/gcs` (`cloud.google.com/go/storage`) for `cmd/worker`, wired via `STORAGE_PROVIDER=gcs` in `internal/config/worker_config.go` and `cmd/worker/main.go`.
- [x] Provision `api-storage` (HMAC for `cmd/api` multipart uploads via `https://storage.googleapis.com`) and `cdn-reader` (read-only HMAC for Cloudflare Worker).
- [x] Scaffold Cloudflare Worker CDN proxy (`deploy/cdn-worker/`) to serve `/hls/*` from private `stillroom-files` using SigV4 (`aws4fetch`).
- [x] Update GitHub Actions / Cloud Run Job region to `us-central1` and update Lambda env `GCP_REGION=us-central1`.
- [x] Deploy `deploy/cdn-worker/` (`wrangler secret put` + `wrangler deploy`), update `cmd/api` env (`AWS_S3_ENDPOINT`, `AWS_BUCKET`, `AWS_CDN_BASE_URL`, `api-storage` HMAC keys), and apply new `worker_image` digest in `infra/terraform.tfvars`.

### 2.3 Verify with 720p & Large (3–4 GB) Video Tests

- [x] Test end-to-end on `us-central1` GCS + Cloudflare Worker: API → Lambda → `us-central1` Cloud Run → `stillroom-files` → Cloudflare Worker playback.
- [ ] Test a 3–4 GB movie with `--memory=8Gi` or `16Gi` and verify peak memory/runtime and smooth HLS playback from India.

---

## Stage 3 — Clean Up Retired Resources

- [x] Remove retired `asia-south1` Cloud Run Job and Artifact Registry repository.
- [ ] Remove any unused Backblaze B2 / S3 worker secrets once `us-central1` GCS E2E is verified.
- [ ] Verify GCP Spend Cap / Budget Alert covers `us-central1` Cloud Run + GCS.

---

## Stage 4 — Finish Phase 4 & Phase 5 (Retry Backoff + Scheduled Recovery)

- [ ] **Worker retry classification & exit code (`cmd/worker/main.go`):**
  - Classify transient errors (S3/GCS network timeouts, temporary DB errors) as `retryable = true` with exponential backoff, vs. permanent errors (invalid media / corrupt file) as `retryable = false`.
  - Exit nonzero (`os.Exit(1)`) on failed attempts so Cloud Run marks failed executions accurately.
- [ ] **Repository recovery & metrics (`internal/repository/postgres/job_repo.go` & `migrations/`):**
  - Add partial indexes `transcoding_jobs_ready_idx` and `transcoding_jobs_expired_idx` if not yet present.
  - Implement `RecoverExpiredJobs(ctx, batchSize, baseBackoff)` using `FOR UPDATE SKIP LOCKED` to move expired `PROCESSING` leases to `RETRY_PENDING` (or `FAILED` when `attempt_count >= max_attempts`).
  - Implement `CountEligibleJobs(ctx)` returning ready job count and oldest pending age.
- [ ] **Scheduled recovery handler (Phase 5):**
  - Create `cmd/recovery/main.go` calling `RecoverExpiredJobs` + `CountEligibleJobs` and invoking `dispatcher.RunCloudRunJob` in bounded batches (with cooldown/lock to prevent duplicate floods).
  - Provision the recovery Lambda + EventBridge Scheduler rule via Terraform.
