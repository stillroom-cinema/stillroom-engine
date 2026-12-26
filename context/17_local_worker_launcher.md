# Step 17 — Local worker launcher

> Status — Historical. The launcher was implemented as a local bridge and later removed in [Step 20](20_cloud_run_dispatcher_migration.md).

## Why a launcher existed

Once workers stopped continuously polling SQS, the project needed a way to start their Docker containers on demand. A local HTTP launcher allowed an emulated Lambda to start a worker without embedding Docker-specific logic in the API.

## Original lifecycle

1. The API persisted a PostgreSQL job and sent a wake request.
2. The dispatcher translated the wake into an HTTP request to the launcher.
3. The launcher started a one-shot Docker worker with the required database, storage and cache configuration.
4. The worker claimed eligible work, processed it and exited. PostgreSQL leases and execution tokens protected ownership.
5. If the launch failed, durable queue state made later redispatch possible.

The launcher was intended to be a thin compute adapter. FFmpeg and queue ownership remained inside the worker. This made it possible to replace the local launch mechanism without redesigning the API.

## Where this fits in the project

The historical binaries and Makefile launcher targets have been removed. The current compute adapter is [internal/dispatcher/cloudrun.go](../internal/dispatcher/cloudrun.go), called by the dispatcher and recoverer. For local development, read [scripts/setup-local.sh](../scripts/setup-local.sh).

Continue with [Step 18](18_floci_lambda_dispatcher_and_recovery.md). The [original launcher implementation guide](history/17_local_worker_launcher.md) and [historical local runbook](18a_local_lambda_launcher_runbook.md) retain the old design and setup details.
