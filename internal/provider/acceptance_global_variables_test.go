package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// testAccSeedGlobalVariables gives the instance global variables of its own
// before a test, and puts back whatever it had when the test ends.
//
// The variables are one document per instance, so a test that only ever saw
// an empty one could not tell a resource that restores what it replaced from
// one that clears everything.
func testAccSeedGlobalVariables(t *testing.T, seed map[string]any) *dataiku.Client {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	original, err := client.GlobalVariables(context.Background())
	if err != nil {
		t.Fatalf("reading the global variables before the test: %s", err)
	}
	if err := client.SetGlobalVariables(context.Background(), seed); err != nil {
		t.Fatalf("seeding the global variables: %s", err)
	}
	t.Cleanup(func() {
		if err := client.SetGlobalVariables(context.Background(), original); err != nil {
			t.Errorf("putting the instance's own global variables back: %s", err)
		}
	})
	return client
}

// checkGlobalVariablesAre compares what the instance holds with want.
func checkGlobalVariablesAre(client *dataiku.Client, want map[string]any) func(*terraform.State) error {
	return func(*terraform.State) error {
		got, err := client.GlobalVariables(context.Background())
		if err != nil {
			return err
		}
		if !jsonEqualValues(want, got) {
			return fmt.Errorf("the instance holds %s, want %s", compactJSON(got), compactJSON(want))
		}
		return nil
	}
}

func TestAccGlobalVariables(t *testing.T) {
	testAccSetup(t)
	seed := map[string]any{"owned_by_someone_else": "kept"}
	client := testAccSeedGlobalVariables(t, seed)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// Destroying must put back what was there, not leave Terraform's
		// values and not clear the document.
		CheckDestroy: checkGlobalVariablesAre(client, seed),
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_global_variables" "test" {
  variables = jsonencode({
    environment = "dev"
    bucket      = "acme-dev-data"
    retries     = 3
    debug       = true
    regions     = ["eu-west-1", "us-east-1"]
    warehouse   = { name = "analytics", size = "small" }
  })
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_global_variables.test", "id", "global_variables"),
					// Authoritative: the variable that was there is gone while
					// this resource manages the document.
					checkGlobalVariablesAre(client, map[string]any{
						"environment": "dev",
						"bucket":      "acme-dev-data",
						"retries":     3,
						"debug":       true,
						"regions":     []any{"eu-west-1", "us-east-1"},
						"warehouse":   map[string]any{"name": "analytics", "size": "small"},
					}),
				),
			},
			{
				// The same document, written differently. Key order and
				// spacing must not plan as a change.
				Config: `
resource "dataiku_global_variables" "test" {
  variables = <<-JSON
    {"warehouse": {"size": "small", "name": "analytics"},
     "regions": ["eu-west-1", "us-east-1"], "debug": true, "retries": 3,
     "bucket": "acme-dev-data", "environment": "dev"}
  JSON
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: `
resource "dataiku_global_variables" "test" {
  variables = jsonencode({
    environment = "prod"
    bucket      = "acme-prod-data"
  })
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_global_variables.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkGlobalVariablesAre(client, map[string]any{
					"environment": "prod",
					"bucket":      "acme-prod-data",
				}),
			},
			{
				ResourceName:      "dataiku_global_variables.test",
				ImportState:       true,
				ImportStateId:     "global_variables",
				ImportStateVerify: true,
			},
		},
	})
}

// A variable changed in the DSS interface has to show up as a change to
// undo, because this resource claims the whole document.
func TestAccGlobalVariablesPutBackAfterAChangeOutsideTerraform(t *testing.T) {
	testAccSetup(t)
	client := testAccSeedGlobalVariables(t, map[string]any{})

	config := `
resource "dataiku_global_variables" "test" {
  variables = jsonencode({ environment = "dev" })
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					err := client.SetGlobalVariables(context.Background(), map[string]any{
						"environment":   "dev",
						"added_by_hand": "x",
					})
					if err != nil {
						t.Fatalf("changing the variables out of band: %s", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_global_variables.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkGlobalVariablesAre(client, map[string]any{"environment": "dev"}),
			},
		},
	})
}

// DSS drops a null variable and answers 200. The plan has to refuse it,
// because the apply would otherwise report a document DSS does not hold.
func TestAccGlobalVariablesRejectANullVariable(t *testing.T) {
	testAccSetup(t)

	for name, variables := range map[string]string{
		"at the top":       `{ environment = "dev", bucket = null }`,
		"inside an object": `{ warehouse = { name = "analytics", size = null } }`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "dataiku_global_variables" "test" {
  variables = jsonencode(%s)
}
`, variables),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(`Null\s+global\s+variable`),
					},
				},
			})
		})
	}
}

// The plan cannot see every null. An object inside a list loses its null
// members too, and DSS still answers 200. Reading the document back is what
// catches it, and the variables that were there have to survive the attempt.
func TestAccGlobalVariablesReportWhatDSSDidNotStore(t *testing.T) {
	testAccSetup(t)
	seed := map[string]any{"owned_by_someone_else": "kept"}
	client := testAccSeedGlobalVariables(t, seed)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_global_variables" "test" {
  variables = jsonencode({
    endpoints = [{ name = "primary", port = null }]
  })
}
`,
				ExpectError: regexp.MustCompile(`did\s+not\s+store\s+the\s+global\s+variables\s+as\s+sent`),
			},
		},
	})

	// Checked here and not in CheckDestroy, which the test framework skips
	// when a failed create has left nothing in state. A check that never runs
	// passed with the restore taken out.
	if err := checkGlobalVariablesAre(client, seed)(nil); err != nil {
		t.Errorf("after the refused apply: %s", err)
	}
}

// A resource that was imported never saw what the variables held before it,
// so destroying it must leave them alone instead of clearing them.
func TestAccGlobalVariablesImportedAreLeftInPlaceOnDestroy(t *testing.T) {
	testAccSetup(t)
	seed := map[string]any{"environment": "prod", "bucket": "acme-prod-data"}
	client := testAccSeedGlobalVariables(t, seed)

	config := `
resource "dataiku_global_variables" "test" {
  variables = jsonencode({
    environment = "prod"
    bucket      = "acme-prod-data"
  })
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkGlobalVariablesAre(client, seed),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "dataiku_global_variables.test",
				ImportState:        true,
				ImportStateId:      "global_variables",
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
