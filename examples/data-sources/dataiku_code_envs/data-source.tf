data "dataiku_code_envs" "all" {}

# The ids are what terraform import takes for dataiku_code_env.
output "code_env_ids" {
  value = data.dataiku_code_envs.all.ids
}

# Environments people built, as opposed to the ones plugins made for
# themselves.
output "design_code_envs" {
  value = [
    for e in data.dataiku_code_envs.all.code_envs : e.name
    if e.deployment_mode == "DESIGN_MANAGED"
  ]
}
