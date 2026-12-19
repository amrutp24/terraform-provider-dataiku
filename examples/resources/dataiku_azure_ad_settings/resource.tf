# Let DSS look users and their groups up in a Microsoft Entra ID tenant, which
# DSS calls Azure AD. This is provisioning. Signing in through Entra ID is
# single sign-on, and is configured with dataiku_sso_settings.
resource "dataiku_azure_ad_settings" "instance" {
  enabled = true

  settings_json = jsonencode({
    credentialsTenantId = var.entra_tenant_id
    credentialsClientId = var.entra_client_id
    credentialMethod    = "OAUTH2_SECRET"

    # Match the DSS login against the user's principal name.
    loginAttributeRef = "USER_PRINCIPAL_NAME"

    autoProvisionUsersAtLoginTime = true
    autoSyncUsersAtLoginTime      = true
  })

  secrets_json_wo         = jsonencode({ credentialsClientSecret = var.entra_client_secret })
  secrets_json_wo_version = "1"
}

variable "entra_tenant_id" {
  type = string
}

variable "entra_client_id" {
  type = string
}

variable "entra_client_secret" {
  type      = string
  sensitive = true
}
