# A cluster that already exists and that the DSS host can already reach: a
# kubeconfig on the host, and which of its contexts to use. Nothing is
# started, because there is nothing for DSS to start.
resource "dataiku_cluster" "analytics" {
  name = "analytics"

  settings_json = jsonencode({
    containerSettings = {
      executionConfigsGenericOverrides = {
        kubeConfigPath = "/home/dataiku/.kube/config"
        kubeCtlContext = "analytics"
      }
    }
  })

  permission {
    group = "data_team"
    use   = true
  }
}

# Make it the cluster every project runs on unless the project says otherwise.
# Reading the id off the resource also gets the order right in both
# directions: the cluster is created before it is named here, and on a
# destroy this stops naming it before it is deleted.
resource "dataiku_container_settings" "instance" {
  default_k8s_cluster_id = dataiku_cluster.analytics.id
}

# A cluster type from a plugin, here the "attach" type of Dataiku's GKE
# plugin. The plugin has to be installed, with its code environment: without
# one, starting the cluster fails with "No module named 'google'".
#
# The GKE plugin runs gcloud and kubectl on the DSS host, and asks the
# Compute Engine metadata server where it is, so DSS has to be on a Compute
# Engine instance. The first start binds cluster-admin to the host's account
# in the cluster, which takes roles/container.admin.
resource "dataiku_plugin" "gke" {
  plugin_id          = "gke-clusters"
  python_interpreter = "PYTHON312"
}

resource "dataiku_cluster" "gke" {
  name = "analytics-gke"
  type = "pycluster_${dataiku_plugin.gke.plugin_id}_attach-gke-cluster"

  # The parameters are the plugin's own, and DSS checks none of them. The
  # dependable way to find the right ones is to create one cluster of the
  # type by hand in DSS, import it, and read config_json from the state.
  config_json = jsonencode({
    clusterId = "analytics"

    # A parameter the plugin declares as a preset has this shape. Written
    # flat, as { zone = "..." }, DSS stores it and hands the plugin an empty
    # connection, which then looks in the project and zone of the DSS host.
    connectionInfo = {
      mode                = "INLINE"
      inlinedConfig       = { zone = "europe-west1-b" }
      inlinedPluginConfig = {}
    }
  })

  # Starting is when the plugin attaches to the cluster. Left out, Terraform
  # defines the cluster and leaves starting it to someone else.
  started = true
}
