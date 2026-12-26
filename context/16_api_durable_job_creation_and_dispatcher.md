# Step 16 — Durable upload completion and job dispatch

> Status — Implemented and evolved in [Step 23](23_distributed_transcoding.md). This chapter describes the transition from SQS to a database-backed queue.

## Why this change was needed

The original upload flow in [Step 04](04_video_upload_architecture.md) and [Step 12](12_multipart_upload_architecture.md) sent SQS messages after accepting source videos. A worker launch or message could fail after upload, leaving an uploaded video without a durable record of pending work. Step 14 introduced a PostgreSQL queue to persist job identity and progress. Step 15 designed the one-shot worker.

The API now records a job before asking an external dispatcher to launch compute. A failed wake can be recovered independently because the database retains the job.

## How the API changed

1. The client uploads directly to object storage using a presigned URL or multipart upload.
2. The API confirms the object exists or completes the multipart upload.
3. `VideoService` calls `JobRepository.CreateJob` with the video ID, source object key and source generation. Job creation is idempotent for that source generation.
4. If a new job was created, the service requests an external wake. The database record remains available even if invocation fails.
5. A worker claims the persisted work. The database controls ownership and eventual publication.

## Where to read the implementation today

- [internal/service/video.go](../internal/service/video.go) — `UpdateVideoStatus`, `CompleteMultiPartUpload`, and `dispatchPrepare` implement both upload completion paths.
- [internal/repository/postgres/job_repo.go](../internal/repository/postgres/job_repo.go) — `CreateJob` creates the parent job and initial PREPARE task in a transaction.
- [internal/dispatcher/dispatcher.go](../internal/dispatcher/dispatcher.go) — `Dispatcher.Dispatch` receives a job ID and stage.
- [internal/dispatcher/lambda/lambda.go](../internal/dispatcher/lambda/lambda.go) — the API invokes Lambda.
- [cmd/api/main.go](../cmd/api/main.go) — dependencies are wired at startup.

The original plan also proposed making all upload-status changes and job creation atomic and reconciling storage-success/database-failure cases. The current service performs multiple operations across storage and PostgreSQL. Review those boundaries before treating the entire upload completion flow as atomic.

## Next step

[Step 17](17_local_worker_launcher.md) explains how we initially launched a one-shot worker. The [original Step 16 implementation plan](history/16_api_durable_job_creation_and_dispatcher.md) preserves the earlier API contract and checklist.
