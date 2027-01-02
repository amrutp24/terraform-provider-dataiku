variable "dss_url" {
  description = "Base URL of the DSS instance."
  type        = string
}

variable "teams" {
  description = "Teams to create a group for, keyed by group name."
  type = map(object({
    description = optional(string)
  }))

  default = {
    fraud-analytics  = { description = "Fraud models and their features" }
    customer-support = { description = "Support assistants and ticket triage" }
  }
}

variable "llm_connections" {
  description = <<-EOT
    Model provider connections, keyed by connection name.

    `type` is the DSS connection type: `OpenAI`, `Anthropic`, `AzureOpenAI`,
    `Bedrock`, `VertexAILLM` and `MistralAI` were all accepted by DSS 15.2.0.

    `teams` lists the keys of `teams` allowed to use the connection.

    `params_json` holds the settings that are not secret, as a JSON object
    under DSS's own names: `resourceName` for Azure OpenAI, `region` for
    Bedrock and Vertex AI, `cachingEnabled` and `maxParallelism` for any of
    them. The key does not go here. It goes in `llm_api_keys`.

    `key_version` is any marker. Change it, and give the new key in
    `llm_api_keys` on the same run, to rotate that connection's key or to
    change its `params_json`. Changing it without giving the key sends the
    settings with no key, and the connection loses the one it had.
  EOT
  type = map(object({
    type        = string
    teams       = list(string)
    description = optional(string)
    params_json = optional(string, "{}")
    key_version = optional(string, "1")
  }))

  default = {
    openai-general = {
      type        = "OpenAI"
      description = "General purpose models, every team"
      teams       = ["fraud-analytics", "customer-support"]
      params_json = "{\"cachingEnabled\": true}"
    }
    anthropic-support = {
      type        = "Anthropic"
      description = "Support assistants only"
      teams       = ["customer-support"]
    }
    bedrock-fraud = {
      type        = "Bedrock"
      description = "Models that stay inside the cloud account"
      teams       = ["fraud-analytics"]
      params_json = "{\"region\": \"us-east-1\"}"
    }
  }

  validation {
    condition = alltrue(flatten([
      for connection in var.llm_connections : [for team in connection.teams : contains(keys(var.teams), team)]
    ]))
    error_message = "A connection names a team that is not in var.teams."
  }

  validation {
    condition     = alltrue([for connection in var.llm_connections : can(keys(jsondecode(connection.params_json)))])
    error_message = "Each connection's params_json must be a JSON object."
  }
}

variable "llm_api_keys" {
  description = <<-EOT
    Provider keys, keyed by connection name. A key is needed on the run that
    creates its connection and on a run that changes the connection's
    `key_version`, and on no other. Leave out a connection whose type takes
    no key.

    The variable is ephemeral: Terraform uses the value while it runs and
    keeps it nowhere. Give it from the environment or from your secret store,
    for example `TF_VAR_llm_api_keys='{"openai-general":"..."}'`.
  EOT
  type        = map(string)
  default     = {}
  sensitive   = true
  ephemeral   = true
}
