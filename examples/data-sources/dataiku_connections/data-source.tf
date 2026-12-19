data "dataiku_connections" "all" {}

# Connections anyone on the instance can use, which is worth a look on an
# instance that holds production credentials.
output "unrestricted_connections" {
  value = [for c in data.dataiku_connections.all.connections : c.name if c.usable_by == "ALL"]
}

output "connections_by_type" {
  value = {
    for c in data.dataiku_connections.all.connections : c.type => c.name...
  }
}
