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
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// testAccPresetPlugin is the plugin the preset tests run against: one with
// parameter sets, a password among its parameters, and nothing of its own
// that a test instance depends on.
const (
	testAccPresetPlugin   = "eks-clusters"
	testAccPresetSet      = "connection-info"
	testAccPresetSetType  = "parameter-set-eks-clusters-connection-info"
	testAccPresetOtherSet = "networking-settings"
)

// testAccKeepPluginSettings records the plugin's presets and configuration
// and puts them back when the test ends. Against a real instance the test is
// skipped when the plugin is not installed: installing a plugin is not
// something a test of presets should do to somebody's instance.
func testAccKeepPluginSettings(t *testing.T) (*dataiku.Client, map[string]any) {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	original, err := client.GetPluginSettings(context.Background(), testAccPresetPlugin)
	if dataiku.IsNotFound(err) {
		t.Skipf("the %s plugin is not installed on this instance; install it from the store to run this test", testAccPresetPlugin)
	}
	if err != nil {
		t.Fatalf("reading the settings of %s before the test: %s", testAccPresetPlugin, err)
	}
	t.Cleanup(func() {
		err := client.UpdatePluginSettings(context.Background(), testAccPresetPlugin, func(settings map[string]any) error {
			settings["presets"] = copyValue(original["presets"])
			settings["config"] = copyValue(original["config"])
			return nil
		})
		if err != nil {
			t.Errorf("putting the settings of %s back: %s", testAccPresetPlugin, err)
		}
	})
	return client, original
}

// checkPluginSettingsAre compares the plugin's presets and configuration
// with what was recorded.
func checkPluginSettingsAre(client *dataiku.Client, want map[string]any) func(*terraform.State) error {
	return func(*terraform.State) error {
		got, err := client.GetPluginSettings(context.Background(), testAccPresetPlugin)
		if err != nil {
			return err
		}
		for _, field := range []string{"presets", "config"} {
			if !jsonEqualValues(want[field], got[field]) {
				return fmt.Errorf("the plugin's %s are %s, were %s", field, compactJSON(got[field]), compactJSON(want[field]))
			}
		}
		return nil
	}
}

// presetOnInstance returns one preset as the instance holds it, or nil.
func presetOnInstance(client *dataiku.Client, parameterSet, name string) (map[string]any, error) {
	settings, err := client.GetPluginSettings(context.Background(), testAccPresetPlugin)
	if err != nil {
		return nil, err
	}
	preset, _ := findPluginPreset(settings, "parameter-set-"+testAccPresetPlugin+"-"+parameterSet, name)
	return preset, nil
}

// checkPreset looks at one field of a preset on the instance, by a path such
// as "config.region". A nil want means the field must not be there.
func checkPreset(client *dataiku.Client, name, at string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		preset, err := presetOnInstance(client, testAccPresetSet, name)
		if err != nil {
			return err
		}
		if preset == nil {
			return fmt.Errorf("the instance has no preset %s", name)
		}
		got, present := lookupSetting(preset, at)
		if want == nil {
			if present {
				return fmt.Errorf("%s of preset %s is %s, want it absent", at, name, compactJSON(got))
			}
			return nil
		}
		if !jsonEqualValues(want, got) {
			return fmt.Errorf("%s of preset %s is %s, want %s", at, name, compactJSON(got), compactJSON(want))
		}
		return nil
	}
}

func checkPresetAbsent(client *dataiku.Client, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		preset, err := presetOnInstance(client, testAccPresetSet, name)
		if err != nil {
			return err
		}
		if preset != nil {
			return fmt.Errorf("the instance still has preset %s: %s", name, compactJSON(preset))
		}
		return nil
	}
}

// checkPresetSecret checks a password is held, and encrypted. Against the
// fake it also checks which plain text reached the instance.
func checkPresetSecret(client *dataiku.Client, fake *fakeDSS, name, plain string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		preset, err := presetOnInstance(client, testAccPresetSet, name)
		if err != nil || preset == nil {
			return fmt.Errorf("reading preset %s: %v", name, err)
		}
		held, _ := lookupSetting(preset, "config.secretKey")
		text, _ := held.(string)
		if !strings.HasPrefix(text, dssEncryptedPrefix) {
			return fmt.Errorf("secretKey of preset %s is not stored encrypted", name)
		}
		if fake != nil {
			if got := fake.pluginSecret(testAccPresetPlugin, testAccPresetSet, name, "secretKey"); got != plain {
				return fmt.Errorf("the secret that reached the instance is %q, want %q", got, plain)
			}
		}
		return nil
	}
}

// presetByHand adds or replaces a preset behind Terraform's back.
func presetByHand(t *testing.T, client *dataiku.Client, name string, config map[string]any) func() {
	return func() {
		err := client.UpdatePluginSettings(context.Background(), testAccPresetPlugin, func(settings map[string]any) error {
			kept := []any{}
			for _, item := range asAnyList(settings["presets"]) {
				preset, _ := item.(map[string]any)
				if presetName, _ := preset["name"].(string); presetName != name || preset["type"] != testAccPresetSetType {
					kept = append(kept, item)
				}
			}
			if config != nil {
				kept = append(kept, map[string]any{"type": testAccPresetSetType, "name": name, "config": config})
			}
			settings["presets"] = kept
			return nil
		})
		if err != nil {
			t.Fatalf("changing preset %s out of band: %s", name, err)
		}
	}
}

func TestAccPluginPreset(t *testing.T) {
	fake := testAccSetup(t)
	client, _ := testAccKeepPluginSettings(t)
	name := randName(t, "preset")
	handMade := randName(t, "preset")

	// Somebody else's preset in the same parameter set.
	presetByHand(t, client, handMade, map[string]any{"region": "ap-south-1"})()
	untouched := func(*terraform.State) error {
		preset, err := presetOnInstance(client, testAccPresetSet, handMade)
		if err != nil {
			return err
		}
		if region, _ := lookupSetting(preset, "config.region"); region != "ap-south-1" {
			return fmt.Errorf("the preset made by hand is now %s", compactJSON(preset))
		}
		return nil
	}

	first := fmt.Sprintf(`
resource "dataiku_plugin_preset" "test" {
  plugin_id     = %[1]q
  parameter_set = %[2]q
  name          = %[3]q
  description   = "Sandbox account"

  config_json = jsonencode({
    accessKey = "AKIAEXAMPLEEXAMPLE"
    region    = "eu-west-1"
  })
  secret_config_json = jsonencode({ secretKey = "first-secret" })

  usable_by_groups = ["data-engineers"]
}
`, testAccPresetPlugin, testAccPresetSet, name)
	second := fmt.Sprintf(`
resource "dataiku_plugin_preset" "test" {
  plugin_id     = %[1]q
  parameter_set = %[2]q
  name          = %[3]q

  config_json        = jsonencode({ region = "eu-central-1" })
  secret_config_json = jsonencode({ secretKey = "second-secret" })

  usable_by_all = true
}
`, testAccPresetPlugin, testAccPresetSet, name)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(checkPresetAbsent(client, name), untouched),
		Steps: []resource.TestStep{
			{
				Config: first,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_plugin_preset.test", "id",
						testAccPresetPlugin+"/"+testAccPresetSet+"/"+name),
					resource.TestCheckResourceAttr("dataiku_plugin_preset.test", "usable_by_all", "false"),
					checkPreset(client, name, "description", "Sandbox account"),
					checkPreset(client, name, "config.accessKey", "AKIAEXAMPLEEXAMPLE"),
					checkPreset(client, name, "config.region", "eu-west-1"),
					checkPreset(client, name, "defaultPermission.use", false),
					checkPreset(client, name, "permissions", []any{map[string]any{"group": "data-engineers", "use": true}}),
					checkPresetSecret(client, fake, name, "first-secret"),
					untouched,
				),
			},
			{
				// The secret cannot be read back to compare. That must not
				// plan as a change.
				Config: first,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: second,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPreset(client, name, "config.region", "eu-central-1"),
					// A parameter the configuration stopped naming leaves
					// the preset, and so does the description.
					checkPreset(client, name, "config.accessKey", nil),
					checkPreset(client, name, "description", nil),
					checkPreset(client, name, "defaultPermission.use", true),
					checkPreset(client, name, "permissions", []any{}),
					checkPresetSecret(client, fake, name, "second-secret"),
					untouched,
				),
			},
			{
				Config: second,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:            "dataiku_plugin_preset.test",
				ImportState:             true,
				ImportStateId:           testAccPresetPlugin + "/" + testAccPresetSet + "/" + name,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret_config_json"},
			},
		},
	})
}

func TestAccPluginPresetWriteOnlySecret(t *testing.T) {
	fake := testAccSetup(t)
	client, _ := testAccKeepPluginSettings(t)
	name := randName(t, "preset")

	config := func(secret, version, region string) string {
		return fmt.Sprintf(`
resource "dataiku_plugin_preset" "test" {
  plugin_id     = %[1]q
  parameter_set = %[2]q
  name          = %[3]q

  config_json = jsonencode({ region = %[6]q })

  secret_config_json_wo         = jsonencode({ secretKey = %[4]q })
  secret_config_json_wo_version = %[5]q
}
`, testAccPresetPlugin, testAccPresetSet, name, secret, version, region)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_11_0),
		},
		CheckDestroy: checkPresetAbsent(client, name),
		Steps: []resource.TestStep{
			{
				Config: config("first-wo-secret", "1", "eu-west-1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPresetSecret(client, fake, name, "first-wo-secret"),
					resource.TestCheckNoResourceAttr("dataiku_plugin_preset.test", "secret_config_json_wo"),
					checkStateHasNoSecret("dataiku_plugin_preset.test", "first-wo-secret"),
				),
			},
			{
				// A different secret under the same version, alongside a
				// change that does cause a write. It must not be sent, and
				// the one DSS holds must survive the write.
				Config: config("second-wo-secret", "1", "eu-west-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPreset(client, name, "config.region", "eu-west-2"),
					checkPresetSecret(client, fake, name, "first-wo-secret"),
				),
			},
			{
				Config: config("second-wo-secret", "2", "eu-west-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPresetSecret(client, fake, name, "second-wo-secret"),
					checkStateHasNoSecret("dataiku_plugin_preset.test", "second-wo-secret"),
				),
			},
		},
	})
}

// Each of these DSS would have answered success to, storing nothing or
// storing something else. They are refused before anything is written.
func TestAccPluginPresetRefusals(t *testing.T) {
	cases := map[string]struct {
		body    string
		message string
	}{
		"a parameter set the plugin does not have": {
			body:    `parameter_set = "connection-infos"` + "\n" + `config_json = jsonencode({ region = "eu-west-1" })`,
			message: `(?s)Unknown parameter set.*connection-info`,
		},
		"a parameter the parameter set does not declare": {
			body:    `parameter_set = "connection-info"` + "\n" + `config_json = jsonencode({ regions = "eu-west-1" })`,
			message: `(?s)Unknown parameter.*regions.*accessKey`,
		},
		"a password among the settings": {
			body:    `parameter_set = "connection-info"` + "\n" + `config_json = jsonencode({ secretKey = "hunter2" })`,
			message: `(?s)Password in config_json.*secretKey`,
		},
		"a preset that is already there": {
			body:    `parameter_set = "connection-info"` + "\n" + `config_json = jsonencode({ region = "eu-west-1" })`,
			message: `(?s)Preset already exists.*terraform\s+import`,
		},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			testAccSetup(t)
			client, _ := testAccKeepPluginSettings(t)
			name := randName(t, "preset")
			if strings.Contains(label, "already there") {
				presetByHand(t, client, name, map[string]any{"region": "ap-south-1"})()
			}
			before, err := client.GetPluginSettings(context.Background(), testAccPresetPlugin)
			if err != nil {
				t.Fatal(err)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "dataiku_plugin_preset" "test" {
  plugin_id = %q
  name      = %q
  %s
}
`, testAccPresetPlugin, name, tc.body),
						ExpectError: regexp.MustCompile(tc.message),
					},
				},
			})
			if err := checkPluginSettingsAre(client, before)(nil); err != nil {
				t.Errorf("after the refused apply: %s", err)
			}
		})
	}
}

func TestAccPluginPresetRefuseAtPlan(t *testing.T) {
	testAccSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_plugin_preset" "test" {
  plugin_id     = "eks-clusters"
  parameter_set = "connection-info"
  name          = "twice"

  config_json        = jsonencode({ region = "eu-west-1", secretKey = "a" })
  secret_config_json = jsonencode({ secretKey = "b" })
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Parameter set twice.*secretKey`),
			},
		},
	})
}

func TestAccPluginPresetDrift(t *testing.T) {
	testAccSetup(t)
	client, _ := testAccKeepPluginSettings(t)
	name := randName(t, "preset")

	config := fmt.Sprintf(`
resource "dataiku_plugin_preset" "test" {
  plugin_id     = %q
  parameter_set = %q
  name          = %q
  config_json   = jsonencode({ region = "eu-west-1" })
}
`, testAccPresetPlugin, testAccPresetSet, name)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkPresetAbsent(client, name),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// A parameter the configuration does not name is not drift.
				PreConfig: presetByHand(t, client, name, map[string]any{"region": "eu-west-1", "accessKey": "AKIABYHAND"}),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// One it names is, and fixing it keeps the other.
				PreConfig: presetByHand(t, client, name, map[string]any{"region": "us-east-1", "accessKey": "AKIABYHAND"}),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin_preset.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPreset(client, name, "config.region", "eu-west-1"),
					checkPreset(client, name, "config.accessKey", "AKIABYHAND"),
				),
			},
			{
				// A preset somebody deleted is made again.
				PreConfig: presetByHand(t, client, name, nil),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin_preset.test", plancheck.ResourceActionCreate),
					},
				},
				Check: checkPreset(client, name, "config.region", "eu-west-1"),
			},
		},
	})
}

// A plugin's presets are one list in one document. Terraform applies these
// in parallel, and without a lock each would write the list back without the
// others.
func TestAccPluginPresetManyOnOnePlugin(t *testing.T) {
	testAccSetup(t)
	client, _ := testAccKeepPluginSettings(t)
	prefix := randName(t, "preset")

	var present, absent []resource.TestCheckFunc
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("%s-%d", prefix, i)
		present = append(present, checkPreset(client, name, "config.region", "eu-west-1"))
		absent = append(absent, checkPresetAbsent(client, name))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(absent...),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_plugin_preset" "many" {
  count         = 10
  plugin_id     = %q
  parameter_set = %q
  name          = "%s-${count.index}"
  config_json   = jsonencode({ region = "eu-west-1" })
}
`, testAccPresetPlugin, testAccPresetSet, prefix),
				Check: resource.ComposeAggregateTestCheckFunc(present...),
			},
		},
	})
}

// checkPluginConfig looks at one parameter of the plugin's own configuration.
// A nil want means it must not be there.
func checkPluginConfig(client *dataiku.Client, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		settings, err := client.GetPluginSettings(context.Background(), testAccPresetPlugin)
		if err != nil {
			return err
		}
		got, present := pluginConfigOf(settings)[key]
		if want == nil {
			if present {
				return fmt.Errorf("%s is %s on the instance, want it absent", key, compactJSON(got))
			}
			return nil
		}
		if !jsonEqualValues(want, got) {
			return fmt.Errorf("%s is %s on the instance, want %s", key, compactJSON(got), compactJSON(want))
		}
		return nil
	}
}

func pluginConfigByHand(t *testing.T, client *dataiku.Client, key string, value any) func() {
	return func() {
		err := client.UpdatePluginSettings(context.Background(), testAccPresetPlugin, func(settings map[string]any) error {
			pluginConfigOf(settings)[key] = value
			return nil
		})
		if err != nil {
			t.Fatalf("changing %s out of band: %s", key, err)
		}
	}
}

func TestAccPluginSettings(t *testing.T) {
	testAccSetup(t)
	client, _ := testAccKeepPluginSettings(t)

	// A parameter somebody set by hand, and one Terraform is about to take
	// over from them.
	pluginConfigByHand(t, client, "tfaccByHand", "kept")()
	pluginConfigByHand(t, client, "tfaccRetries", 1)()

	config := func(retries int, endpoint string) string {
		return fmt.Sprintf(`
resource "dataiku_plugin_settings" "test" {
  plugin_id = %q
  config_json = jsonencode({
    tfaccRetries  = %d
    tfaccEndpoint = %q
    tfaccZones    = ["a", "b"]
  })
}
`, testAccPresetPlugin, retries, endpoint)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// Destroying puts back what was there: the value taken over returns,
		// and the parameters Terraform added are gone.
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			checkPluginConfig(client, "tfaccRetries", 1),
			checkPluginConfig(client, "tfaccEndpoint", nil),
			checkPluginConfig(client, "tfaccZones", nil),
			checkPluginConfig(client, "tfaccByHand", "changed by hand"),
		),
		Steps: []resource.TestStep{
			{
				Config: config(3, "https://first.example.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_plugin_settings.test", "id", testAccPresetPlugin),
					checkPluginConfig(client, "tfaccRetries", 3),
					checkPluginConfig(client, "tfaccEndpoint", "https://first.example.com"),
					checkPluginConfig(client, "tfaccZones", []any{"a", "b"}),
					checkPluginConfig(client, "tfaccByHand", "kept"),
				),
			},
			{
				// A parameter the configuration does not name is not drift.
				PreConfig: pluginConfigByHand(t, client, "tfaccByHand", "changed by hand"),
				Config:    config(3, "https://first.example.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// One it names is.
				PreConfig: pluginConfigByHand(t, client, "tfaccRetries", 9),
				Config:    config(3, "https://first.example.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_plugin_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkPluginConfig(client, "tfaccRetries", 3),
			},
			{
				Config: config(5, "https://second.example.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPluginConfig(client, "tfaccRetries", 5),
					checkPluginConfig(client, "tfaccEndpoint", "https://second.example.com"),
					checkPluginConfig(client, "tfaccByHand", "changed by hand"),
				),
			},
			{
				ResourceName:  "dataiku_plugin_settings.test",
				ImportState:   true,
				ImportStateId: testAccPresetPlugin,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}
					settings := states[0].Attributes["config_json"]
					for _, want := range []string{`"tfaccRetries":5`, `"tfaccByHand":"changed by hand"`} {
						if !strings.Contains(settings, want) {
							return fmt.Errorf("config_json after import lacks %s: %s", want, settings)
						}
					}
					return nil
				},
			},
		},
	})
}

func TestAccPluginSettingsOfAPluginThatIsNotInstalled(t *testing.T) {
	testAccSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_plugin_settings" "test" {
  plugin_id   = "tfacc-no-such-plugin"
  config_json = jsonencode({ retries = 3 })
}
`,
				ExpectError: regexp.MustCompile(`(?s)tfacc-no-such-plugin.*is\s+not\s+installed`),
			},
		},
	})
}
