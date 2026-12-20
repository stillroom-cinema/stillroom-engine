# Stillroom distributed transcoding

**Resume here.** Clean up the three local media stages before wiring the worker again. The first change is to make the audio bitrate consistent. The first larger simplification is to share one video playlist reader between TRANSCODE and FINALIZE.

**Goal.** Turn the same 3.5 GB source into playable 720p and 1080p HLS with the original audio choices. The single-worker baseline was 79m 29s. Aim for under 20 minutes, then try 15. No distributed movie timing has been measured.

## What exists after the rollback

- [x] **Modules 1–5.** Migrations 10 and 11 define parent jobs and child tasks. The local database was returned to version 11. A job tracks the stage and overall status. Each task owns its execution token, attempts, heartbeat and lease.
- [x] **Repository transitions.** In `internal/repository/postgres/`, `CreateJob` creates the PREPARE task. `CompletePrepare` creates one TRANSCODE task per actual chunk. The last successful `CompleteTranscode` creates FINALIZE. `CompleteJob` completes FINALIZE and publishes the video in one transaction.
- [x] **Repository recovery.** `ClaimNextTask`, `RenewTaskLease`, `FailTaskAttempt` and `RecoverExpiredTasks` exist. Permanent failure propagates to the parent and stops unfinished siblings. The worker still needs to call these methods.
- [x] **Module 6, local media functions.** All three packages under `internal/worker/` have a `Run` function. Their current responsibilities are below.

| Stage | Reads | Produces |
|---|---|---|
| PREPARE | Local source video | Keyframe-aligned video-only MP4 chunks, continuous audio HLS and a local manifest |
| TRANSCODE | Manifest, chunk index and one local MP4 | Video segments and a partial playlist for each requested rendition. Checks the local files |
| FINALIZE | Manifest, audio playlists and chunk playlists | Rendition playlists in chunk order and a master playlist. No FFmpeg, FFprobe or segment downloads |

**Module 7 is pending.** The worker, Lambda, storage and deployment integration was reverted. The three Floci stage jobs and the sweep rule are absent. Migration 12 was removed. The earlier Lambda handlers target the legacy single job. The current worker still calls `ClaimNextJob` and reads `job.AttemptCount`. The recoverer still uses job-level recovery. The old local runner calls outdated stage signatures. The full pipeline is not runnable as checked out.

**What was tested.** A nine-second synthetic clip passed through the reverted Floci implementation with three chunks, audio and 216 video frames. That experiment used probe fixes that were also reverted. It does not establish playback correctness for the current tree, the full movie or production GCS. There is currently no stage integration test in the tree.

## 1. Simplify the local stages first

These are suggested changes. Keep the existing stage boundaries and make each change separately so it is easy to review.

### PREPARE

- [ ] **Start with one audio bitrate.** `internal/media/ffmpeg.go` encodes audio at 192 kbps. `prepare/prepare.go` hashes 128 kbps and `finalize/finalize.go` budgets 128 kbps. Define the rate once, derive the FFmpeg argument and hash from it, and use the same value for the master estimate. Check that changing the rate changes the hash.
- [ ] Pull the cut selection out of `prepare.Run`. Give it duration, keyframe times and requested chunk count. Return increasing cut times. Test one chunk, too few keyframes, and two cuts nearest the same keyframe. Build the manifest from the files actually produced.
- [ ] Fix `internal/media/probe.go`. Read named timestamps from FFprobe JSON so extra frame metadata cannot break number parsing. Check stream start and duration against actual frames for nonzero starts. A chunk starting at 7s and lasting 8s must end at 15s. Verify manifest write and read together.
- [ ] Decide which renditions to request. `GetProfilesForVideo` currently returns after the first match. Test a 1080p input requesting both 720p and 1080p.
- [ ] Measure the full decode of every MP4 in `SplitVideoChunks`. It adds a second decode before encoding. Consider a first-frame check in PREPARE and full decoding in tests if the boundary tests support that change.

### TRANSCODE and FINALIZE

- [ ] **Share one playlist reader.** Compare `transcode.verifyPlaylist` with `finalize.readVideoPlaylist`. Both read a VOD header, pair each duration with a segment name and check the ending. Extract that logic into one small function that reads playlist text and returns ordered duration and filename pairs. Keep path and sequence checks. Test missing durations, unsafe names, duplicate headers and missing end markers.
- [ ] **Keep file checks in TRANSCODE.** After encoding, use the shared reader and verify each segment exists, is a regular file and is nonempty. Keep the chunk output directory fresh for each attempt.
- [ ] **Keep FINALIZE small.** Read each partial playlist once, add the chunk folder to each filename, and write the combined playlist. Remove repeated directory and playlist checks once the reader covers them. Keep audio validation separate where the naming rules differ.
- [ ] **Example.** Two chunks may both contain `segment-720p-000.ts`. FINALIZE writes `chunk_000/segment-720p-000.ts` followed by `chunk_001/segment-720p-000.ts` with the original durations. Test this with only playlist files on disk. Never fetch the TS files to stitch them.

### Local acceptance

- [ ] Use a short synthetic source with continuous audio and three chunks. Check frame count and timestamps across both joins, including a short final chunk. Confirm the MPEG-TS counter reset signal works with the intended players. The signal alone does not prove audio sync.
- [ ] Run FINALIZE twice and compare playlist contents. Seek across joins, switch quality and check dialogue sync on a real excerpt when ready.

## 2. Wire the worker after the media cleanup

- [ ] Update `cmd/worker` to claim by job ID and stage, renew the task lease during work, cancel on ownership loss and record failures. Use the claimed task's chunk index. Cloud Run's task number is independent of that index.
- [ ] Remove obsolete job-level claim, lease and recovery calls as their replacements are wired. Decide whether to update or retire `cmd/localrun`. Verify the full build.
- [ ] Keep network transfers in the worker. PREPARE downloads the source once, creates the thumbnail and uploads private chunks, manifest, thumbnail and continuous audio. Record source generation and portable object keys. Local paths cannot be shared between workers.
- [ ] TRANSCODE downloads the manifest and its assigned MP4 only. Upload the partial playlists and segments under a unique attempt prefix. Commit the winning prefix only after upload succeeds.
- [ ] FINALIZE reads the manifest and playlists from the committed outputs only. Resolve the real object paths, upload rendition playlists and publish the master last. Complete the job and invalidate affected caches. Verify references over HTTP before cleaning up intermediates.

## 3. Dispatch and recovery are still open

- [ ] Decide how Lambda launches eligible tasks, limits concurrent work and avoids duplicate launches. The reverted reservation column is absent. No new migration is assumed.
- [ ] Wake the next stage after a successful transaction. Use scheduled recovery for missed notifications, expired leases and due retries. Decide which layer owns retries to avoid multiplying attempts.
- [ ] Verify with a disposable database and isolated storage before deployment. Floci S3 and production GCS need separate checks.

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
