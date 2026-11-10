variable "conjur_appliance_url" {}
variable "conjur_account" {}
variable "conjur_secret_variable" {}
variable "conjur_authn_type" {}
variable "conjur_ssl_cert" {}

# Randomized per run by generate_random_values() in bin/run_resource_tests
variable "conjur_managed_safe_name" {}
variable "conjur_managed_secret_name" {}

terraform {
  required_providers {
    conjur = {
      source  = "terraform.example.com/cyberark/conjur"
      version = "~> 0"
    }
  }
}

provider "conjur" {
  # Login and api_key are passed through environmental variables
  appliance_url = var.conjur_appliance_url
  account       = var.conjur_account
  authn_type    = var.conjur_authn_type
  ssl_cert      = var.conjur_ssl_cert
}

resource "conjur_safe" "safe" {
  name        = var.conjur_managed_safe_name
  type        = "managed"
  description = "My Managed Test Safe"
  environment = "test"
}

# Note: value_wo is write-only and cannot be output or referenced in state.
resource "conjur_managed_secret" "test_secret" {
  safe_name        = conjur_safe.safe.name
  name             = var.conjur_managed_secret_name
  mime_type        = "text/plain"
  value_wo         = "mysecretvalue"
  value_wo_version = 1
  annotations = {
    note = "TF managed secret",
    key2 = "value2"
  }
}

# Secret without mime_type and annotations: exercises the null mime_type path and the empty-map annotations default
resource "conjur_managed_secret" "test_no_mime" {
  safe_name        = conjur_safe.safe.name
  name             = "${var.conjur_managed_secret_name}-nomime"
  value_wo         = "mynomimevalue"
  value_wo_version = 1
}

# Save the IDs for later use in other stages
output "managed_secret_id" {
  value = conjur_managed_secret.test_secret.id
}

output "create_status" {
  value = conjur_managed_secret.test_secret.id == "${var.conjur_managed_safe_name}/${var.conjur_managed_secret_name}" && conjur_managed_secret.test_secret.mime_type == "text/plain" && length(conjur_managed_secret.test_secret.annotations) == 2 && conjur_managed_secret.test_secret.annotations.note == "TF managed secret" && conjur_managed_secret.test_secret.version != null && conjur_managed_secret.test_secret.created_at != null && conjur_managed_secret.test_secret.last_updated != null && conjur_managed_secret.test_secret.replicated != null && conjur_managed_secret.test_no_mime.mime_type == null && length(conjur_managed_secret.test_no_mime.annotations) == 0 ? "success" : "fail"
}
