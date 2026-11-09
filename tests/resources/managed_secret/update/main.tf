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

# The safe is identical to the one in ../create, so that it plans clean after being imported by bin/run_resource_tests
resource "conjur_safe" "safe" {
  name        = var.conjur_managed_safe_name
  type        = "managed"
  description = "My Managed Test Safe"
  environment = "test"
}

# The secrets are named "imported" and "imported_nomime" because bin/run_resource_tests imports the secrets created in
# ../create into this directory's state before applying
resource "conjur_managed_secret" "imported" {
  safe_name        = conjur_safe.safe.name
  name             = var.conjur_managed_secret_name
  mime_type        = "text/plain"
  value_wo         = "myupdatedsecretvalue"
  value_wo_version = 2
  annotations = {
    note = "UPDATED TF managed secret",
    key3 = "value3"
  }
}

resource "conjur_managed_secret" "imported_nomime" {
  safe_name        = conjur_safe.safe.name
  name             = "${var.conjur_managed_secret_name}-nomime"
  value_wo         = "mynomimevalue"
  value_wo_version = 1
  annotations = {
    env = "updated"
  }
}

output "update_status" {
  value = conjur_managed_secret.imported.annotations.note == "UPDATED TF managed secret" && conjur_managed_secret.imported.annotations.key3 == "value3" && !contains(keys(conjur_managed_secret.imported.annotations), "key2") && conjur_managed_secret.imported.mime_type == "text/plain" && conjur_managed_secret.imported.version > 1 && conjur_managed_secret.imported_nomime.annotations.env == "updated" && conjur_managed_secret.imported_nomime.mime_type == null ? "success" : "fail"
}
