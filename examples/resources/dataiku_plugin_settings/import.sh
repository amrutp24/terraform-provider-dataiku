# The id is the plugin identifier.
terraform import dataiku_plugin_settings.connector my-connector

# The import fills config_json with every parameter the plugin holds except
# the ones DSS stores encrypted.
