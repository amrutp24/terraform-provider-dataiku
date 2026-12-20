# Containerized execution with a profile per shape of workload: a GKE cluster
# attached to DSS, a registry for the images, and execution configurations
# for ordinary, CPU-heavy and memory-heavy jobs, with a code environment built
# for all of them.
#
# This is layer two. The cluster, its node pools and the registry exist
# already, the DSS host can reach them, and you have an API key. On Google
# Cloud the host is a Compute Engine instance whose service account holds
# roles/container.admin; the dataiku_cluster page says why.

terraform {
  required_version = ">= 1.5"

  required_providers {
    dataiku = {
      source  = "amrutp24/dataiku"
      version = ">= 0.11"
    }
  }
}

provider "dataiku" {
  host = var.dss_url
  # api_key comes from DATAIKU_API_KEY
}

# --------------------------------------------------------------------------
# The cluster
# --------------------------------------------------------------------------

# The cluster type comes from Dataiku's GKE plugin, which does nothing until
# its code environment exists.
resource "dataiku_plugin" "gke" {
  plugin_id          = "gke-clusters"
  python_interpreter = var.python_interpreter
}

resource "dataiku_cluster" "gke" {
  name = var.gke_cluster
  type = "pycluster_${dataiku_plugin.gke.plugin_id}_attach-gke-cluster"

  config_json = jsonencode({
    clusterId = var.gke_cluster

    # The plugin declares this parameter as a preset, and a preset has this
    # shape. An empty inlinedConfig means the project and zone of the DSS
    # host.
    connectionInfo = {
      mode                = "INLINE"
      inlinedConfig       = var.gke_zone == null ? {} : { zone = var.gke_zone }
      inlinedPluginConfig = {}
    }
  })

  # Attaching is what gives DSS a kubeconfig for the cluster.
  started = true
}

# --------------------------------------------------------------------------
# Where images are built and pushed
# --------------------------------------------------------------------------

resource "dataiku_container_image_build_config" "registry" {
  name = "registry"

  settings_json = jsonencode({
    baseImageType    = "EXEC"
    imageBuilderType = "DOCKER"

    dockerBuilderConfig = {
      pushConfigs = [
        {
          repositoryURL = var.registry_url
          # The host authenticates through a credential helper, so nothing
          # has to run before a push.
          prePushMode = "NONE"
        },
      ]
    }
  })
}

# --------------------------------------------------------------------------
# One execution configuration per shape of workload
# --------------------------------------------------------------------------

# A configuration cannot name a node pool: DSS accepts a node selector on one
# and does not put it on the pod. What it does send is these requests and
# limits, and Kubernetes puts the pod on a node where they fit. So a profile
# steers a workload only when its request is more than an ordinary node has
# free, and a node pool exists whose nodes are big enough and that scales from
# zero. The sizes are in var.profiles because they have to be fitted to the
# node pools of the cluster at hand.
resource "dataiku_container_execution_config" "profile" {
  for_each = var.profiles

  name = each.key

  settings_json = jsonencode({
    type             = "KUBERNETES"
    imageBuildConfig = dataiku_container_image_build_config.registry.name
    usableBy         = "ALL"
    allowedGroups    = []

    kubernetesRuntimeConfig = {
      kubernetesNamespace = var.namespace
      createNamespace     = true

      kubernetesResources = {
        cpuRequest   = each.value.cpu_request
        cpuLimit     = each.value.cpu_limit
        memRequestMB = each.value.mem_request
        memLimitMB   = each.value.mem_limit
      }
    }
  })
}

# --------------------------------------------------------------------------
# Which cluster, and which profile when a project does not choose
# --------------------------------------------------------------------------

resource "dataiku_container_settings" "instance" {
  default_k8s_cluster_id   = dataiku_cluster.gke.id
  default_execution_config = dataiku_container_execution_config.profile["standard"].name
}

# --------------------------------------------------------------------------
# A code environment that runs under every profile
# --------------------------------------------------------------------------

# A recipe that runs in a container needs its code environment in an image.
# Listing the profiles here is the "Build for" choice on the environment's
# Containers tab.
resource "dataiku_code_env" "workloads" {
  name = "workloads"
  lang = "PYTHON"

  python_interpreter      = var.python_interpreter
  install_core_packages   = true
  install_jupyter_support = false
  usable_by_all           = true

  packages = var.packages

  all_container_configs = false
  container_configs     = [for profile in dataiku_container_execution_config.profile : profile.name]

  install_packages_on_change = true

  # Images are pushed with what the cluster and the settings above provide.
  depends_on = [dataiku_container_settings.instance]
}

output "profiles" {
  description = "The execution configurations a recipe, notebook or scenario can be pointed at."
  value       = [for profile in dataiku_container_execution_config.profile : profile.name]
}
