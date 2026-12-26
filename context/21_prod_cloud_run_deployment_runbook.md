# Step 21 — Production Deployment Runbook — Cloud Run Worker & AWS Lambda Dispatcher

> Historical manual production runbook. Later Terraform and GCS changes are in [Step 22](22_gcs_terraform_and_hardening_roadmap.md). Consult current infrastructure and workflow files before deploying.

Step-by-step checklist to take `video-engine` from local Floci testing to production on **Google Cloud Run Jobs** + **AWS Lambda**.

> [!IMPORTANT]
> **Registry Note (`ghcr.io` vs. Google Artifact Registry):**
> Google Cloud Run Jobs **cannot** pull private images from GitHub Container Registry (`ghcr.io`) or AWS ECR. Use **GitHub Actions** for free build-on-push CI, and push the `video-worker` image to **Google Artifact Registry** (0.5 GB/month free tier; add a cleanup policy to keep costs ~$0). *(If you deploy `cmd/api` to a VM/ECS/Coolify, that image can still use `ghcr.io` or ECR.)*

---

## Step 1 — Google Artifact Registry & GitHub Actions CI

### 1.1 GCP Project & Artifact Registry Setup
- [ ] Create (or select) a GCP project and link billing.
- [ ] Enable required APIs:
  - `run.googleapis.com` (Cloud Run)
  - `artifactregistry.googleapis.com` (Artifact Registry)
  - `iam.googleapis.com` and `iamcredentials.googleapis.com` (IAM & Workload Identity Federation)
  - `sts.googleapis.com` (Security Token Service for WIF)
- [ ] Create a Docker Artifact Registry repository (e.g., `video-engine` in `asia-south1`).
- [ ] Configure a **Cleanup Policy** on the repository (e.g., keep the last 3–5 tagged/untagged images) so storage stays within the 0.5 GB free tier.

### 1.2 GitHub Actions → Artifact Registry (Keyless OIDC)
- [ ] Create a GCP Workload Identity Pool & Provider for GitHub Actions (`token.actions.githubusercontent.com`), scoped to your GitHub repo (`attribute.repository == "<owner>/<repo>"`).
- [ ] Create a CI Service Account with `roles/artifactregistry.writer` (and optionally `roles/run.developer` if CI will update the Cloud Run Job image digest).
- [ ] Add `.github/workflows/build-worker.yml` triggered on push to `main`:
  - Checks out repo
  - Authenticates via `google-github-actions/auth` (OIDC, no JSON keys)
  - Builds `Dockerfile.worker` on `ubuntu-latest` (`linux/amd64`, matching Cloud Run)
  - Pushes `asia-south1-docker.pkg.dev/<project>/video-engine/video-worker:<git-sha>` (and captures the immutable `@sha256:...` digest)
- [ ] Push a commit and verify the `video-worker` image appears in Artifact Registry.

---

## Step 2 — Cloud Run Job (`video-worker`) Setup

### 2.1 Worker Runtime Service Account
- [ ] Create a dedicated GCP Service Account for the worker (e.g., `video-worker-runtime@<project>.iam.gserviceaccount.com`) with **least privilege** (only Secret Manager access if using GCP Secret Manager, and logging).

### 2.2 Create & Configure the Cloud Run Job
- [ ] Create the `video-worker` Cloud Run Job in `asia-south1` pointing to the immutable Artifact Registry image digest:
  - **Tasks:** `1`
  - **Parallelism:** `1`
  - **Max retries:** `0` (retry scheduling belongs to PostgreSQL + recovery dispatcher)
  - **Timeout:** set based on your largest expected video (e.g., `1800s`–`3600s`)
  - **Resources:** at least **`4Gi` memory / `4000m` CPU** for 1080p/4K transcoding.
    > [!WARNING]
    > Cloud Run's `/tmp` is **memory-backed**. The `memory` limit must fit the raw downloaded video + all HLS output files in `/tmp` + FFmpeg's working RAM simultaneously. Measure with a representative large video before finalizing.
- [ ] Supply worker runtime environment variables (via GCP Secret Manager references or Cloud Run job env vars — never bake into the Docker image):
  - `PORT=8080`
  - `ENV=production`
  - `DB_URL` (production PostgreSQL connection string with TLS, e.g., `sslmode=require`)
  - `REDIS_URL` (production Redis URL)
  - `JWT_SECRET`
  - `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION`
  - `AWS_BUCKET`, `AWS_CDN_BASE_URL`
  - `AWS_S3_ACCESS_KEY_ID`, `AWS_S3_SECRET_ACCESS_KEY`, `AWS_S3_ENDPOINT` (Backblaze B2 S3-compatible endpoint)
- [ ] Manually execute `video-worker` once from the GCP Console / `gcloud run jobs execute video-worker --region asia-south1`:
  - Verify it connects to production Postgres & Redis, logs `"No jobs to process"`, and exits `0`.

---

## Step 3 — AWS-to-GCP Workload Identity Federation (for Lambda)

Allows your AWS Lambda dispatcher to call `RunJob` in GCP using its AWS IAM Execution Role — **no long-lived GCP JSON private keys**.

- [ ] Create a GCP Service Account for the dispatcher (e.g., `lambda-dispatcher@<project>.iam.gserviceaccount.com`).
- [ ] Grant it **`roles/run.invoker`** scoped **only** to the `video-worker` Cloud Run Job (not project-wide).
- [ ] Create a GCP Workload Identity Pool & **AWS Provider** trusting your AWS Account ID (and restrict the attribute condition to your Lambda's IAM Role ARN, e.g., `assertion.arn.startsWith("arn:aws:sts::<account-id>:assumed-role/<lambda-role-name>/")`).
- [ ] Bind `roles/iam.workloadIdentityUser` on the `lambda-dispatcher` service account to that WIF principal.
- [ ] Generate the **WIF external-account credential JSON** (`gcloud iam workload-identity-pools create-cred-config ...`) and package it with your Lambda (or load via path).
  - Note: this external-account config file contains **no secrets** — it only tells the Google SDK how to exchange the Lambda's AWS STS signature for a short-lived GCP token.

---

## Step 4 — Build & Deploy the Dispatcher Lambda

### 4.1 Build `dispatcher.zip`
- [ ] Build the Linux binary from `cmd/dispatcher`:
  - Match your Lambda's architecture (`GOARCH=amd64` for x86_64 Lambda, or `arm64` for Graviton2 Lambda).
  - Use `CGO_ENABLED=0 GOOS=linux` and `-ldflags="-s -w" -tags lambda.norpc`, outputting `build/bootstrap`.
- [ ] Zip `build/bootstrap` (and the non-secret WIF `gcp-wif-config.json` if bundled) into `build/dispatcher.zip`.

### 4.2 Deploy & Configure Lambda in AWS
- [ ] Create/update the Lambda function (runtime: `provided.al2023`) with `build/dispatcher.zip`.
- [ ] Configure **Asynchronous Invocation** settings:
  - Set bounded retry attempts (e.g., `2`) and max event age.
  - Attach a DLQ / CloudWatch alarm on repeated dispatch errors.
- [ ] Set the Lambda production environment variables:
  - `ENV=production`
  - `GCP_PROJECT_ID=<your-gcp-project-id>`
  - `GCP_REGION=asia-south1`
  - `GCP_JOB_NAME=video-worker`
  - `GOOGLE_APPLICATION_CREDENTIALS=/var/task/gcp-wif-config.json` (path to the WIF external-account config)
  - **Ensure `GCP_ENDPOINT` is NOT set** (`MustLoadDispatcherConfig` fails closed if it is set in production).
- [ ] Run a test invoke on the AWS Lambda and verify:
  - CloudWatch Logs show `"dispatched cloud run job"` with an `operation_name`.
  - Cloud Run Jobs shows a new execution of `video-worker` started and exited `0` (`"No jobs to process"`).

---

## Step 5 — Update the Main Go API Environment

- [ ] Verify your API's production environment variables (used by `internal/config/config.go` and `internal/dispatcher/lambda/lambda.go`):
  - `ENV=production` (ensures `NewLambdaDispatcher` uses real AWS Lambda instead of `http://localhost:4566`)
  - `LAMBDA_FUNCTION_NAME=<your-aws-lambda-function-name>`
  - `AWS_REGION` / `AWS_DEFAULT_REGION` matching where the Lambda is deployed
  - IAM permissions on the API's role/credentials allowing `lambda:InvokeFunction` on that Lambda ARN.
- [ ] Remove any retired `AWS_QUEUE_URL`, `LAUNCH_URL`, or `LAUNCH_AUTH_TOKEN` variables from production API config.

---

## Step 6 — Production Smoke Test & Hardening Gate

- [ ] Upload a small test video through the production API and trace:
  1. `transcoding_jobs` row created (`PENDING`)
  2. API invokes Lambda asynchronously
  3. Lambda calls Cloud Run `RunJob`
  4. `video-worker` claims job, transcodes, uploads to `hls/<videoId>/<executionToken>/...` on Backblaze B2, and marks `COMPLETED`
  5. Playback works via CDN URL.
- [ ] Set GCP **Budget & Alerts** (note: alerts notify, they do not hard-cap spending).
- [ ] **Before high-traffic unattended production**, finish the remaining reliability items from [20_cloud_run_dispatcher_migration.md](20_cloud_run_dispatcher_migration.md):
  - Retryable error classification + exponential backoff + `os.Exit(1)` on worker failure (Phase 4)
  - `RecoverExpiredJobs` + scheduled recovery Lambda via EventBridge Scheduler (Phase 5).
