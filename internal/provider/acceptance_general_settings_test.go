package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// testAccGeneralSettingsFields are the top-level fields these tests write to.
// They are what is recorded before a test and put back after it.
var testAccGeneralSettingsFields = []string{
	"maxRunningActivities",
	"maxRunningActivitiesPerJob",
	"limits",
	"cgroupSettings",
	"sparkSettings",
	"globalTagsCategories",
	"codeEnvs",
	"security",
}

// testAccKeepGeneralSettings records the fields these tests write to and puts
// them back when the test ends, whatever the test did.
//
// These are instance-wide settings, so the suite must not leave an instance
// it was pointed at with limits or session policy it did not have. The
// resource restoring what it replaced is the thing under test; this is the
// net under it.
func testAccKeepGeneralSettings(t *testing.T) (*dataiku.Client, map[string]any) {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	document, err := client.GeneralSettings(context.Background())
	if err != nil {
		t.Fatalf("reading the general settings before the test: %s", err)
	}
	original := map[string]any{}
	for _, field := range testAccGeneralSettingsFields {
		if value, has := document[field]; has {
			original[field] = copyValue(value)
		}
	}
	t.Cleanup(func() {
		err := client.UpdateGeneralSettings(context.Background(), func(document map[string]any) error {
			for field, value := range original {
				document[field] = copyValue(value)
			}
			return nil
		})
		if err != nil {
			t.Errorf("putting the instance's own general settings back: %s", err)
		}
	})
	return client, original
}

// lookupSetting reads a value by a path such as
// "sparkSettings.executionConfigs[0].name".
func lookupSetting(document map[string]any, at string) (any, bool) {
	var current any = document
	for _, part := range strings.Split(at, ".") {
		name, index := part, -1
		if open := strings.Index(part, "["); open >= 0 {
			name = part[:open]
			index, _ = strconv.Atoi(strings.TrimSuffix(part[open+1:], "]"))
		}
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		value, has := object[name]
		if !has {
			return nil, false
		}
		current = value
		if index >= 0 {
			list, ok := current.([]any)
			if !ok || index >= len(list) {
				return nil, false
			}
			current = list[index]
		}
	}
	return current, true
}

// checkGeneralSetting compares one field of the document on the instance.
func checkGeneralSetting(client *dataiku.Client, at string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		document, err := client.GeneralSettings(context.Background())
		if err != nil {
			return err
		}
		got, _ := lookupSetting(document, at)
		if !jsonEqualValues(want, got) {
			return fmt.Errorf("%s is %s on the instance, want %s", at, compactJSON(got), compactJSON(want))
		}
		return nil
	}
}

// checkGeneralSettingsAre compares every field these tests write to with
// what was recorded. It is how a test shows that a destroy, or a refused
// apply, left nothing behind.
func checkGeneralSettingsAre(client *dataiku.Client, want map[string]any) func(*terraform.State) error {
	return func(*terraform.State) error {
		document, err := client.GeneralSettings(context.Background())
		if err != nil {
			return err
		}
		var differences []string
		for _, field := range testAccGeneralSettingsFields {
			if !jsonEqualValues(want[field], document[field]) {
				differences = append(differences, fmt.Sprintf("%s is %s, was %s",
					field, compactJSON(document[field]), compactJSON(want[field])))
			}
		}
		if len(differences) > 0 {
			return fmt.Errorf("the instance's general settings are not as they were: %s", strings.Join(differences, "; "))
		}
		return nil
	}
}

// setGeneralSetting changes the instance behind Terraform's back, the way an
// administrator would in the DSS interface.
func setGeneralSetting(t *testing.T, client *dataiku.Client, edit func(map[string]any)) func() {
	return func() {
		err := client.UpdateGeneralSettings(context.Background(), func(document map[string]any) error {
			edit(document)
			return nil
		})
		if err != nil {
			t.Fatalf("changing the general settings out of band: %s", err)
		}
	}
}

func testAccGeneralSettingsConfig(name, settings string) string {
	return fmt.Sprintf(`
resource "dataiku_general_settings" %q {
  settings_json = jsonencode(%s)
}
`, name, settings)
}

const testAccGeneralSettingsFirst = `{
  maxRunningActivities = 7
  limits = {
    attachmentBytes = { soft = 1000, hard = 2000 }
  }
  codeEnvs = {
    pipInstallExtraOptions = ["--index-url", "https://pypi.example.com/simple"]
  }
  security = {
    sessionsMaxIdleTimeMinutes = 45
  }
  sparkSettings = {
    executionConfigs = [
      {
        name        = "tf-small"
        description = "two gigabyte executors"
        conf        = [{ key = "spark.executor.memory", value = "2g" }]
      },
    ]
  }
  globalTagsCategories = [
    {
      name       = "Sensitivity"
      appliesTo  = ["DATASET"]
      globalTags = [{ name = "PII", color = "#ff0000" }]
    },
  ]
}`

const testAccGeneralSettingsSecond = `{
  maxRunningActivities = 9
  limits = {
    attachmentBytes = { soft = 1000, hard = 2000 }
  }
  codeEnvs = {
    pipInstallExtraOptions = ["--index-url", "https://pypi.example.com/simple"]
  }
  security = {
    sessionsMaxIdleTimeMinutes = 45
  }
  sparkSettings = {
    executionConfigs = [
      {
        name        = "tf-small"
        description = "two gigabyte executors"
        conf        = [{ key = "spark.executor.memory", value = "2g" }]
      },
      {
        name = "tf-large"
        conf = [{ key = "spark.executor.memory", value = "8g" }]
      },
    ]
  }
  globalTagsCategories = [
    {
      name       = "Sensitivity"
      appliesTo  = ["DATASET"]
      globalTags = [{ name = "PII", color = "#ff0000" }]
    },
  ]
}`

func TestAccGeneralSettings(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepGeneralSettings(t)

	limits, _ := original["limits"].(map[string]any)
	security, _ := original["security"].(map[string]any)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// The settings exist whether or not Terraform manages them, so a
		// destroy has to return every field it touched.
		CheckDestroy: checkGeneralSettingsAre(client, original),
		Steps: []resource.TestStep{
			{
				Config: testAccGeneralSettingsConfig("test", testAccGeneralSettingsFirst),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_general_settings.test", "id", "general_settings"),
					checkGeneralSetting(client, "maxRunningActivities", 7),
					checkGeneralSetting(client, "limits.attachmentBytes.soft", 1000),
					checkGeneralSetting(client, "limits.attachmentBytes.hard", 2000),
					checkGeneralSetting(client, "codeEnvs.pipInstallExtraOptions",
						[]any{"--index-url", "https://pypi.example.com/simple"}),
					checkGeneralSetting(client, "security.sessionsMaxIdleTimeMinutes", 45),
					checkGeneralSetting(client, "sparkSettings.executionConfigs[0].name", "tf-small"),
					checkGeneralSetting(client, "sparkSettings.executionConfigs[0].conf[0].value", "2g"),
					checkGeneralSetting(client, "globalTagsCategories[0].globalTags[0].name", "PII"),
					// Fields the configuration does not name keep what the
					// instance had. A write that sent only the named fields
					// would have reset these.
					checkGeneralSetting(client, "limits.memSampleBytes", limits["memSampleBytes"]),
					checkGeneralSetting(client, "security.forceSingleSessionPerUser", security["forceSingleSessionPerUser"]),
					checkGeneralSetting(client, "maxRunningActivitiesPerJob", original["maxRunningActivitiesPerJob"]),
					// DSS fills an entry of a list with fields of its own.
					// This is one of them, and it is why a list cannot be
					// compared whole.
					func(*terraform.State) error {
						document, err := client.GeneralSettings(context.Background())
						if err != nil {
							return err
						}
						if _, added := lookupSetting(document, "sparkSettings.executionConfigs[0].conf[0].isFinal"); !added {
							return fmt.Errorf("the instance added nothing to the Spark configuration entry, so this " +
								"test no longer shows that what DSS adds is not reported as a change")
						}
						return nil
					},
				),
			},
			{
				// Nothing changed. What DSS added to the entries of the
				// lists must not plan as a change.
				Config: testAccGeneralSettingsConfig("test", testAccGeneralSettingsFirst),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testAccGeneralSettingsConfig("test", testAccGeneralSettingsSecond),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_general_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkGeneralSetting(client, "maxRunningActivities", 9),
					checkGeneralSetting(client, "sparkSettings.executionConfigs[0].name", "tf-small"),
					checkGeneralSetting(client, "sparkSettings.executionConfigs[1].name", "tf-large"),
					checkGeneralSetting(client, "sparkSettings.executionConfigs[1].conf[0].value", "8g"),
				),
			},
			{
				Config: testAccGeneralSettingsConfig("test", testAccGeneralSettingsSecond),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// DSS answers 200 to a settings document whatever is in it. A field it does
// not have is dropped, at any depth, and a value an enumeration does not have
// is replaced by the default. Either would leave Terraform reporting settings
// the instance does not hold, and in each case what was there has to come
// back, including the valid field written alongside.
func TestAccGeneralSettingsRejectWhatDSSDidNotStore(t *testing.T) {
	cases := map[string]struct {
		settings string
		message  string
	}{
		"a field DSS does not have": {
			settings: `{ maxRunningActivities = 7, codeEnvs = { pipInstallExtraOption = ["--no-cache-dir"] } }`,
			message:  `codeEnvs\.pipInstallExtraOption\s+\(dropped\)`,
		},
		"a field DSS does not have at the top": {
			settings: `{ maxRunningActivities = 7, maxRunningActivity = 3 }`,
			message:  `maxRunningActivity\s+\(dropped\)`,
		},
		"a field DSS does not have in an entry of a list": {
			settings: `{ maxRunningActivities = 7, cgroupSettings = { pythonRRecipes = { targets = [
				{ cgroupPathTemplate = "memory/DSS/recipes", memoryLimit = "2G" },
			] } } }`,
			message: `targets\[0\]\.memoryLimit\s+\(dropped\)`,
		},
		"a value DSS does not allow": {
			settings: `{ maxRunningActivities = 7, cgroupSettings = { cgroupsVersion = "V9" } }`,
			message:  `cgroupsVersion\s+\(sent\s+"V9",\s+stored\s+"CGROUPS_V[12]"\)`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := testAccSetup(t)
			client, original := testAccKeepGeneralSettings(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      testAccGeneralSettingsConfig("test", tc.settings),
						ExpectError: regexp.MustCompile(tc.message),
					},
				},
			})

			// Checked here and not in CheckDestroy, which the test framework
			// skips when a failed create has left nothing in state.
			if fake != nil && fake.generalSettingsWriteCount() < 2 {
				t.Errorf("the instance saw %d write(s): the settings were refused before being "+
					"sent, so nothing shows they are put back afterwards", fake.generalSettingsWriteCount())
			}
			// maxRunningActivities was valid and was written. It must not
			// outlive the refused apply.
			if err := checkGeneralSettingsAre(client, original)(nil); err != nil {
				t.Errorf("after the refused apply: %s", err)
			}
		})
	}
}

// A value of the wrong type is the one thing DSS refuses outright, and it
// refuses the whole document without naming the field.
func TestAccGeneralSettingsReportAValueOfTheWrongType(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepGeneralSettings(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccGeneralSettingsConfig("test", `{ maxRunningActivities = "seven" }`),
				ExpectError: regexp.MustCompile(`(?s)Unable to write Dataiku general settings.*wrong\s+type`),
			},
		},
	})
	if err := checkGeneralSettingsAre(client, original)(nil); err != nil {
		t.Errorf("after the refused apply: %s", err)
	}
}

// What can only fail or fight at apply is refused at plan, before anything
// reaches the instance.
func TestAccGeneralSettingsRefuseAtPlan(t *testing.T) {
	cases := map[string]struct {
		settings string
		message  string
	}{
		"single sign-on": {
			settings: `{ ssoSettings = { enabled = true } }`,
			message:  `(?s)Settings managed by another resource.*ssoSettings\s+\(use\s+dataiku_sso_settings\)`,
		},
		"a container execution configuration": {
			settings: `{ containerSettings = { executionConfigs = [] } }`,
			message:  `containerSettings\.executionConfigs\s+\(use\s+dataiku_container_execution_config\)`,
		},
		"the default cluster": {
			settings: `{ defaultK8sClusterId = "main" }`,
			message:  `defaultK8sClusterId\s+\(use\s+dataiku_container_settings\)`,
		},
		"a null": {
			settings: `{ maxRunningActivities = null }`,
			message:  `(?s)Null in settings_json.*maxRunningActivities`,
		},
		"a secret": {
			settings: `{ proxySettings = { password = "hunter2" } }`,
			message:  `(?s)Secret in settings_json.*proxySettings\.password`,
		},
		"nothing": {
			settings: `{}`,
			message:  `No settings to manage`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := testAccSetup(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      testAccGeneralSettingsConfig("test", tc.settings),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(tc.message),
					},
				},
			})
			if fake != nil && fake.generalSettingsWriteCount() != 0 {
				t.Errorf("the instance saw %d write(s) of settings that should have been refused at plan",
					fake.generalSettingsWriteCount())
			}
		})
	}
}

// Drift is reported on what the configuration names and on nothing else, and
// undoing it leaves hand-made changes to other fields where they are.
func TestAccGeneralSettingsReportDriftOnManagedFieldsOnly(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepGeneralSettings(t)

	config := testAccGeneralSettingsConfig("test", `{
  maxRunningActivities = 7
  sparkSettings = {
    executionConfigs = [
      { name = "tf-small", conf = [{ key = "spark.executor.memory", value = "2g" }] },
    ]
  }
}`)
	entries := func(document map[string]any) []any {
		spark, _ := document["sparkSettings"].(map[string]any)
		list, _ := spark["executionConfigs"].([]any)
		return list
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(state *terraform.State) error {
			// The field changed by hand below was never Terraform's, so the
			// destroy must leave the hand-made value where it is.
			if err := checkGeneralSetting(client, "maxRunningActivitiesPerJob", 3)(state); err != nil {
				return fmt.Errorf("destroy touched a field the resource never managed: %w", err)
			}
			if err := checkGeneralSetting(client, "maxRunningActivities", original["maxRunningActivities"])(state); err != nil {
				return fmt.Errorf("destroy did not restore a field the resource managed: %w", err)
			}
			return checkGeneralSetting(client, "sparkSettings", original["sparkSettings"])(state)
		},
		Steps: []resource.TestStep{
			{Config: config},
			{
				// A field the configuration does not name.
				PreConfig: setGeneralSetting(t, client, func(document map[string]any) {
					document["maxRunningActivitiesPerJob"] = 3
				}),
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A field of a list entry the configuration does not name.
				PreConfig: setGeneralSetting(t, client, func(document map[string]any) {
					entries(document)[0].(map[string]any)["description"] = "written by hand"
				}),
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A field it does name.
				PreConfig: setGeneralSetting(t, client, func(document map[string]any) {
					document["maxRunningActivities"] = 2
				}),
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_general_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkGeneralSetting(client, "maxRunningActivities", 7),
					// Undoing the drift must not undo the hand-made change
					// next to it.
					checkGeneralSetting(client, "maxRunningActivitiesPerJob", 3),
				),
			},
			{
				// A field inside an entry of a list it names.
				PreConfig: setGeneralSetting(t, client, func(document map[string]any) {
					conf := entries(document)[0].(map[string]any)["conf"].([]any)
					conf[0].(map[string]any)["value"] = "16g"
				}),
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_general_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkGeneralSetting(client, "sparkSettings.executionConfigs[0].conf[0].value", "2g"),
			},
			{
				// An entry somebody added to a list it names.
				PreConfig: setGeneralSetting(t, client, func(document map[string]any) {
					spark := document["sparkSettings"].(map[string]any)
					spark["executionConfigs"] = append(entries(document), map[string]any{
						"name": "added-by-hand",
						"conf": []any{},
					})
				}),
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_general_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: func(*terraform.State) error {
					document, err := client.GeneralSettings(context.Background())
					if err != nil {
						return err
					}
					if got := len(entries(document)); got != 1 {
						return fmt.Errorf("the list holds %d entries after the apply, want the 1 configured", got)
					}
					return nil
				},
			},
		},
	})
}

// Two of these in one configuration, naming different fields of the same
// object, each keep their own field and each put their own back.
func TestAccGeneralSettingsTwoResourcesNamingDifferentFields(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepGeneralSettings(t)

	both := testAccGeneralSettingsConfig("limits", `{ limits = { attachmentBytes = { soft = 1000, hard = 2000 } } }`) +
		testAccGeneralSettingsConfig("sessions", `{ security = { sessionsMaxIdleTimeMinutes = 45 }, limits = { memSampleBytes = { soft = 5000, hard = 6000 } } }`)
	one := testAccGeneralSettingsConfig("limits", `{ limits = { attachmentBytes = { soft = 1000, hard = 2000 } } }`)

	limits, _ := original["limits"].(map[string]any)
	security, _ := original["security"].(map[string]any)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkGeneralSettingsAre(client, original),
		Steps: []resource.TestStep{
			{
				Config: both,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkGeneralSetting(client, "limits.attachmentBytes.hard", 2000),
					checkGeneralSetting(client, "limits.memSampleBytes.hard", 6000),
					checkGeneralSetting(client, "security.sessionsMaxIdleTimeMinutes", 45),
				),
			},
			{
				Config: both,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Removing one of the two puts its fields back and leaves
				// the other's alone.
				Config: one,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkGeneralSetting(client, "limits.attachmentBytes.hard", 2000),
					checkGeneralSetting(client, "limits.memSampleBytes", limits["memSampleBytes"]),
					checkGeneralSetting(client, "security.sessionsMaxIdleTimeMinutes", security["sessionsMaxIdleTimeMinutes"]),
				),
			},
		},
	})
}

// A field dropped from the configuration is left at its last value, and is
// still put back on destroy: Terraform wrote it, so undoing it is Terraform's
// job even after the configuration stopped mentioning it.
func TestAccGeneralSettingsAFieldNoLongerConfiguredIsStillRestored(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepGeneralSettings(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkGeneralSettingsAre(client, original),
		Steps: []resource.TestStep{
			{
				Config: testAccGeneralSettingsConfig("test", `{ maxRunningActivities = 7, security = { sessionsMaxIdleTimeMinutes = 45 } }`),
			},
			{
				Config: testAccGeneralSettingsConfig("test", `{ maxRunningActivities = 8 }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkGeneralSetting(client, "maxRunningActivities", 8),
					checkGeneralSetting(client, "security.sessionsMaxIdleTimeMinutes", 45),
				),
			},
		},
	})
}

// An import names the fields to adopt and takes what the instance holds in
// them. It has no record of what was there before, so a destroy leaves them.
func TestAccGeneralSettingsImport(t *testing.T) {
	testAccSetup(t)
	client, _ := testAccKeepGeneralSettings(t)

	// Something worth importing, set the way an administrator would have.
	setGeneralSetting(t, client, func(document map[string]any) {
		document["maxRunningActivities"] = 9
		setPath(document, []string{"security", "sessionsMaxIdleTimeMinutes"}, 30)
		document["globalTagsCategories"] = []any{
			map[string]any{
				"name":       "Sensitivity",
				"appliesTo":  []any{"DATASET"},
				"globalTags": []any{map[string]any{"name": "PII", "color": "#ff0000"}},
			},
		}
	})()
	before, err := client.GeneralSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	config := testAccGeneralSettingsConfig("test", `{ maxRunningActivities = 9 }`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkGeneralSettingsAre(client, before),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "dataiku_general_settings.test",
				ImportState:        true,
				ImportStateId:      "maxRunningActivities, globalTagsCategories,security.sessionsMaxIdleTimeMinutes",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}
					settings := states[0].Attributes["settings_json"]
					for _, want := range []string{`"maxRunningActivities":9`, `"sessionsMaxIdleTimeMinutes":30`, `"name":"PII"`} {
						if !strings.Contains(settings, want) {
							return fmt.Errorf("settings_json after import lacks %s: %s", want, settings)
						}
					}
					// Only what was asked for: not the rest of an object a
					// named field sits in, and not the rest of the document.
					for _, unwanted := range []string{"forceSingleSessionPerUser", "maxRunningActivitiesPerJob", "limits"} {
						if strings.Contains(settings, unwanted) {
							return fmt.Errorf("settings_json after import carries %s: %s", unwanted, settings)
						}
					}
					return nil
				},
			},
		},
	})
}

func TestAccGeneralSettingsImportRefusals(t *testing.T) {
	cases := map[string]struct {
		id      string
		message string
	}{
		"a field the instance does not have": {
			id:      "maxRunningActivity",
			message: `(?s)General settings field not found.*maxRunningActivity`,
		},
		"a field another resource manages": {
			id:      "ldapSettings",
			message: `(?s)Settings managed by another resource.*dataiku_ldap_settings`,
		},
		"no field at all": {
			id:      " , ",
			message: `No fields to import`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			testAccSetup(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:        testAccGeneralSettingsConfig("test", `{ maxRunningActivities = 9 }`),
						ResourceName:  "dataiku_general_settings.test",
						ImportState:   true,
						ImportStateId: tc.id,
						ExpectError:   regexp.MustCompile(tc.message),
					},
				},
			})
		})
	}
}
