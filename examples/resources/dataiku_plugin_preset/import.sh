# <plugin_id>/<parameter_set>/<name>
terraform import dataiku_plugin_preset.sandbox_account eks-clusters/connection-info/sandbox-account

# The import fills config_json with the preset's parameters except the
# passwords, which DSS never returns.
