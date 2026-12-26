# Step 22 — Roadmap: Terraform IaC → GCS (`us-central1`) Migration → Phase 4/5 Hardening

> Implemented historical infrastructure migration and single-worker recovery record. The single-resolution worker and job-level recovery described here evolved in [Step 23](23_distributed_transcoding.md). Pricing and live-resource settings are historical observations.

## Recorded deployment state (December 14, 2026)

- **GCP Project:** `video-worker-prod-517319` (project number `304393630497`), all regional resources in **`us-central1`**:
  - **GCS Bucket:** `stillroom-files` (`us-central1`, Always Free 5 GB + 100 GB/mo egress, CORS enabled, 3-day auto-delete lifecycle rule).
  - **Artifact Registry:** `us-central1-docker.pkg.dev/video-worker-prod-517319/video-engine` (3-version / 4-day cleanup policy).
  - **Cloud Run Job:** `video-worker` (`us-central1`, `tasks=1`, `parallelism=1`, `max_retries=0`, `8` CPUs, `16Gi` RAM, `7200s` timeout, `STORAGE_PROVIDER=gcs`, `AWS_BUCKET=stillroom-files`, SA `video-worker-runtime`).
  - **Transcoding (`internal/media/ffmpeg.go`):** Single-resolution HLS (`1080p` if source height >= 1080, else `720p`).
- **Storage & CDN Architecture (Verified E2E):**
  - **`cmd/worker`:** Native `internal/storage/gcs` (`cloud.google.com/go/storage`) using `video-worker-runtime` SA (no HMAC keys needed).
  - **`cmd/api`:** Uses `internal/storage/s3` pointed at `https://storage.googleapis.com` with `api-storage` HMAC keys for multipart uploads.
  - **Playback CDN:** Cloudflare Worker in `deploy/cdn-worker/` (`stillroom-cdn`, `aws4fetch` SigV4) proxies `/hls/*` from private `stillroom-files` using `cdn-reader` (`roles/storage.objectViewer`) HMAC keys.
- **AWS Lambda Dispatcher:** `video-worker-dispatcher` (`ap-south-1`, `arm64`, `ENV=production`, `GCP_REGION=us-central1`) authenticates to GCP via `aws-oidc-pool` / `aws-provider` WIF (`build/gcp-wif-config.json`).
- **Terraform (`infra/`) & CI/CD:** `main.tf`, `variables.tf`, `outputs.tf`, `github-actions.tf`, `cloudrun.tf`, `lambda.tf`, `gcs.tf` with remote state in `gs://stillroom-terraform-state/video-engine/prod` (versioned, `prevent_destroy = true`), deployed automatically on `push` to `main` via `.github/workflows/build-worker.yml` → `.github/workflows/terraform.yml` (`workflow_call`).
- **Priority at that stage:**
  1. Complete **Stage 4** (Phase 4 & 5 reliability: retryable backoff + `os.Exit(1)` in `cmd/worker/main.go`, tail `ffmpeg` error output in `internal/media/ffmpeg.go`, `RecoverExpiredJobs` + `CountEligibleJobs` in `job_repo.go`, partial indexes, and `cmd/recovery` + EventBridge Scheduler).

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

### 1.3 Move Terraform into GitHub Actions CI/CD

- [x] **Move `terraform.tfstate` off your Mac into a GCS Remote Backend:**
  - Created `stillroom-terraform-state` (`us-central1`, versioned, `num_newer_versions = 10` lifecycle, `prevent_destroy = true`), added `backend "gcs"` (`prefix = "video-engine/prod"`) in [infra/main.tf](../infra/main.tf), migrated state, and deleted local `infra/terraform.tfstate*`.
- [x] **Pass `terraform.tfvars` values via GitHub Secrets/Vars:**
  - Passed `TF_VAR_*` environment variables in `.github/workflows/terraform.yml` (`GCP_REGION`, `GCP_ZONE`, `LAMBDA_ROLE_NAME`, `GCS_BUCKET_ORIGINS`, `GCS_TERRAFORM_BUCKET`, `AWS_ACCOUNT_ID`, `PROJECT_ID`, and `image_tag` from `build-worker.yml`).
- [x] **Grant `github-ci` Terraform permissions & add a workflow:**
  - Granted `github-ci` `roles/storage.objectAdmin` on `stillroom-terraform-state` plus project roles (`editor`, `resourcemanager.projectIamAdmin`, `iam.workloadIdentityPoolAdmin`, `secretmanager.admin`, `run.admin`, `storage.admin`), enabled `cloudresourcemanager.googleapis.com`, and wired `.github/workflows/build-worker.yml` → `.github/workflows/terraform.yml` (`workflow_call`) on `push` to `main`.

---

## Stage 2 — Move Object Storage to GCS (`us-central1` Always Free)

> [!NOTE]
> **Why `us-central1`:** GCS Always Free (**5 GB storage + 100 GB/month worldwide egress**) applies to `us-central1`, `us-east1`, and `us-west1` (not `asia-south1`). Running both Cloud Run `video-worker` and the GCS bucket in `us-central1` keeps storage, worker transfer, compute, and ~50 GB/month streaming at **₹0/month** post-trial.

### 2.1 Provision Bucket & Safety Lifecycle (via Terraform)

- [x] Create GCS bucket (`stillroom-files`, Uniform bucket-level access) with CORS (`ETag`, `Range`, `PUT`/`GET`) and 3-day auto-delete lifecycle rule in [infra/gcs.tf](../infra/gcs.tf).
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
- [x] Test a 3–4 GB movie with `16Gi` RAM / `8` CPUs / `7200s` timeout and single-resolution 1080p HLS (`video-worker-vgtrj`: 2h27m movie downloaded 3.5 GB in 25.7s, transcoded in 1h16m43s, uploaded HLS in 1m41s, total 1h19m28s, `COMPLETED`).

---

## Stage 3 — Clean Up Retired Resources

- [x] Remove retired `asia-south1` Cloud Run Job and Artifact Registry repository.
- [x] Remove unused `worker-s3-access-key` / `worker-s3-secret-key` Secret Manager secrets & S3 env vars from `infra/cloudrun.tf` and `infra/variables.tf`.
- [x] Verify GCP Budget / Billing covers `us-central1` Cloud Run + GCS (verified ₹0.00 net cost, ₹0.00 gross on GCS/AR/Secrets/Logging).

---

## Stage 4 — Finish Phase 4 & Phase 5 (Retry Backoff + Scheduled Recovery)

- [x] **Worker retry classification & exit code (`cmd/worker/main.go` & `internal/media/media.go`):**
  - Classified transient errors (`types.ErrTransientMedia` for download/upload/tempdir/context errors) as `retryable = true` with exponential backoff (`calculateRetryDelay` + jitter), vs. permanent media errors (`types.ErrPermanentMedia` for `Probe`/`ExtractThumbnail`/`TranscodeHLS`) as `retryable = false`.
  - Updated `run()` to return an `error` and exit nonzero (`os.Exit(1)`) on failed attempts so Cloud Run marks failed executions accurately (with a 5s `failCtx` fallback on `SIGTERM`).
- [x] **Repository recovery & metrics (`internal/repository/postgres/job_repo.go`):**
  - Implemented `RecoverExpiredJobs(ctx, batchSize, baseBackOff)` using `FOR UPDATE SKIP LOCKED` to move expired `PROCESSING` leases to `RETRY_PENDING` (or `FAILED` when `attempt_count >= max_attempts`).
  - Implemented `CountEligibleJobs(ctx)` returning ready job count and oldest pending age.
  - [ ] *(Deferred)* Add partial indexes `transcoding_jobs_ready_idx` and `transcoding_jobs_expired_idx` in a dedicated indexing pass.
- [x] **Scheduled recovery handler (Phase 5):**
  - Created `cmd/recoverer/main.go` + `internal/config/recover_config.go` calling `RecoverExpiredJobs` + `CountEligibleJobs` and invoking `dispatcher.RunCloudRunJob` in bounded batches (`MAX_DISPATCHES=2`).
  - Deployed `video-worker-recoverer` Lambda (`ap-south-1`, reusing `video-worker-dispatcher-role-3788f87g`) and EventBridge Scheduler `video-worker-recoverer-schedule` (verified end-to-end in Floci and prod).
