# Stillroom distributed transcoding checklist

**Goal** — Find the fastest repeatable way to turn the same 3.5 GB source into playable 720p and 1080p HLS with the original audio selection. Aim for under 20 minutes first, then try to beat 15. Keep the existing worker available throughout.

**First milestone** — Run a short excerpt through three chunks locally. Play across both joins. Prove this works before changing PostgreSQL, Lambda or Terraform.

## 1. Freeze the benchmark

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

## 2. Build a local pipeline in the existing Go project

- [ ] Add a feature flag for distributed mode. Default to the current single-worker path. Give each test run its own output prefix.
- [ ] Keep one worker binary and Docker image. Route `WORKER_MODE` in `cmd/worker/main.go` to separate packages under `internal/worker/` for `prepare`, `transcode` and `finalize`. Share storage, FFmpeg and logging helpers.
- [ ] Add a local runner that invokes the same packages against files. Use a 10–15 minute sample with dialogue and fast motion. Start with three chunks and two concurrent processes.

### Prepare

- [ ] Choose boundaries near equal time intervals at independently decodable source keyframes. Stream-copy video into chunks. Verify each chunk decodes from its first frame. If a cut is unsafe, move it or use overlapping decode with exact trimming.
- [ ] Write an immutable manifest with source generation, encoding settings hash, chunk ID, input path, actual start and exclusive end timestamps, time base and expected renditions. Use the actual number of chunks produced.
- [ ] Confirm that the planned intervals cover the entire source once, with no gaps or overlaps. Include the final partial interval.
- [ ] Upload each closed chunk and release its local storage promptly. Measure peak memory with the raw input present.
- [ ] Encode audio once on the source timeline. For the first prototype, run it during preparation and measure it separately. If audio delays video dispatch, move it to an independent task that can overlap video encoding.

### Transcode

- [ ] Extract the current 720p and 1080p encoding logic. Decode each chunk once and feed both renditions where practical.
- [ ] Map each task index through the execution's immutable list of chunk IDs. For a retry list of `[7,15,23]`, task 0 processes chunk 7. Never claim another movie from a chunk task.
- [ ] Align output keyframes across renditions. Preserve the source presentation timeline or restore the measured offset after local timestamp resets. Check actual output timestamps with ffprobe.
- [ ] Write segments and partial playlists under `jobs/{job}/runs/{run}/chunks/{chunk}/attempts/{attempt}/`. Validate every referenced object before committing the winning attempt.

### Finalize

- [ ] Require complete audio and every expected chunk for both renditions. Reject missing, duplicate or mismatched outputs.
- [ ] Assemble each rendition in numeric chunk order. Rewrite segment URIs, preserve actual EXTINF durations, calculate a valid shared target duration and emit one header and one ENDLIST per playlist.
- [ ] Verify timestamp continuity, including MPEG-TS continuity at joins. If independent muxers reset timestamps or counters, fix packaging or signal discontinuities consistently across audio and video. A playlist edit alone cannot correct audio drift.
- [ ] Write rendition and audio playlists first. Publish the master last under a versioned path. Keep the current published version until validation succeeds.

**Local acceptance**

- [ ] Decode the complete result and check for missing or duplicated frames around both joins. Compare total frames and audio offsets with the baseline.
- [ ] Seek before and after both joins, switch quality at a join and check lip sync near the start, middle and end. Repeat with a short final chunk.
- [ ] Run finalization twice. Both runs must reference the same validated outputs without duplicate segments.

## 3. Extend PostgreSQL and recovery

- [ ] Add parent stage, run ID, source generation, manifest URI, expected chunk count, audio status and published output URI. Keep stage separate from retry status so recovery resumes the correct step.
- [ ] Add `job_chunks` with a unique key on `(job_id, run_id, chunk_index)`. Store status, attempts, execution ID, ownership token, lease expiry, output URI, timestamps and last error.
- [ ] Persist each dispatch's stage, ordered chunk IDs, unique dispatch ID and Cloud Run execution name when available. Insert chunks and mark the parent ready in one transaction.
- [ ] Reuse existing lease and heartbeat logic per active worker. Do not let the parent expire just because preparation exited. The scheduler should reconcile the active execution and individual leases.
- [ ] Claim each chunk atomically. Accept completion only from its current unexpired owner. A duplicate task must not overwrite a successful result.
- [ ] Advance to finalization with one conditional database update after every required output is committed. Guard publication with the current run ID.

## 4. Wire the existing Lambdas and Cloud Run Jobs

Use one Artifact Registry image digest and three Terraform job definitions. Treat resource sizes as initial test settings.

| Mode | Tasks | Initial resources per task | Starting retry limit |
|---|---:|---|---:|
| Prepare | 1 | 2 vCPU, 8 GiB | 1 |
| Transcode | Actual chunk count | See benchmark matrix | 1 |
| Finalize | 1 | 1 vCPU, 2 GiB | 2 |

- [ ] Keep all stages in the bucket's region. Set timeouts above the slowest observed task with headroom. Check CPU, memory, database connection limits and remaining monthly budget before scaling.
- [ ] Have the upload dispatcher launch preparation for the specific job ID. Pass only IDs and manifest references between stages.
- [ ] After preparation commits, invoke the existing dispatcher immediately. Launch one transcode execution with task count equal to the pending assignment list length.
- [ ] After the final required output commits, trigger finalization immediately through the same dispatcher. Measure dispatch latency. Avoid waiting for a scheduled tick on the normal path.
- [ ] Keep the scheduled Lambda as recovery. Check existing ready stages, lost dispatches and expired leases even when no new records changed. Reconcile uncertain launches before retrying.
- [ ] Let Cloud Run retry individual failures first. After an execution ends, create a new assignment list containing only unfinished chunks. Cap total attempts across executions and stop on permanent errors.

## 5. Prove failure recovery on a small input

- [ ] Kill one task during encoding. Verify that completed chunks survive and only unfinished work is retried.
- [ ] Fail after upload but before the database commit. Confirm orphaned objects cannot become published output.
- [ ] Simulate an expired lease and a late completion. Confirm the stale worker cannot replace the winning output.
- [ ] Deliver the same dispatch twice and simulate a missed stage notification. Verify recovery without duplicate publication.
- [ ] Fail finalization once. Retry it using existing segments without rerunning FFmpeg.
- [ ] Remove one segment from a test output. Confirm publication is blocked and the affected chunk can be regenerated.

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
- [ ] Enable distributed mode for one test upload. Roll back by disabling the feature flag and retaining the previous master playlist if validation fails.
- [ ] Clean up only unreferenced intermediate files after publication and the recovery window. Never delete segments referenced by the published playlists.

**Decision record**

- Winning configuration and image digest —
- Time from upload completion to playable HLS —
- Execution elapsed time and speedup —
- Total CPU, memory, storage operations and estimated spend —
- Slowest remaining step and next experiment —
