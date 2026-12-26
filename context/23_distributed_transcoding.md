# Step 23 — Stillroom distributed transcoding

> Implemented distributed pipeline and historical integration/benchmark checklist. The bulk-copy FINALIZE layout below was superseded by [Step 25](25_direct_hls_uploads_and_finalize_hardening.md). Use Step 25 for current HLS keys, and retain the failure and benchmark checks here.

**Integration milestone recorded at this stage.** Core FINALIZE integration, local setup (`make setup-local`), `ProbeKeyFrames` JSON parsing, multi-rendition `RESOLUTION` playlists, and `ClaimEligibleTaskGroups` dispatch reservation are implemented, and a 1-hour multi-chunk video completed `PREPARE -> TRANSCODE -> FINALIZE` locally. Next up: confirm UI playback/cleanup on the local run, prove failure recovery (Section 4), move the stack to production (Section 8), and run the 3.5 GB movie benchmarks (Sections 5–7).

**How to collaborate.** Follow [AGENTS.md](../AGENTS.md). Explain the next small change using the actual file and function names. Give focused Go snippets when the user explicitly asks for code. Let the user apply the changes, then review their diff and run a build when they ask you to check it. At this stage, the user deferred new tests and audio bitrate cleanup.

**Goal.** Turn the same 3.5 GB source into playable 720p and 1080p HLS with the original audio choices. The single-worker baseline was 79m 29s. Aim for under 20 minutes, then try 15. No distributed movie timing has been measured.

## 1. Implementation state at the distributed-worker milestone

- [x] **Database.** Migrations 10, 11, and 12 define parent jobs, child tasks, and job dispatch reservation (`last_dispatched_at`). Task rows own their attempts, execution tokens, heartbeats and leases.
- [x] **Upload and initial launch.** Both paths in `internal/service/video.go` use `created` from `CreateJob` to send an immediate `PREPARE` wake (`dispatchPrepare`) and stamp `MarkJobDispatched`. The dispatcher Lambda event carries the job ID and stage. `cmd/dispatcher/main.go` launches one worker for that event.
- [x] **Worker ownership.** `cmd/worker/main.go` reads `JOB_ID` and `JOB_STAGE`, claims a task, renews its lease, cancels on ownership loss and records failures on the task row. `cmd/worker/stages.go` routes by the claimed task's stage. The worker accepts `PREPARE`, `TRANSCODE`, and `FINALIZE`.
- [x] **PREPARE.** `cmd/worker/prepare.go` downloads `job.SourceObjectKey`, calls `prepare.Run` (which auto-calculates `targetChunks` targeting ~9-minute chunks clamped to `[1, 35]`), generates a thumbnail, writes portable chunk keys into the manifest and uploads outputs. `CompletePrepare` stores `manifest_key`, clears `last_dispatched_at`, and creates one `TRANSCODE` task per actual chunk in the same transaction.
- [x] **TRANSCODE.** `cmd/worker/transcode.go` downloads the committed manifest and the MP4 for `task.ChunkIndex`, runs the local encoder, and uploads partial playlists and segments under an attempt-specific prefix. `CompleteTranscode` saves that prefix as `OutputKey`; the last successful chunk creates the `FINALIZE` task, clears `last_dispatched_at`, and advances the parent to `PROCESSING / FINALIZE`.
- [x] **Scheduled dispatch.** `cmd/recoverer/main.go` recovers expired task leases and calls `ClaimEligibleTaskGroups` on every tick, atomically stamping `last_dispatched_at` only when no task is `PROCESSING` in the current stage and the 90s dispatch cooldown has elapsed (clearing it via `ClearJobDispatch` on launch error). `MAX_DISPATCHES` limits Cloud Run executions per tick, and `group.TaskCount` sets `TaskCount` overrides. `infra/cloudrun.tf` sets `parallelism = 10` for prod; `scripts/setup-local.sh` sets `parallelism = 2` locally for the 7.8 GiB Docker VM.
- [x] **Local playlist logic.** TRANSCODE and `internal/worker/finalize/finalize.go` use `filesystem.ReadVideoPlaylist`. `finalize.Run` emits `chunks/chunk_000/...` URIs, writes `RESOLUTION=%dx%d` in `master.m3u8`, and validates referenced segments against bucket listings in `readChunkPlaylist`. Both stages resolve renditions through `media.ResolveProfiles`, and `GetProfilesForVideo` returns all matching profiles up to source height (`720p` + `1080p` for `>=1080p`).
- [x] **FINALIZE integration.** `cmd/worker/finalize.go` loads the committed manifest, resolves winning chunk `OutputKey` prefixes via `taskRepo.ListTasksByJob`, downloads partial video and audio playlists, runs `finalize.Run`, server-side copies chunk `.ts` files, audio objects, and `thumbnail.jpg` via `storage.StorageRepository` (`ListObjects` / `CopyObject` in `s3` and `gcs`), uploads stitched renditions before `master.m3u8`, commits atomically via `jobRepo.CompleteJob`, and runs best-effort post-commit cache invalidation, `intermediate/<job-id>/{prepare,transcode,finalize}/` cleanup, and `job.SourceObjectKey` deletion.
- [ ] **Runtime verification.** `go build ./...`, `go vet ./...`, and `make setup-local` pass, and a 1-hour multi-chunk video completed `PREPARE -> TRANSCODE -> FINALIZE` locally. Still pending: confirming UI playback/seek/quality-switching/audio sync and bucket cleanup on that run, plus production Cloud Run/GCS verification (Section 8).

## 2. Original FINALIZE implementation (bulk-copy approach)

### First change to teach

- [x] In `cmd/worker/finalize.go`, use `job.ManifestKey` to download the PREPARE manifest to a temporary directory and read it with `worker.ReadManifest`. Use `taskRepo.ListTasksByJob` to get completed TRANSCODE tasks. Build an ordered slice of their `OutputKey` values indexed by `ChunkIndex`. Require exactly one usable prefix for each manifest chunk. Explain why the committed prefix is used even if an earlier attempt left files in the bucket.
- [x] Review and build that small change before wiring it into `runWorker`. The worker's current stage guard keeps it from claiming FINALIZE before a handler is ready.

### Bucket keys and playlist placement

The staging keys at this stage were:

```text
intermediate/<job-id>/prepare/<prepare-token>/manifest.json
intermediate/<job-id>/prepare/<prepare-token>/thumbnail.jpg
intermediate/<job-id>/prepare/<prepare-token>/chunks/parts_000.mp4
intermediate/<job-id>/prepare/<prepare-token>/hls/audio/playlist-English.m3u8
intermediate/<job-id>/transcode/chunk_000/<transcode-token>/playlist-720p.m3u8
intermediate/<job-id>/transcode/chunk_000/<transcode-token>/segment-720p-000.ts
```

The original published layout was:

```text
hls/<video-id>/<finalize-token>/
  master.m3u8
  720p.m3u8
  1080p.m3u8                 # when requested in the manifest
  thumbnail.jpg
  chunks/
    chunk_000/
      segment-720p-000.ts
      segment-1080p-000.ts
    chunk_001/
      segment-720p-000.ts
  audio/
    playlist-English.m3u8
    segment-English-000.ts
```

The stitched `720p.m3u8` references `chunks/chunk_000/segment-720p-000.ts` relative to its location. Per-chunk **video** playlists stay in staging because FINALIZE only needs their ordering and durations. Published **audio** playlists stay under `audio/` because the master references them. FFmpeg already includes the rendition in the segment filename, so keep the existing flat output within each chunk. The FINALIZE token isolates concurrent attempts and lets the database select the successful output.

### Remaining FINALIZE changes

- [x] Download the partial playlists from the winning chunk prefixes and the audio playlists from PREPARE. Reuse `internal/worker/finalize.Run` to stitch them. The local reader currently opens `chunk_000/playlist-720p.m3u8` and writes `chunk_000/...` URIs. Adjust the emitted URI to `chunks/chunk_000/...` to match the published destination. Explain the difference between the worker's local path and the player-facing URI.
- [x] Add the smallest shared storage operation needed to list and copy a committed chunk's `.ts` files into the corresponding published prefix. Verify that filenames referenced by a partial playlist are present in the selected chunk's bucket listing so a missing segment blocks publication. Keep that validation close to the chunk reader. Avoid bringing back a separate job-wide `ReferencedAssets` list. Copy the prepared audio objects and thumbnail while keeping their relative paths. Segment bodies should stay in the bucket during FINALIZE.
- [x] Upload stitched renditions and write the master last. Use `jobRepo.CompleteJob` with the claimed FINALIZE task ID and token, the duration, and the published master and thumbnail keys. It already commits the task, job and video together and returns the optional season ID. Reuse the existing cache conventions for the video list, the video and its season.
- [x] After confirming the published references and a successful database commit, clean up this job's `intermediate/<job-id>/prepare/`, `transcode/` and `finalize/` prefixes when present. Missing prefixes should be harmless. Keep the source and published `hls/` objects. If there is uncertainty about whether the database commit succeeded, keep the candidate publish prefix until its status is known. (Note: `cmd/worker/finalize.go` also deletes `job.SourceObjectKey` best-effort at the end matching `main`; disable for benchmark jobs in Section 5.)
- [x] Register FINALIZE in `cmd/worker/main.go` once the handler is ready. Verify the whole scheduled flow in an isolated environment before enabling the updated schedule. The recoverer already considers FINALIZE groups, and the current worker rejects that stage at startup.

## 3. Deferred integration and media work

- [ ] Validate the scheduler and deployed Lambda/Cloud Run configuration end-to-end in local Floci and separately in production (`dispatcher`/`recoverer` Lambdas, EventBridge schedule, `parallelism = 10` / `0`, multi-task overrides, and GCS bucket access). (`ClaimEligibleTaskGroups` + migration 12 `last_dispatched_at` now prevent overlapping dispatches across ticks.)
- [ ] Remove legacy job-level claim, lease and recovery repository methods once their callers are confirmed gone. Some SQL still refers to columns removed by migration 10. The active worker and recoverer use task-level methods.
- [ ] Verify `ProbeChunk` against stream and frame timestamps for nonzero starts and confirm the persisted manifest can be read back without gaps or overlaps. (`ProbeKeyFrames` in `internal/media/probe.go` is fixed to use `-of json`, avoiding CSV side-data parse errors.)
- [x] Decide whether a 1080p input should always request both renditions. `GetProfilesForVideo` in `internal/media/ffmpeg.go` now returns all matching profiles up to source height (`720p` + `1080p` for `>=1080p` inputs), and `writeMasterPlaylist` emits `RESOLUTION=%dx%d`.
- [ ] Defer extracting PREPARE's keyframe cut selection, measuring the extra full decode in `SplitVideoChunks` and centralizing the audio rate. FFmpeg, the PREPARE settings hash and the FINALIZE bandwidth estimate currently use 192 kbps.
- [ ] When the integration is ready, try a short clip with continuous audio and three chunks, including a short final chunk. Check seek, quality switching, frame continuity and dialogue sync at joins. Keep the failure and benchmark work below for after the first playable run.

## 4. Prove failure recovery on a small input

- [ ] Kill one task during encoding. Verify that completed chunks survive and only unfinished work is retried.
- [ ] Fail after upload but before the database commit. Confirm orphaned objects cannot become published output.
- [ ] Simulate an expired lease and a late completion. Confirm the stale worker cannot replace the winning output.
- [ ] Deliver the same dispatch twice and simulate a missed stage notification. Verify recovery without duplicate publication.
- [ ] Fail finalization once. Retry it using existing segments without rerunning FFmpeg.
- [ ] Remove one segment from a test output. Confirm publication is blocked and the affected chunk can be regenerated.

## 5. Freeze the benchmark

The supplied assessment for `video-worker-vgtrj` in `us-central1` reports these measurements. The distributed timings are still unknown.

| Baseline | Value |
|---|---:|
| Single task | 8 vCPU, 16 GiB |
| Download | 25.70 s |
| FFmpeg | 4,603.04 s |
| Upload | 101.54 s |
| Execution start to completion | 79m 28.61s |
| CPU allocation | 37,666.51 vCPU-s |
| Memory allocation | 75,285.97 GiB-s |

- [ ] Pin the source object generation or checksum. Keep the raw object available for every run. Disable automatic source deletion for benchmark jobs only.
- [ ] Save the current image digest, FFmpeg version, full encoding arguments without credentials, output sizes and baseline playlists.
- [ ] Inspect the actual duration, frame rate, stream start times, codecs, audio tracks and keyframes. The estimates of movie length differ. Use measured timestamps for all splits.

```bash
ffprobe -v error -show_format -show_streams -of json raw.mp4 > source.json
ffprobe -v error -select_streams v:0 -skip_frame nokey -show_frames \
  -show_entries frame=best_effort_timestamp_time -of csv=p=0 raw.mp4 > keyframes.csv
```

- [ ] Keep preset, bitrates, scaling, audio and HLS segment duration fixed during the parallelism experiment. Test preset changes separately.
- [ ] Log two clocks. Record first execution start through final execution completion for comparison with 79m 29s. Also record upload completion through first playable master playlist, including dispatch delays. Measure this second clock for the original worker too.

## 6. Race the same movie

- [ ] First test one easy, one average and one difficult interval on each candidate CPU size. Record throughput, startup, peak memory and output quality. Eliminate configurations that cannot meet the target.
- [ ] Check current billing usage before full runs. The assessment's remaining allowance is a snapshot. Several full runs can exhaust it. Include storage writes, retention, soft deletion and retries. Run locally when the remaining allowance is uncertain.
- [ ] Run the most promising configuration first. For each row, set parallelism to the chunk count if quota permits. Record actual concurrency and actual chunk count. Pin all other settings.

| Trial | Chunks | vCPU / GiB per task | Peak vCPU | Elapsed | vCPU-s | GiB-s | Playback |
|---|---:|---:|---:|---|---:|---:|---|
| Original | 1 | 8 / 16 | 8 | 79m 29s | 37,667 | 75,286 | Reference |
| A | 7 | 8 / 16 | 56 | — | — | — | — |
| B | 15 | 4 / 8 | 60 | — | — | — | — |
| C | 35 | 2 / 4 | 70 | — | — | — | — |
| D, optional speed test | 35 | 4 / 8 | 140 | — | — | — | — |

- [ ] Sum CPU and memory allocation across all stages and attempts. Compare speedup using `4768.61 / elapsed_seconds`. Track CPU change using `100 × (total_vcpu_seconds / 37666.51 - 1)`.
- [ ] Record preparation, audio, dispatch waits, first and last task start, median and slowest task duration, retries and publication time. Identify what delayed the last playable output.
- [ ] If one chunk dominates, split the slowest intervals more finely. If startup dominates, try fewer chunks. If temporary uploads dominate, measure streaming closed chunks during preparation. Change one variable per trial.
- [ ] Repeat the fastest passing configuration when budget permits. Record the range. Keep a single run labeled provisional.

## 7. Select the winner and roll out

- [ ] Choose the fastest repeatable run with correct playback, successful recovery and acceptable spend. Suggested initial CPU guardrail is 41,433 vCPU-s per movie, about 10% above baseline. Track memory separately.
- [ ] Validate the full movie at every join automatically and inspect the hardest scenes manually. Compare output bitrate, size, resolution switching and audio sync with the original.
- [ ] Enable distributed mode for one test upload. Keep the previous master available and verify the rollback path before wider use.
- [ ] Clean up only unreferenced intermediate files after publication and the recovery window. Never delete segments referenced by the published playlists.

**Decision record**

- Winning configuration and image digest —
- Time from upload completion to playable HLS —
- Execution elapsed time and speedup —
- Total CPU, memory, storage operations and estimated spend —
- Slowest remaining step and next experiment —

## 8. Original distributed-worker production rollout checklist

This checklist documents the original rollout order. Reconcile the settings and migration state with Step 25 and the current infrastructure before reusing it.

1. **Drain & pause before cutover**
   - [ ] Confirm no active `PROCESSING` jobs remain in prod Postgres before applying migration 10 (migration 10 drops job-level lease/attempt/token columns from `transcoding_jobs`).
   - [ ] Pause `video-worker-recoverer-schedule` in AWS EventBridge (`ap-south-1`) during deployment so the old recoverer cannot run against the new schema.

2. **Apply production database migrations (10 → 12)**
   - [ ] Back up / snapshot prod Postgres (Neon) and run migrations up through `000012_add_dispatch_tracking` (`go run ./cmd/migrate up` against prod `DB_URL`).

3. **Review Terraform & GCS settings (`infra/`)**
   - [ ] Confirm `infra/cloudrun.tf` settings for prod (`parallelism = 10` or `0` for uncapped trials, `timeout = "7200s"`, `cpu = "8"`, `memory = "16Gi"` or `4`/`8Gi` per trial). Verify `terraform -chdir=infra fmt -check` passes (it currently does).
   - [ ] Scope the 3-day `Delete` lifecycle rule in `infra/gcs.tf` to `matches_prefix = ["intermediate/"]` so published `hls/` streams are not auto-deleted after 3 days.
   - [ ] Decide on source-object retention in `cmd/worker/finalize.go`: currently `job.SourceObjectKey` is deleted after `CompleteJob` commits (add an opt-out flag before running Section 5–6 benchmark repeats).

4. **Ship worker image & Cloud Run Job (`main` CI/CD)**
   - [ ] Merge `feature/add-chunk-to-video-and-transcode` to `main`. `.github/workflows/build-worker.yml` builds/pushes `Dockerfile.worker` to Artifact Registry (`us-central1`) and runs `.github/workflows/terraform.yml` to update `video-worker`.
   - [ ] Verify the Terraform run updated `video-worker` in `us-central1` with the new image digest, `STORAGE_PROVIDER=gcs`, `AWS_BUCKET=stillroom-files`, and updated `parallelism`.

5. **Rebuild & deploy both AWS Lambdas (`ap-south-1`, `arm64`)**
   - [ ] Generate `build/gcp-wif-config.json` from `terraform -chdir=infra output -raw lambda_wif_cred_config_command` (as in `notes/lambda.md`).
   - [ ] Build `arm64` zip bundles (`-tags lambda.norpc`) for **both** `./cmd/dispatcher` and `./cmd/recoverer` (including `build/gcp-wif-config.json`), and deploy both via `aws lambda update-function-code --region ap-south-1` for `video-worker-dispatcher` and `video-worker-recoverer`.
   - [ ] Verify `video-worker-recoverer` still has `reserved-concurrent-executions = 1`, `GOOGLE_APPLICATION_CREDENTIALS=/var/task/gcp-wif-config.json`, `GCP_REGION=us-central1`, `GCP_JOB_NAME=video-worker`, and `MAX_DISPATCHES=2`.

6. **Deploy API & re-enable scheduler**
   - [ ] Deploy the updated `cmd/api` binary/container (`VideoService.dispatchPrepare` sends `job_id` + `job_stage` and calls `MarkJobDispatched`).
   - [ ] Re-enable `video-worker-recoverer-schedule` in EventBridge (`ap-south-1`).

7. **Production smoke test**
   - [ ] Upload a short multi-chunk 1080p clip through the prod API and watch `/aws/lambda/video-worker-dispatcher`, `/aws/lambda/video-worker-recoverer`, Cloud Run `video-worker` executions (`us-central1`), Postgres `transcoding_jobs` / `transcoding_tasks`, GCS (`stillroom-files`), and Cloudflare CDN playback (`720p` + `1080p` switching, seek, audio sync).
