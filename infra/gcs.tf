resource "google_storage_bucket" "stillroom-storage" {
  project                     = var.gcp_project
  location                    = var.gcp_region
  name                        = var.gcs_bucket
  uniform_bucket_level_access = true

  soft_delete_policy {
    retention_duration_seconds = 0
  }

  # Uploads restricted to trusted application origins
  cors {
    origin          = tolist(var.gcs_bucket_origins)
    method          = ["PUT", "POST"]
    response_header = ["Content-Type", "ETag", "Range", "Accept-Ranges"]
    max_age_seconds = 3600
  }

  # Direct HLS playback through signed GCS URLs
  cors {
    origin = ["*"]
    method = ["GET", "HEAD"]

    response_header = [
      "Content-Type",
      "Content-Length",
      "Content-Range",
      "Accept-Ranges",
      "ETag",
      "Cache-Control"
    ]

    max_age_seconds = 3600
  }

  lifecycle_rule {
    action {
      type = "Delete"
    }

    condition {
      age = 7
    }
  }

  lifecycle_rule {
    action {
      type = "Delete"
    }

    condition {
      matches_prefix = ["intermediate/"]
      age            = 1
    }
  }
}

resource "google_storage_bucket_iam_member" "stillroom_worker_access" {
  bucket = google_storage_bucket.stillroom-storage.name
  role   = "roles/storage.objectAdmin"
  member = google_service_account.video-worker-runtime.member
}

# Bucket for tf deployment via github  actions
resource "google_storage_bucket" "terraform-storage" {
  name                        = var.gcs_terraform_bucket
  location                    = var.gcp_region
  uniform_bucket_level_access = true
  project                     = var.gcp_project

  public_access_prevention = "enforced"

  versioning {
    enabled = true
  }

  lifecycle_rule {
    action {
      type = "Delete"
    }

    condition {
      num_newer_versions = 10
    }
  }

  lifecycle {
    prevent_destroy = true
  }
}
