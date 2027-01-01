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

// testAccProjectOutOfBand creates a project the way somebody would in the DSS
// interface, so that a test can show what a grant does to a project
// Terraform does not manage. It is deleted when the test ends.
func testAccProjectOutOfBand(t *testing.T) (*dataiku.Client, string) {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	key := randProjectKey(t)
	err = client.CreateProject(context.Background(), dataiku.CreateProjectRequest{
		ProjectKey: key,
		Name:       "Grant test",
		Owner:      "admin",
	})
	if err != nil {
		t.Fatalf("creating project %s: %s", key, err)
	}
	t.Cleanup(func() {
		err := client.DeleteProject(context.Background(), key, dataiku.DeleteProjectOptions{})
		if err != nil && !dataiku.IsNotFound(err) {
			t.Errorf("deleting project %s: %s", key, err)
		}
	})
	return client, key
}

// grantByHand adds or replaces one entry of a project's permissions behind
// Terraform's back. rights are the ones held; every other right is not.
func grantByHand(t *testing.T, client *dataiku.Client, projectKey, kind, name string, rights ...string) func() {
	return func() {
		err := client.UpdateProjectPermissions(context.Background(), projectKey, func(document map[string]any) error {
			entry := map[string]any{kind: name}
			for _, right := range rights {
				entry[right] = true
			}
			entries := []any{}
			for _, item := range projectGrantEntries(document) {
				if held, _ := item.(map[string]any)[kind].(string); held != name {
					entries = append(entries, item)
				}
			}
			document["permissions"] = append(entries, entry)
			return nil
		})
		if err != nil {
			t.Fatalf("granting %s %s rights on %s out of band: %s", kind, name, projectKey, err)
		}
	}
}

// checkProjectGrant compares the rights one group or user holds on the
// instance with want, which lists the rights held. No rights at all means
// there must be no entry.
func checkProjectGrant(client *dataiku.Client, projectKey, kind, name string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		document, err := client.ProjectPermissionsDocument(context.Background(), projectKey)
		if err != nil {
			return err
		}
		entry, _ := findProjectGrant(document, kind, name)
		if len(want) == 0 {
			if entry != nil {
				return fmt.Errorf("%s %s still has a grant on %s: %s", kind, name, projectKey, compactJSON(entry))
			}
			return nil
		}
		if entry == nil {
			return fmt.Errorf("%s %s has no grant on %s", kind, name, projectKey)
		}
		wanted := map[string]bool{}
		for _, right := range want {
			wanted[right] = true
		}
		for _, right := range projectGrantRights {
			if held, _ := entry[right.name].(bool); held != wanted[right.name] {
				return fmt.Errorf("%s %s on %s: %s is %t, want %t", kind, name, projectKey, right.name, held, wanted[right.name])
			}
		}
		return nil
	}
}

func TestAccProjectGrant(t *testing.T) {
	testAccSetup(t)
	client, key := testAccProjectOutOfBand(t)
	support := randName(t, "grp")
	others := randName(t, "grp")
	auditor := randName(t, "usr")
	someone := randName(t, "usr")

	// Access people gave by hand, which is none of Terraform's business.
	grantByHand(t, client, key, "group", others, "readProjectContent", "writeProjectContent")()
	grantByHand(t, client, key, "user", someone, "readDashboards")()
	handMade := resource.ComposeAggregateTestCheckFunc(
		checkProjectGrant(client, key, "group", others, "readProjectContent", "writeProjectContent"),
		checkProjectGrant(client, key, "user", someone, "readDashboards"),
	)

	config := func(supportRights string) string {
		return fmt.Sprintf(`
resource "dataiku_project_grant" "support" {
  project_key = %[1]q
  group       = %[2]q
%[4]s
}

resource "dataiku_project_grant" "auditor" {
  project_key = %[1]q
  user        = %[3]q

  read_project_content = true
  read_dashboards      = true
}
`, key, support, auditor, supportRights)
	}
	first := config("  read_project_content = true\n  run_scenarios        = true")
	second := config("  read_project_content  = true\n  write_project_content = true")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// The project outlives the grants here, so what a destroy leaves on
		// it can be looked at: the two grants gone, the hand-made ones not.
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			checkProjectGrant(client, key, "group", support),
			checkProjectGrant(client, key, "user", auditor),
			handMade,
		),
		Steps: []resource.TestStep{
			{
				Config: first,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_project_grant.support", "id", key+"/group/"+support),
					resource.TestCheckResourceAttr("dataiku_project_grant.support", "run_scenarios", "true"),
					resource.TestCheckResourceAttr("dataiku_project_grant.support", "admin", "false"),
					resource.TestCheckResourceAttr("dataiku_project_grant.auditor", "id", key+"/user/"+auditor),
					checkProjectGrant(client, key, "group", support, "readProjectContent", "runScenarios"),
					checkProjectGrant(client, key, "user", auditor, "readProjectContent", "readDashboards"),
					handMade,
				),
			},
			{
				Config: first,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: second,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_project_grant.support", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("dataiku_project_grant.auditor", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkProjectGrant(client, key, "group", support, "readProjectContent", "writeProjectContent"),
					checkProjectGrant(client, key, "user", auditor, "readProjectContent", "readDashboards"),
					handMade,
				),
			},
			{
				// A grant somebody else makes on the project is not drift.
				PreConfig: grantByHand(t, client, key, "group", randName(t, "grp"), "readDashboards"),
				Config:    second,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A change to the grant this resource manages is.
				PreConfig: grantByHand(t, client, key, "group", support, "admin"),
				Config:    second,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_project_grant.support", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkProjectGrant(client, key, "group", support, "readProjectContent", "writeProjectContent"),
					handMade,
				),
			},
			{
				ResourceName:      "dataiku_project_grant.support",
				ImportState:       true,
				ImportStateId:     key + "/group/" + support,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "dataiku_project_grant.auditor",
				ImportState:       true,
				ImportStateId:     key + "/user/" + auditor,
				ImportStateVerify: true,
			},
		},
	})
}

// A grant that was already there is replaced, and comes back when the
// resource is destroyed. Terraform never leaves a project with less access
// than it found.
func TestAccProjectGrantPutsBackTheGrantItReplaced(t *testing.T) {
	testAccSetup(t)
	client, key := testAccProjectOutOfBand(t)
	support := randName(t, "grp")

	grantByHand(t, client, key, "group", support, "readDashboards")()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkProjectGrant(client, key, "group", support, "readDashboards"),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_project_grant" "support" {
  project_key          = %[1]q
  group                = %[2]q
  read_project_content = true
}
`, key, support),
				Check: checkProjectGrant(client, key, "group", support, "readProjectContent"),
			},
			{
				// An update replaces the resource's own grant. What is put
				// back at the end must still be what was there before
				// Terraform, not what this step replaced.
				Config: fmt.Sprintf(`
resource "dataiku_project_grant" "support" {
  project_key = %[1]q
  group       = %[2]q
  admin       = true
}
`, key, support),
				Check: checkProjectGrant(client, key, "group", support, "admin"),
			},
		},
	})
}

// A project's permissions are one document that is replaced whole. Terraform
// applies these in parallel, and without a lock each would read the list,
// add its own entry and write it back over the others.
func TestAccProjectGrantManyOnOneProject(t *testing.T) {
	testAccSetup(t)
	client, key := testAccProjectOutOfBand(t)
	prefix := randName(t, "grp")

	var present, absent []resource.TestCheckFunc
	for i := 0; i < 12; i++ {
		group := fmt.Sprintf("%s-%d", prefix, i)
		present = append(present, checkProjectGrant(client, key, "group", group, "readDashboards"))
		absent = append(absent, checkProjectGrant(client, key, "group", group))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(absent...),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_project_grant" "many" {
  count           = 12
  project_key     = %[1]q
  group           = "%[2]s-${count.index}"
  read_dashboards = true
}
`, key, prefix),
				Check: resource.ComposeAggregateTestCheckFunc(present...),
			},
		},
	})
}

func TestAccProjectGrantRefuseAtPlan(t *testing.T) {
	cases := map[string]struct {
		grantee string
		message string
	}{
		"a group and a user": {
			grantee: "group = \"support\"\n  user = \"ada\"",
			message: `(?s)Invalid Attribute Combination.*group.*user`,
		},
		"neither": {
			grantee: "",
			message: `(?s)(Missing Attribute Configuration|Invalid Attribute Combination).*group.*user`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testAccSetup(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "dataiku_project_grant" "test" {
  project_key = "ANALYTICS"
  %s
  read_dashboards = true
}
`, tc.grantee),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(tc.message),
					},
				},
			})
		})
	}
}

func TestAccProjectGrantImportRefusals(t *testing.T) {
	testAccSetup(t)
	_, key := testAccProjectOutOfBand(t)

	cases := map[string]struct {
		id      string
		message string
	}{
		"an id with no kind": {
			id:      key + "/support",
			message: `Invalid import id`,
		},
		"a kind DSS does not have": {
			id:      key + "/role/support",
			message: `Invalid import id`,
		},
		"a grant that is not there": {
			id:      key + "/group/nobody-has-this-grant",
			message: `(?i)cannot import non-existent`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "dataiku_project_grant" "test" {
  project_key     = %q
  group           = "support"
  read_dashboards = true
}
`, key),
						ResourceName:  "dataiku_project_grant.test",
						ImportState:   true,
						ImportStateId: tc.id,
						ExpectError:   regexp.MustCompile(tc.message),
					},
				},
			})
		})
	}
}

// dataiku_project_permissions owns the grants to groups. A grant to one user
// sits in the same list, and replacing the list with the groups alone used to
// remove it.
func TestAccProjectPermissionsKeepGrantsToUsers(t *testing.T) {
	testAccSetup(t)
	client, key := testAccProjectOutOfBand(t)
	group := randName(t, "grp")
	stray := randName(t, "grp")
	someone := randName(t, "usr")

	grantByHand(t, client, key, "user", someone, "readProjectContent", "readDashboards")()
	grantByHand(t, client, key, "group", stray, "admin")()
	userGrant := checkProjectGrant(client, key, "user", someone, "readProjectContent", "readDashboards")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// Destroying clears the groups and still leaves the user.
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			checkProjectGrant(client, key, "group", group),
			userGrant,
		),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_project_permissions" "test" {
  project_key = %[1]q

  permission {
    group                = %[2]q
    read_project_content = true
  }
}
`, key, group),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_project_permissions.test", "permission.#", "1"),
					checkProjectGrant(client, key, "group", group, "readProjectContent"),
					// It is authoritative for groups: the one made by hand
					// goes.
					checkProjectGrant(client, key, "group", stray),
					userGrant,
				),
			},
			{
				Config: fmt.Sprintf(`
resource "dataiku_project_permissions" "test" {
  project_key = %[1]q

  permission {
    group                = %[2]q
    read_project_content = true
  }
}
`, key, group),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
