# Stillroom distributed transcoding

**Resume here.** The user is writing the FINALIZE worker integration one step at a time. Start with the stub in `cmd/worker/finalize.go`. Teach the user how to load the committed manifest and identify the winning output prefix for each chunk. Have them write that part and review it before moving to playlist downloads or publication.

**How to collaborate.** Follow [AGENTS.md](../AGENTS.md). Explain the next small change using the actual file and function names. Give focused Go snippets when the user explicitly asks for code. Let the user apply the changes, then review their diff and run a build when they ask you to check it. Keep the current work on integration. The user deferred new tests and the audio bitrate cleanup.

**Goal.** Turn the same 3.5 GB source into playable 720p and 1080p HLS with the original audio choices. The single-worker baseline was 79m 29s. Aim for under 20 minutes, then try 15. No distributed movie timing has been measured.

## 1. Current state

- [x] **Database.** Migrations 10 and 11 define parent jobs and child tasks. Task rows own their attempts, execution tokens, heartbeats and leases. The earlier local database rollback stopped at migration 11. Confirm the database being used before a local run.
- [x] **Upload and initial launch.** Both paths in `internal/service/video.go` use the `created` result from `CreateJob` to send an immediate PREPARE wake for a newly created job. The dispatcher Lambda event carries the job ID and stage. `cmd/dispatcher/main.go` launches one worker for that event.
- [x] **Worker ownership.** `cmd/worker/main.go` reads `JOB_ID` and `JOB_STAGE`, claims a task, renews its lease, cancels on ownership loss and records failures on the task row. `cmd/worker/stages.go` routes by the claimed task's stage. The worker currently accepts PREPARE and TRANSCODE.
- [x] **PREPARE.** `cmd/worker/prepare.go` downloads `job.SourceObjectKey` to a local file, calls `prepare.Run`, generates a thumbnail, writes portable chunk keys into the manifest and uploads the outputs. `CompletePrepare` stores the manifest key and creates one TRANSCODE task per actual chunk in the same transaction.
- [x] **TRANSCODE.** `cmd/worker/transcode.go` downloads the committed manifest and the MP4 for `task.ChunkIndex`, runs the local encoder, and uploads the partial playlists and segments under an attempt-specific prefix. `CompleteTranscode` saves that prefix as the task's `OutputKey`. Only the last successful chunk creates the FINALIZE task and advances the parent to `PROCESSING / FINALIZE`.
- [x] **Scheduled dispatch.** `cmd/recoverer/main.go` recovers expired task leases and lists eligible groups on every tick, including when zero leases expired. `ListEligibleTaskGroups` shares filters with `ClaimNextTask` and returns a ready-task count per job and current stage. `MAX_DISPATCHES` limits Cloud Run executions per tick. The group count sets the number of workers in one execution. The schedule drives TRANSCODE and FINALIZE and also picks up a missed PREPARE wake. PREPARE and TRANSCODE handlers finish at their database commit.
- [x] **Local playlist logic.** TRANSCODE and the local FINALIZE stitcher use `filesystem.ReadVideoPlaylist`. TRANSCODE checks that each produced segment exists and is a nonempty regular file. The local stitcher reads the partial playlists and writes relative URIs without opening segment files. Both stages resolve renditions through `media.ResolveProfiles`.
- [ ] **FINALIZE integration.** `cmd/worker/finalize.go` is a `package main` stub. The earlier agent-written publisher, `ReferencedAssets`, and S3/GCS changes were rolled back at the user's request. The local `internal/worker/finalize/finalize.go` still exists. The storage interface still has the original download, directory upload and delete methods. There is no server-side copy helper yet.
- [ ] **Runtime verification.** `go build ./...` passes and the old `cmd/localrun` entry point has been removed. The current scheduled flow has not been exercised end to end with PostgreSQL, Floci, Cloud Run or production GCS. A historical nine-second Floci run used an earlier implementation and probe fixes that were reverted.

## 2. Write FINALIZE in small steps

### First change to teach

- [ ] In `cmd/worker/finalize.go`, use `job.ManifestKey` to download the PREPARE manifest to a temporary directory and read it with `worker.ReadManifest`. Use `taskRepo.ListTasksByJob` to get completed TRANSCODE tasks. Build an ordered slice of their `OutputKey` values indexed by `ChunkIndex`. Require exactly one usable prefix for each manifest chunk. Explain why the committed prefix is used even if an earlier attempt left files in the bucket.
- [ ] Review and build that small change before wiring it into `runWorker`. The worker's current stage guard keeps it from claiming FINALIZE before a handler is ready.

### Bucket keys and playlist placement

Current staging keys are:

```text
intermediate/<job-id>/prepare/<prepare-token>/manifest.json
intermediate/<job-id>/prepare/<prepare-token>/thumbnail.jpg
intermediate/<job-id>/prepare/<prepare-token>/chunks/parts_000.mp4
intermediate/<job-id>/prepare/<prepare-token>/hls/audio/playlist-English.m3u8
intermediate/<job-id>/transcode/chunk_000/<transcode-token>/playlist-720p.m3u8
intermediate/<job-id>/transcode/chunk_000/<transcode-token>/segment-720p-000.ts
```

Use this proposed published layout:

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

- [ ] Download the partial playlists from the winning chunk prefixes and the audio playlists from PREPARE. Reuse `internal/worker/finalize.Run` to stitch them. The local reader currently opens `chunk_000/playlist-720p.m3u8` and writes `chunk_000/...` URIs. Adjust the emitted URI to `chunks/chunk_000/...` to match the published destination. Explain the difference between the worker's local path and the player-facing URI.
- [ ] Add the smallest shared storage operation needed to list and copy a committed chunk's `.ts` files into the corresponding published prefix. Verify that filenames referenced by a partial playlist are present in the selected chunk's bucket listing so a missing segment blocks publication. Keep that validation close to the chunk reader. Avoid bringing back a separate job-wide `ReferencedAssets` list. Copy the prepared audio objects and thumbnail while keeping their relative paths. Segment bodies should stay in the bucket during FINALIZE.
- [ ] Upload stitched renditions and write the master last. Use `jobRepo.CompleteJob` with the claimed FINALIZE task ID and token, the duration, and the published master and thumbnail keys. It already commits the task, job and video together and returns the optional season ID. Reuse the existing cache conventions for the video list, the video and its season.
- [ ] After confirming the published references and a successful database commit, clean up this job's `intermediate/<job-id>/prepare/`, `transcode/` and `finalize/` prefixes when present. Missing prefixes should be harmless. Keep the source and published `hls/` objects. If there is uncertainty about whether the database commit succeeded, keep the candidate publish prefix until its status is known.
- [ ] Register FINALIZE in `cmd/worker/main.go` once the handler is ready. Verify the whole scheduled flow in an isolated environment before enabling the updated schedule. The recoverer already considers FINALIZE groups, and the current worker rejects that stage at startup.

## 3. Deferred integration and media work

- [ ] Validate the scheduler and deployed Lambda/Cloud Run configuration in the local Floci runbook and separately in production. Verify multi-task launch overrides, claim behavior and bucket access. The scheduler query counts eligible work, and task claims prevent two workers from owning the same chunk. A second scheduler tick can still launch extra workers before the first execution claims its tasks. Decide if a launch reservation or another concurrency control is needed after observing this.
- [ ] Remove legacy job-level claim, lease and recovery repository methods once their callers are confirmed gone. Some SQL still refers to columns removed by migration 10. The active worker and recoverer use task-level methods.
- [ ] Fix `internal/media/probe.go` if it blocks the first playback run. `ProbeKeyFrames` parses FFprobe CSV as bare numbers and can fail when extra frame metadata appears. Check `ProbeChunk` against stream and frame timestamps for nonzero starts and confirm the persisted manifest can be read back without gaps or overlaps.
- [ ] Decide whether a 1080p input should always request both renditions. `GetProfilesForVideo` currently returns after its first matching profile. Keep this work separate from the FINALIZE folder layout.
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
