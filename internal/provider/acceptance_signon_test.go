package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// testAccKeepSignOn records one of the sign-on documents before a test and
// puts it back when the test ends, whatever the test did.
//
// These are instance-wide settings that decide how people sign in, so the
// suite must not leave an instance it was pointed at configured for an
// identity provider that does not exist. The resource restoring what it
// replaced is the thing under test; this is the net under it.
func testAccKeepSignOn(t *testing.T, kind dataiku.SignOnSettingsKind) (*dataiku.Client, map[string]any) {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	original, err := client.SignOnSettings(context.Background(), kind)
	if err != nil {
		t.Fatalf("reading the %s settings before the test: %s", kind, err)
	}
	if enabled, _ := original["enabled"].(bool); enabled {
		t.Skipf("the instance has %s switched on, and this test would switch it off and on", kind)
	}
	t.Cleanup(func() {
		if err := client.ReplaceSignOnSettings(context.Background(), kind, original); err != nil {
			t.Errorf("putting the instance's own %s settings back: %s", kind, err)
		}
	})
	return client, original
}

// checkSignOnIs compares the whole document with want. It is how a test shows
// that a destroy, or a refused apply, left nothing behind.
func checkSignOnIs(client *dataiku.Client, kind dataiku.SignOnSettingsKind, want map[string]any) func(*terraform.State) error {
	return func(*terraform.State) error {
		got, err := client.SignOnSettings(context.Background(), kind)
		if err != nil {
			return err
		}
		if differences := documentDifferences(want, got, ""); len(differences) > 0 {
			return fmt.Errorf("the instance's %s settings are not as they were: %s", kind, strings.Join(differences, "; "))
		}
		if differences := documentDifferences(got, want, ""); len(differences) > 0 {
			return fmt.Errorf("the instance's %s settings gained fields: %s", kind, strings.Join(differences, "; "))
		}
		return nil
	}
}

// checkSignOnField compares one field of the document on the instance.
func checkSignOnField(client *dataiku.Client, kind dataiku.SignOnSettingsKind, at string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		document, err := client.SignOnSettings(context.Background(), kind)
		if err != nil {
			return err
		}
		got, _ := getPath(document, strings.Split(at, "."))
		if !jsonEqualValues(want, got) {
			return fmt.Errorf("%s is %s on the instance, want %s", at, compactJSON(got), compactJSON(want))
		}
		return nil
	}
}

// checkSignOnSecretIsSet checks that a secret is held, which is all that can
// be asked of a real instance: it returns the secret encrypted.
func checkSignOnSecretIsSet(client *dataiku.Client, kind dataiku.SignOnSettingsKind, at, plain string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		document, err := client.SignOnSettings(context.Background(), kind)
		if err != nil {
			return err
		}
		got, _ := getPath(document, strings.Split(at, "."))
		held, _ := got.(string)
		if held == "" {
			return fmt.Errorf("%s is not set on the instance", at)
		}
		if held == plain {
			return fmt.Errorf("%s came back in plain text, which no DSS has been seen to do", at)
		}
		return nil
	}
}

const testAccSSOOpenID = `
resource "dataiku_sso_settings" "test" {
  enabled = %[1]t

  settings_json = jsonencode({
    protocol = "OPENID"
    openIDParams = {
      clientId              = %[2]q
      issuer                = "https://idp.example.com"
      authorizationEndpoint = "https://idp.example.com/authorize"
      tokenEndpoint         = "https://idp.example.com/token"
      jwksUri               = "https://idp.example.com/keys"
      scope                 = "openid email profile"
    }
    authorizedGroups = ["dss-users"]
  })

  secrets_json = jsonencode({
    openIDParams = { clientSecret = %[3]q }
  })
}
`

func TestAccSSOSettings(t *testing.T) {
	fake := testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnSSO)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// The settings exist whether or not Terraform manages them, so a
		// destroy has to return every field it touched, the secret included.
		CheckDestroy: checkSignOnIs(client, dataiku.SignOnSSO, original),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccSSOOpenID, true, "dss-client", "first-client-secret"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_sso_settings.test", "id", "sso_settings"),
					resource.TestCheckResourceAttr("dataiku_sso_settings.test", "enabled", "true"),
					checkSignOnField(client, dataiku.SignOnSSO, "enabled", true),
					checkSignOnField(client, dataiku.SignOnSSO, "protocol", "OPENID"),
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.clientId", "dss-client"),
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.scope", "openid email profile"),
					checkSignOnField(client, dataiku.SignOnSSO, "authorizedGroups", []any{"dss-users"}),
					checkSignOnSecretIsSet(client, dataiku.SignOnSSO, "openIDParams.clientSecret", "first-client-secret"),
					// Fields the configuration does not name keep what the
					// instance had. A write that sent only the named fields
					// would have reset these to nothing.
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.claimKeyEmail",
						original["openIDParams"].(map[string]any)["claimKeyEmail"]),
					checkSignOnField(client, dataiku.SignOnSSO, "samlSPParams.hashingAlgorithm",
						original["samlSPParams"].(map[string]any)["hashingAlgorithm"]),
					func(*terraform.State) error {
						if fake == nil {
							return nil
						}
						if got := fake.signOnSecret("ssoSettings/openIDParams.clientSecret"); got != "first-client-secret" {
							return fmt.Errorf("the secret that reached the instance is %q", got)
						}
						return nil
					},
				),
			},
			{
				// Nothing changed, and the secret cannot be read back to
				// compare. That must not plan as a change.
				Config: fmt.Sprintf(testAccSSOOpenID, true, "dss-client", "first-client-secret"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: fmt.Sprintf(testAccSSOOpenID, false, "dss-client-2", "second-client-secret"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_sso_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSignOnField(client, dataiku.SignOnSSO, "enabled", false),
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.clientId", "dss-client-2"),
					func(*terraform.State) error {
						if fake == nil {
							return nil
						}
						if got := fake.signOnSecret("ssoSettings/openIDParams.clientSecret"); got != "second-client-secret" {
							return fmt.Errorf("the rotated secret did not reach the instance, which holds %q", got)
						}
						return nil
					},
				),
			},
		},
	})
}

// DSS answers 200 to a settings document whatever is in it. A field it does
// not have is dropped, and a value an enumeration does not have is replaced
// by the default. Either would leave Terraform reporting settings the
// instance does not hold, and in both cases what was there has to come back.
func TestAccSSOSettingsRejectWhatDSSDidNotStore(t *testing.T) {
	cases := map[string]struct {
		settings string
		message  string
	}{
		"a field DSS does not have": {
			settings: `{ authorizedGroups = ["dss-users"], openIDParams = { clientID = "wrong-case" } }`,
			message:  `openIDParams\.clientID\s+\(dropped\)`,
		},
		"a value DSS does not allow": {
			settings: `{ authorizedGroups = ["dss-users"], protocol = "OIDC" }`,
			message:  `protocol\s+\(sent\s+"OIDC",\s+stored\s+"SAML"\)`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := testAccSetup(t)
			client, original := testAccKeepSignOn(t, dataiku.SignOnSSO)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "dataiku_sso_settings" "test" {
  enabled       = true
  settings_json = jsonencode(%s)
}
`, tc.settings),
						ExpectError: regexp.MustCompile(tc.message),
					},
				},
			})

			// Checked here and not in CheckDestroy, which the test framework
			// skips when a failed create has left nothing in state.
			if fake != nil && fake.signOnWriteCount() < 2 {
				t.Errorf("the instance saw %d write(s): the settings were refused before being "+
					"sent, so nothing shows they are put back afterwards", fake.signOnWriteCount())
			}
			// enabled and authorizedGroups were valid and were written. They
			// must not outlive the refused apply.
			if err := checkSignOnIs(client, dataiku.SignOnSSO, original)(nil); err != nil {
				t.Errorf("after the refused apply: %s", err)
			}
		})
	}
}

// A secret is stored encrypted and read back as something else every time,
// so one in settings_json would plan as a change forever.
func TestAccSSOSettingsRejectASecretAmongTheSettings(t *testing.T) {
	testAccSetup(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_sso_settings" "test" {
  enabled = false
  settings_json = jsonencode({
    openIDParams = { clientId = "dss-client", clientSecret = "not-here" }
  })
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Secret\s+in\s+settings_json`),
			},
			{
				Config: `
resource "dataiku_sso_settings" "test" {
  enabled       = false
  settings_json = jsonencode({ enabled = true })
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`enabled\s+is\s+set\s+in\s+settings_json`),
			},
		},
	})
}

// Only the fields the configuration names are Terraform's. A change to one of
// them outside Terraform is drift to undo. A change to any other is none of
// its business, and reporting it would make every plan on a hand-tuned
// instance noisy.
func TestAccSSOSettingsReportDriftOnManagedFieldsOnly(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnSSO)

	config := `
resource "dataiku_sso_settings" "test" {
  enabled = false
  settings_json = jsonencode({
    authorizedGroups = ["dss-users"]
    openIDParams     = { scope = "openid email profile" }
  })
}
`
	set := func(at string, value any) func() {
		return func() {
			_, err := client.UpdateSignOnSettings(context.Background(), dataiku.SignOnSSO, func(document map[string]any) error {
				setPath(document, strings.Split(at, "."), value)
				return nil
			})
			if err != nil {
				t.Fatalf("changing %s out of band: %s", at, err)
			}
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(state *terraform.State) error {
			// The field changed by hand below was never Terraform's, so the
			// destroy must leave the hand-made value where it is.
			if err := checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.claimKeyEmail", "mail")(state); err != nil {
				return fmt.Errorf("destroy touched a field the resource never managed: %w", err)
			}
			if err := checkSignOnField(client, dataiku.SignOnSSO, "authorizedGroups", original["authorizedGroups"])(state); err != nil {
				return fmt.Errorf("destroy did not restore a field the resource managed: %w", err)
			}
			return checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.scope",
				original["openIDParams"].(map[string]any)["scope"])(state)
		},
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: set("openIDParams.claimKeyEmail", "mail"),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: set("openIDParams.scope", "openid"),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_sso_settings.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.scope", "openid email profile"),
					// Undoing the drift must not undo the hand-made change
					// next to it, which a write of only the managed fields
					// would have done.
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.claimKeyEmail", "mail"),
				),
			},
		},
	})
}

// A field dropped from the configuration is left at its last value, and is
// still put back on destroy: Terraform wrote it, so undoing it is Terraform's
// job even after the configuration stopped mentioning it.
func TestAccSSOSettingsAFieldNoLongerConfiguredIsStillRestored(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnSSO)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkSignOnIs(client, dataiku.SignOnSSO, original),
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_sso_settings" "test" {
  enabled = false
  settings_json = jsonencode({
    authorizedGroups = ["dss-users"]
    openIDParams     = { scope = "openid email profile" }
  })
}
`,
			},
			{
				Config: `
resource "dataiku_sso_settings" "test" {
  enabled = false
  settings_json = jsonencode({
    openIDParams = { scope = "openid email profile" }
  })
}
`,
				Check: checkSignOnField(client, dataiku.SignOnSSO, "authorizedGroups", []any{"dss-users"}),
			},
		},
	})
}

// The write-only secret reaches DSS and never reaches state, and is sent
// again only when its version marker changes.
func TestAccSSOSettingsWriteOnlySecret(t *testing.T) {
	fake := testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnSSO)

	config := func(secret, version, clientID string) string {
		return fmt.Sprintf(`
resource "dataiku_sso_settings" "test" {
  enabled       = false
  settings_json = jsonencode({ openIDParams = { clientId = %[3]q } })

  secrets_json_wo         = jsonencode({ openIDParams = { clientSecret = %[1]q } })
  secrets_json_wo_version = %[2]q
}
`, secret, version, clientID)
	}
	reached := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if fake == nil {
				return nil
			}
			if got := fake.signOnSecret("ssoSettings/openIDParams.clientSecret"); got != want {
				return fmt.Errorf("the instance holds the secret %q, want %q", got, want)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_11_0),
		},
		CheckDestroy: checkSignOnIs(client, dataiku.SignOnSSO, original),
		Steps: []resource.TestStep{
			{
				Config: config("first-wo-secret", "1", "dss-client"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSignOnSecretIsSet(client, dataiku.SignOnSSO, "openIDParams.clientSecret", "first-wo-secret"),
					reached("first-wo-secret"),
					resource.TestCheckNoResourceAttr("dataiku_sso_settings.test", "secrets_json_wo"),
					resource.TestCheckNoResourceAttr("dataiku_sso_settings.test", "secrets_json"),
					checkStateHasNoSecret("dataiku_sso_settings.test", "first-wo-secret"),
				),
			},
			{
				// A different secret under the same version, alongside a
				// change that does cause a write. Nothing is retained to say
				// the secret changed, so it must not be sent, and the one
				// DSS holds must survive the write.
				Config: config("second-wo-secret", "1", "dss-client-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSignOnField(client, dataiku.SignOnSSO, "openIDParams.clientId", "dss-client-2"),
					checkSignOnSecretIsSet(client, dataiku.SignOnSSO, "openIDParams.clientSecret", "second-wo-secret"),
					reached("first-wo-secret"),
				),
			},
			{
				Config: config("second-wo-secret", "2", "dss-client-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					reached("second-wo-secret"),
					checkStateHasNoSecret("dataiku_sso_settings.test", "second-wo-secret"),
				),
			},
		},
	})
}

// Importing fills settings_json with everything the instance holds except
// the secrets, so that generated configuration starts from the truth. And an
// imported resource leaves the settings alone when it is destroyed, because
// it never saw what they were before.
func TestAccSSOSettingsImport(t *testing.T) {
	testAccSetup(t)
	client, _ := testAccKeepSignOn(t, dataiku.SignOnSSO)

	// Something worth importing, set the way an administrator would have.
	_, err := client.UpdateSignOnSettings(context.Background(), dataiku.SignOnSSO, func(document map[string]any) error {
		setPath(document, []string{"protocol"}, "OPENID")
		setPath(document, []string{"openIDParams", "clientId"}, "set-by-hand")
		setPath(document, []string{"openIDParams", "clientSecret"}, "secret-set-by-hand")
		return nil
	})
	if err != nil {
		t.Fatalf("configuring single sign-on out of band: %s", err)
	}
	before, err := client.SignOnSettings(context.Background(), dataiku.SignOnSSO)
	if err != nil {
		t.Fatal(err)
	}

	config := `
resource "dataiku_sso_settings" "test" {
  enabled = false
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkSignOnIs(client, dataiku.SignOnSSO, before),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "dataiku_sso_settings.test",
				ImportState:        true,
				ImportStateId:      "sso_settings",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}
					settings := states[0].Attributes["settings_json"]
					for _, want := range []string{`"protocol":"OPENID"`, `"clientId":"set-by-hand"`, `"samlSPParams"`, `"authorizedGroups"`} {
						if !strings.Contains(settings, want) {
							return fmt.Errorf("settings_json after import lacks %s: %s", want, settings)
						}
					}
					for _, unwanted := range []string{"clientSecret", `"enabled"`, "secret-set-by-hand"} {
						if strings.Contains(settings, unwanted) {
							return fmt.Errorf("settings_json after import carries %s", unwanted)
						}
					}
					if states[0].Attributes["enabled"] != "false" {
						return fmt.Errorf("enabled after import is %q", states[0].Attributes["enabled"])
					}
					return nil
				},
			},
		},
	})
}

// LDAP is licensed separately. An instance without it stores the settings
// while LDAP is off and refuses to switch it on, with a 500.
func TestAccLDAPSettings(t *testing.T) {
	fake := testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnLDAP)

	config := func(enabled bool, url string) string {
		return fmt.Sprintf(`
resource "dataiku_ldap_settings" "test" {
  enabled = %[1]t

  settings_json = jsonencode({
    url        = %[2]q
    bindDN     = "cn=dss,ou=services,dc=example,dc=com"
    useTls     = true
    userFilter = "(&(objectClass=person)(uid={USERNAME}))"
  })

  secrets_json = jsonencode({ bindPassword = "bind-secret" })
}
`, enabled, url)
	}

	steps := []resource.TestStep{
		{
			Config: config(false, "ldaps://ldap.example.com:636/dc=example,dc=com"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("dataiku_ldap_settings.test", "id", "ldap_settings"),
				checkSignOnField(client, dataiku.SignOnLDAP, "enabled", false),
				checkSignOnField(client, dataiku.SignOnLDAP, "url", "ldaps://ldap.example.com:636/dc=example,dc=com"),
				checkSignOnField(client, dataiku.SignOnLDAP, "useTls", true),
				checkSignOnSecretIsSet(client, dataiku.SignOnLDAP, "bindPassword", "bind-secret"),
				checkSignOnField(client, dataiku.SignOnLDAP, "groupNameAttribute", original["groupNameAttribute"]),
			),
		},
		{
			Config: config(false, "ldaps://ldap2.example.com:636/dc=example,dc=com"),
			Check:  checkSignOnField(client, dataiku.SignOnLDAP, "url", "ldaps://ldap2.example.com:636/dc=example,dc=com"),
		},
	}
	// Switching LDAP on is refused without a licence for it, which is what the
	// fake and an unlicensed instance both are. On a licensed instance this
	// step would really switch LDAP on, so it only runs when told the
	// instance has no licence.
	if fake != nil || os.Getenv("DATAIKU_TEST_UNLICENSED") != "" {
		steps = append(steps, resource.TestStep{
			Config:      config(true, "ldaps://ldap2.example.com:636/dc=example,dc=com"),
			ExpectError: regexp.MustCompile(`license\s+does\s+not\s+allow\s+you\s+to\s+enable\s+LDAP`),
		})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkSignOnIs(client, dataiku.SignOnLDAP, original),
		Steps:                    steps,
	})
}

func TestAccAzureADSettings(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnAzureAD)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkSignOnIs(client, dataiku.SignOnAzureAD, original),
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_azure_ad_settings" "test" {
  enabled = true

  settings_json = jsonencode({
    credentialsTenantId = "00000000-0000-0000-0000-000000000000"
    credentialsClientId = "11111111-1111-1111-1111-111111111111"
    loginAttributeRef   = "EMAIL"
    groupsLimit         = 200
  })

  secrets_json = jsonencode({ credentialsClientSecret = "entra-secret" })
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_azure_ad_settings.test", "id", "azure_ad_settings"),
					checkSignOnField(client, dataiku.SignOnAzureAD, "enabled", true),
					checkSignOnField(client, dataiku.SignOnAzureAD, "credentialsTenantId", "00000000-0000-0000-0000-000000000000"),
					checkSignOnField(client, dataiku.SignOnAzureAD, "loginAttributeRef", "EMAIL"),
					checkSignOnField(client, dataiku.SignOnAzureAD, "groupsLimit", 200),
					checkSignOnSecretIsSet(client, dataiku.SignOnAzureAD, "credentialsClientSecret", "entra-secret"),
					checkSignOnField(client, dataiku.SignOnAzureAD, "userQueryFilter", original["userQueryFilter"]),
				),
			},
			{
				ResourceName:            "dataiku_azure_ad_settings.test",
				ImportState:             true,
				ImportStateId:           "azure_ad_settings",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"settings_json", "secrets_json"},
			},
		},
	})
}

// DSS 15.2 answers a write of trustAllCerts = true with a document that says
// true, and goes on holding false. Only a read made after the write shows it,
// which is why the provider never takes the answer to a PUT as the result.
func TestAccAzureADSettingsReportAFieldDSSAcceptsAndDoesNotKeep(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepSignOn(t, dataiku.SignOnAzureAD)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_azure_ad_settings" "test" {
  enabled       = false
  settings_json = jsonencode({ groupsLimit = 200, trustAllCerts = true })
}
`,
				ExpectError: regexp.MustCompile(`trustAllCerts\s+\(sent\s+true,\s+stored\s+false\)`),
			},
		},
	})

	// groupsLimit was valid and was written. Checked here and not in
	// CheckDestroy, which is skipped when a failed create leaves no state.
	if err := checkSignOnIs(client, dataiku.SignOnAzureAD, original)(nil); err != nil {
		t.Errorf("after the refused apply: %s", err)
	}
}
