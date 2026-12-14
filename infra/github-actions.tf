# Configuring Github actions

/**
  The complete plan of this github-actions is this
  GitHub hands your workflow a signed OIDC token → GCP's ID Scanner (#4) verifies it → Badge Swap (#5) hands back a 1-hour token for github-ci (#1) → docker push uses that token to enter the video-engine room (#2).
*/

# 1. Create IAM
resource "google_service_account" "github-ci" {
  depends_on = [google_project_service.services]
  project    = var.gcp_project
  account_id = "github-ci"
}

# 2. Grant Artifact Registry writer scoped only to the video-engine repo

resource "google_artifact_registry_repository_iam_member" "video-engine" {
  project    = var.gcp_project
  location   = google_artifact_registry_repository.video-engine.location
  repository = google_artifact_registry_repository.video-engine.name
  role       = "roles/artifactregistry.writer"
  member     = google_service_account.github-ci.member
}

# 3. Create the Workload Identity Pool

resource "google_iam_workload_identity_pool" "github-pool" {
  depends_on                = [google_project_service.services]
  workload_identity_pool_id = "github-oidc-pool"
  project                   = var.gcp_project
  display_name              = "GitHub Actions Pool"
}


# 4. Create the GitHub OIDC provider (restricted to your repo only)

resource "google_iam_workload_identity_pool_provider" "github-provider" {
  project                            = var.gcp_project
  workload_identity_pool_id          = google_iam_workload_identity_pool.github-pool.workload_identity_pool_id
  workload_identity_pool_provider_id = "github-provider"
  display_name                       = "GitHub Provider"

  attribute_condition = "assertion.repository == 'sudarshana133/video-engine'"
  attribute_mapping = {
    "google.subject"       = "assertion.sub"
    "attribute.actor"      = "assertion.actor"
    "attribute.repository" = "assertion.repository"
  }
  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

# 5. Allow your GitHub repo to impersonate github-ci

resource "google_service_account_iam_member" "github-iam-binding" {
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github-pool.name}/attribute.repository/sudarshana133/video-engine"
  service_account_id = google_service_account.github-ci.name
}

# TERRAFORM DEPLOYMENT BUCKET
resource "google_storage_bucket_iam_member" "tf-deployment" {
  bucket = google_storage_bucket.terraform-storage.name
  role   = "roles/storage.objectAdmin"
  member = google_service_account.github-ci.member
}

locals {
  github_ci_roles = [
    "roles/editor",
    "roles/resourcemanager.projectIamAdmin",
    "roles/iam.workloadIdentityPoolAdmin",
    "roles/secretmanager.admin",
    "roles/run.admin",
    "roles/storage.admin",
  ]
}

resource "google_project_iam_member" "github_ci_project_roles" {
  for_each = toset(local.github_ci_roles)
  project  = var.gcp_project
  role     = each.value
  member   = google_service_account.github-ci.member
}
