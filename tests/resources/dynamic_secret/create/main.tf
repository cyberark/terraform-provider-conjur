variable "conjur_appliance_url" {}
variable "conjur_account" {}
variable "conjur_secret_variable" {}
variable "conjur_authn_type" {}
variable "conjur_ssl_cert" {}

# Randomized per run by generate_random_values() in bin/run_resource_tests
variable "conjur_dynamic_safe_name" {}
variable "conjur_dynamic_secret_name" {}
variable "conjur_dynamic_issuer_name" {}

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

locals {
  inline_policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Action = ["s3:GetObject"], Resource = "*" }] })
}

resource "conjur_safe" "safe" {
  name        = var.conjur_dynamic_safe_name
  type        = "dynamic"
  description = "My Dynamic Test Safe"
  environment = "test"
}

resource "conjur_issuer" "issuer" {
  id      = var.conjur_dynamic_issuer_name
  max_ttl = 3600

  # The referenced secrets are declared in conf/policy/api-key/root.yml and given their values by bin/test
  aws = {
    access_key_id_secret_ref     = "data/terraform/aws-access-key-id"
    secret_access_key_secret_ref = "data/terraform/aws-secret-access-key"
  }
}

resource "conjur_dynamic_secret" "test_secret" {
  safe_name = conjur_safe.safe.name
  name      = var.conjur_dynamic_secret_name
  issuer    = conjur_issuer.issuer.id
  ttl       = 1800
  method = {
    aws_federation_token = {
      region        = "us-east-1"
      inline_policy = local.inline_policy
    }
  }
  annotations = {
    note = "TF dynamic secret",
    key2 = "value2"
  }
}

# Secret without ttl, region, inline_policy and annotations: exercises the null ttl/region/inline_policy paths and the empty-map annotations default
resource "conjur_dynamic_secret" "test_assume_role" {
  safe_name = conjur_safe.safe.name
  name      = "${var.conjur_dynamic_secret_name}-ar"
  issuer    = conjur_issuer.issuer.id
  method = {
    aws_assume_role = {
      role_arn = "arn:aws:iam::123456789012:role/tf-test"
    }
  }
}

# Save the IDs for later use in other stages
output "dynamic_secret_id" {
  value = conjur_dynamic_secret.test_secret.id
}

output "create_status" {
  value = conjur_dynamic_secret.test_secret.id == "${var.conjur_dynamic_safe_name}/${var.conjur_dynamic_secret_name}" && conjur_dynamic_secret.test_secret.issuer == var.conjur_dynamic_issuer_name && conjur_dynamic_secret.test_secret.ttl == 1800 && conjur_dynamic_secret.test_secret.method.aws_federation_token.region == "us-east-1" && conjur_dynamic_secret.test_secret.method.aws_federation_token.inline_policy == local.inline_policy && conjur_dynamic_secret.test_secret.method.aws_assume_role == null && length(conjur_dynamic_secret.test_secret.annotations) == 2 && conjur_dynamic_secret.test_secret.annotations.note == "TF dynamic secret" && conjur_dynamic_secret.test_secret.created_at != null && conjur_dynamic_secret.test_assume_role.ttl == null && conjur_dynamic_secret.test_assume_role.method.aws_federation_token == null && conjur_dynamic_secret.test_assume_role.method.aws_assume_role.role_arn == "arn:aws:iam::123456789012:role/tf-test" && conjur_dynamic_secret.test_assume_role.method.aws_assume_role.region == null && length(conjur_dynamic_secret.test_assume_role.annotations) == 0 ? "success" : "fail"
}
