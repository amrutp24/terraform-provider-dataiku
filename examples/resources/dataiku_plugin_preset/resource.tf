resource "dataiku_plugin" "eks" {
  plugin_id = "eks-clusters"
}

# The AWS connection the EKS plugin uses, as a preset of its
# "connection-info" parameter set. Referring to the plugin resource makes
# Terraform install the plugin first.
resource "dataiku_plugin_preset" "sandbox_account" {
  plugin_id     = dataiku_plugin.eks.plugin_id
  parameter_set = "connection-info"
  name          = "sandbox-account"
  description   = "Sandbox AWS account, eu-west-1"

  config_json = jsonencode({
    accessKey = "AKIAEXAMPLEEXAMPLE"
    region    = "eu-west-1"
  })

  # Password parameters. Not written to plan or state; bump the version to
  # send a rotated secret.
  secret_config_json_wo = jsonencode({
    secretKey = var.aws_secret_key
  })
  secret_config_json_wo_version = "1"

  usable_by_groups = ["data-engineers"]
}

# A preset with no secrets, usable by everyone.
resource "dataiku_plugin_preset" "private_subnets" {
  plugin_id     = dataiku_plugin.eks.plugin_id
  parameter_set = "networking-settings"
  name          = "private-subnets"

  config_json = jsonencode({
    subnets           = ["subnet-0a1b2c3d", "subnet-4e5f6a7b"]
    privateNetworking = true
  })

  usable_by_all = true
}

variable "aws_secret_key" {
  type      = string
  sensitive = true
}
