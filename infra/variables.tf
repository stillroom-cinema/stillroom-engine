variable "gcp_project" {
  type        = string
  description = "Project Id of google cloud"
}

variable "gcp_region" {
  type        = string
  description = "Region of gcp"
  default     = "asia-south1"
}

variable "gcp_zone" {
  type        = string
  description = "Zone of gcp"
  default     = "asia-south1-c"
}

variable "services" {
  type    = list(string)
  default = ["run.googleapis.com", "artifactregistry.googleapis.com", "iam.googleapis.com", "iamcredentials.googleapis.com", "sts.googleapis.com", "secretmanager.googleapis.com"]
}

variable "repository_id" {
  type        = string
  description = "Artifact registry repo name"
  default     = "video-engine"
}

variable "secrets_keys" {
  type        = list(string)
  description = "Secret keys for worker engine"
  default     = ["worker-db-url", "worker-redis-url", "worker-s3-access-key", "worker-s3-secret-key"]
}

variable "worker_image" {
  type        = string
  description = "Container image URI (with tag or digest) for video-worker"
  default     = "us-docker.pkg.dev/cloudrun/container/hello"
}

variable "worker_env_vars" {
  type        = map(string)
  description = "Non-secret environment variables for video-worker"
  default = {
    ENV                = "production"
    AWS_DEFAULT_REGION = "ap-south-1"
    AWS_BUCKET         = "stillroom-files"
    AWS_S3_ENDPOINT    = "https://s3.ap-south-1.amazonaws.com"
    STORAGE_PROVIDER   = "gcs"
  }
}

variable "lambda_role_name" {
  type        = string
  description = "Lambda execution role name"
}

variable "aws_account_id" {
  type    = string
  default = "AWS account ID"
}

variable "gcs_bucket" {
  type        = string
  description = "GCS bucket name"
  default     = "stillroom-files"
}

variable "gcs_bucket_origins" {
  type        = list(string)
  description = "GCS bucket origins"
}
