# Step 17: Local Worker Launcher (`cmd/launcher`)

> Historical original plan. Read the [updated chapter](../17_local_worker_launcher.md) for its development summary and current implementation references. Commands and unchecked items reflect the earlier architecture.

## 1. Overview & Objective

Neither **FloCI Lambda** (in local dev) nor **AWS Lambda** (in cloud) can directly `fork`/`exec` a Go worker process on your local machine. To bridge **FloCI Lambda** in local dev (and optionally a self-hosted local/VM worker in hybrid mode) to the one-shot worker binary (`cmd/worker`), we introduce a small, always-running Go HTTP service: **`cmd/launcher`**.

> [!NOTE]
> **Local Dev vs. Actual AWS Production**:
> - **Local (`ENV=development`)**: `cmd/launcher` acts as the local stand-in for AWS container launch compute, receiving HTTP requests from FloCI Lambda and spawning `./build/worker`.
> - **Actual AWS (`ENV=prod`)**: When you move compute to AWS, `cmd/dispatcher` can swap its HTTP launcher adapter for **AWS ECS `RunTask` (Fargate)** or **AWS Batch `SubmitJob`** running [`Dockerfile.worker`](../../Dockerfile.worker), retiring `cmd/launcher` entirely without touching `cmd/worker` or PostgreSQL.

The launcher is **not** the transcoder. Its sole job is to accept authenticated wake-up requests, enforce a local concurrency limit (starting at **1** worker slot), spawn the fixed one-shot worker binary via `os/exec`, reap finished child processes, and exit cleanly on shutdown.

### Objectives

- [ ] Create `cmd/launcher/main.go` (and supporting internal package if needed, e.g. `internal/launcher/`).
- [ ] Expose `POST /internal/workers/launch` and `GET /healthz`.
- [ ] Authenticate requests using a shared bearer token (`LAUNCHER_AUTH_TOKEN`).
- [ ] Enforce a concurrency limit of `LAUNCHER_MAX_CONCURRENCY=1` using a semaphore/mutex covering the **entire child lifetime**.
- [ ] Spawn a fixed worker binary (`LAUNCHER_WORKER_BIN`, e.g. `./build/worker`) using `exec.CommandContext(launcherCtx, ...)` — never accept caller-supplied commands, args, or env vars.
- [ ] Reap children with `cmd.Wait()`, release the concurrency slot, and log exit codes.
- [ ] Add `build-launcher`, `run-launcher`, and `start-launcher` targets to [`Makefile`](../../Makefile).

---

## 2. Request & Response Contract

### Endpoint

```text
POST /internal/workers/launch
Authorization: Bearer <LAUNCHER_AUTH_TOKEN>
Content-Type: application/json

{"dispatch_id": "<uuid>"}
```

### Status Codes

| HTTP Status | Meaning | Dispatcher Action |
| :---: | :--- | :--- |
| `202 Accepted` | Worker process started (`os/exec` `Start()` succeeded) | Success (no-op) |
| `200 OK` | `dispatch_id` already accepted recently (deduplicated) | Success (no-op) |
| `429 Too Many Requests` | All local worker slots are busy (`max_concurrency` reached) | Deliberate no-op (periodic recovery handles remaining `PENDING` jobs) |
| `401 Unauthorized` / `403 Forbidden` | Missing or invalid bearer token | Configuration/auth error |
| `500 Internal Server Error` | Worker binary missing or failed to start | Transient launch failure (Lambda may retry) |

---

## 3. Process Lifecycle & Concurrency Rules

- [ ] **Slot acquisition before `Start()`**:
  - Acquire semaphore/mutex **non-blockingly** (`select { case sem <- struct{}{}: ... default: return 429 }`).
  - If `cmd.Start()` fails, immediately release the slot (`<-sem`) and return `500`.
- [ ] **Decoupled from HTTP request context**:
  - Do **not** pass `r.Context()` to `exec.CommandContext`. If the HTTP client (FloCI Lambda) disconnects or times out after receiving `202`, the worker must keep running!
  - Use the launcher's root `launcherCtx` (cancelled only on `SIGINT`/`SIGTERM`).
- [ ] **Async reaping goroutine**:
  - After `cmd.Start()` succeeds, launch a goroutine that calls `err := cmd.Wait()`, logs `dispatch_id`, `pid`, duration, and exit code, and releases `<-sem` in a `defer`.
- [ ] **Dispatch ID deduplication**:
  - Keep a small bounded in-memory map/TTL cache (e.g. last 5 minutes) of recently accepted `dispatch_id`s protected by a `sync.Mutex`.
  - Return `200 OK` if the same `dispatch_id` arrives again (e.g., from a Lambda retry). Even if the launcher restarts and loses this map, PostgreSQL `FOR UPDATE SKIP LOCKED` remains the correctness boundary.
- [ ] **Graceful shutdown**:
  - On `SIGINT`/`SIGTERM`, stop accepting new HTTP requests (`srv.Shutdown`), cancel `launcherCtx` (sending `SIGTERM` to active worker children), and wait up to a grace period (e.g. 15s) for active `cmd.Wait()` goroutines to finish before exiting.

---

## 4. Configuration & Environment Variables

Add to `.env` / `.env.example` (and `internal/config/config.go` or launcher-specific config):

- [ ] `LAUNCHER_PORT` (default `8090`)
- [ ] `LAUNCHER_AUTH_TOKEN` (local dev secret, never committed to git)
- [ ] `LAUNCHER_WORKER_BIN` (default `./build/worker`)
- [ ] `LAUNCHER_MAX_CONCURRENCY` (default `1`)

> [!IMPORTANT]
> **Docker / FloCI Networking Note**: When `cmd/launcher` runs on your macOS host at `localhost:8090` and FloCI Lambda runs inside a Docker container (via `/var/run/docker.sock`), FloCI Lambda must call `http://host.docker.internal:8090/internal/workers/launch`, **not** `http://localhost:8090`. Bind the launcher to `0.0.0.0:8090` (or `:8090`) in local dev so Docker containers can reach it.

---

## 5. Verification & Acceptance Checklist

- [ ] Build both binaries: `make build-worker && make build-launcher`.
- [ ] Start launcher: `./build/launcher` (listening on `:8090`).
- [ ] **Auth check**: `curl -i -X POST http://localhost:8090/internal/workers/launch -d '{"dispatch_id":"test-1"}'` without token → returns `401`.
- [ ] **Single launch**: `curl -i -X POST http://localhost:8090/internal/workers/launch -H "Authorization: Bearer $LAUNCHER_AUTH_TOKEN" -H "Content-Type: application/json" -d '{"dispatch_id":"test-1"}'` → returns `202` immediately; worker claims 1 job (or exits `0` if queue empty).
- [ ] **Duplicate dispatch ID**: Repeat same `dispatch_id: "test-1"` → returns `200 OK` without spawning a second worker.
- [ ] **Capacity limit**: While a worker is busy transcoding, send a new `dispatch_id: "test-2"` → returns `429 Too Many Requests`. Once the first worker exits, `test-3` returns `202`.
- [ ] **Graceful shutdown**: Send `SIGTERM` to launcher while worker is running → worker receives `SIGTERM`, cleans up temp files, and launcher exits cleanly.
