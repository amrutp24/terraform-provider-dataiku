# Give one group read access to a project. Every other grant on the project,
# including ones made in the DSS interface, is left alone.
resource "dataiku_project_grant" "analysts" {
  project_key = dataiku_project.analytics.project_key
  group       = dataiku_group.analysts.name

  read_project_content = true
  read_dashboards      = true
}

# Give the support team access to every project on the instance. DSS has no
# permissions on project folders that projects inherit, so this is done
# project by project.
data "dataiku_projects" "all" {}

resource "dataiku_project_grant" "support" {
  for_each = toset(data.dataiku_projects.all.project_keys)

  project_key = each.value
  group       = "support"

  read_project_content = true
  read_dashboards      = true
  run_scenarios        = true
}

# A grant to a single user.
resource "dataiku_project_grant" "auditor" {
  project_key = dataiku_project.analytics.project_key
  user        = "ada"

  read_project_content = true
}
