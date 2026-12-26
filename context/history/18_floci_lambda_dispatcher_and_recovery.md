# Step 18: Lambda Dispatcher (FloCI Dev + AWS Prod) & Periodic Recovery

> Historical original plan. Read the [updated chapter](../18_floci_lambda_dispatcher_and_recovery.md) for its development summary and current implementation references. Commands and unchecked items reflect the earlier architecture.

## 1. Overview & Objective

With the one-shot worker (Step 15), durable API job creation (Step 16), and local worker launcher (Step 17) working independently, this step implements the **Lambda dispatcher (`cmd/dispatcher`)** and **periodic recovery scheduler (`cmd/recovery`)**.

It is designed so **FloCI Lambda** emulates AWS Lambda cleanly in local development (`ENV=development`), and the exact same code switches to **actual AWS Lambda** in production (`ENV=prod`) without changing the PostgreSQL claim contract.

```mermaid
flowchart LR
    API[Go API<br/>cmd/api] -->|Async Invoke Event| L[Lambda<br/>Dev: FloCI localhost:4566<br/>Prod: AWS Lambda]
    REC[Recovery Scheduler<br/>Dev: cmd/recovery 60s<br/>Prod: EventBridge / Sidecar] -->|Find expired leases & due jobs| DB[(PostgreSQL<br/>Dev: Docker / Prod: Neon or RDS)]
    REC -->|Async Invoke Event| L
    L -->|Dev/Hybrid: POST /internal/workers/launch| LA[Local Launcher<br/>cmd/launcher]
    LA -->|os/exec| W1[One-Shot Worker<br/>cmd/worker]
    L -.->|Prod Pure AWS: ECS RunTask / Batch| W2[One-Shot Worker<br/>Dockerfile.worker]
    W1 -->|Claim, Heartbeat, Complete| DB
    W2 -->|Claim, Heartbeat, Complete| DB
```

### Objectives

- [ ] Add `github.com/aws/aws-lambda-go` and `github.com/aws/aws-sdk-go-v2/service/lambda` to [`go.mod`](../../go.mod).
- [ ] Create `cmd/dispatcher/main.go` — the Go Lambda function (`provided.al2023` custom runtime) behind a `DispatchTarget` interface (`HTTPLauncherTarget` for FloCI/local now; `ECSRunTaskTarget` for pure AWS later).
- [ ] Implement `LambdaDispatcher` (`internal/dispatcher/lambda.go`) in the Go API using AWS SDK Go v2 `lambda.Client.Invoke` with `InvocationType: types.InvocationTypeEvent`:
  - `ENV=development`/`dev` → `BaseEndpoint = http://localhost:4566` (FloCI Lambda).
  - `ENV=prod` → standard AWS Lambda regional endpoint (e.g. `ap-south-1`).
- [ ] Package and deploy `cmd/dispatcher` to **FloCI Lambda** locally with `LAUNCHER_URL=http://host.docker.internal:8090/internal/workers/launch` (and document real AWS Lambda deployment commands).
- [ ] Create `cmd/recovery/main.go` — a lightweight recovery process that runs every 60 seconds to recover expired leases and trigger bounded redispatch when due work exists.

---

## 2. Lambda Function (`cmd/dispatcher/main.go`)

### Lambda Event & `DispatchTarget` Adapter

- [ ] Accept a minimal JSON event:
  ```go
  type WakeEvent struct {
      DispatchID string `json:"dispatch_id"`
  }
  ```
- [ ] **Never** accept `job_id`, **never** query PostgreSQL, and **never** wait for FFmpeg.
- [ ] Define a small `DispatchTarget` interface inside `cmd/dispatcher` selected by env (e.g. `DISPATCH_TARGET=http|ecs`, defaulting to `http`):
  - **`HTTPLauncherTarget`** (local FloCI & optional TLS-tunnelled launcher): sends an authenticated `POST` to `LAUNCHER_URL` with a `5s` HTTP timeout.
    - `202 Accepted` or `200 OK` → return `nil` (success).
    - `429 Too Many Requests` → log `"launcher busy; deferring to recovery"` and return `nil` (deliberate no-op).
    - `401` / `403` → log auth failure and return non-retryable error.
    - `5xx` or network timeout → return error so Lambda async retry retries dispatch.
  - **`ECSRunTaskTarget`** (future pure-AWS production upgrade — do not implement until moving worker compute to AWS ECS Fargate/Batch): calls AWS ECS `RunTask` on your `Dockerfile.worker` task definition and exits immediately without waiting for task completion.

### Building & Deploying to FloCI Lambda (Local Dev)

FloCI (`floci/floci:latest` in [`docker-compose.yml`](../../docker-compose.yml)) mounts `/var/run/docker.sock` and executes `provided.al2023` Lambda containers locally.

- [ ] Add `build-dispatcher` and `deploy-floci-lambda` targets to [`Makefile`](../../Makefile):
  - Build static binary named `bootstrap` matching your Docker host architecture (`GOARCH=arm64` on Apple Silicon, `GOARCH=amd64` on x86_64):
    ```bash
    CGO_ENABLED=0 GOOS=linux GOARCH=$(shell uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/') \
      go build -tags lambda.norpc -o build/bootstrap ./cmd/dispatcher
    cd build && zip -j dispatcher.zip bootstrap
    ```
- [ ] Create/update the function in **FloCI** on port `4566`:
  ```bash
  aws --endpoint-url=http://localhost:4566 lambda create-function \
    --function-name video-worker-dispatcher \
    --runtime provided.al2023 \
    --handler bootstrap \
    --role arn:aws:iam::000000000000:role/lambda-role \
    --zip-file fileb://build/dispatcher.zip \
    --timeout 15 \
    --environment "Variables={DISPATCH_TARGET=http,LAUNCHER_URL=http://host.docker.internal:8090/internal/workers/launch,LAUNCHER_AUTH_TOKEN=$LAUNCHER_AUTH_TOKEN}"
  ```
- [ ] Configure async retry behavior on FloCI (`put-function-event-invoke-config` with `--maximum-retry-attempts 2 --maximum-event-age-in-seconds 120`, verifying FloCI support).

### Deploying to Actual AWS Lambda (Production)

When deploying to actual AWS (`ENV=prod`, matching `AWS_DEFAULT_REGION=ap-south-1` in [`.env.docker`](../../.env.docker)):

- [ ] Build `dispatcher.zip` for the chosen Lambda architecture (`arm64` Graviton2 recommended for lower cost, or `amd64`).
- [ ] Create/update the real AWS Lambda function (no `--endpoint-url`):
  ```bash
  aws lambda create-function \
    --region ap-south-1 \
    --function-name video-worker-dispatcher \
    --runtime provided.al2023 \
    --architectures arm64 \
    --handler bootstrap \
    --role arn:aws:iam::<ACCOUNT_ID>:role/<LAMBDA_EXEC_ROLE> \
    --zip-file fileb://build/dispatcher.zip \
    --timeout 15
  ```
- [ ] Configure async invoke retries & dead-letter/failure destination (`aws lambda put-function-event-invoke-config --maximum-retry-attempts 2 --maximum-event-age-in-seconds 120`).
- [ ] Restrict the Go API's IAM policy to `lambda:InvokeFunction` on only the `video-worker-dispatcher` ARN.
- [ ] Set `LAUNCHER_URL` to your authenticated TLS tunnel endpoint (if hybrid) or switch `DISPATCH_TARGET=ecs` with `ecs:RunTask` + `iam:PassRole` permissions when running workers on AWS ECS Fargate.

---

## 3. API `LambdaDispatcher` (`internal/dispatcher/lambda.go`)

- [ ] Mirror the exact `ENV` switching pattern used in `internal/queue/sqs/sqs.go`:
  ```go
  sdkConfig, err := config.LoadDefaultConfig(ctx,
      config.WithRegion(awsCfg.DefaultRegion),
      config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
          awsCfg.AccessKey,
          awsCfg.SecretKey,
          "",
      )),
  )
  client := lambda.NewFromConfig(sdkConfig, func(o *lambda.Options) {
      if env == "development" || env == "dev" {
          o.BaseEndpoint = aws.String(lambdaEndpoint) // http://localhost:4566 for FloCI
      }
  })
  ```
  - Note: In `ENV=prod` on AWS ECS/EC2, prefer standard IAM task/instance roles when static keys are unset.
- [ ] Add config fields in [`internal/config/config.go`](../../internal/config/config.go):
  - `LAMBDA_FUNCTION_NAME` (e.g. `video-worker-dispatcher`)
  - `AWS_LAMBDA_ENDPOINT` (optional; defaults to `http://localhost:4566` when `ENV=development`/`dev`, unused in `ENV=prod`)
  - `JOB_DISPATCH_MODE` (`sqs`, `noop`, `lambda`)
- [ ] Implement `Wake(ctx context.Context, dispatchID string) error`:
  - Marshal `{"dispatch_id": dispatchID}`.
  - Call `client.Invoke` with `InvocationType: types.InvocationTypeEvent` and a short bounded context timeout (e.g. `3s`).
  - Log `dispatch_id` and `StatusCode` (`202`).

---

## 4. Periodic Recovery & Bounded Redispatch (`cmd/recovery/main.go`)

- [ ] **Local dev (`ENV=development`)**: Run `cmd/recovery` locally (`60s` `time.Ticker` + graceful `SIGINT`/`SIGTERM` shutdown) so local Docker Postgres never needs public exposure to FloCI containers.
- [ ] **Actual AWS prod (`ENV=prod`)**: Because your production DB in [`.env.docker`](../../.env.docker) is **Neon PostgreSQL** (TLS endpoint), `cmd/recovery` can either run as a lightweight scheduled AWS Lambda triggered by **Amazon EventBridge Scheduler** (`rate(1 minute)`), or run as a single supervised container/process alongside `cmd/api`. (If you later move DB to private Amazon RDS, place the recovery Lambda inside the VPC or keep `cmd/recovery` inside the ECS private subnet.)
  > [!TIP]
  > **Neon Serverless Compute Note**: Polling Neon every `60s` keeps Neon's compute active 24/7 (preventing auto-suspend after 5 minutes of idle time). Make `RECOVERY_INTERVAL` configurable (e.g. `60s` locally in dev, or `5m`–`15m` in prod if you want Neon to scale to zero during idle periods — or rely on RDS/always-on Postgres in prod).
- [ ] On each tick (single-threaded, no overlapping ticks):
  1. Call `jobRepo.RecoverExpiredJobs(ctx, 50, 30*time.Second)` — transitions expired `PROCESSING` rows to `RETRY_PENDING` or `FAILED` (if `attempt_count >= max_attempts`).
  2. Call `jobRepo.CountEligibleJobs(ctx)` — counts `PENDING` and `RETRY_PENDING` jobs where `next_retry_at <= now()`.
  3. If `count > 0`, generate a new `dispatchID` (UUID) and call `dispatcher.Wake(ctx, dispatchID)` **at most once per tick** (or bounded by configured worker capacity).
- [ ] Emit structured metrics/logs on every tick:
  - `recovered_expired_count`
  - `eligible_jobs_count`
  - `oldest_eligible_age_seconds`
  - `last_successful_tick`
  - `consecutive_dispatch_failures`

---

## 5. Verification & Acceptance Checklist

- [ ] **Direct FloCI Lambda test**:
  ```bash
  aws --endpoint-url=http://localhost:4566 lambda invoke \
    --function-name video-worker-dispatcher \
    --invocation-type Event \
    --payload '{"dispatch_id":"manual-floci-test-1"}' \
    /tmp/lambda-out.json
  ```
  Verify `cmd/launcher` logs receiving `manual-floci-test-1` over `host.docker.internal:8090` and spawns `cmd/worker`.
- [ ] **End-to-end upload**: Upload a video via API `POST /v1/videos/{id}/upload/complete` → API persists `PENDING` job → invokes FloCI Lambda asynchronously → Lambda calls launcher → worker claims job, transcodes, and publishes video.
- [ ] **Offline launcher recovery**: Stop `cmd/launcher`, upload a video (API logs/Lambda fails dispatch, job stays `PENDING`), start `cmd/launcher` + `cmd/recovery` → within 60s, recovery dispatches a worker and the video is published without re-uploading.
- [ ] **Crash recovery**: Kill `cmd/worker` with `kill -9` mid-FFmpeg → after 60s lease expiry, `cmd/recovery` transitions the job to `RETRY_PENDING` and redispatches after backoff.
- [ ] **Delayed retry**: Verify jobs with `next_retry_at > now()` are **not** dispatched early.
