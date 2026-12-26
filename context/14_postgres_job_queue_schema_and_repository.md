# Step 14: PostgreSQL Job Queue Schema & Repository

> Original job-level queue model. Migrations 10–12 and [Step 23](23_distributed_transcoding.md) introduced the current task-level lease and attempt model.

## 1. Overview & Objective

This step replaces **SQS** as the source of truth for transcoding job state with **PostgreSQL**. Instead of ephemeral queue messages and SQS visibility timeouts, PostgreSQL owns the durable job queue, retry backoff, execution leases, and fencing tokens.

### Objectives

- [x] Inspect existing migrations (`migrations/000003_create_catalog_tables.up.sql`, `migrations/000004_add_video_upload_fields.up.sql`, `migrations/000007_create_video_uploads.up.sql`) to match UUID types, timestamp conventions, and foreign keys.
- [x] Add versioned migration `migrations/000009_create_transcoding_jobs.up.sql` and `.down.sql`.
- [ ] Define job domain types and status enums in `internal/types/job.go`.
- [ ] Define `JobRepository` interface in `internal/repository/repository.go`.
- [ ] Implement `internal/repository/postgres/job_repo.go` using `*sql.DB` (`pgx/v5/stdlib` via `internal/db/db.go`).
- [ ] Write integration tests against real PostgreSQL (Docker `database` service) proving atomic `FOR UPDATE SKIP LOCKED` claims, lease fencing, and backoff behavior.

---

## 2. Database Schema Design

### Migration: `migrations/000009_create_transcoding_jobs.up.sql`

Adapted to match `videos(id)` (`UUID`) and `video_uploads(upload_id)` in this repository:

```sql
CREATE TABLE transcoding_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_generation TEXT NOT NULL,
    source_object_key TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'PENDING'
        CHECK (status IN ('PENDING', 'PROCESSING', 'RETRY_PENDING', 'COMPLETED', 'FAILED')),
    attempt_count INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts INTEGER NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
    next_retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    worker_id TEXT,
    execution_token UUID,
    lease_expires_at TIMESTAMPTZ,
    heartbeat_at TIMESTAMPTZ,
    last_error TEXT,
    result_manifest_key TEXT,
    result_thumbnail_key TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    UNIQUE (video_id, source_generation),
    CHECK (attempt_count <= max_attempts),
    CHECK (
        status <> 'PROCESSING'
        OR (execution_token IS NOT NULL AND lease_expires_at IS NOT NULL)
    )
);

CREATE INDEX transcoding_jobs_ready_idx
    ON transcoding_jobs (next_retry_at, created_at, id)
    WHERE status IN ('PENDING', 'RETRY_PENDING');

CREATE INDEX transcoding_jobs_expired_idx
    ON transcoding_jobs (lease_expires_at)
    WHERE status = 'PROCESSING';
```

### Migration: `migrations/000009_create_transcoding_jobs.down.sql`

```sql
DROP INDEX IF EXISTS transcoding_jobs_expired_idx;
DROP INDEX IF EXISTS transcoding_jobs_ready_idx;
DROP TABLE IF EXISTS transcoding_jobs;
```

### Key Schema Decisions

| Field / Constraint                             | Purpose in This Codebase                                                                                                                                                                                                                                                                 |
| :--------------------------------------------- | :--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `UNIQUE (video_id, source_generation)`         | Prevents duplicate completion calls (`POST /v1/videos/{id}/upload/complete` or `UpdateVideoStatus`) from creating duplicate logical jobs. For multipart uploads, `source_generation` can be `upload_id`; for single-PUT or manual re-transcodes, use a new generation ID/timestamp/UUID. |
| `source_object_key`                            | Stores the S3 object key (currently `video_id` or `raw_file_key`), **never** presigned URLs or credentials.                                                                                                                                                                              |
| `execution_token`                              | Fresh UUID generated per claim attempt. Acts as a fencing token so a stalled/expired worker cannot overwrite a newer attempt's output or finalize the job.                                                                                                                               |
| `lease_expires_at` & `heartbeat_at`            | Always compared against PostgreSQL `now()`, never local Go wall-clock time, to avoid clock skew across containers/hosts.                                                                                                                                                                 |
| `result_manifest_key` & `result_thumbnail_key` | Stores the winning attempt's S3 keys (e.g., `hls/<video_id>/<job_id>/<execution_token>/master.m3u8` and `thumbnail.jpg`), keeping `videos.stream_url` / `videos.thumbnail_url` synchronized in a single transaction on completion.                                                       |

### Job State Machine

| State           | Meaning                                                                                                |
| :-------------- | :----------------------------------------------------------------------------------------------------- |
| `PENDING`       | Created by API; eligible for first worker claim.                                                       |
| `PROCESSING`    | Claimed by a worker under a renewable lease (`execution_token` + `lease_expires_at`).                  |
| `RETRY_PENDING` | Previous attempt failed with a retryable error or expired lease; waits until `next_retry_at <= now()`. |
| `COMPLETED`     | HLS segments + `master.m3u8` uploaded and `videos` row updated atomically. Terminal.                   |
| `FAILED`        | Permanent failure (e.g., corrupt source) or `attempt_count >= max_attempts` exhausted. Terminal.       |

---

## 3. Go Types & Repository Interface

### `internal/types/job.go`

- [ ] Define `JobStatus` constants (`JobPending`, `JobProcessing`, `JobRetryPending`, `JobCompleted`, `JobFailed`).
- [ ] Define `TranscodingJob` struct mapping all columns of `transcoding_jobs` (using `*string`, `*time.Time` for nullable columns).
- [ ] Define `CreateJobInput` (`VideoID`, `SourceGeneration`, `SourceObjectKey`, `MaxAttempts`).
- [ ] Define `CompleteJobInput` (`JobID`, `ExecutionToken`, `DurationSeconds`, `ManifestKey`, `ThumbnailKey`).
- [ ] Define `ErrJobOwnershipLost` (returned when `RowsAffected() == 0` on heartbeat, complete, or fail).

### `internal/repository/repository.go`

Add `JobRepository` interface alongside `VideoRepository`, `UserRepository`, and `TVRepository`:

- [ ] `CreateJob(ctx context.Context, input CreateJobInput) (*TranscodingJob, bool, error)` — returns `(job, created, err)` using `ON CONFLICT (video_id, source_generation) DO NOTHING` + fallback `SELECT` for idempotency.
- [ ] `GetJob(ctx context.Context, jobID string) (*TranscodingJob, error)`
- [ ] `ClaimNextJob(ctx context.Context, workerID string, executionToken string, leaseDuration time.Duration) (*TranscodingJob, error)` — returns `(nil, nil)` when no eligible job exists (`sql.ErrNoRows` is not an error).
- [ ] `RenewLease(ctx context.Context, jobID string, executionToken string, leaseDuration time.Duration) error`
- [ ] `CompleteJob(ctx context.Context, input CompleteJobInput) (seasonID *string, err error)` — atomically updates `transcoding_jobs` AND `videos` (`status = 'published'`, `duration_seconds`, `thumbnail_url`, `stream_url`) in a single `sql.Tx`!
- [ ] `FailAttempt(ctx context.Context, jobID string, executionToken string, errMsg string, retryable bool, retryDelay time.Duration) error`
- [ ] `RecoverExpiredJobs(ctx context.Context, batchSize int, baseBackoff time.Duration) (int, error)`
- [ ] `CountEligibleJobs(ctx context.Context) (count int, oldestAgeSeconds float64, err error)`

---

## 4. Critical SQL Queries (`internal/repository/postgres/job_repo.go`)

### Atomic Claim (`ClaimNextJob`)

One statement, short transaction, commit before any S3 or FFmpeg work:

```sql
WITH candidate AS (
    SELECT id
    FROM transcoding_jobs
    WHERE status IN ('PENDING', 'RETRY_PENDING')
      AND next_retry_at <= now()
      AND attempt_count < max_attempts
    ORDER BY next_retry_at, created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE transcoding_jobs AS j
SET status = 'PROCESSING',
    attempt_count = j.attempt_count + 1,
    worker_id = $1,
    execution_token = $2::uuid,
    lease_expires_at = now() + ($3 * interval '1 second'),
    heartbeat_at = now(),
    started_at = COALESCE(j.started_at, now()),
    updated_at = now()
FROM candidate
WHERE j.id = candidate.id
RETURNING j.id, j.video_id, j.source_generation, j.source_object_key,
          j.status, j.attempt_count, j.max_attempts, j.next_retry_at,
          j.worker_id, j.execution_token, j.lease_expires_at,
          j.heartbeat_at, j.last_error, j.result_manifest_key,
          j.result_thumbnail_key, j.created_at, j.updated_at,
          j.started_at, j.finished_at;
```

### Lease Renewal (`RenewLease`)

```sql
UPDATE transcoding_jobs
SET lease_expires_at = now() + ($3 * interval '1 second'),
    heartbeat_at = now(),
    updated_at = now()
WHERE id = $1::uuid
  AND execution_token = $2::uuid
  AND status = 'PROCESSING'
  AND lease_expires_at > now();
```

- [ ] Check `res.RowsAffected()`. If `0`, return `types.ErrJobOwnershipLost`.

### Atomic Completion (`CompleteJob`)

Inside `tx, err := r.db.BeginTx(ctx, nil)`:

1. Update `transcoding_jobs` with fencing condition (`id = $1 AND execution_token = $2 AND status = 'PROCESSING' AND lease_expires_at > now()`), setting `status = 'COMPLETED'`, `result_manifest_key`, `result_thumbnail_key`, `finished_at = now()`, `worker_id = NULL`, `execution_token = NULL`, `lease_expires_at = NULL`, `last_error = NULL`.
2. If `RowsAffected() == 0`, rollback and return `types.ErrJobOwnershipLost`.
3. Update `videos` (`SET status = 'published', duration_seconds = $2, thumbnail_url = $3, stream_url = $4, updated_at = now() WHERE id = $1 RETURNING season_id`) inside the **same** `tx`.
4. Commit `tx`.

---

## 5. Verification & Acceptance Checklist

- [x] Run `make migrate-up` against local Docker Postgres (`docker compose up -d database`) and verify `transcoding_jobs` table and partial indexes exist (also verify against Neon/RDS `sslmode=require` before production cutover).
- [x] Run `make migrate-down` and `make migrate-up` to verify clean rollback without errors.
- [ ] Run Go integration tests (`go test -v ./internal/repository/postgres/...`) against real Postgres verifying:
  - [ ] **Concurrent claims**: 10 goroutines call `ClaimNextJob` for 1 pending job → exactly 1 succeeds, 9 get `(nil, nil)`.
  - [ ] **Parallel jobs**: 2 pending jobs + 2 concurrent callers → both jobs claimed by distinct workers.
  - [ ] **Fencing**: `RenewLease`, `CompleteJob`, and `FailAttempt` fail with `ErrJobOwnershipLost` when `execution_token` is stale or `lease_expires_at <= now()`.
  - [ ] **Delayed retry**: Jobs with `next_retry_at > now()` are skipped by `ClaimNextJob`.
  - [ ] **Idempotent creation**: Duplicate `CreateJob` with same `(video_id, source_generation)` returns the existing job with `created = false`.
