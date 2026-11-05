resource "conjur_safe" "my_safe" {
  name        = "my-safe"
  type        = "static"
  description = "My Test Safe"
  environment = "test"
  annotations = {
    first_key  = "firstvalue"
    second_key = "secondvalue"
  }
}
