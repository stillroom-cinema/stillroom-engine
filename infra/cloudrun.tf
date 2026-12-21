# 1. Create dedicated worker runtime Service account
resource "google_service_account" "video-worker-runtime" {
  depends_on = [google_project_service.services]
  project    = var.gcp_project
  account_id = "video-worker-runtime"
}

# 2. Create secrets
resource "google_secret_manager_secret" "worker-secrets" {
  depends_on = [google_project_service.services]
  for_each   = toset(var.secrets_keys)
  secret_id  = each.value
  project    = var.gcp_project
  replication {
    auto {}
  }
}

# 3. Grant access to secrets to worker
resource "google_secret_manager_secret_iam_member" "worker_secret_access" {
  for_each  = google_secret_manager_secret.worker-secrets
  project   = each.value.project
  secret_id = each.value.secret_id
  member    = google_service_account.video-worker-runtime.member
  role      = "roles/secretmanager.secretAccessor"
}

locals {
  worker_secret_env_map = {
    DB_URL    = "worker-db-url"
    REDIS_URL = "worker-redis-url"
  }
}

# 4. Create cloud run job
resource "google_cloud_run_v2_job" "worker_run_job" {
  depends_on = [
    google_project_service.services,
    google_secret_manager_secret_iam_member.worker_secret_access,
  ]
  deletion_protection = false
  for_each            = var.worker_stages
  name                = "video-worker-${each.key}"
  project             = var.gcp_project
  location            = var.gcp_region

  template {
    parallelism = each.value.parallelism
    task_count  = each.value.task_count

    template {
      service_account = google_service_account.video-worker-runtime.email
      max_retries     = 0
      timeout         = each.value.timeout
      containers {
        image = var.worker_image

        env {
          name  = "JOB_STAGE"
          value = each.value.name
        }

        dynamic "env" {
          for_each = var.worker_env_vars
          content {
            name  = env.key
            value = env.value
          }
        }

        dynamic "env" {
          for_each = local.worker_secret_env_map
          content {
            name = env.key
            value_source {
              secret_key_ref {
                secret  = google_secret_manager_secret.worker-secrets[env.value].secret_id
                version = "latest"
              }
            }
          }
        }

        resources {
          limits = {
            cpu    = each.value.cpu
            memory = each.value.memory
          }
        }
      }
    }
  }
}
