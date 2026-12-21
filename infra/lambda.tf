# 1. Create the dispatcher GCP Service account
resource "google_service_account" "lambda" {
  depends_on = [google_project_service.services]
  project    = var.gcp_project
  account_id = "lambda"
}


# 2. Grant Run job permission (with runtime overrides) scoped ONLY to worker Cloud Run jobs
resource "google_cloud_run_v2_job_iam_member" "lambda_invoker" {
  depends_on = [google_service_account.lambda]
  member     = google_service_account.lambda.member
  role       = "roles/run.jobsExecutorWithOverrides"
  project    = var.gcp_project
  for_each   = google_cloud_run_v2_job.worker_run_job
  location   = each.value.location
  name       = each.value.name
}

# 3. Create the AWS Workload Identity Pool
resource "google_iam_workload_identity_pool" "aws-pool" {
  depends_on                = [google_project_service.services]
  project                   = var.gcp_project
  workload_identity_pool_id = "aws-oidc-pool"
}

# 4. Create the AWS provider (restricted to only Lambda's IAM role only)
resource "google_iam_workload_identity_pool_provider" "aws-provider" {
  depends_on                         = [google_iam_workload_identity_pool.aws-pool]
  workload_identity_pool_id          = google_iam_workload_identity_pool.aws-pool.workload_identity_pool_id
  workload_identity_pool_provider_id = "aws-provider"
  project                            = var.gcp_project
  attribute_mapping = {
    "google.subject"     = "assertion.arn"
    "attribute.aws_role" = "assertion.arn.extract('assumed-role/{role}/')"
  }
  attribute_condition = "assertion.arn.startsWith('arn:aws:sts::${var.aws_account_id}:assumed-role/${var.lambda_role_name}/')"

  aws {
    account_id = var.aws_account_id
  }
}

# 5. Allow that AWS lambda role to impersonate lambda
resource "google_service_account_iam_member" "lambda-iam-binding" {
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.aws-pool.name}/attribute.aws_role/${var.lambda_role_name}"
  role               = "roles/iam.workloadIdentityUser"
  service_account_id = google_service_account.lambda.name
}
