# A service account and a key that acts as it, without anyone signing in as
# the account.
resource "dataiku_user" "pipeline" {
  login        = "svc-pipeline"
  display_name = "Pipeline service account"
  user_profile = "DESIGNER"
  password     = var.pipeline_password
}

resource "dataiku_personal_api_key" "pipeline" {
  user        = dataiku_user.pipeline.login
  label       = "nightly-load"
  description = "Used by the nightly load job"
}

# The secret is shown once by DSS and kept in state. Hand it to whatever
# needs it from here.
output "pipeline_api_key" {
  value     = dataiku_personal_api_key.pipeline.key
  sensitive = true
}

variable "pipeline_password" {
  type      = string
  sensitive = true
}

# Personal keys made from now on stop working after 90 days. Making the key
# depend on this gives it the expiry.
resource "dataiku_general_settings" "key_lifetime" {
  settings_json = jsonencode({
    security = { apiKeysLifetimeDays = 90 }
  })
}

resource "dataiku_personal_api_key" "expiring" {
  user  = dataiku_user.pipeline.login
  label = "expires-in-90-days"

  depends_on = [dataiku_general_settings.key_lifetime]
}
