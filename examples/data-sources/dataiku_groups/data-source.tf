data "dataiku_groups" "all" {}

output "admin_groups" {
  value = [for g in data.dataiku_groups.all.groups : g.name if g.admin]
}

# Adopt the groups people created, leaving out the three DSS ships with.
locals {
  shipped_groups = ["administrators", "data_team", "readers"]
  own_groups = {
    for g in data.dataiku_groups.all.groups : g.name => g
    if g.source_type == "LOCAL" && !contains(local.shipped_groups, g.name)
  }
}

import {
  for_each = local.own_groups
  to       = dataiku_group.adopted[each.key]
  id       = each.key
}

resource "dataiku_group" "adopted" {
  for_each = local.own_groups

  name        = each.key
  description = each.value.description
  admin       = each.value.admin
}
