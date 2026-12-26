# Step 14a: Deferred Job Queue Hardening (To Revisit After Basic Worker E2E)

> Historical deferred checklist. Some job-level schema proposals were superseded by the task model in [Step 23](23_distributed_transcoding.md). Reassess individual items against current migrations and repository methods.

This file tracks the items from [14_postgres_job_queue_schema_and_repository.md](14_postgres_job_queue_schema_and_repository.md) that were intentionally deferred while building the initial end-to-end Lambda + worker flow.

---

## 1. Database Schema (`migrations/`)

Currently [migrations/000009_create_transcoding_jobs.up.sql](../migrations/000009_create_transcoding_jobs.up.sql) has `execution_token` and `next_retry_at`, but is missing the lease/heartbeat/error columns, constraints, and partial indexes. Add a new migration (e.g. `000010_add_job_leases_and_indexes`) for:

- [ ] `lease_expires_at TIMESTAMPTZ`
- [ ] `heartbeat_at TIMESTAMPTZ`
- [ ] `last_error TEXT`
- [ ] `CHECK` constraint enforcing lease presence when `status = 'PROCESSING'`:
  - `status <> 'PROCESSING' OR (execution_token IS NOT NULL AND lease_expires_at IS NOT NULL)`
- [ ] Partial index `transcoding_jobs_ready_idx` on `(next_retry_at, created_at, id) WHERE status IN ('PENDING', 'RETRY_PENDING')`
- [ ] Partial index `transcoding_jobs_expired_idx` on `(lease_expires_at) WHERE status = 'PROCESSING'`

---

## 2. Domain Types & Errors (`internal/types/`)

### `internal/types/job.go`
- [ ] Add `ExecutionToken *string`, `LeaseExpiresAt *time.Time`, `HeartbeatAt *time.Time`, and `LastError *string` to `TranscodingJob`.
- [ ] Fix JSON tag typo on `TranscodingJob.ResultThumbnailKey` (`"result_thumnail_key"` → `"result_thumbnail_key"`).
- [ ] Add `ExecutionToken string` to `CompleteJobInput`.

### `internal/types/errors.go`
- [ ] Add `ErrJobOwnershipLost` sentinel error (returned when `RowsAffected() == 0` due to stale `execution_token` or expired `lease_expires_at`).

---

## 3. Repository Interface & Postgres Implementation

Files: `internal/repository/repository.go` and `internal/repository/postgres/job_repo.go`

- [ ] Update `jobSelectColumns` and `scanTranscodingJob` to include `execution_token`, `lease_expires_at`, `heartbeat_at`, and `last_error`.
- [ ] **Fencing in `ClaimNextJob`**:
  - Accept `executionToken string` and `leaseDuration time.Duration`.
  - Set `execution_token = $2::uuid`, `lease_expires_at = now() + ($3 * interval '1 second')`, and `heartbeat_at = now()`.
- [ ] **Add `RenewLease(ctx, jobID, executionToken, leaseDuration)`**:
  - Extend `lease_expires_at` and update `heartbeat_at = now()` only when `id`, `execution_token`, `status = 'PROCESSING'`, and `lease_expires_at > now()` match.
  - Return `types.ErrJobOwnershipLost` when `RowsAffected() == 0`.
- [ ] **Fencing in `CompleteJob`**:
  - Require `execution_token = $...::uuid` and `lease_expires_at > now()` in the `WHERE` clause.
  - Clear `execution_token = NULL` and `lease_expires_at = NULL`.
  - Return `types.ErrJobOwnershipLost` when no row matches (`sql.ErrNoRows`), and update `videos.updated_at = now()` in the same transaction.
- [ ] **Fencing & `last_error` in `FailAttempt`**:
  - Accept `errMsg string` and persist `last_error`.
  - Require `execution_token` and `lease_expires_at > now()` in `WHERE`.
  - Clear `execution_token = NULL` and `lease_expires_at = NULL`, and return `types.ErrJobOwnershipLost` when `RowsAffected() == 0`.
- [ ] **Add `RecoverExpiredJobs(ctx, batchSize, baseBackoff)`**:
  - Reclaim `PROCESSING` jobs where `lease_expires_at <= now()` using `FOR UPDATE SKIP LOCKED LIMIT $1`, transitioning them to `RETRY_PENDING` (with exponential backoff) or `FAILED` if `attempt_count >= max_attempts`.
- [ ] **Add `CountEligibleJobs(ctx)`**:
  - Return `(count int, oldestAgeSeconds float64, err error)` for jobs ready to run (`status IN ('PENDING', 'RETRY_PENDING') AND next_retry_at <= now() AND attempt_count < max_attempts`).

---

## 4. Integration Tests (`internal/repository/postgres/job_repo_test.go`)

- [ ] **Concurrent claims**: 10 goroutines call `ClaimNextJob` for 1 pending job → 1 succeeds, 9 get `(nil, nil)`.
- [ ] **Parallel jobs**: 2 pending jobs + 2 concurrent callers → both claimed by distinct workers.
- [ ] **Lease fencing**: `RenewLease`, `CompleteJob`, and `FailAttempt` return `ErrJobOwnershipLost` on stale `execution_token` or expired `lease_expires_at`.
- [ ] **Delayed retry**: Jobs with `next_retry_at > now()` are skipped by `ClaimNextJob`.
- [ ] **Idempotent creation**: Duplicate `CreateJob` with same `(video_id, source_generation)` returns `created = false` with the existing job.
- [ ] **Expired lease recovery**: `RecoverExpiredJobs` moves expired `PROCESSING` jobs to `RETRY_PENDING` (or `FAILED` when `attempt_count >= max_attempts`).
