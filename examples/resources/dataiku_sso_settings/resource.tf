# Sign in to DSS through an OpenID Connect identity provider.
#
# Register DSS with the provider first. The redirect URI to give it is the
# address of the instance followed by /login/openid-redirect-uri/. The
# endpoints below are listed in the provider's discovery document, at
# <issuer>/.well-known/openid-configuration.
resource "dataiku_sso_settings" "instance" {
  enabled = true

  # Only the fields named here are managed. The rest keep what the instance
  # has. A field name this DSS version does not have fails the apply, because
  # DSS would otherwise drop it and report success.
  settings_json = jsonencode({
    protocol = "OPENID"
    openIDParams = {
      clientId              = var.oidc_client_id
      issuer                = "https://idp.example.com"
      authorizationEndpoint = "https://idp.example.com/oauth2/authorize"
      tokenEndpoint         = "https://idp.example.com/oauth2/token"
      jwksUri               = "https://idp.example.com/.well-known/jwks.json"
      scope                 = "openid email profile"
      claimKeyIdentifier    = "email"
    }

    # Create the DSS user the first time someone signs in.
    autoProvisionUsersAtLoginTime = true
    defaultUserProfile            = "READER"
  })

  # Never written to plan or state. Change the version to send it again.
  secrets_json_wo = jsonencode({
    openIDParams = { clientSecret = var.oidc_client_secret }
  })
  secrets_json_wo_version = "1"
}

variable "oidc_client_id" {
  type = string
}

variable "oidc_client_secret" {
  type      = string
  sensitive = true
}
