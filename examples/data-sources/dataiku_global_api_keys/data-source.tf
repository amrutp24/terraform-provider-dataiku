data "dataiku_global_api_keys" "all" {}

# Keys with administrator rights of their own. The secrets are not in the
# list: DSS returns a key's secret once, when the key is created.
output "admin_keys" {
  value = [
    for k in data.dataiku_global_api_keys.all.keys : {
      id         = k.id
      label      = k.label
      created_on = k.created_on
    } if k.admin
  ]
}
