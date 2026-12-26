# Step 19 — End-to-end verification and SQS retirement

> Status — SQS and the legacy polling worker were removed in commit `0fce714`. The original test matrix remains useful as a historical design checklist. Current runtime verification belongs to Steps 23 and 25.

## What the cutover changed

The durable queue became PostgreSQL, Lambda became the wake mechanism, and workers became one-shot processes. SQS no longer supplied job identity or execution ownership. Removing the polling loop and queue configuration simplified the runtime, while retry and lease recovery moved into the database-backed design.

## Acceptance criteria for the transition

| Scenario | Expected behavior |
| --- | --- |
| Successful upload | Create durable work and wake the dispatcher. |
| Duplicate completion / wake | Avoid duplicate work for the same source generation. |
| Dispatcher unavailable | Retain eligible work for a later scheduled dispatch. |
| Worker killed or lease expires | Recover and retry eligible work without publishing stale output. |
| Upload or processing failure | Preserve retry inputs until a successful commit or terminal failure. |
| Successful completion | Commit the published stream URL and invalidate affected caches. |

These are verification targets. Source history establishes removal of SQS, but does not independently establish that every failure-mode test passed.

## How to investigate today

- [cmd/api](../cmd/api) — upload completion and job creation.
- [cmd/dispatcher](../cmd/dispatcher) and [cmd/recoverer](../cmd/recoverer) — launch and scheduled recovery logs.
- [cmd/worker](../cmd/worker) — task claim, lease heartbeat, FFmpeg, failure classification and publication.
- [internal/repository/postgres/task_repo.go](../internal/repository/postgres/task_repo.go) — current task ownership and retry behavior.
- [Step 11](11_observability_metrics_and_tracing.md) — the earlier observability design.

The [original Step 19 test and retirement checklist](history/19_e2e_testing_observability_and_sqs_cutover.md) preserves the detailed cutover and rollback proposal. Continue to [Step 20](20_cloud_run_dispatcher_migration.md) for the replacement of the launcher.
