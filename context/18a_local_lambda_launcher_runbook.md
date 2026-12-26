# Step 18a — Local Runbook: Lambda Dispatcher → Launcher → Docker Worker

> Historical runbook for the retired launcher. Current local setup is `make setup-local`, backed by [scripts/setup-local.sh](../scripts/setup-local.sh). See [Step 20](20_cloud_run_dispatcher_migration.md).

Quick reference for building, deploying, and testing the local **Floci Lambda → `cmd/launcher` → `video-engine-worker` container** flow.

---

## 1. Build the Worker Docker Image

Run whenever `cmd/worker` or `internal/` changes:

```bash
docker build -f Dockerfile.worker -t video-engine-worker .
```

Make sure `.env.worker` exists in the repo root and points to the Docker Compose service names (`database:5432`, `redis:6379`, `http://floci:4566`).

---

## 2. Build & Zip `cmd/dispatcher` (`bootstrap`)

```bash
mkdir -p build
CGO_ENABLED=0 GOOS=linux GOARCH=$(uname -m | sed 's/x86_64/amd64/;s/arm64/arm64/') \
  go build -tags lambda.norpc -o build/bootstrap ./cmd/dispatcher
zip -j build/dispatcher.zip build/bootstrap
```

---

## 3. Deploy to Floci Lambda (`http://localhost:4566`)

### First-time create
```bash
aws --endpoint-url=http://localhost:4566 lambda create-function \
  --function-name video-worker-dispatcher \
  --runtime provided.al2023 \
  --handler bootstrap \
  --role arn:aws:iam::000000000000:role/lambda-role \
  --zip-file fileb://build/dispatcher.zip \
  --timeout 15 \
  --environment "Variables={ENV=development,LAUNCH_URL=http://host.docker.internal:8090/internal/workers/launch,LAUNCH_AUTH_TOKEN=dev-launcher-secret}"
```

### Updating code after edits to `cmd/dispatcher`
```bash
aws --endpoint-url=http://localhost:4566 lambda update-function-code \
  --function-name video-worker-dispatcher \
  --zip-file fileb://build/dispatcher.zip
```

---

## 4. Run & Test

1. Start the local launcher (Terminal 1):
   ```bash
   go run ./cmd/launcher
   ```

2. Invoke the Lambda function (Terminal 2, or from the Floci UI):
   ```bash
   aws --endpoint-url=http://localhost:4566 lambda invoke \
     --function-name video-worker-dispatcher \
     --payload '{"dispatch_id":"test-1"}' \
     --cli-binary-format raw-in-base64-out \
     /tmp/lambda-out.json && cat /tmp/lambda-out.json
   ```

### Expected Result
- Lambda returns `null` (no error).
- Launcher terminal logs `202 Accepted` and runs `docker run --rm --network video-engine_default --env-file .env.worker video-engine-worker`.
- Worker container logs `"No jobs to process"` (when the `transcoding_jobs` table has no `PENDING` rows) and exits cleanly.
