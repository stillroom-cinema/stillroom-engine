#### To create dispatcher lambda by zipping the code use this command

```bash
(eval "$(terraform -chdir=infra output -raw lambda_wif_cred_config_command)" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -tags lambda.norpc -o build/bootstrap ./cmd/dispatcher && zip -j build/dispatcher.zip build/bootstrap build/gcp-wif-config.json && unzip -l build/dispatcher.zip)
```

---

#### Build & zip `cmd/recoverer`

**Production (`arm64` + WIF config):**

```bash
(eval "$(terraform -chdir=infra output -raw lambda_wif_cred_config_command)" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -tags lambda.norpc -o build/bootstrap ./cmd/recoverer && zip -j build/recoverer.zip build/bootstrap build/gcp-wif-config.json && unzip -l build/recoverer.zip)
```

**Local Floci (`arm64` on Apple Silicon, or `amd64` on x86):**

```bash
mkdir -p build
CGO_ENABLED=0 GOOS=linux GOARCH=$(uname -m | sed 's/x86_64/amd64/;s/arm64/arm64/') \
  go build -ldflags="-s -w" -tags lambda.norpc -o build/bootstrap ./cmd/recoverer
zip -j build/recoverer.zip build/bootstrap
```

---

#### Local: Deploy `video-worker-recoverer` & EventBridge Scheduler in Floci (`http://localhost:4566`)

1. **Create the Lambda in Floci** (note: `DB_URL` and `GCP_ENDPOINT` use Docker Compose service names like `database` and `floci-gcp` since Floci runs the Lambda inside Docker):

```bash
aws --endpoint-url=http://localhost:4566 lambda create-function \
  --function-name video-worker-recoverer \
  --runtime provided.al2023 \
  --handler bootstrap \
  --role arn:aws:iam::000000000000:role/lambda-role \
  --zip-file fileb://build/recoverer.zip \
  --timeout 15 \
  --environment "Variables={ENV=development,DB_URL=postgres://postgres:1234@database:5432/default?sslmode=disable,GCP_ENDPOINT=http://floci-gcp:4588,GCP_PROJECT_ID=floci-local,GCP_REGION=asia-south1,GCP_JOB_NAME=video-worker,BATCH_SIZE=20,MAX_DISPATCHES=2}"
```

2. **Update code after edits to `cmd/recoverer`:**

```bash
aws --endpoint-url=http://localhost:4566 lambda update-function-code \
  --function-name video-worker-recoverer \
  --zip-file fileb://build/recoverer.zip
```

3. **Test invoke manually (without waiting for the scheduler):**

```bash
aws --endpoint-url=http://localhost:4566 lambda invoke \
  --function-name video-worker-recoverer \
  --payload '{}' \
  --cli-binary-format raw-in-base64-out \
  /tmp/recoverer-out.json && cat /tmp/recoverer-out.json
```

4. **Create the EventBridge Scheduler in Floci (every 1 minute):**

```bash
aws --endpoint-url=http://localhost:4566 scheduler create-schedule \
  --name video-worker-recoverer-schedule \
  --schedule-expression "rate(1 minute)" \
  --flexible-time-window '{"Mode":"OFF"}' \
  --target '{"Arn":"arn:aws:lambda:us-east-1:000000000000:function:video-worker-recoverer","RoleArn":"arn:aws:iam::000000000000:role/scheduler-role","Input":"{}"}'
```

5. **Inspect or delete the local schedule:**

Inspect

```bash
aws --endpoint-url=http://localhost:4566 scheduler get-schedule --name video-worker-recoverer-schedule
```

Delete

```bash
aws --endpoint-url=http://localhost:4566 scheduler delete-schedule --name video-worker-recoverer-schedule
```

6. **Check CloudWatch Logs in Floci:**

```bash
# List log groups
aws --endpoint-url=http://localhost:4566 logs describe-log-groups

# Fetch recent logs for the recoverer Lambda
aws --endpoint-url=http://localhost:4566 logs filter-log-events \
  --log-group-name /aws/lambda/video-worker-recoverer \
  --limit 20

# Fetch logs from the last 5 minutes (macOS/zsh)
aws --endpoint-url=http://localhost:4566 logs filter-log-events \
  --log-group-name /aws/lambda/video-worker-recoverer \
  --start-time $(($(date +%s)*1000 - 300000)) \
  --limit 20
```

---

#### Production (AWS): Deploy `video-worker-recoverer` & EventBridge Scheduler

1. **Create the Lambda (reuse the dispatcher IAM role so existing GCP WIF in `infra/lambda.tf` works, or add the new role to `infra/lambda.tf`):**

```bash
aws lambda create-function \
  --region ap-south-1 \
  --function-name video-worker-recoverer \
  --runtime provided.al2023 \
  --architectures arm64 \
  --handler bootstrap \
  --role arn:aws:iam::<AWS_ACCOUNT_ID>:role/<LAMBDA_ROLE_NAME> \
  --zip-file fileb://build/recoverer.zip \
  --timeout 15 \
  --environment "Variables={ENV=production,DB_URL=<PROD_DB_URL>,GCP_PROJECT_ID=video-worker-prod-517319,GCP_REGION=us-central1,GCP_JOB_NAME=video-worker,BATCH_SIZE=20,MAX_DISPATCHES=2,GOOGLE_APPLICATION_CREDENTIALS=/var/task/gcp-wif-config.json}"
```

2. **Cap concurrency to 1 (prevents overlapping scheduled ticks from double-dispatching):**

```bash
aws lambda put-function-concurrency \
  --region ap-south-1 \
  --function-name video-worker-recoverer \
  --reserved-concurrent-executions 1
```

3. **Update code after future edits:**

```bash
aws lambda update-function-code \
  --region ap-south-1 \
  --function-name video-worker-recoverer \
  --zip-file fileb://build/recoverer.zip
```

4. **Create the EventBridge Scheduler (requires an IAM role with `lambda:InvokeFunction` on `video-worker-recoverer` and trust policy for `scheduler.amazonaws.com`):**

```bash
aws scheduler create-schedule \
  --region ap-south-1 \
  --name video-worker-recoverer-schedule \
  --schedule-expression "rate(2 minutes)" \
  --flexible-time-window '{"Mode":"OFF"}' \
  --target '{"Arn":"arn:aws:lambda:ap-south-1:<AWS_ACCOUNT_ID>:function:video-worker-recoverer","RoleArn":"arn:aws:iam::<AWS_ACCOUNT_ID>:role/<SCHEDULER_ROLE_NAME>","Input":"{}"}'
```

5. **Tail CloudWatch Logs in AWS:**

```bash
aws logs tail /aws/lambda/video-worker-recoverer --region ap-south-1 --follow
```
