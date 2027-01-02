# Model access per team: a group for each team, a connection for each model
# provider account, and every connection usable only by the teams named on it.
# The provider keys are write-only, so they reach DSS and are never written to
# a plan or to state.
#
# This is layer two. DSS is running and you have an admin API key for it.

terraform {
  # Write-only arguments and ephemeral variables need Terraform 1.11.
  required_version = ">= 1.11"

  required_providers {
    dataiku = {
      source  = "amrutp24/dataiku"
      version = ">= 0.12"
    }
  }
}

provider "dataiku" {
  host = var.dss_url
  # api_key comes from DATAIKU_API_KEY
}

# --------------------------------------------------------------------------
# The teams
# --------------------------------------------------------------------------

# If your groups come from a directory, they exist already: delete this
# resource and put the group names straight into allowed_groups below.
resource "dataiku_group" "team" {
  for_each = var.teams

  name        = each.key
  description = each.value.description
}

# --------------------------------------------------------------------------
# The model providers
# --------------------------------------------------------------------------

resource "dataiku_connection" "llm" {
  for_each = var.llm_connections

  name        = each.key
  type        = each.value.type
  description = each.value.description

  # DSS stores the key encrypted and fills in every setting left out. It also
  # drops a setting whose name it does not know without saying so, so copy
  # names from a connection that exists rather than from memory.
  params_json_wo = jsonencode(merge(
    jsondecode(each.value.params_json),
    # Bedrock and Vertex AI authenticate as the host or with a key pair and
    # take no key here, so one is sent only where one was given.
    contains(keys(var.llm_api_keys), each.key) ? { apiKey = var.llm_api_keys[each.key] } : {},
  ))

  # Nothing of the parameters is kept, so Terraform cannot see a key change.
  # Changing this marker is what sends them again, and only then, and when
  # the connection is first made, does the key have to be supplied. A run
  # that changes who may use a connection leaves its key as it is.
  params_json_wo_version = each.value.key_version

  # Always restricted to the groups listed, never open to everyone: a
  # connection is something a team is cleared for.
  usable_by      = "ALLOWED"
  allowed_groups = [for team in each.value.teams : dataiku_group.team[team].name]
}

output "access" {
  description = "Which model connections each team can use."
  value = {
    for team in keys(var.teams) :
    team => sort([for name, connection in var.llm_connections : name if contains(connection.teams, team)])
  }
}
