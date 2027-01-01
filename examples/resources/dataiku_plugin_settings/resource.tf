# The parameters a plugin takes once for the whole instance. Only the ones
# named here are managed; presets are dataiku_plugin_preset.
resource "dataiku_plugin_settings" "connector" {
  plugin_id = dataiku_plugin.connector.plugin_id

  config_json = jsonencode({
    apiEndpoint = "https://api.example.com"
    maxRetries  = 3
  })
}
