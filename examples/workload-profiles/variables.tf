variable "dss_url" {
  description = "Base URL of the DSS instance, for example the dss_url output of a provisioning module."
  type        = string
}

variable "gke_cluster" {
  description = "Name of the GKE cluster to attach. The cluster in DSS takes the same name."
  type        = string
}

variable "gke_zone" {
  description = "Zone of the GKE cluster. Null means the zone of the DSS host."
  type        = string
  default     = null
}

variable "namespace" {
  description = "Kubernetes namespace the workloads run in. DSS creates it."
  type        = string
  default     = "dss-workloads"
}

variable "profiles" {
  description = <<-EOT
    The execution configurations to define, by name: CPU in cores and memory
    in MB, each as what the pod requests and the most it may use. A limit of
    -1 is no limit. One of them has to be called standard, which becomes the
    default.

    Fit the requests to the cluster. The defaults suit ordinary nodes of 2
    CPUs and 8 GB beside a pool of 4-CPU nodes and a pool of 32 GB nodes. On
    a cluster whose ordinary nodes also had 4 CPUs, a request of 3 ran on an
    ordinary node, because that much was free there.
  EOT
  type = map(object({
    cpu_request = number
    cpu_limit   = number
    mem_request = number
    mem_limit   = number
  }))
  default = {
    standard = { cpu_request = 0.5, cpu_limit = 1, mem_request = 1024, mem_limit = 2048 }
    high-cpu = { cpu_request = 3, cpu_limit = -1, mem_request = 1024, mem_limit = 2048 }
    high-mem = { cpu_request = 1, cpu_limit = -1, mem_request = 20480, mem_limit = 24576 }
  }

  validation {
    condition     = contains(keys(var.profiles), "standard")
    error_message = "profiles needs an entry called standard."
  }
}

variable "registry_url" {
  description = "Where DSS pushes the images it builds, for example us-central1-docker.pkg.dev/my-project/dss-images."
  type        = string
}

variable "python_interpreter" {
  description = "An interpreter the DSS host has. Ubuntu 24.04 ships 3.12 only."
  type        = string
  default     = "PYTHON312"
}

variable "packages" {
  description = "What the code environment installs, in requirements.txt form."
  type        = string
  default     = "scikit-learn==1.5.2"
}
