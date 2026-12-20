# Clusters are imported by their id, which is not always their name. The
# dataiku_clusters data source lists both.
#
# The cluster's parameters arrive in config_json, all of them: an import
# cannot tell which are credentials. Move those to secret_config_json
# afterwards. Its settings are not imported; settings_json manages only the
# fields it names, so add the ones you want Terraform to own.
terraform import dataiku_cluster.analytics analytics
