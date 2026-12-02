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

resource "conjur_safe" "test_safe" {
  name        = var.conjur_safe_name
  type        = "managed"
  description = "My Test Safe"
  environment = "test"
  annotations = {
    first_key  = "firstvalue",
    second_key = "secondvalue"
  }
}

# Save the IDs for later use in other stages
output "safe_id" {
  value = conjur_safe.test_safe.id
}

output "create_status" {
  value = conjur_safe.test_safe.id == "managed/${var.conjur_safe_name}" && conjur_safe.test_safe.description == "My Test Safe" && conjur_safe.test_safe.environment == "test" && length(conjur_safe.test_safe.annotations) == 2 && conjur_safe.test_safe.annotations.second_key == "secondvalue" && conjur_safe.test_safe.replicated != null ? "success" : "fail"
}
