# Every personal API key on the instance, whoever made it.
data "dataiku_personal_api_keys" "all" {}

# Keys that never expire. Setting a lifetime for keys on the instance does
# not give one to the keys made before, so this is the list to replace.
output "keys_without_expiry" {
  value = [
    for key in data.dataiku_personal_api_keys.all.keys :
    "${key.user}: ${coalesce(key.label, key.id)} (created ${key.created_on})"
    if key.expires_on == null
  ]
}

# Keys whose user no longer exists. DSS leaves them behind when a user is
# deleted.
data "dataiku_users" "all" {}

output "keys_of_deleted_users" {
  value = [
    for key in data.dataiku_personal_api_keys.all.keys : key.id
    if !contains(data.dataiku_users.all.logins, key.user)
  ]
}

# The keys of one user.
data "dataiku_personal_api_keys" "pipeline" {
  user = "svc-pipeline"
}
