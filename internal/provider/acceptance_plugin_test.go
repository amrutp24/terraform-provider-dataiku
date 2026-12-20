package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// The plugin these tests install. It is small, it is in the Dataiku store,
// its repository is public, and it declares a code environment, which is
// everything the resource has to deal with.
const (
	testAccPluginID      = "googlesheets"
	testAccPluginRepo    = "https://github.com/dataiku/dss-plugin-googlesheets"
	testAccPluginOldTag  = "v1.2.0"
	testAccPluginOldVers = "1.2.0"
)

// testAccPluginSetup makes sure the test plugin is not on the instance, and
// refuses to run where it already is: a plugin somebody installed on a real
// instance is not this suite's to remove.
func testAccPluginSetup(t *testing.T) *fakeDSS {
	t.Helper()
	fake := testAccSetup(t)

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	_, found, err := client.GetPlugin(context.Background(), testAccPluginID)
	if err != nil {
		t.Fatalf("listing plugins: %s", err)
	}
	if found {
		t.Skipf("the plugin %s is already installed on this instance, and these tests install and delete it", testAccPluginID)
	}
	return fake
}

// pluginCodeEnvs lists the code environments DSS built for the test plugin.
// There should never be more than one: building a second time does not
// replace the first, it adds another with a suffix.
func pluginCodeEnvs(client *dataiku.Client) ([]string, error) {
	envs, err := client.ListCodeEnvs(context.Background())
	if err != nil {
		return nil, err
	}
	var names []string
	for _, env := range envs {
		if strings.HasPrefix(env.EnvName, "plugin_"+testAccPluginID) {
			names = append(names, env.EnvName)
		}
	}
	return names, nil
}

func checkPluginGone(_ *terraform.State) error {
	client, err := testAccAdminClient()
	if err != nil {
		return err
	}
	if _, found, err := client.GetPlugin(context.Background(), testAccPluginID); err != nil {
		return err
	} else if found {
		return fmt.Errorf("the plugin is still installed after the resource was destroyed")
	}
	envs, err := pluginCodeEnvs(client)
	if err != nil {
		return err
	}
	if len(envs) > 0 {
		return fmt.Errorf("the plugin is gone and its code environments are not: %v", envs)
	}
	return nil
}

// assertPluginGone is for after resource.Test returns, in a test that ends on
// a create that fails at the build. The plugin is installed by then, and the
// destroy at the end of the test removes it only if the create recorded it
// first. CheckDestroy cannot tell whether it did: the test framework skips
// CheckDestroy when nothing is in state, which is what a create that recorded
// nothing leaves behind.
func assertPluginGone(t *testing.T) {
	t.Helper()
	if err := checkPluginGone(nil); err != nil {
		t.Errorf("after a create that failed at the build: %s", err)
	}
}

// checkPluginHasOneCodeEnv is the assertion that the environment in state is
// real, is the one the plugin uses, and is the only one.
func checkPluginHasOneCodeEnv(resourceName string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s is not in state", resourceName)
		}
		want := rs.Primary.Attributes["code_env_name"]
		if want == "" {
			return fmt.Errorf("%s has no code_env_name", resourceName)
		}
		client, err := testAccAdminClient()
		if err != nil {
			return err
		}
		settings, err := client.GetPluginSettings(context.Background(), testAccPluginID)
		if err != nil {
			return err
		}
		if got, _ := settings["codeEnvName"].(string); got != want {
			return fmt.Errorf("state says the plugin uses %q and the plugin's settings say %q", want, got)
		}
		envs, err := pluginCodeEnvs(client)
		if err != nil {
			return err
		}
		if len(envs) != 1 || envs[0] != want {
			return fmt.Errorf("want exactly one code environment, %q, and the instance has %v", want, envs)
		}
		return nil
	}
}

func TestAccPlugin(t *testing.T) {
	fake := testAccPluginSetup(t)
	interpreter := testAccPythonInterpreter(t)

	var version string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkPluginGone,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id = %[1]q
}
`, testAccPluginID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_plugin.test", "id", testAccPluginID),
					resource.TestMatchResourceAttr("dataiku_plugin.test", "version", regexp.MustCompile(`^\d+\.\d+`)),
					resource.TestCheckNoResourceAttr("dataiku_plugin.test", "code_env_name"),
					resource.TestCheckResourceAttr("dataiku_plugin.test", "force_delete", "false"),
					rememberAPIKeyAttr("dataiku_plugin.test", "version", &version),
				),
			},
			{
				// Adding an interpreter to a plugin with no code environment
				// builds one where it stands.
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = %[1]q
  python_interpreter = %[2]q
}
`, testAccPluginID, interpreter),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkPluginHasOneCodeEnv("dataiku_plugin.test"),
			},
			{
				// An update from the store rebuilds the environment it has.
				// It must not build another.
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = %[1]q
  python_interpreter = %[2]q
  update_trigger     = "second"
}
`, testAccPluginID, interpreter),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPluginHasOneCodeEnv("dataiku_plugin.test"),
					checkAPIKeyAttrIs("dataiku_plugin.test", "version", &version, true),
					func(_ *terraform.State) error {
						if fake == nil {
							return nil
						}
						// The store already had this version, so nothing a read
						// returns shows whether the update was asked for.
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if fake.pluginStoreUpdates != 1 {
							return fmt.Errorf("update_trigger changed and DSS was asked to update from the store %d times, want 1", fake.pluginStoreUpdates)
						}
						if fake.pluginCodeEnvUpdates != 1 {
							return fmt.Errorf("the plugin was updated and its code environment was rebuilt %d times, want 1", fake.pluginCodeEnvUpdates)
						}
						return nil
					},
				),
			},
			{
				// A change that has nothing to do with the code. The plugin
				// has an environment and an interpreter in configuration, and
				// that must not be read as a reason to build another.
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = %[1]q
  python_interpreter = %[2]q
  update_trigger     = "second"
  force_delete       = true
}
`, testAccPluginID, interpreter),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_plugin.test", "force_delete", "true"),
					checkPluginHasOneCodeEnv("dataiku_plugin.test"),
					func(_ *terraform.State) error {
						if fake == nil {
							return nil
						}
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if fake.pluginStoreUpdates != 1 || fake.pluginCodeEnvUpdates != 1 {
							return fmt.Errorf("an edit to force_delete updated the plugin or rebuilt its environment (store updates %d, rebuilds %d)",
								fake.pluginStoreUpdates, fake.pluginCodeEnvUpdates)
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "dataiku_plugin.test",
				ImportState:       true,
				ImportStateId:     testAccPluginID,
				ImportStateVerify: true,
				// DSS does not record how a plugin was installed or what its
				// environment was built with, so neither survives an import.
				// force_delete is in neither list on purpose: nothing on the
				// instance holds it, so the import has to supply the default
				// or the first plan afterwards shows a change. It is true in
				// state here, which an import cannot know, hence the ignore.
				ImportStateVerifyIgnore: []string{"python_interpreter", "update_trigger", "force_delete"},
			},
			{
				// A different interpreter means a different environment, and
				// the only way to get one is to start again. The interpreter
				// here is one no current host has, so the replacement gets as
				// far as the build and stops, which also shows the plugin was
				// reinstalled rather than edited.
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = %[1]q
  python_interpreter = "PYTHON36"
  update_trigger     = "second"
  force_delete       = true
}
`, testAccPluginID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin.test", plancheck.ResourceActionReplace),
					},
				},
				ExpectError: regexp.MustCompile(`(?s)Unable\s+to\s+build\s+the\s+Dataiku\s+plugin's\s+code\s+environment`),
			},
		},
	})

	assertPluginGone(t)
}

func TestAccPluginFromGit(t *testing.T) {
	testAccPluginSetup(t)

	config := func(checkout string) string {
		return fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = %[1]q
  git_repository_url = %[2]q
  git_checkout       = %[3]q
}
`, testAccPluginID, testAccPluginRepo, checkout)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkPluginGone,
		Steps: []resource.TestStep{
			{
				// A tag is how a version gets pinned, which the store cannot do.
				Config: config(testAccPluginOldTag),
				Check:  resource.TestCheckResourceAttr("dataiku_plugin.test", "version", testAccPluginOldVers),
			},
			{
				Config: config("master"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("dataiku_plugin.test", "version", regexp.MustCompile(`^\d+\.\d+`)),
					func(state *terraform.State) error {
						if got := state.RootModule().Resources["dataiku_plugin.test"].Primary.Attributes["version"]; got == testAccPluginOldVers {
							return fmt.Errorf("the checkout moved to master and the version is still %s", got)
						}
						return nil
					},
				),
			},
			{
				// A checkout that does not exist fails inside the task DSS
				// runs, and the poll for that task is what reports it.
				Config:      config("no-such-ref-xyz"),
				ExpectError: regexp.MustCompile(`(?s)Unable\s+to\s+update\s+Dataiku\s+plugin.*no-such-ref-xyz`),
			},
		},
	})
}

// A git install takes its id from the repository's plugin.json. Name the
// resource anything else and DSS installs the plugin happily under its real
// id, which is not the one Terraform is about to record.
func TestAccPluginFromGitUnderTheWrongID(t *testing.T) {
	testAccPluginSetup(t)

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	// The plugin does get installed, under its own id, and the provider says
	// so and leaves it. Removing it is this test's job.
	t.Cleanup(func() {
		if _, found, _ := client.GetPlugin(context.Background(), testAccPluginID); found {
			if err := client.DeletePlugin(context.Background(), testAccPluginID, true); err != nil {
				t.Logf("could not remove the plugin this test caused to be installed: %s", err)
			}
		}
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = "not-what-the-repository-calls-it"
  git_repository_url = %[1]q
  git_checkout       = "master"
}
`, testAccPluginRepo),
				ExpectError: regexp.MustCompile(`(?s)missing\s+after\s+installation.*plugin\.json`),
			},
		},
	})
}

// An imported plugin has to plan clean against a configuration that names
// nothing but its id.
func TestAccPluginImportPlansClean(t *testing.T) {
	testAccPluginSetup(t)

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.InstallPluginFromStore(context.Background(), testAccPluginID); err != nil {
		t.Fatalf("installing the plugin out of band: %s", err)
	}
	t.Cleanup(func() {
		if _, found, _ := client.GetPlugin(context.Background(), testAccPluginID); found {
			_ = client.DeletePlugin(context.Background(), testAccPluginID, true)
		}
	})

	config := fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id = %[1]q
}
`, testAccPluginID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "dataiku_plugin.test",
				ImportState:        true,
				ImportStateId:      testAccPluginID,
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

// DSS answers 200 to an install it refuses. The refusal is in the result of
// the task, and a provider that only looked at the status would record a
// plugin that was never installed.
func TestAccPluginRejectsAnIDTheStoreDoesNotHave(t *testing.T) {
	testAccSetup(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_plugin" "test" {
  plugin_id = "no-such-plugin-xyz"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Unable\s+to\s+install\s+Dataiku\s+plugin.*no-such-plugin-xyz`),
			},
		},
	})
}

func TestAccPluginAlreadyInstalledSaysToImport(t *testing.T) {
	testAccPluginSetup(t)

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.InstallPluginFromStore(context.Background(), testAccPluginID); err != nil {
		t.Fatalf("installing the plugin out of band: %s", err)
	}
	t.Cleanup(func() {
		if err := client.DeletePlugin(context.Background(), testAccPluginID, true); err != nil {
			t.Logf("could not remove the plugin installed for this test: %s", err)
		}
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id = %[1]q
}
`, testAccPluginID),
				// Terraform wraps the message, so the words can be a line apart.
				ExpectError: regexp.MustCompile(`(?s)already\s+installed.*terraform\s+import\s+dataiku_plugin`),
			},
		},
	})

	// Refusing must leave the plugin somebody else installed where it was.
	if _, found, err := client.GetPlugin(context.Background(), testAccPluginID); err != nil {
		t.Fatal(err)
	} else if !found {
		t.Error("the plugin that was already installed is gone after the provider refused to take it over")
	}
}

// Building a code environment answers 200 and names the environment whether
// or not it was built. An interpreter the host does not have is the usual
// reason it was not.
func TestAccPluginReportsACodeEnvThatFailedToBuild(t *testing.T) {
	testAccPluginSetup(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkPluginGone,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id          = %[1]q
  python_interpreter = "PYTHON36"
}
`, testAccPluginID),
				ExpectError: regexp.MustCompile(`(?s)Unable\s+to\s+build\s+the\s+Dataiku\s+plugin's\s+code\s+environment.*PYTHON36`),
			},
		},
	})

	// The plugin is installed and has no environment. It has to be in state
	// all the same, or nothing removes it.
	assertPluginGone(t)
}

// Reading the settings of a plugin that is not installed answers 403 and
// deleting one answers 500. Neither says "not found", so the provider has to
// decide from the list, or a plugin removed in the DSS interface would fail
// every later plan.
func TestAccPluginRecreatedWhenRemovedOutsideTerraform(t *testing.T) {
	testAccPluginSetup(t)

	config := fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id = %[1]q
}
`, testAccPluginID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkPluginGone,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					client, err := testAccAdminClient()
					if err != nil {
						t.Fatal(err)
					}
					if err := client.DeletePlugin(context.Background(), testAccPluginID, true); err != nil {
						t.Fatalf("deleting the plugin out of band: %s", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin.test", plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

func TestAccPluginRejectsHalfAGitSource(t *testing.T) {
	testAccSetup(t)

	for name, body := range map[string]string{
		"a repository with no checkout": `git_repository_url = "https://example.com/plugin.git"`,
		"a checkout with no repository": `git_checkout = "v1.0.0"`,
		"a store trigger on a git plugin": `git_repository_url = "https://example.com/plugin.git"
  git_checkout       = "v1.0.0"
  update_trigger     = "x"`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "dataiku_plugin" "test" {
  plugin_id = "never-installed"
  %s
}
`, body),
						PlanOnly: true,
						// The validator's own words. A plan-only step with no
						// error fails anyway, for having a non-empty plan, in
						// a message that prints every attribute name.
						ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
					},
				},
			})
		})
	}
}
