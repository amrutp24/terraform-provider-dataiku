# A plugin from the Dataiku store, with the code environment it needs.
#
# The store has no versions to pin: this installs whatever is current. Change
# update_trigger later to move to the store's current version.
resource "dataiku_plugin" "sheets" {
  plugin_id = "googlesheets"

  # Most plugins do nothing until their code environment exists. The
  # interpreter has to be one the DSS host has installed.
  python_interpreter = "PYTHON312"

  update_trigger = "2026-11-30"
}

# The other way to install the same plugin: from its git repository, pinned
# to a tag. Use one or the other for a given plugin, not both. plugin_id has
# to be the id in the repository's plugin.json, because that is what DSS
# installs it as.
resource "dataiku_plugin" "sheets_pinned" {
  plugin_id          = "googlesheets"
  git_repository_url = "https://github.com/dataiku/dss-plugin-googlesheets"
  git_checkout       = "v1.2.0"
}
