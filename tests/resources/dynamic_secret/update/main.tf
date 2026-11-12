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
  inline_policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Action = ["s3:GetObject", "s3:ListBucket"], Resource = "*" }] })
}

# The safe and the issuer are identical to the ones in ../create, so that they plan clean after being imported by bin/run_resource_tests
resource "conjur_safe" "safe" {
  name        = var.conjur_dynamic_safe_name
  type        = "dynamic"
  description = "My Dynamic Test Safe"
  environment = "test"
}

resource "conjur_issuer" "issuer" {
  id      = var.conjur_dynamic_issuer_name
  max_ttl = 3600

  aws = {
    access_key_id_secret_ref     = "data/terraform/aws-access-key-id"
    secret_access_key_secret_ref = "data/terraform/aws-secret-access-key"
  }
}

# The secrets are named "imported" and "imported_assume_role" because bin/run_resource_tests imports the secrets created in ../create into this directory's state before applying
resource "conjur_dynamic_secret" "imported" {
  safe_name = conjur_safe.safe.name
  name      = var.conjur_dynamic_secret_name
  issuer    = conjur_issuer.issuer.id
  ttl       = 2700
  method = {
    aws_federation_token = {
      region        = "us-west-2"
      inline_policy = local.inline_policy
    }
  }
  annotations = {
    note = "UPDATED TF dynamic secret",
    key3 = "value3"
  }
}

resource "conjur_dynamic_secret" "imported_assume_role" {
  safe_name = conjur_safe.safe.name
  name      = "${var.conjur_dynamic_secret_name}-ar"
  issuer    = conjur_issuer.issuer.id
  ttl       = 900
  method = {
    aws_assume_role = {
      role_arn = "arn:aws:iam::123456789012:role/tf-test"
      region   = "eu-west-1"
    }
  }
  annotations = {
    env = "updated"
  }
}

output "update_status" {
  value = conjur_dynamic_secret.imported.annotations.note == "UPDATED TF dynamic secret" && conjur_dynamic_secret.imported.annotations.key3 == "value3" && !contains(keys(conjur_dynamic_secret.imported.annotations), "key2") && conjur_dynamic_secret.imported.ttl == 2700 && conjur_dynamic_secret.imported.method.aws_federation_token.region == "us-west-2" && conjur_dynamic_secret.imported.method.aws_federation_token.inline_policy == local.inline_policy && conjur_dynamic_secret.imported_assume_role.ttl == 900 && conjur_dynamic_secret.imported_assume_role.method.aws_assume_role.region == "eu-west-1" && conjur_dynamic_secret.imported_assume_role.annotations.env == "updated" ? "success" : "fail"
}
