# Step 19: End-to-End Testing, Observability & SQS Cutover

> Historical original plan. Read the [updated chapter](../19_e2e_testing_observability_and_sqs_cutover.md) for its development summary and current implementation references. Commands and unchecked items reflect the earlier architecture.

## 1. Overview & Objective

This final step validates all failure modes end-to-end, standardizes structured `slog` observability across `cmd/api`, `cmd/launcher`, `cmd/dispatcher`, `cmd/recovery`, and `cmd/worker`, and safely retires FloCI SQS from the active transcoding flow.

### Objectives

- [ ] Execute and verify the full end-to-end & failure-mode test matrix.
- [ ] Standardize structured `slog` fields across all 5 binaries (without logging secrets or presigned URLs).
- [ ] Perform controlled cutover from `JOB_DISPATCH_MODE=sqs` to `JOB_DISPATCH_MODE=lambda`.
- [ ] Drain and verify any remaining FloCI SQS messages before removing SQS code and config.
- [ ] Keep Redis (`internal/cache/redis`) intact — it is actively used for catalog/video/season caching and invalidation.

---

## 2. Structured Observability Checklist

Ensure every log line in the job lifecycle includes consistent `slog` keys:

- [ ] `job_id` (UUID)
- [ ] `video_id` (UUID)
- [ ] `execution_token` (UUID, in worker/repo logs)
- [ ] `worker_id` (hostname/PID or UUID)
- [ ] `attempt_count`
- [ ] `dispatch_id` (in API, Lambda dispatcher, launcher, recovery)
- [ ] `state_transition` (e.g., `PENDING->PROCESSING`, `PROCESSING->COMPLETED`, `PROCESSING->RETRY_PENDING`, `PROCESSING->FAILED`)
- [ ] `stage_duration_ms` (download, probe, ffmpeg, upload)
- [ ] `error_class` (`transient` vs `permanent` vs `ownership_lost`)
- [ ] **Security check**: Confirm no AWS keys, `LAUNCHER_AUTH_TOKEN`, `DB_URL`, or presigned S3 URLs are ever logged.

---

## 3. End-to-End & Failure-Mode Test Matrix

Run and check off every scenario against local Docker (`database`, `floci`, `redis`) + `cmd/api`, `cmd/launcher`, `cmd/recovery`:

- [ ] **Successful multipart upload**: Complete upload → 1 `transcoding_jobs` row → FloCI Lambda → launcher → worker → `COMPLETED` + `videos.status = 'published'`.
- [ ] **Concurrent workers**: 2 workers started simultaneously for 1 `PENDING` job → at most 1 claims and completes it; the other exits `0`.
- [ ] **Duplicate Lambda invocation**: Invoke `video-worker-dispatcher` twice with same/different `dispatch_id` for 1 job → no duplicate published result.
- [ ] **Empty queue**: Run `./build/worker` with no eligible jobs → exits `0`.
- [ ] **Two jobs, one launcher slot**: Submit 2 uploads simultaneously → launcher returns `202` for 1st, `429` for 2nd → `cmd/recovery` dispatches 2nd job after slot frees → both complete.
- [ ] **Worker `SIGTERM`**: Send `SIGTERM` to active worker → FFmpeg stops, temp dir cleaned, job recovers/retries cleanly.
- [ ] **Worker `SIGKILL`**: `kill -9` worker mid-FFmpeg → lease expires after 60s → `cmd/recovery` sets `RETRY_PENDING` → new worker completes job.
- [ ] **Transient failure**: Simulate S3 outage/timeout → `RETRY_PENDING` with exponential backoff → succeeds on retry.
- [ ] **Permanent invalid video**: Upload corrupt/non-video file → `ffprobe` fails → immediately `FAILED` (`attempt_count < max_attempts` not retried).
- [ ] **Final attempt crash**: `kill -9` on `attempt_count == max_attempts` → `RecoverExpiredJobs` marks terminal `FAILED`.
- [ ] **DB unavailable during heartbeat**: Pause Postgres container during FFmpeg → worker cancels FFmpeg conservatively before lease expiry; no stale publication.
- [ ] **Launcher offline**: Stop `cmd/launcher`, submit upload → job stays `PENDING`; start launcher → `cmd/recovery` processes it automatically.
- [ ] **Crash after S3 upload, before DB commit**: No partial/uncommitted `stream_url` published on `videos`.
- [ ] **Crash after DB commit**: Completed job is never reprocessed.

---

## 4. Cutover & SQS Retirement Checklist

### Pre-Cutover

- [ ] Back up local/staging Postgres database (`pg_dump`).
- [ ] Verify `make migrate-up` applies `000009_create_transcoding_jobs.up.sql` cleanly.
- [ ] Run with `JOB_DISPATCH_MODE=lambda` in `.env` and stop the old SQS polling worker.

### Drain & Verify SQS (FloCI Dev & Actual AWS Prod)

- [ ] Check SQS for any in-flight or leftover messages before retiring:
  - **Local (FloCI)**:
    ```bash
    aws --endpoint-url=http://localhost:4566 sqs get-queue-attributes \
      --queue-url http://localhost:4566/000000000000/video-queue \
      --attribute-names ApproximateNumberOfMessages ApproximateNumberOfMessagesNotVisible
    ```
  - **Production (Actual AWS, e.g. `ap-south-1` from [`.env.docker`](../../.env.docker))**:
    ```bash
    aws sqs get-queue-attributes \
      --region ap-south-1 \
      --queue-url "$AWS_QUEUE_URL" \
      --attribute-names ApproximateNumberOfMessages ApproximateNumberOfMessagesNotVisible
    ```
- [ ] Reconcile any unfinished `videos` rows (`status = 'queued'`) that have no `transcoding_jobs` row by inserting `PENDING` jobs idempotently.
- [ ] Run a real end-to-end upload smoke test and verify HLS playback works via `GET /v1/videos/{id}/stream` (against FloCI S3 locally and Backblaze B2 / Cloudflare CDN in prod).

### Remove Legacy SQS Code & Config

Only after all checks above pass:

- [ ] Remove SQS dependency from `cmd/api/main.go`, `internal/service/video.go`, and `cmd/worker/main.go`.
- [ ] Remove `internal/queue/queue.go` and `internal/queue/sqs/sqs.go` (and `JOB_DISPATCH_MODE` flag if no longer needed).
- [ ] Remove `AWS_QUEUE_URL` requirement from [`internal/config/config.go`](../../internal/config/config.go#L76-L79), `.env`, `.env.docker`, and `.env.example`.
- [ ] Run `go mod tidy` to remove `github.com/aws/aws-sdk-go-v2/service/sqs` from [`go.mod`](../../go.mod#L10).
- [ ] Delete/archive the legacy AWS SQS queue (`video-queue`) and remove `sqs:*` permissions from production IAM policies.
- [ ] **Do NOT remove Redis, Neon/RDS, or S3/Backblaze configs**: `internal/cache/redis` (Upstash in prod) remains required for catalog/video/season caching, and `AWS_S3_*` / `AWS_CDN_BASE_URL` remain required for media storage & Cloudflare delivery.

### Rollback Plan (If Needed Before Removal)

- [ ] Set `JOB_DISPATCH_MODE=sqs`, stop `cmd/recovery` and `cmd/launcher`, wait for active one-shot workers to finish, and enqueue unfinished `PENDING`/`RETRY_PENDING` `video_id`s back to SQS once (never run both consumers on the same logical jobs simultaneously).
