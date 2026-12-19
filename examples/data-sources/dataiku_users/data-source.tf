data "dataiku_users" "all" {}

output "disabled_users" {
  value = [for u in data.dataiku_users.all.users : u.login if !u.enabled]
}

# Adopt every local user in one go. The import block needs Terraform 1.7 or
# later. Passwords cannot be read from DSS, so none is set here and the
# existing ones are left as they are.
locals {
  local_users = {
    for u in data.dataiku_users.all.users : u.login => u if u.source_type == "LOCAL"
  }
}

import {
  for_each = local.local_users
  to       = dataiku_user.adopted[each.key]
  id       = each.key
}

resource "dataiku_user" "adopted" {
  for_each = local.local_users

  login        = each.key
  display_name = each.value.display_name
  email        = each.value.email
  user_profile = each.value.user_profile
  enabled      = each.value.enabled
  groups       = each.value.groups
}
