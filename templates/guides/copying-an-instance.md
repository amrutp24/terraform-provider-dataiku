---
page_title: "Copying an instance's configuration"
subcategory: ""
description: |-
  Reproduce the users, groups, connections, code environments, plugins and settings of one DSS instance on another.
---

# Copying an instance's configuration

A second instance, a replacement for an old one, or a test copy of
production all start the same way: the new instance needs the groups, users,
connections, code environments, plugins and settings of the old one. DSS has
no export for these. The usual answers are to copy the data directory, which
brings everything whether you want it or not, or to write a script for each
kind of object.

With this provider the copy is two steps. Read the old instance into
Terraform configuration, then apply that configuration to the new one.

This covers how an instance is set up. It does not move what is inside
projects. Datasets, recipes, flows and models travel as project exports or
bundles, which is what DSS built those for.

## Step 1: read the old instance

Point the provider at the old instance and import what it has. Nothing on
the instance changes during an import.

```terraform
provider "dataiku" {
  host    = "https://old-dss.example.com"
  api_key = var.old_api_key
}
```

The list data sources return every object of a kind, with the ids imports
take, so one `import` block with `for_each` adopts all of them. Groups:

```terraform
data "dataiku_groups" "all" {}

locals {
  own_groups = {
    for g in data.dataiku_groups.all.groups : g.name => g
    if g.source_type == "LOCAL"
  }
}

import {
  for_each = local.own_groups
  to       = dataiku_group.this[each.key]
  id       = each.key
}

resource "dataiku_group" "this" {
  for_each = local.own_groups

  name        = each.key
  description = each.value.description
  admin       = each.value.admin
}
```

For kinds with more arguments than a list can supply, let Terraform write
the blocks. List the ids in `import` blocks and run:

```shell
terraform plan -generate-config-out=generated.tf
```

The guide "Adopting an existing instance" goes through both forms and gives
every import id. What to read with each kind:

| What | Data source to list it | Resource to import |
| --- | --- | --- |
| Groups | `dataiku_groups` | `dataiku_group` |
| Users | `dataiku_users` | `dataiku_user` |
| Connections | `dataiku_connections` | `dataiku_connection` |
| Code environments | `dataiku_code_envs` | `dataiku_code_env` |
| Plugins | `dataiku_plugins` | `dataiku_plugin`, then `dataiku_plugin_preset` for each preset |
| Global API keys | `dataiku_global_api_keys` | `dataiku_global_api_key` |
| Clusters | `dataiku_clusters` | `dataiku_cluster` |
| Projects and their access | `dataiku_projects` | `dataiku_project`, `dataiku_project_permissions` or `dataiku_project_grant` |
| Project folders | | `dataiku_project_folder` |
| Single sign-on, LDAP, Azure AD | | `dataiku_sso_settings`, `dataiku_ldap_settings`, `dataiku_azure_ad_settings` |
| Global variables | | `dataiku_global_variables` |
| Containerized execution | | `dataiku_container_image_build_config`, `dataiku_container_execution_config`, `dataiku_container_settings` |
| Limits, cgroups, Spark configurations, global tags, session policy | | `dataiku_general_settings`, naming the fields to take |

Apply once against the old instance. The plan should be all imports and no
changes, and it leaves you with configuration files that describe the
instance.

## Step 2: fill in what DSS does not give back

An import cannot read a secret, and the new instance needs every one of them.
Before pointing the configuration anywhere else, supply:

- **Connection credentials.** DSS does not give back the passwords and keys
  in `params_json`. Put the real values in from your secret store.
- **User passwords**, for local users. Users that come from LDAP or single
  sign-on have none.
- **Sign-on secrets**: the OpenID client secret, the LDAP bind password.
- **Plugin preset passwords**, in `secret_config_json_wo`.
- **API keys.** A key's secret cannot be copied. The new instance makes new
  keys with new secrets, and whatever used the old ones has to be given the
  new ones.

The section "What an import cannot recover" of that guide lists the rest,
such as group abilities, which have to be named to be managed.

The licence is not copied either. Install it on the new instance before
creating users. An instance with no licence cannot resolve a user profile,
and a user written with one breaks it, so the provider refuses to write a
user there.

## Step 3: apply to the new instance

The configuration now describes what you want. To create it on the new
instance, it needs a state that does not already hold the old one's objects.
The simple way is a second copy of the directory, or a second workspace, with
the `import` blocks removed and the provider pointed at the new instance:

```terraform
provider "dataiku" {
  host    = "https://new-dss.example.com"
  api_key = var.new_api_key
}
```

```shell
terraform workspace new new-dss
terraform plan
```

This plan is all additions. Replace any `for_each` that reads a list data
source with a fixed list first, or it will read the new instance, find
nothing, and plan nothing.

Order takes care of itself where resources refer to each other. Where they
only share a name, add the reference: a user's `groups` should refer to
`dataiku_group.this[...]`, a plugin preset to `dataiku_plugin.x.plugin_id`,
a project grant to the group it names. Code environments are rebuilt on the
new instance, which takes as long as installing their packages takes.

Things that depend on the new host are not part of the copy and are better
checked by hand afterwards: the interpreters the host has for code
environments, the base images for containerized execution, and whether the
new host can reach what the connections point at.

## Keeping two instances alike

Once both instances are applied from the same files, a change made in the
files reaches both. Keep the differences, such as host names and
credentials, in variables, with one variable file for each instance.
