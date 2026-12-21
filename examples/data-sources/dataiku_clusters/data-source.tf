data "dataiku_clusters" "all" {}

output "running_clusters" {
  value = [for c in data.dataiku_clusters.all.clusters : c.name if c.state == "RUNNING"]
}

# The ids that terraform import takes. A cluster's rights and parameters are
# not in this list, so do not write resource blocks from it: import one
# cluster and let terraform plan -generate-config-out write its block.
output "cluster_ids" {
  value = data.dataiku_clusters.all.ids
}
