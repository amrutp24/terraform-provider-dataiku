---
page_title: "Instance settings without editing general-settings.json"
subcategory: ""
description: |-
  Set limits, session policy, Spark configurations, global tags and containerized execution from Terraform instead of by hand or by editing files on the server.
---

# Instance settings without editing general-settings.json

The settings under Administration > Settings live in one file on the DSS
server, `config/general-settings.json`. When they have to be the same on
several instances, or set without clicking through the interface, the usual
routes are to edit that file with `jq` or a template and restart DSS, or to
write a script around the Python client. Both write the whole document, so
both can undo a change somebody else made, and a misspelt field is stored
nowhere without any error.

The resources here go through the API, need no restart and no access to the
server, and touch only the fields you name.

## Which resource for which settings

| Settings | Resource |
| --- | --- |
| Containerized execution configurations | `dataiku_container_execution_config`, one for each |
| Container image build configurations | `dataiku_container_image_build_config`, one for each |
| The default execution configuration and default cluster | `dataiku_container_settings` |
| Single sign-on | `dataiku_sso_settings` |
| LDAP | `dataiku_ldap_settings` |
| Azure AD | `dataiku_azure_ad_settings` |
| Global variables | `dataiku_global_variables` |
| Everything else: limits, session and API key policy, cgroups, Spark configurations, global tags, code environment options | `dataiku_general_settings` |

`dataiku_general_settings` refuses the fields the other resources own and
names the resource to use, so there is no way to manage one setting twice by
accident.

## Name the fields, leave the rest

`settings_json` holds the fields you want to manage, under the names DSS
uses. Everything it does not name keeps the value it has, including changes
people make in the interface later.

```terraform
resource "dataiku_general_settings" "session_policy" {
  settings_json = jsonencode({
    security = {
      sessionsMaxIdleTimeMinutes = 60
      forceSingleSessionPerUser  = true
      apiKeysLifetimeDays        = 90
    }
  })
}
```

The resource is not one to an instance. Split it by concern, one for session
policy, one for limits, one for Spark, so each can change on its own. Two of
them must not name the same field.

To find a field's name, read the settings as the instance returns them:

```shell
curl -su "$DATAIKU_API_KEY:" "$DATAIKU_HOST/public/api/admin/general-settings/" | jq 'keys'
```

Change the setting once in the interface and read the document again if the
name is not obvious: the field that changed is the one.

## What happens to a mistake

DSS accepts a field it does not know, answers with success and stores
nothing. It does the same inside nested objects and list entries. An enum
value it does not know is replaced by the default, again with no error.

After every write the resource reads the settings back and compares them
with what you asked for. If a field did not arrive as written, the apply
fails, names the field, and puts back what was there before. A value of the
wrong type is the one case DSS refuses itself, and that error is passed on.

## Lists are managed whole

Spark configurations and global tag categories are lists. A list you name is
yours: an entry somebody adds in the interface shows as drift, and the next
apply removes it.

```terraform
resource "dataiku_general_settings" "spark" {
  settings_json = jsonencode({
    sparkSettings = {
      executionConfigs = [
        {
          name = "small"
          conf = [
            { key = "spark.executor.memory", value = "2g" },
            { key = "spark.executor.cores", value = "1" },
          ]
        },
      ]
    }
  })
}
```

DSS adds fields of its own to each entry when it stores them. Those are
ignored in the comparison, so they do not show as drift.

Containerized execution configurations are also a list in the same document,
and they are the exception: each has its own resource, so one team's
configuration can be added or removed without owning the others.

```terraform
resource "dataiku_container_execution_config" "team" {
  name = "team-exec"

  settings_json = jsonencode({
    type             = "KUBERNETES"
    imageBuildConfig = dataiku_container_image_build_config.gke.name
    kubernetesRuntimeConfig = {
      kubernetesNamespace = "dssns-$${dssUserLogin}"
      createNamespace     = true
    }
  })
}
```

## Settings that are already in place

Importing takes the names of the fields to manage, separated by commas, with
dots to reach inside an object:

```shell
terraform import dataiku_general_settings.session_policy security.sessionsMaxIdleTimeMinutes,security.forceSingleSessionPerUser
```

The import reads their current values into `settings_json`, so the first
plan shows no changes.

## What destroy does

A resource that set a field remembers the value it replaced and puts it back
when it is destroyed. A field taken out of `settings_json` keeps its last
value until then. A resource that was imported never saw an earlier value,
so it leaves the settings as they are.

## Secrets

`dataiku_general_settings` refuses fields that hold secrets. DSS encrypts a
secret and never returns it, so there is nothing to compare it with, and
`settings_json` is shown in plans. The sign-on resources take their secrets
in a separate sensitive argument, `secrets_json`, and plugin presets do the
same with `secret_config_json`.

## The same settings on several instances

Keep the resources in a module and apply it once for each instance, with the
host and API key as variables. A setting changed in the module reaches every
instance on its next apply, and `terraform plan` against an instance shows
whether anybody has changed a managed setting there by hand.
