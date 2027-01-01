---
page_title: "Adopting an existing instance"
subcategory: ""
description: |-
  Bring projects, groups, users and the rest of a running DSS instance under Terraform without changing them.
---

# Adopting an existing instance

Most instances were configured by hand long before Terraform arrives. Every
resource in this provider supports import, and importing is the safe way in:
it creates nothing and destroys nothing. You import what is there, run
`terraform plan`, and read the result before letting Terraform change
anything.

## Import with generated configuration

Terraform can write the configuration for you. List what you want to adopt in
`import` blocks:

```terraform
import {
  to = dataiku_project.analytics
  id = "ANALYTICS"
}

import {
  to = dataiku_project_permissions.analytics
  id = "ANALYTICS"
}

import {
  to = dataiku_group.data_scientists
  id = "data_scientists"
}

import {
  to = dataiku_user.jsmith
  id = "jsmith"
}
```

Then ask for a plan that also generates the resource blocks:

```shell
terraform plan -generate-config-out=generated.tf
```

The plan should read `N to import, 0 to add, 0 to change, 0 to destroy`.
Review `generated.tf`, move the blocks into your own files, and apply. The
apply records the objects in state and changes nothing on the instance.

Terraform still calls configuration generation experimental. With this
provider it has been checked for projects, their permissions and variables,
groups, users and API keys. For anything else, read what it generates with
more care, or write the block by hand and use the `terraform import` command
described at the end.

Each resource's page gives its import id. The ones that are not simply a name:

| Resource | Import id |
| --- | --- |
| `dataiku_project`, `dataiku_project_permissions`, `dataiku_project_variables` | The project key |
| `dataiku_project_grant` | `<project_key>/group/<name>` or `<project_key>/user/<login>` |
| `dataiku_code_env` | `<lang>/<name>`, for example `PYTHON/ml-python311` |
| `dataiku_scenario` | `<project_key>/<scenario_id>` |
| `dataiku_project_folder` | The id DSS assigned the folder |
| `dataiku_global_api_key`, `dataiku_personal_api_key` | The key's id, not its secret or label |
| `dataiku_plugin`, `dataiku_plugin_settings` | The plugin's id |
| `dataiku_plugin_preset` | `<plugin_id>/<parameter_set>/<name>` |
| `dataiku_general_settings` | The fields to manage, separated by commas, such as `maxRunningActivities,limits.attachmentBytes` |
| `dataiku_cluster` | The cluster's id, which is not always its name |
| `dataiku_global_variables`, `dataiku_sso_settings`, `dataiku_ldap_settings`, `dataiku_azure_ad_settings`, `dataiku_container_settings` | Anything: there is one per instance |

## Everything of a kind at once

Listing every object by hand does not scale past a handful. The list data
sources return what is on the instance, with the ids `terraform import`
takes, and an `import` block accepts `for_each` from Terraform 1.7 on. Put
together, they adopt every group or user in one plan:

```terraform
data "dataiku_groups" "all" {}

locals {
  # The three groups DSS ships with are left out.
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
```

The plan should again be all imports and no changes. Written this way the
resource follows the instance: a group somebody adds later is imported by
the next apply. That is the right shape for taking stock of an instance. To
make Terraform the source of truth instead, replace the data source with
your own list once the import has been applied.

Be careful when narrowing the filter afterwards. A group that still exists
and no longer matches is planned for deletion, like any resource whose
`for_each` key goes away. A `removed` block with `destroy = false` lets go of
it without deleting it.

`dataiku_users` adopts users the same way, and its page has the example.
`dataiku_connections`, `dataiku_code_envs`, `dataiku_global_api_keys`,
`dataiku_personal_api_keys`, `dataiku_plugins` and `dataiku_clusters` return
the ids to import by. Those
resources need arguments no list can supply, such as a connection's
`params_json`, which holds credentials, so their blocks are written by hand
or generated as above.

## What an import cannot recover

DSS does not give everything back, and a few attributes describe your intent
rather than the instance's state. After importing, check these.

**Secrets.** DSS never returns a user's password, a connection's secret
parameters or an API key's secret. An imported `dataiku_user` has a null
password, an imported `dataiku_connection` needs its credentials supplied
again in `params_json`, and an imported `dataiku_global_api_key` or
`dataiku_personal_api_key` has no `key`. An imported `dataiku_plugin_preset`
comes without its password parameters.

**Abilities on groups and API keys.** The `permissions` map tracks only the
ability names your configuration lists, and an import has no configuration to
read. Generated configuration comes out as `permissions = {}`. Add the
abilities you want Terraform to manage. The `dataiku_group` data source shows
every ability the instance supports in `definition_json`.

**A user's groups.** Importing a user adopts its full group membership,
including the per-user group DSS creates on its own for users made through
the API. Keep every group in the generated list unless you mean to remove the
membership.

**A project's folder.** DSS does not report which folder a project is in, so
`project_folder_id` is null after an import. Leave it unset for an imported
project: setting it forces a new project.

**Project permissions are authoritative.** Once imported and applied,
`dataiku_project_permissions` owns every group grant on the project. A grant
to a group that somebody adds in the DSS interface later is removed by the
next apply. Grants to individual users are left alone. To manage some grants
and leave the rest to other people, use `dataiku_project_grant` for each one
instead.

**Scenario ids made in the DSS interface.** A scenario created through the
API gets its id from its name, with anything that is not a letter, digit, dot
or dash replaced by an underscore. The DSS interface also uppercases, so a
scenario named `test1` in the browser has the id `TEST1`. Read the id from
the scenario's URL in DSS rather than working it out.

**Sign-on settings.** Importing `dataiku_sso_settings`,
`dataiku_ldap_settings` or `dataiku_azure_ad_settings` fills `settings_json`
with every field the instance holds except the secrets. Cut it down to the
fields you mean to manage, and supply the secrets again if Terraform should
own them. A resource that was imported leaves the settings in place when it
is destroyed, as does `dataiku_global_variables`, because neither saw what
was there before.

**Clusters.** Importing `dataiku_cluster` brings in a plugin cluster's
parameters, all of them in `config_json`: nothing on the instance says which
are credentials. Move those to `secret_config_json`. The cluster's settings
are not imported. `settings_json` manages only the fields it names, so add
the ones Terraform should own. `started` is left unset, which means Terraform
neither starts nor stops the cluster until you say which it should be.

**Containerized execution settings.** `dataiku_container_image_build_config`
and `dataiku_container_execution_config` seed `settings_json` empty on import,
because the instance holds your settings merged with every default DSS added
and cannot say which were yours. Read `effective_json` and write
`settings_json` from the parts you mean to manage.
`dataiku_container_settings` records no previous values on import, so a later
destroy will say it cannot put them back rather than guess.

## One at a time

The `terraform import` command works too, for one object at a time against
configuration you have already written:

```shell
terraform import dataiku_group.data_scientists data_scientists
terraform plan
```

An empty plan afterwards means your configuration matches the instance.
