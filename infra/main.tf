terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
  }

  backend "gcs" {
    bucket = "stillroom-terraform-state"
    prefix = "video-engine/prod"
  }
}

provider "google" {
  project = var.gcp_project
  region  = var.gcp_region
  zone    = var.gcp_zone
}


# Enable services

resource "google_project_service" "services" {
  for_each = toset(var.services)
  project  = var.gcp_project
  service  = each.value

  disable_on_destroy = false # Don't disable services in terraform destroy
}

# Create artifactory for video-engine
resource "google_artifact_registry_repository" "video-engine" {
  depends_on    = [google_project_service.services]
  location      = var.gcp_region
  repository_id = var.repository_id
  description   = "Video Engine worker images"
  format        = "DOCKER"

  cleanup_policies {
    id     = "delete-old"
    action = "DELETE"

    condition {
      older_than = "4d"
    }
  }

  cleanup_policies {
    id     = "keep-recent"
    action = "KEEP"

    most_recent_versions {
      keep_count = 3
    }
  }
}
