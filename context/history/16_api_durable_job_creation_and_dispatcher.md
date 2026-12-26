# Step 16: Go API Durable Job Creation & `WorkerDispatcher`

> Historical original plan. Read the [updated chapter](../16_api_durable_job_creation_and_dispatcher.md) for its development summary and current implementation references. Commands and unchecked items reflect the earlier architecture.

## 1. Overview & Objective

In [`internal/service/video.go`](../../internal/service/video.go), both `CompleteMultiPartUpload` (lines 313–335) and `UpdateVideoStatus` (lines 151–174) currently call `vs.queue.SendMessage(ctx, ...)` directly against FloCI SQS, without any durable `transcoding_jobs` row in PostgreSQL.

This step integrates durable job creation into the Go API inside the same PostgreSQL transaction as upload completion, makes repeated completion requests idempotent, and introduces a `WorkerDispatcher` abstraction (initially backed by a local/noop or HTTP dispatcher before FloCI Lambda is wired in).

### Objectives

- [ ] Add `WorkerDispatcher` interface (`internal/dispatcher/dispatcher.go`) with `Wake(ctx context.Context, dispatchID string) error`.
- [ ] Implement a local/noop `NoopDispatcher` (or `LocalHTTPDispatcher`) for incremental testing before Lambda is introduced.
- [ ] Update `CompleteMultiPartUpload` in [`internal/service/video.go`](../../internal/service/video.go#L313-L335) to:
  1. Complete the S3 multipart upload in FloCI S3.
  2. In a single PostgreSQL transaction, update `video_uploads` (`status = 'completed'`), update `videos` (`status = 'queued'`, `raw_file_key`, `file_size_bytes`), and `CreateJob` in `transcoding_jobs` using `source_generation = upload_id`.
  3. After the DB transaction commits, call `dispatcher.Wake(ctx, dispatchID)` (best-effort; never fail the upload completion if wake fails).
- [ ] Update `UpdateVideoStatus` (single-PUT completion path) similarly using a deterministic/idempotent `source_generation` (or S3 `ETag` / upload generation).
- [ ] Support reconciliation if FloCI S3 `CompleteMultipartUpload` succeeds but the subsequent DB transaction fails.

---

## 2. End-to-End Upload Completion Flow

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant API as Go API (internal/service/video.go)
    participant S3 as FloCI S3 (localhost:4566)
    participant DB as PostgreSQL
    participant Disp as WorkerDispatcher

    Client->>API: POST /v1/videos/{id}/upload/complete {upload_id, parts}
    API->>DB: Lookup video_uploads by upload_id
    alt Already completed in DB
        API->>DB: Fetch existing transcoding_job by (video_id, upload_id)
        API-->>Client: 200 OK (idempotent; existing job_id + status)
    else status = 'initiated'
        API->>S3: CompleteMultipartUpload(key, upload_id, parts)
        S3-->>API: 200 OK (ETag, size)
        API->>DB: BEGIN TX
        API->>DB: UPDATE video_uploads SET status = 'completed'
        API->>DB: UPDATE videos SET status = 'queued', raw_file_key = key
        API->>DB: INSERT INTO transcoding_jobs (...) ON CONFLICT DO NOTHING
        API->>DB: COMMIT TX
        API->>Disp: Wake(ctx, dispatchID) (non-fatal if error)
        API-->>Client: 200 OK {message, job_id, job_status}
    end
```

---

## 3. `WorkerDispatcher` Interface (`internal/dispatcher/`)

Create `internal/dispatcher/dispatcher.go`:

- [ ] Define interface:
  ```go
  package dispatcher

  import "context"

  // WorkerDispatcher requests generic compute capacity to wake up and claim
  // eligible jobs from PostgreSQL. It intentionally does NOT accept a jobID.
  type WorkerDispatcher interface {
      Wake(ctx context.Context, dispatchID string) error
  }
  ```
- [ ] Implement `NoopDispatcher` in `internal/dispatcher/noop.go` (logs `dispatch_id` and returns `nil`) for unit tests and local DB-only testing.
- [ ] Wire `WorkerDispatcher` into `VideoService` in [`internal/service/video.go`](../../internal/service/video.go) and [`cmd/api/main.go`](../../cmd/api/main.go) via config (`JOB_DISPATCH_MODE=sqs|noop|lambda`), preserving the existing `ENV` convention:
  - `ENV=development` / `dev`: dispatches to **FloCI Lambda** (`http://localhost:4566`) and reads/writes FloCI S3.
  - `ENV=prod`: dispatches to **actual AWS Lambda** in `AWS_DEFAULT_REGION` (e.g. `ap-south-1` from [`.env.docker`](../../.env.docker)) while keeping your S3-compatible storage (`AWS_S3_ENDPOINT`, e.g. Backblaze B2).

---

## 4. Transactional Job Creation & Idempotency

### Repository Method in `internal/repository/postgres/video_repo.go` (or `job_repo.go`)

- [ ] Add `CompleteUploadAndCreateJob(ctx context.Context, params CompleteUploadParams) (*types.TranscodingJob, bool, error)`:
  - Starts `tx, err := db.BeginTx(ctx, nil)`.
  - Updates `video_uploads` (`SET status = 'completed', updated_at = now() WHERE upload_id = $1 AND video_id = $2`).
  - Updates `videos` (`SET status = 'queued', raw_file_key = $2, file_size_bytes = $3, updated_at = now() WHERE id = $1`).
  - Inserts into `transcoding_jobs` (`video_id`, `source_generation`, `source_object_key`, `status = 'PENDING'`) with `ON CONFLICT (video_id, source_generation) DO NOTHING`, then selects the row.
  - Commits `tx`.

### Reconciliation for S3-Success / DB-Failure

Because FloCI S3 and PostgreSQL cannot share a transaction:

- [ ] Before calling `S3.CompleteMultipartUpload`, ensure `video_uploads` already has `status = 'initiated'` and `storage_key` persisted (which `InitiateVideoUpload` already does).
- [ ] If a client retries `POST /v1/videos/{id}/upload/complete` after a DB failure (when S3 already completed the multipart upload), check `S3.HeadObject(key)`:
  - If the object exists in FloCI S3 and `video_uploads` is still `'initiated'`, proceed to `CompleteUploadAndCreateJob` instead of failing on `NoSuchUpload`.
- [ ] **Never** delete the S3 object or job if `dispatcher.Wake` fails — the job is safely persisted as `PENDING` in PostgreSQL and will be picked up by periodic recovery (Step 18).

### API Response Shape

- [ ] Preserve existing response compatibility for `POST /v1/videos/{id}/upload/complete` while optionally returning `job_id` and `job_status` in the JSON payload.

---

## 5. Verification & Acceptance Checklist

- [ ] **Idempotent completion**: Call `POST /v1/videos/{id}/upload/complete` twice with the same `upload_id` → only **1** `transcoding_jobs` row exists in PostgreSQL.
- [ ] **Failed S3 completion**: Call `CompleteMultiPartUpload` with invalid part ETags → S3 returns error, **0** `transcoding_jobs` rows created.
- [ ] **Dispatcher failure resilience**: Configure a failing `WorkerDispatcher` → `POST /v1/videos/{id}/upload/complete` still returns `200 OK` and `transcoding_jobs` row remains `PENDING`.
- [ ] **Manual worker verification**: After API creates a `PENDING` job, run `go run ./cmd/worker` manually → worker claims the job, transcodes, and publishes the video.
