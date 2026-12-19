# Authenticate users against an LDAP directory and take their groups from it.
#
# Switching LDAP on needs a licence that includes it. Without one DSS stores
# the settings while enabled is false and refuses to enable them.
resource "dataiku_ldap_settings" "instance" {
  enabled = true

  settings_json = jsonencode({
    url    = "ldaps://ldap.example.com:636/dc=example,dc=com"
    bindDN = "cn=dss,ou=services,dc=example,dc=com"
    useTls = true

    userFilter           = "(&(objectClass=person)(uid={USERNAME}))"
    displayNameAttribute = "cn"
    emailAttribute       = "mail"

    enableGroups       = true
    groupFilter        = "(&(objectClass=groupOfNames)(member={USERDN}))"
    groupNameAttribute = "cn"

    # Only members of these directory groups may sign in.
    authorizedGroups = ["dss-users"]
  })

  secrets_json_wo         = jsonencode({ bindPassword = var.ldap_bind_password })
  secrets_json_wo_version = "1"
}

variable "ldap_bind_password" {
  type      = string
  sensitive = true
}
