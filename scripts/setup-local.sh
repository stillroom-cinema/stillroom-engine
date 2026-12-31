#!/usr/bin/env bash
set -euo pipefail
IFS=$'\n\t'
umask 077

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
ENV_FILE="$REPO_ROOT/.env"
ENV_EXAMPLE_FILE="$REPO_ROOT/.env.example"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

log() {
  printf '[setup-local] %s\n' "$1"
}

fail() {
  printf '[setup-local] ERROR: %s\n' "$1" >&2
  exit 1
}

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || fail "Missing required command: $1"
}

# Read a single KEY=VALUE from a dotenv file without sourcing or executing it.
read_env_var() {
  local file="$1"
  local target_key="$2"
  local line key val
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    [[ -z "$line" || "$line" =~ ^[[:space:]]*# ]] && continue
    [[ "$line" != *=* ]] && continue
    key="${line%%=*}"
    key="$(printf '%s' "$key" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
    [[ "$key" != "$target_key" ]] && continue
    val="${line#*=}"
    val="$(printf '%s' "$val" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
    if [[ ( "$val" == \"*\" && "$val" == *\" ) || ( "$val" == \'*\' && "$val" == *\' ) ]]; then
      val="${val:1:${#val}-2}"
    fi
    printf '%s' "$val"
    return 0
  done <"$file"
  return 1
}

upsert_env_var() {
  local file="$1"
  local key="$2"
  local val="$3"
  local out="$TMP_DIR/env.tmp"
  local found=0
  local line cur_key

  : >"$out"
  if [[ -f "$file" ]]; then
    while IFS= read -r line || [[ -n "$line" ]]; do
      line="${line%$'\r'}"
      if [[ "$line" == *=* && ! "$line" =~ ^[[:space:]]*# ]]; then
        cur_key="${line%%=*}"
        cur_key="$(printf '%s' "$cur_key" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
        if [[ "$cur_key" == "$key" ]]; then
          printf '%s=%s\n' "$key" "$val" >>"$out"
          found=1
          continue
        fi
      fi
      printf '%s\n' "$line" >>"$out"
    done <"$file"
  fi

  if [[ "$found" -eq 0 ]]; then
    printf '%s=%s\n' "$key" "$val" >>"$out"
  fi

  mv "$out" "$file"
  chmod 600 "$file"
}

ensure_local_env() {
  if [[ -f "$ENV_FILE" ]]; then
    log "Using existing .env"
    return 0
  fi

  [[ -f "$ENV_EXAMPLE_FILE" ]] || fail ".env.example not found at $ENV_EXAMPLE_FILE"

  cp "$ENV_EXAMPLE_FILE" "$ENV_FILE"
  chmod 600 "$ENV_FILE"

  local jwt_secret
  jwt_secret="$(openssl rand -hex 32)"

  # Defaults aligned with docker-compose.yml host ports for local development.
  upsert_env_var "$ENV_FILE" "PORT" "8080"
  upsert_env_var "$ENV_FILE" "ENV" "development"
  upsert_env_var "$ENV_FILE" "DB_URL" "postgres://postgres:1234@localhost:5432/default?sslmode=disable"
  upsert_env_var "$ENV_FILE" "JWT_SECRET" "$jwt_secret"
  upsert_env_var "$ENV_FILE" "STORAGE_PROVIDER" "s3"
  upsert_env_var "$ENV_FILE" "AWS_ACCESS_KEY_ID" "test"
  upsert_env_var "$ENV_FILE" "AWS_SECRET_ACCESS_KEY" "test"
  upsert_env_var "$ENV_FILE" "AWS_DEFAULT_REGION" "us-east-1"
  upsert_env_var "$ENV_FILE" "AWS_BUCKET" "videos"
  upsert_env_var "$ENV_FILE" "AWS_CDN_BASE_URL" "http://localhost:4566/videos"
  upsert_env_var "$ENV_FILE" "AWS_S3_ACCESS_KEY_ID" "test"
  upsert_env_var "$ENV_FILE" "AWS_S3_SECRET_ACCESS_KEY" "test"
  upsert_env_var "$ENV_FILE" "AWS_S3_ENDPOINT" "http://localhost:4566"
  upsert_env_var "$ENV_FILE" "REDIS_URL" "redis://localhost:6379/0"
  upsert_env_var "$ENV_FILE" "LAMBDA_FUNCTION_NAME" "video-worker-dispatcher"

  log "Created .env from .env.example with local docker-compose defaults"
}

wait_for_services() {
  local floci_endpoint="$1"
  local gcp_endpoint="$2"
  local i

  log "Waiting for Postgres, Floci, and Floci-GCP..."
  for i in $(seq 1 45); do
    if docker compose -f "$REPO_ROOT/docker-compose.yml" \
      exec -T database pg_isready -h 127.0.0.1 -p 5432 -U postgres -d default >/dev/null 2>&1; then
      break
    fi
    [[ "$i" -eq 45 ]] && fail "Postgres did not become ready in time"
    sleep 1
  done

  for i in $(seq 1 30); do
    if curl -s -o /dev/null "$floci_endpoint"; then
      break
    fi
    [[ "$i" -eq 30 ]] && fail "Floci ($floci_endpoint) did not become reachable in time"
    sleep 1
  done

  for i in $(seq 1 30); do
    if curl -s -o /dev/null "$gcp_endpoint"; then
      break
    fi
    [[ "$i" -eq 30 ]] && fail "Floci-GCP ($gcp_endpoint) did not become reachable in time"
    sleep 1
  done
}

run_floci_aws() {
  local endpoint="$1"
  local access_key="$2"
  local secret_key="$3"
  local region="$4"
  shift 4

  AWS_EC2_METADATA_DISABLED=true \
  AWS_ACCESS_KEY_ID="$access_key" \
  AWS_SECRET_ACCESS_KEY="$secret_key" \
  AWS_DEFAULT_REGION="$region" \
    aws --endpoint-url="$endpoint" --region "$region" "$@"
}

ensure_bucket() {
  local provider="$1"
  local bucket="$2"
  local region="$3"
  local s3_endpoint="$4"
  local s3_key="$5"
  local s3_secret="$6"
  local gcp_region="$7"

  [[ -n "$bucket" ]] || fail "AWS_BUCKET is empty in .env"

  case "$provider" in
    s3)
      if run_floci_aws "$s3_endpoint" "$s3_key" "$s3_secret" "$region" \
        s3api head-bucket --bucket "$bucket" >/dev/null 2>&1; then
        log "S3 bucket '$bucket' already exists; updating CORS for http://localhost:3000 and http://localhost:3001"
      else
        log "Creating S3 bucket '$bucket' with CORS for http://localhost:3000 and http://localhost:3001"
        if [[ "$region" == "us-east-1" ]]; then
          run_floci_aws "$s3_endpoint" "$s3_key" "$s3_secret" "$region" \
            s3api create-bucket --bucket "$bucket" >/dev/null
        else
          run_floci_aws "$s3_endpoint" "$s3_key" "$s3_secret" "$region" \
            s3api create-bucket --bucket "$bucket" \
            --create-bucket-configuration "LocationConstraint=$region" >/dev/null
        fi
      fi

      jq -n '{
        CORSRules: [
          {
            AllowedOrigins: ["http://localhost:3000", "http://localhost:3001"],
            AllowedMethods: ["GET", "HEAD", "PUT", "POST", "DELETE"],
            AllowedHeaders: ["*"],
            ExposeHeaders: ["ETag", "Content-Length", "Content-Range", "Accept-Ranges"],
            MaxAgeSeconds: 3600
          }
        ]
      }' >"$TMP_DIR/s3-cors.json"

      run_floci_aws "$s3_endpoint" "$s3_key" "$s3_secret" "$region" \
        s3api put-bucket-cors --bucket "$bucket" --cors-configuration "file://$TMP_DIR/s3-cors.json"
      ;;
    gcs)
      require_cmd gcloud
      if gcloud storage buckets describe "gs://$bucket" >/dev/null 2>&1; then
        log "GCS bucket '$bucket' already exists; updating CORS for http://localhost:3000 and http://localhost:3001"
      else
        log "Creating GCS bucket '$bucket' with CORS for http://localhost:3000 and http://localhost:3001"
        gcloud storage buckets create "gs://$bucket" --location="$gcp_region" >/dev/null
      fi

      jq -n '[{
        origin: ["http://localhost:3000", "http://localhost:3001"],
        method: ["GET", "HEAD", "PUT", "POST", "OPTIONS"],
        responseHeader: ["Content-Type", "ETag", "Range", "Accept-Ranges"],
        maxAgeSeconds: 3600
      }]' >"$TMP_DIR/gcs-cors.json"

      gcloud storage buckets update "gs://$bucket" --cors-file="$TMP_DIR/gcs-cors.json" >/dev/null
      ;;
    *)
      fail "Unsupported STORAGE_PROVIDER '$provider' (expected 's3' or 'gcs')"
      ;;
  esac
}

upsert_cloud_run_job() {
  local gcp_endpoint="$1"
  local gcp_project="$2"
  local gcp_region="$3"
  local job_id="$4"
  local job_stage="$5"
  local cpu="$6"
  local memory="$7"
  local parallelism="$8"
  local storage_provider="$9"
  local bucket="${10}"
  local aws_region="${11}"
  local s3_key="${12}"
  local s3_secret="${13}"
  local cdn_url="${14}"

  local payload="$TMP_DIR/${job_id}.json"
  jq -n \
    --arg image "$WORKER_IMAGE" \
    --arg cpu "$cpu" \
    --arg memory "$memory" \
    --argjson parallelism "$parallelism" \
    --arg db_url "$DOCKER_DB_URL" \
    --arg redis_url "$DOCKER_REDIS_URL" \
    --arg storage_provider "$storage_provider" \
    --arg aws_region "$aws_region" \
    --arg bucket "$bucket" \
    --arg cdn_url "$cdn_url" \
    --arg s3_key "$s3_key" \
    --arg s3_secret "$s3_secret" \
    --arg s3_endpoint "$DOCKER_FLOCI_ENDPOINT" \
    --arg job_stage "$job_stage" \
    '{
      template: {
        parallelism: $parallelism,
        taskCount: 1,
        template: {
          maxRetries: 0,
          timeout: "3600s",
          containers: [
            {
              image: $image,
              resources: {
                limits: {
                  cpu: $cpu,
                  memory: $memory
                }
              },
              env: (
                [
                  { name: "PORT", value: "8080" },
                  { name: "ENV", value: "development" },
                  { name: "DB_URL", value: $db_url },
                  { name: "REDIS_URL", value: $redis_url },
                  { name: "STORAGE_PROVIDER", value: $storage_provider },
                  { name: "AWS_DEFAULT_REGION", value: $aws_region },
                  { name: "AWS_BUCKET", value: $bucket },
                  { name: "AWS_CDN_BASE_URL", value: $cdn_url },
                  { name: "AWS_S3_ACCESS_KEY_ID", value: $s3_key },
                  { name: "AWS_S3_SECRET_ACCESS_KEY", value: $s3_secret },
                  { name: "AWS_S3_ENDPOINT", value: $s3_endpoint }
                ] + (if $job_stage != "" then [{ name: "JOB_STAGE", value: $job_stage }] else [] end)
              )
            }
          ]
        }
      }
    }' >"$payload"

  local base_url="$gcp_endpoint/v2/projects/$gcp_project/locations/$gcp_region/jobs"
  local status
  status="$(curl -sS -o /dev/null -w '%{http_code}' "$base_url/$job_id")"

  if [[ "$status" == "200" ]]; then
    local patch_status
    patch_status="$(curl -sS -o "$TMP_DIR/job-resp.json" -w '%{http_code}' \
      -X PATCH \
      -H 'Content-Type: application/json' \
      --data-binary "@$payload" \
      "$base_url/$job_id")"
    if [[ "$patch_status" =~ ^2 ]]; then
      log "Updated Cloud Run job '$job_id' ($job_stage)"
      return 0
    fi
    log "Cloud Run job '$job_id' already exists (PATCH returned $patch_status; keeping existing definition)"
    return 0
  fi

  local create_status
  create_status="$(curl -sS -o "$TMP_DIR/job-resp.json" -w '%{http_code}' \
    -X POST \
    -H 'Content-Type: application/json' \
    --data-binary "@$payload" \
    "$base_url?jobId=$job_id")"
  [[ "$create_status" =~ ^2 ]] || fail "Failed creating Cloud Run job '$job_id' (HTTP $create_status): $(cat "$TMP_DIR/job-resp.json")"
  log "Created Cloud Run job '$job_id' ($job_stage)"
}

build_lambda_zip() {
  local pkg="$1"
  local zip_path="$2"
  local arch
  arch="$(uname -m | sed 's/x86_64/amd64/;s/arm64/arm64/')"

  mkdir -p "$(dirname "$zip_path")"
  rm -f "$zip_path" "$TMP_DIR/bootstrap"

  (
    cd "$REPO_ROOT"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
      go build -ldflags="-s -w" -tags lambda.norpc -o "$TMP_DIR/bootstrap" "$pkg"
  )
  zip -j -q "$zip_path" "$TMP_DIR/bootstrap"
  rm -f "$TMP_DIR/bootstrap"
}

upsert_lambda() {
  local floci_endpoint="$1"
  local access_key="$2"
  local secret_key="$3"
  local region="$4"
  local fn_name="$5"
  local zip_path="$6"
  local env_json_file="$7"

  if run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
    lambda get-function --function-name "$fn_name" >/dev/null 2>&1; then
    run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
      lambda update-function-code \
      --function-name "$fn_name" \
      --zip-file "fileb://$zip_path" >/dev/null
    run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
      lambda update-function-configuration \
      --function-name "$fn_name" \
      --timeout 15 \
      --environment "file://$env_json_file" >/dev/null
    log "Updated Lambda '$fn_name'"
  else
    run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
      lambda create-function \
      --function-name "$fn_name" \
      --runtime provided.al2023 \
      --handler bootstrap \
      --role arn:aws:iam::000000000000:role/lambda-role \
      --zip-file "fileb://$zip_path" \
      --timeout 15 \
      --environment "file://$env_json_file" >/dev/null
    log "Created Lambda '$fn_name'"
  fi
}

upsert_recoverer_schedule() {
  local floci_endpoint="$1"
  local access_key="$2"
  local secret_key="$3"
  local region="$4"
  local recoverer_fn="$5"
  local schedule_name="$6"

  local fn_arn
  fn_arn="$(run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
    lambda get-function --function-name "$recoverer_fn" \
    --query 'Configuration.FunctionArn' --output text)"
  [[ -n "$fn_arn" && "$fn_arn" != "None" ]] || fail "Could not resolve ARN for Lambda '$recoverer_fn'"

  local target_json
  target_json="$(jq -cn --arg arn "$fn_arn" '{
    Arn: $arn,
    RoleArn: "arn:aws:iam::000000000000:role/scheduler-role",
    Input: "{}"
  }')"

  if run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
    scheduler get-schedule --name "$schedule_name" >/dev/null 2>&1; then
    run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
      scheduler update-schedule \
      --name "$schedule_name" \
      --schedule-expression "rate(1 minute)" \
      --flexible-time-window '{"Mode":"OFF"}' \
      --target "$target_json" >/dev/null
    log "Updated EventBridge schedule '$schedule_name' -> '$recoverer_fn'"
  else
    run_floci_aws "$floci_endpoint" "$access_key" "$secret_key" "$region" \
      scheduler create-schedule \
      --name "$schedule_name" \
      --schedule-expression "rate(1 minute)" \
      --flexible-time-window '{"Mode":"OFF"}' \
      --target "$target_json" >/dev/null
    log "Created EventBridge schedule '$schedule_name' -> '$recoverer_fn'"
  fi
}

main() {
  local cmd
  for cmd in aws curl docker go jq openssl zip; do
    require_cmd "$cmd"
  done

  docker info >/dev/null 2>&1 || fail "Docker daemon is not running"

  ensure_local_env

  local env_name storage_provider bucket aws_region aws_key aws_secret s3_endpoint s3_key s3_secret cdn_url db_url dispatcher_fn
  env_name="$(read_env_var "$ENV_FILE" "ENV" || true)"
  [[ "$env_name" == "development" || "$env_name" == "dev" ]] || fail "Refusing to run local setup when ENV='$env_name' (expected development/dev)"

  storage_provider="$(read_env_var "$ENV_FILE" "STORAGE_PROVIDER" || printf 's3')"
  storage_provider="$(printf '%s' "$storage_provider" | tr '[:upper:]' '[:lower:]')"
  bucket="$(read_env_var "$ENV_FILE" "AWS_BUCKET" || true)"
  aws_region="$(read_env_var "$ENV_FILE" "AWS_DEFAULT_REGION" || printf 'us-east-1')"
  aws_key="$(read_env_var "$ENV_FILE" "AWS_ACCESS_KEY_ID" || printf 'test')"
  aws_secret="$(read_env_var "$ENV_FILE" "AWS_SECRET_ACCESS_KEY" || printf 'test')"
  s3_endpoint="$(read_env_var "$ENV_FILE" "AWS_S3_ENDPOINT" || printf 'http://localhost:4566')"
  s3_key="$(read_env_var "$ENV_FILE" "AWS_S3_ACCESS_KEY_ID" || printf 'test')"
  s3_secret="$(read_env_var "$ENV_FILE" "AWS_S3_SECRET_ACCESS_KEY" || printf 'test')"
  cdn_url="$(read_env_var "$ENV_FILE" "AWS_CDN_BASE_URL" || printf 'http://localhost:4566/%s' "$bucket")"
  db_url="$(read_env_var "$ENV_FILE" "DB_URL" || true)"
  dispatcher_fn="$(read_env_var "$ENV_FILE" "LAMBDA_FUNCTION_NAME" || printf 'video-worker-dispatcher')"

  if [[ "$storage_provider" == "s3" ]]; then
    case "$s3_endpoint" in
      http://localhost:*|http://127.0.0.1:*|http://floci:*) ;;
      *) fail "Refusing to run local setup against non-local AWS_S3_ENDPOINT '$s3_endpoint'" ;;
    esac
  fi

  local floci_endpoint="${FLOCI_ENDPOINT:-http://localhost:4566}"
  local gcp_endpoint="${FLOCI_GCP_ENDPOINT:-http://localhost:4588}"
  local gcp_project="${GCP_PROJECT_ID:-floci-local}"
  local gcp_region="${GCP_REGION:-asia-south1}"

  WORKER_IMAGE="${WORKER_IMAGE:-video-engine-worker:latest}"
  DOCKER_DB_URL="${DOCKER_DB_URL:-postgres://postgres:1234@database:5432/default?sslmode=disable}"
  DOCKER_REDIS_URL="${DOCKER_REDIS_URL:-redis://redis:6379/0}"
  DOCKER_FLOCI_ENDPOINT="${DOCKER_FLOCI_ENDPOINT:-http://floci:4566}"

  log "Starting local containers via docker compose..."
  docker compose -f "$REPO_ROOT/docker-compose.yml" up -d

  wait_for_services "$floci_endpoint" "$gcp_endpoint"

  if [[ -n "$db_url" ]]; then
    log "Running database migrations..."
    local migrate_out migrate_rc=0
    migrate_out="$(cd "$REPO_ROOT" && go run ./cmd/migrate up 2>&1)" || migrate_rc=$?
    if [[ "$migrate_rc" -ne 0 ]]; then
      if printf '%s' "$migrate_out" | grep -q 'no change'; then
        log "Database migrations already up to date"
      else
        printf '%s\n' "$migrate_out" >&2
        fail "Database migration failed"
      fi
    else
      printf '%s\n' "$migrate_out"
    fi
  fi

  ensure_bucket "$storage_provider" "$bucket" "$aws_region" "$s3_endpoint" "$s3_key" "$s3_secret" "$gcp_region"

  log "Building worker Docker image '$WORKER_IMAGE'..."
  docker build -f "$REPO_ROOT/Dockerfile.worker" -t "$WORKER_IMAGE" "$REPO_ROOT"

  local gcp_job_name="${GCP_JOB_NAME:-video-worker}"

  upsert_cloud_run_job "$gcp_endpoint" "$gcp_project" "$gcp_region" "${gcp_job_name}-prepare"   "PREPARE"   "4000m" "4Gi" 1 "$storage_provider" "$bucket" "$aws_region" "$s3_key" "$s3_secret" "$cdn_url"
  upsert_cloud_run_job "$gcp_endpoint" "$gcp_project" "$gcp_region" "${gcp_job_name}-transcode" "TRANSCODE" "4000m" "4Gi" 2 "$storage_provider" "$bucket" "$aws_region" "$s3_key" "$s3_secret" "$cdn_url"
  upsert_cloud_run_job "$gcp_endpoint" "$gcp_project" "$gcp_region" "${gcp_job_name}-finalize"  "FINALIZE"  "1000m" "1Gi" 1 "$storage_provider" "$bucket" "$aws_region" "$s3_key" "$s3_secret" "$cdn_url"

  log "Building Lambda bundles..."
  build_lambda_zip "./cmd/dispatcher" "$REPO_ROOT/build/dispatcher.zip"
  build_lambda_zip "./cmd/recoverer"  "$REPO_ROOT/build/recoverer.zip"

  local docker_gcp_endpoint="http://floci-gcp:4588"

  jq -n \
    --arg gcp_endpoint "$docker_gcp_endpoint" \
    --arg gcp_project "$gcp_project" \
    --arg gcp_region "$gcp_region" \
    --arg gcp_job_name "$gcp_job_name" \
    '{
      Variables: {
        ENV: "development",
        GCP_ENDPOINT: $gcp_endpoint,
        GCP_PROJECT_ID: $gcp_project,
        GCP_REGION: $gcp_region,
        GCP_JOB_NAME: $gcp_job_name
      }
    }' >"$TMP_DIR/dispatcher-env.json"

  jq -n \
    --arg db_url "$DOCKER_DB_URL" \
    --arg gcp_endpoint "$docker_gcp_endpoint" \
    --arg gcp_project "$gcp_project" \
    --arg gcp_region "$gcp_region" \
    --arg gcp_job_name "$gcp_job_name" \
    '{
      Variables: {
        ENV: "development",
        DB_URL: $db_url,
        GCP_ENDPOINT: $gcp_endpoint,
        GCP_PROJECT_ID: $gcp_project,
        GCP_REGION: $gcp_region,
        GCP_JOB_NAME: $gcp_job_name,
        BATCH_SIZE: "20",
        MAX_DISPATCHES: "2"
      }
    }' >"$TMP_DIR/recoverer-env.json"

  upsert_lambda "$floci_endpoint" "$aws_key" "$aws_secret" "$aws_region" \
    "$dispatcher_fn" "$REPO_ROOT/build/dispatcher.zip" "$TMP_DIR/dispatcher-env.json"

  local recoverer_fn="video-worker-recoverer"
  upsert_lambda "$floci_endpoint" "$aws_key" "$aws_secret" "$aws_region" \
    "$recoverer_fn" "$REPO_ROOT/build/recoverer.zip" "$TMP_DIR/recoverer-env.json"

  upsert_recoverer_schedule "$floci_endpoint" "$aws_key" "$aws_secret" "$aws_region" \
    "$recoverer_fn" "video-worker-recoverer-schedule"

  log "Local setup complete!"
}

main "$@"
