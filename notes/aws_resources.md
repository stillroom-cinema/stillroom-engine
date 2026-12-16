# AWS Resources Inventory (Manual / Outside Terraform)

> [!NOTE]
> `infra/` Terraform only manages **GCP** resources (`video-worker-prod-517319`). All AWS resources below live in **`ap-south-1` (Account `637423526843`)** and are managed via AWS Console / CLI.

---

## Active AWS Resources

### 1. AWS Lambda
- **`video-worker-dispatcher`** (`provided.al2023`, `arm64`)
  - Invoked by `cmd/api` (`internal/dispatcher/lambda`) when a video upload completes.
  - Authenticates to GCP via Workload Identity Federation (`build/gcp-wif-config.json` → `aws-oidc-pool`) and triggers the `video-worker` Cloud Run Job in `us-central1`.
- **`video-worker-recoverer`** (`provided.al2023`, `arm64`)
  - Scheduled janitor that connects to prod Postgres, runs `RecoverExpiredJobs` + `CountEligibleJobs`, and triggers `video-worker` in bounded batches (`MAX_DISPATCHES=2`).

### 2. Amazon EventBridge Scheduler
- **`video-worker-recoverer-schedule`** (Schedule group: `default`)
  - Recurring `rate(10 minutes)` schedule (`Flexible time window: Off`, `Retry policy: None`).
  - Invokes `video-worker-recoverer` with `{}`.

### 3. AWS IAM
- **`video-worker-dispatcher-role-3788f87g`** (Lambda execution role, shared by both Lambdas)
  - Trusted by `lambda.amazonaws.com`.
  - Allowed by `infra/lambda.tf` (`aws-oidc-pool` / `aws-provider`) to impersonate the GCP `lambda` Service Account (`roles/run.invoker` on `video-worker`).
  - Policy `AWSLambdaBasicExecutionRole-9e38cd4f-e3f4-41e3-af86-6aa5622c9e0d` grants `logs:CreateLogGroup` and `logs:CreateLogStream` / `logs:PutLogEvents` on both `/aws/lambda/video-worker-dispatcher:*` and `/aws/lambda/video-worker-recoverer:*`.
- **`Amazon_EventBridge_Scheduler_LAMBDA_39bb102e99`** (Scheduler execution role)
  - Auto-created by EventBridge Scheduler (`scheduler.amazonaws.com` trust policy) with `lambda:InvokeFunction` on `video-worker-recoverer`.
- **`cmd/api` IAM User / Keys** (`AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` in `cmd/api` env)
  - Grants `lambda:InvokeFunction` on `video-worker-dispatcher`.

### 4. Amazon CloudWatch Logs
- `/aws/lambda/video-worker-dispatcher`
- `/aws/lambda/video-worker-recoverer`

---

## Deprecated / Retired AWS Resources (Safe to Delete if Any Remain)
- **Amazon S3:** Replaced by GCS bucket `stillroom-files` (`us-central1`).
- **Amazon CloudFront:** Replaced by Cloudflare Worker `stillroom-cdn` (`deploy/cdn-worker/`).
- **Amazon SQS:** Replaced by the Postgres `transcoding_jobs` table + Lambda/Cloud Run Job dispatcher.
