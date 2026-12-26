# Stillroom Engine — development history and project context

Start here when joining the project or resuming work. The numbered chapters follow the order in which the system was developed. Each chapter explains the architecture at that point in time, and later chapters describe its evolution. The lettered chapters are companion notes. The [history/](history/) folder preserves detailed earlier plans for the SQS-to-Lambda transition.

## Current architecture (December 26, 2026)

The Go API manages users, sessions, catalog metadata, uploads and playback. PostgreSQL stores catalog data, watch progress, jobs and their tasks. Redis caches catalog responses. Clients upload video directly to object storage and retrieve HLS playlists and segments through the CDN. FFmpeg runs inside one-shot Cloud Run workers.

- **Local development** uses FloCI to emulate AWS Lambda and Cloud Run Jobs, with local dependencies configured by [scripts/setup-local.sh](../scripts/setup-local.sh) and the `make setup-local` target.
- **Production design** uses AWS Lambda for dispatch and scheduled recovery, Google Cloud Run Jobs for computation, GCS for media storage, and a Cloudflare Worker for CDN access. Terraform in [infra/](../infra/) and GitHub Actions in [.github/workflows/](../.github/workflows/) define the infrastructure and deployment automation.
- **Processing** uses a parent job and task rows. PREPARE probes and splits the source, extracts audio and creates the manifest. TRANSCODE encodes chunks independently. FINALIZE validates the committed attempts, stitches playlists and commits the published stream. Audio and encoded segments are uploaded directly to attempt-specific HLS prefixes.

```mermaid
flowchart TD
    Client --> API[Go API]
    API --> DB[(PostgreSQL)]
    API --> Redis[(Redis)]
    Client -->|Direct upload| Storage[(Object storage)]
    API --> Lambda[Dispatcher Lambda]
    Lambda --> CloudRun[Cloud Run Jobs]
    Schedule[Scheduled trigger] --> Recoverer[Recoverer Lambda]
    Recoverer --> DB
    Recoverer --> CloudRun
    CloudRun --> Prepare[PREPARE task]
    CloudRun --> Transcode[TRANSCODE tasks]
    CloudRun --> Finalize[FINALIZE task]
    Prepare --> Storage
    Transcode --> Storage
    Finalize --> Storage
    Finalize --> DB
    Finalize --> Redis
    Storage --> CDN[CDN]
    CDN --> Client
```

The diagram shows responsibilities, with task groups launched according to the current job stage. It describes the repository design. The actual deployed versions and live cloud configuration have not been checked for this documentation update.

## Development sequence

### 1. Application foundations and video streaming

| Step | Chapter | What we developed |
| --- | --- | --- |
| 00 | [Architecture](00_architecture.md) | Go HTTP, service, repository and database layers. |
| 01 | [Authentication and profile](01_auth_middleware_and_profile.md) | JWT middleware and protected profile route. |
| 02 | [Catalog schema](02_video_catalog_schema.md) | Videos, genres and relational constraints. |
| 03 | [Catalog APIs](03_video_catalog_apis.md) | Catalog reads, writes and pagination design. |
| 04 | [Video uploads](04_video_upload_architecture.md) | Direct object uploads using presigned URLs. |
| 05 | [Media processing pipeline](05_media_processing_pipeline.md) | Original SQS worker and FFmpeg HLS pipeline. |
| 06 | [Playback and streaming](06_playback_and_streaming_api.md) | Stream metadata and player integration. |
| 07 | [Watch progress](07_playback_tracking_and_resume.md) | Resume playback and progress persistence. |
| 08 | [Redis caching](08_redis_caching_and_catalog.md) | Cache-aside reads and invalidation. |
| 09 | [CDN and edge caching](09_cdn_and_edge_caching.md) | Original CloudFront design and HLS edge delivery. |
| 10 | [Containerization and AWS deployment design](10_production_containerization_and_aws_deployment.md) | Docker images and early production topology. |
| 11 | [Observability](11_observability_metrics_and_tracing.md) | Structured logs and metrics/tracing design. |
| 12 | [Multipart uploads](12_multipart_upload_architecture.md) | Resilient large-file uploads. |
| 13 | [TV series and seasons](13_tv_series_and_seasons.md) | Series, seasons and episodes. |

### 2. Durable queue and launch architecture

| Step | Chapter | What we developed |
| --- | --- | --- |
| 14 | [PostgreSQL job queue](14_postgres_job_queue_schema_and_repository.md) | Durable jobs and original claim/lease design. |
| 14a | [Deferred queue hardening](14a_job_queue_deferred_hardening.md) | Historical checklist. Reassess against task-level ownership in Step 23. |
| 15 | [One-shot worker](15_oneshot_worker_and_safe_output.md) | Worker lifecycle, attempt isolation and safe publication. |
| 16 | [Durable API dispatch](16_api_durable_job_creation_and_dispatcher.md) | Persist before requesting worker execution. |
| 17 | [Local launcher](17_local_worker_launcher.md) | Historical Lambda-to-Docker launch bridge. |
| 18 | [Lambda dispatch and recovery design](18_floci_lambda_dispatcher_and_recovery.md) | Immediate launch and periodic recovery responsibilities. |
| 18a | [Local launcher runbook](18a_local_lambda_launcher_runbook.md) | Historical setup for the retired launcher. |
| 19 | [SQS retirement](19_e2e_testing_observability_and_sqs_cutover.md) | Verification criteria for the database-backed queue. |

### 3. Cloud execution, infrastructure and distributed processing

| Step | Chapter | What we developed |
| --- | --- | --- |
| 20 | [Cloud Run dispatcher migration](20_cloud_run_dispatcher_migration.md) | Replace launcher with Cloud Run Jobs; preserve Lambda invocation. |
| 21 | [Production Cloud Run deployment](21_prod_cloud_run_deployment_runbook.md) | Original deployment runbook, including workload identity federation. |
| 22 | [Terraform, GCS and recovery](22_gcs_terraform_and_hardening_roadmap.md) | Infrastructure as code, GCS migration, Cloudflare delivery, and job-level recovery. |
| 23 | [Distributed transcoding](23_distributed_transcoding.md) | Parent jobs, task leases, PREPARE/TRANSCODE/FINALIZE and benchmark plan. |
| 24 | [Sessions and refresh tokens](24_sessions_and_refresh_tokens.md) | Refresh token rotation, session persistence and client changes. |
| 25 | [Direct HLS uploads and FINALIZE hardening](25_direct_hls_uploads_and_finalize_hardening.md) | Eliminate bulk segment copying in FINALIZE and improve PREPARE timing. |

### 4. Latest implemented feature

| Step | Chapter | Status |
| --- | --- | --- |
| 26 | [First administrator and RBAC](26_first_admin_creation_and_rbac.md) | Implemented (Dec 26, 2026). Pending end-to-end verification and production bootstrap run. |

## Where to start by task

- **Learning the project:** Read Steps 00–26 in sequence. Treat historical commands and configuration as belonging to the documented stage.
- **Working on processing:** Read Steps 14–16 for the original reliability model, then Steps 23 and 25 for the current model.
- **Working on local setup or deployment:** Read Steps 20–23 and 25, then inspect the current Makefile, setup script, Terraform, GitHub workflows and [operator notes](../notes/).
- **Working on authentication:** Read Steps 01, 24 and 26.
- **Resuming the latest work:** Step 26 is implemented in code and awaits local/staging verification and first production bootstrap. Step 25 retains outstanding media verification and performance work, while Step 23 retains distributed failure-recovery and benchmark targets.

## Source map

| Area | Source of truth |
| --- | --- |
| Application wiring | [cmd/api/main.go](../cmd/api/main.go) |
| HTTP endpoints and authorization | [internal/handlers/](../internal/handlers/), [internal/middleware/](../internal/middleware/) |
| Business rules and sessions | [internal/service/](../internal/service/) |
| SQL and domain models | [migrations/](../migrations/), [internal/repository/](../internal/repository/), [internal/types/](../internal/types/) |
| Object storage and CDN | [internal/storage/](../internal/storage/), [deploy/cdn-worker/](../deploy/cdn-worker/) |
| Dispatcher and recoverer | [cmd/dispatcher/](../cmd/dispatcher/), [cmd/recoverer/](../cmd/recoverer/), [internal/dispatcher/](../internal/dispatcher/) |
| Processing stages | [cmd/worker/](../cmd/worker/), [internal/worker/](../internal/worker/), [internal/media/](../internal/media/) |
| Deployment and local setup | [infra/](../infra/), [.github/workflows/](../.github/workflows/), [scripts/setup-local.sh](../scripts/setup-local.sh), [Makefile](../Makefile) |

## Maintaining this folder

- Give new development chapters the next two-digit number and add them to this index.
- Use lettered suffixes for a companion runbook or checklist tied to an existing chapter.
- Label planned, implemented, historical and superseded material explicitly. Link to the successor when a design changes.
- Keep original benchmark results, design decisions and failure-mode checklists. Record later verification separately from implementation status.
- Prefer repository-relative links and inspect the current source before following old file paths, commands or deployment settings.
- Follow [AGENTS.md](../AGENTS.md) for the teaching-first collaboration workflow.
