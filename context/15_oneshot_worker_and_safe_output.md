# Step 15: One-Shot Worker & Safe Output Publication

> Original one-shot worker design. Attempt isolation and fencing remain relevant; current stage handling and output paths are in [Step 23](23_distributed_transcoding.md) and [Step 25](25_direct_hls_uploads_and_finalize_hardening.md).

## 1. Overview & Objective

Currently, [`cmd/worker/main.go`](../cmd/worker/main.go) runs an infinite `for` loop polling FloCI SQS, writes HLS output directly to `hls/{videoId}`, and immediately deletes the raw source video. That design cannot support safe retries or ephemeral Lambda-triggered worker launches.

This step refactors the worker into a **one-shot process** that claims at most one job from PostgreSQL, renews its lease via a background heartbeat, writes HLS output to an attempt-isolated S3 prefix, atomically publishes the winning manifest, and exits.

### Objectives

- [ ] Refactor [`internal/media/media.go`](../internal/media/media.go) into a transport-independent processor that accepts `(sourceKey, outputS3Prefix)` and does **not** delete the raw source object mid-attempt.
- [ ] Refactor [`cmd/worker/main.go`](../cmd/worker/main.go) into a one-shot `run() int` lifecycle (or behind a worker mode flag during migration).
- [ ] Implement lease heartbeat goroutine with conservative cancellation if lease renewal fails or cannot be confirmed before expiry.
- [ ] Handle `SIGTERM` / `SIGINT` cleanly so FFmpeg child processes are killed and temp directories (`os.MkdirTemp`) are removed before exit.
- [ ] Classify transient vs. permanent FFmpeg/storage errors and implement `RecoverExpiredJobs` for crashed/killed workers.

---

## 2. One-Shot Worker Lifecycle

```text
main()
 └── os.Exit(run())
       ├── Load config, logger, DB, S3, Redis
       ├── Setup signal.NotifyContext(SIGINT, SIGTERM)
       ├── ClaimNextJob(ctx, workerID, executionToken, 60s)
       │     ├── No job -> log & return 0
       │     └── Job claimed -> start heartbeat goroutine (every 15s)
       ├── media.ProcessVideoAttempt(jobCtx, job.SourceObjectKey, attemptPrefix)
       │     ├── Download raw video to temp dir
       │     ├── Probe -> ExtractThumbnail -> TranscodeHLS
       │     └── Upload all HLS files + thumbnail to hls/{video_id}/{job_id}/{execution_token}/
       ├── Stop heartbeat goroutine & wait for it to exit
       ├── Finalize in DB:
       │     ├── Success -> CompleteJob(jobID, token, duration, manifestKey, thumbKey) + clear Redis cache
       │     └── Error   -> FailAttempt(jobID, token, errMsg, retryable, backoff)
       └── Deferred cleanup (temp dir, DB, Redis) -> exit 0 or 1
```

### Exit Code Contract

| Outcome | Exit Code | Database State |
| :--- | :---: | :--- |
| No eligible work | `0` | Unchanged |
| Successful job | `0` | `COMPLETED` (and `videos.status = 'published'`) |
| Retryable processing failure | `1` | `RETRY_PENDING` with `next_retry_at` |
| Permanent failure / attempts exhausted | `1` | `FAILED` with `finished_at` |
| Crash / `SIGKILL` / DB unreachable | nonzero / signal | Remains `PROCESSING` until `RecoverExpiredJobs` |

---

## 3. Safe Output Isolation & Publication

Currently [`internal/media/media.go`](../internal/media/media.go#L59-L69) uploads to `hls/{videoId}` and deletes the raw file. With retries and lease expiry, two attempts could collide on the same prefix or delete the raw file before a retry runs.

### Required Changes in `internal/media/media.go`

- [ ] Add `ProcessVideoAttempt(ctx context.Context, sourceKey string, s3OutputPrefix string) (*VideoMetadata, error)` (or update `ProcessVideo`).
- [ ] Use a distinct local temp dir per attempt (`os.MkdirTemp("", "job-"+jobID+"-"+token+"-")`) with `defer os.RemoveAll(jobDir)`.
- [ ] Upload all segments, variant playlists, `master.m3u8`, and `thumbnail.jpg` to:
  ```text
  hls/{video_id}/{job_id}/{execution_token}/
  ├── master.m3u8
  ├── thumbnail.jpg
  ├── 360p/...
  ├── 720p/...
  └── 1080p/...
  ```
- [ ] **Do NOT delete `sourceKey`** inside `ProcessVideoAttempt`. Raw source cleanup (if desired) must happen separately or only after `CompleteJob` commits.
- [ ] **Schema & delete-path compatibility**:
  - The attempt-scoped path `hls/{video_id}/{job_id}/{execution_token}/thumbnail.jpg` is 128 characters, fitting within `videos.thumbnail_url VARCHAR(255)` ([`000003_create_catalog_tables.up.sql`](../migrations/000003_create_catalog_tables.up.sql#L9)) and `videos.stream_url TEXT` ([`000005_add_stream_url.up.sql`](../migrations/000005_add_stream_url.up.sql#L1)).
  - Because the prefix remains rooted under `hls/{video_id}/`, [`DeleteVideo`](../internal/service/video.go#L362) (`dir := "hls/" + id`) automatically cleans up all attempt prefixes when a video is deleted.
  - Ensure [`UploadDirectory`](../internal/storage/s3/s3.go#L193-L231) propagates any upload failure before `CompleteJob` is attempted (and works identically against FloCI S3 in dev and Backblaze B2 in prod).
- [ ] Note on `videos.stream_url` & `videos.thumbnail_url`: Because `CompleteJob` writes `hls/{video_id}/{job_id}/{execution_token}/master.m3u8` and `hls/{video_id}/{job_id}/{execution_token}/thumbnail.jpg` to `videos`, [`GetStreamInfo`](../internal/repository/postgres/video_repo.go#L308-L329) and CDN URL construction in [`internal/service/video.go`](../internal/service/video.go) and [`internal/service/tv.go`](../internal/service/tv.go) automatically serve the winning attempt's immutable prefix!

---

## 4. Heartbeat & Lease Fencing

- [ ] Default timing constants (configurable via env):
  - `WORKER_LEASE_DURATION`: `60s`
  - `WORKER_HEARTBEAT_INTERVAL`: `15s`
  - `WORKER_DB_TIMEOUT`: `5s`
- [ ] After `ClaimNextJob` succeeds, derive a cancellable `jobCtx, cancelJob := context.WithCancel(rootCtx)`.
- [ ] Launch a heartbeat goroutine with `time.NewTicker(15s)`:
  - Track `lastConfirmedRenewal := time.Now()`.
  - Call `jobRepo.RenewLease(hbCtx, job.ID, executionToken, 60s)` with a `5s` timeout.
  - If `errors.Is(err, types.ErrJobOwnershipLost)` → immediately call `cancelJob()` so FFmpeg aborts.
  - If transient DB error persists and `time.Until(lastConfirmedRenewal.Add(leaseDuration)) < 15s` → call `cancelJob()` conservatively so we never continue transcoding past lease expiry.
- [ ] Always stop the ticker and `<-hbDone` before calling `CompleteJob` or `FailAttempt`.
- [ ] Ensure `exec.CommandContext(jobCtx, "ffmpeg", ...)` in [`internal/media/ffmpeg.go`](../internal/media/ffmpeg.go) and [`internal/media/probe.go`](../internal/media/probe.go) terminates FFmpeg promptly on cancellation.

---

## 5. Failure Classification, Retry Policy & Lease Recovery

### Error Classification

- [ ] Create a helper `ClassifyProcessingError(err error) (retryable bool)` in `cmd/worker` or `internal/media`:
  - **Permanent (`retryable = false`)**: `ffprobe` / `ffmpeg` invalid input or unsupported/corrupt media format errors, `context.Canceled` only when not shutting down? (Wait: `SIGINT`/`SIGTERM` shutdown should be retryable or recovered via lease expiry — do **not** mark `SIGTERM` as permanent `FAILED`!).
  - **Retryable (`retryable = true`)**: S3 download/upload timeouts, 5xx errors, temporary DB errors, `SIGTERM`/`SIGINT` interruption.
- [ ] **Backoff formula** for `RETRY_PENDING`:
  - Attempt 1 failure → `30s` + jitter (0–5s)
  - Attempt 2 failure → `60s` + jitter (0–10s)
  - Attempt 3 (`attempt_count >= max_attempts`) → `FAILED` (`finished_at = now()`).
- [ ] Clear `worker_id = NULL`, `execution_token = NULL`, `lease_expires_at = NULL` whenever leaving `PROCESSING`.
- [ ] Sanitize `last_error` (truncate to e.g. 1000 chars, never log/store AWS keys or signed URLs).

### `RecoverExpiredJobs` in `internal/repository/postgres/job_repo.go`

- [ ] Atomically transition expired `PROCESSING` rows (`lease_expires_at <= now()`) in bounded batches (e.g. `LIMIT 50`):
  - If `attempt_count >= max_attempts` → set `status = 'FAILED'`, `finished_at = now()`, `last_error = 'lease expired on final attempt'`, clear ownership.
  - Else → set `status = 'RETRY_PENDING'`, `next_retry_at = now() + backoff`, `last_error = 'lease expired; scheduled for retry'`, clear ownership.
- [ ] Use `FOR UPDATE SKIP LOCKED` inside `RecoverExpiredJobs` so concurrent recovery ticks never double-transition the same row.

---

## 6. Cache Invalidation After Commit

- [ ] Only after `CompleteJob` commits successfully, clear Redis keys (`constants.VideosCacheKey`, `constants.VideoKey(videoID)`, and `constants.SeasonKey(*seasonID)` if `seasonID != nil`) — matching the existing logic in [`cmd/worker/main.go`](../cmd/worker/main.go#L107-L124).
- [ ] If Redis delete fails, log a warning/error, **do not** fail the already-committed DB job.

---

## 7. Verification & Acceptance Checklist

- [ ] Build worker (`make build-worker` or `go run ./cmd/worker`) with **no SQS credentials/queue needed**.
- [ ] **Empty queue**: Run worker → exits `0` immediately with "no eligible jobs" log.
- [ ] **Single job**: Manually `INSERT` a `PENDING` job for an existing uploaded video in FloCI S3 → run worker → processes 1 job, uploads to `hls/<video_id>/<job_id>/<token>/`, sets `COMPLETED` + `videos.status = 'published'`, and exits `0`.
- [ ] **Two jobs**: Insert 2 `PENDING` jobs → run worker once → processes 1 job and exits `0`, leaving the 2nd job `PENDING`.
- [ ] **Crash / `SIGKILL` recovery**: Kill worker with `kill -9` during FFmpeg → wait >60s → run `RecoverExpiredJobs` → job transitions to `RETRY_PENDING` → run a new worker → completes successfully.
- [ ] **Stale worker fencing**: Simulate an expired lease (`UPDATE transcoding_jobs SET lease_expires_at = now() - interval '1 minute'`) while worker runs → heartbeat/completion returns `ErrJobOwnershipLost` and does not overwrite `videos`.
