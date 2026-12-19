# The instance's global variables, which every project can read as ${name}.
# Keeping the values that differ between instances here is what lets the same
# project run unchanged on each of them.
#
# This is authoritative: a variable added in the DSS interface is removed on
# the next apply. There is one document per instance, so declare it once.
resource "dataiku_global_variables" "instance" {
  variables = jsonencode({
    environment = "production"
    data_bucket = "acme-prod-data"
    retries     = 3
    regions     = ["eu-west-1", "us-east-1"]
    warehouse = {
      name = "analytics"
      size = "large"
    }
  })
}
