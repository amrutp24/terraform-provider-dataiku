package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// Somebody deletes an object in the DSS interface that Terraform made. The
// next plan should offer to make it again. DSS does not answer 404 for most
// missing objects: on 15.2.0 a missing connection is a 400, a missing code
// environment a 500 and a missing project a 403. Where the provider reads
// one of those as a failure, every plan from then on stops at the refresh,
// and the only way out is to remove the object from state by hand.
//
// Each test below makes the object, deletes it behind Terraform's back, and
// expects a plan that creates it.

func testAccDeletedOutside(t *testing.T, address, config string, deleteIt func(*dataiku.Client) error) {
	t.Helper()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					client, err := testAccAdminClient()
					if err != nil {
						t.Fatal(err)
					}
					if err := deleteIt(client); err != nil {
						t.Fatalf("deleting %s out of band: %s", address, err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

func TestAccConnectionRecreatedWhenDeletedOutsideTerraform(t *testing.T) {
	testAccSetup(t)
	name := randName(t, "conn")

	testAccDeletedOutside(t, "dataiku_connection.test", fmt.Sprintf(`
resource "dataiku_connection" "test" {
  name = %[1]q
  type = "PostgreSQL"

  params_json = jsonencode({
    host = "db.example.com"
    port = "5432"
  })
}
`, name), func(client *dataiku.Client) error {
		return client.DeleteConnection(context.Background(), name)
	})
}

func TestAccProjectRecreatedWhenDeletedOutsideTerraform(t *testing.T) {
	testAccSetup(t)
	key := randProjectKey(t)

	testAccDeletedOutside(t, "dataiku_project.test", fmt.Sprintf(`
resource "dataiku_project" "test" {
  project_key = %[1]q
  name        = "Deleted outside Terraform"
  owner       = "admin"
}
`, key), func(client *dataiku.Client) error {
		return client.DeleteProject(context.Background(), key, dataiku.DeleteProjectOptions{})
	})
}

func TestAccGroupRecreatedWhenDeletedOutsideTerraform(t *testing.T) {
	testAccSetup(t)
	name := randName(t, "grp")

	testAccDeletedOutside(t, "dataiku_group.test", fmt.Sprintf(`
resource "dataiku_group" "test" {
  name = %[1]q
}
`, name), func(client *dataiku.Client) error {
		return client.DeleteGroup(context.Background(), name)
	})
}

func TestAccCodeEnvRecreatedWhenDeletedOutsideTerraform(t *testing.T) {
	testAccSetup(t)
	name := randName(t, "env")

	testAccDeletedOutside(t, "dataiku_code_env.test", fmt.Sprintf(`
resource "dataiku_code_env" "test" {
  name               = %[1]q
  lang               = "PYTHON"
  python_interpreter = %[2]q
}
`, name, testAccPythonInterpreter(t)), func(client *dataiku.Client) error {
		return client.DeleteCodeEnv(context.Background(), "PYTHON", name)
	})
}

// A project takes what is inside it along. Its permissions, variables and
// scenarios are resources of their own, each reads the instance on refresh,
// and each gets the same 403 the project does.
func TestAccProjectContentsRecreatedWhenProjectDeletedOutsideTerraform(t *testing.T) {
	fake := testAccSetup(t)
	key := randProjectKey(t)
	group := randName(t, "grp")

	// A Python scenario needs a licence that covers one, so on a real
	// instance without it the scenario is left out and the rest still runs.
	withScenario := fake != nil || testAccLicenseFeature(t, "advancedScenarioStepsAllowed")

	config := fmt.Sprintf(`
resource "dataiku_group" "team" {
  name = %[2]q
}

resource "dataiku_project" "test" {
  project_key = %[1]q
  name        = "Deleted outside Terraform"
  owner       = "admin"
}

resource "dataiku_project_permissions" "test" {
  project_key = dataiku_project.test.project_key

  permission {
    group                = dataiku_group.team.name
    read_project_content = true
  }
}

resource "dataiku_project_variables" "test" {
  project_key = dataiku_project.test.project_key
  standard    = jsonencode({ threshold = "0.8" })
}
`, key, group)

	recreated := []plancheck.PlanCheck{
		plancheck.ExpectResourceAction("dataiku_project.test", plancheck.ResourceActionCreate),
		plancheck.ExpectResourceAction("dataiku_project_permissions.test", plancheck.ResourceActionCreate),
		plancheck.ExpectResourceAction("dataiku_project_variables.test", plancheck.ResourceActionCreate),
	}
	if withScenario {
		config += `
resource "dataiku_scenario" "test" {
  project_key = dataiku_project.test.project_key
  name        = "Retrain"
  type        = "custom_python"
  script      = "pass"
}
`
		recreated = append(recreated,
			plancheck.ExpectResourceAction("dataiku_scenario.test", plancheck.ResourceActionCreate))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					client, err := testAccAdminClient()
					if err != nil {
						t.Fatal(err)
					}
					if err := client.DeleteProject(context.Background(), key, dataiku.DeleteProjectOptions{}); err != nil {
						t.Fatalf("deleting the project out of band: %s", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: recreated,
				},
			},
		},
	})
}
