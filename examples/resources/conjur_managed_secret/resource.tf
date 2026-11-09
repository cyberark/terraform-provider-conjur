variable "secret_value" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "conjur_safe" "managed" {
  name = "my-managed-safe"
  type = "managed"
}

resource "conjur_managed_secret" "my_secret" {
  safe_name        = conjur_safe.managed.name
  name             = "my-secret"
  mime_type        = "text/plain"
  value_wo         = var.secret_value
  value_wo_version = 1
  annotations = {
    description = "Secret managed by Terraform"
    environment = "development"
  }
}
