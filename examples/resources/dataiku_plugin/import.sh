# Plugins are imported by their id.
#
# DSS does not record where a plugin came from, so an imported plugin is
# treated as a store plugin. If it was installed from git, add
# git_repository_url and git_checkout to the configuration by hand; that
# plans a replacement, so do it when a reinstall is acceptable.
terraform import dataiku_plugin.sheets googlesheets
