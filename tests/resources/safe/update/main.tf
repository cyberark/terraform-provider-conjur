variable "conjur_appliance_url" {}
variable "conjur_account" {}
variable "conjur_secret_variable" {}
variable "conjur_authn_type" {}
variable "conjur_ssl_cert" {}

# Randomized per run by generate_random_values() in bin/run_resource_tests
variable "conjur_safe_name" {}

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

# Named "imported" because bin/run_resource_tests imports the safe created in ../create into
# this directory's state before applying
resource "conjur_safe" "imported" {
  name        = var.conjur_safe_name
  type        = "managed"
  description = "My Updated Test Safe"
  environment = "staging"
  annotations = {
    first_key = "updatedvalue",
    third_key = "thirdvalue"
  }
}

output "update_status" {
  value = conjur_safe.imported.description == "My Updated Test Safe" && conjur_safe.imported.environment == "staging" && conjur_safe.imported.annotations.first_key == "updatedvalue" && !contains(keys(conjur_safe.imported.annotations), "second_key") && conjur_safe.imported.annotations.third_key == "thirdvalue" ? "success" : "fail"
}
