package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// checkPersonalKeysOf checks how many personal keys the instance lists for a
// user.
func checkPersonalKeysOf(client *dataiku.Client, user string, want int) func(*terraform.State) error {
	return func(*terraform.State) error {
		keys, err := client.ListPersonalAPIKeys(context.Background())
		if err != nil {
			return err
		}
		got := 0
		for _, key := range keys {
			if stringFromMap(key, "user") == user {
				got++
			}
		}
		if got != want {
			return fmt.Errorf("the instance lists %d personal key(s) for %s, want %d", got, user, want)
		}
		return nil
	}
}

func TestAccPersonalAPIKey(t *testing.T) {
	testAccSetup(t)
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := testAccUserProfiles(t)
	login := randName(t, "svc")

	config := func(description string) string {
		return fmt.Sprintf(`
resource "dataiku_user" "service" {
  login        = %[1]q
  display_name = "Service account"
  user_profile = %[2]q
  password     = "Tfacc-%[1]s-Pw9"
}

resource "dataiku_personal_api_key" "test" {
  user        = dataiku_user.service.login
  label       = "pipeline"
  description = %[3]q
}

# Somebody else's key, which the filtered list must leave out.
resource "dataiku_user" "other" {
  login        = "%[1]s-other"
  display_name = "Another account"
  user_profile = %[2]q
  password     = "Tfacc-%[1]s-Pw8"
}

resource "dataiku_personal_api_key" "other" {
  user  = dataiku_user.other.login
  label = "pipeline"
}

data "dataiku_personal_api_keys" "of_service" {
  user       = dataiku_user.service.login
  depends_on = [dataiku_personal_api_key.test, dataiku_personal_api_key.other]
}

data "dataiku_personal_api_keys" "all" {
  depends_on = [dataiku_personal_api_key.test, dataiku_personal_api_key.other]
}
`, login, profile, description)
	}

	var firstID, firstSecret string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			checkPersonalKeysOf(client, login, 0),
			checkPersonalKeysOf(client, login+"-other", 0),
		),
		Steps: []resource.TestStep{
			{
				Config: config("Nightly load"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("dataiku_personal_api_key.test", "id"),
					resource.TestCheckResourceAttrSet("dataiku_personal_api_key.test", "key"),
					resource.TestCheckResourceAttrSet("dataiku_personal_api_key.test", "created_on"),
					resource.TestCheckNoResourceAttr("dataiku_personal_api_key.test", "expires_on"),
					resource.TestCheckResourceAttr("dataiku_personal_api_key.test", "user", login),
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.of_service", "keys.#", "1"),
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.of_service", "keys.0.user", login),
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.of_service", "keys.0.label", "pipeline"),
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.of_service", "keys.0.description", "Nightly load"),
					resource.TestCheckResourceAttrPair("data.dataiku_personal_api_keys.of_service", "ids.0",
						"dataiku_personal_api_key.test", "id"),
					resource.TestCheckResourceAttrWith("data.dataiku_personal_api_keys.all", "keys.#", func(count string) error {
						if n, err := strconv.Atoi(count); err != nil || n < 2 {
							return fmt.Errorf("the unfiltered list has %s key(s), want both users' at least", count)
						}
						return nil
					}),
					checkPersonalKeysOf(client, login, 1),
					func(state *terraform.State) error {
						var err error
						if firstID, err = apiKeyAttr(state, "dataiku_personal_api_key.test", "id"); err != nil {
							return err
						}
						if firstSecret, err = apiKeyAttr(state, "dataiku_personal_api_key.test", "key"); err != nil {
							return err
						}
						// The secret is what matters: it has to be the real
						// one, not the mask a later read carries.
						works, err := apiKeyAuthenticates(firstSecret)
						if err != nil {
							return err
						}
						if !works {
							return fmt.Errorf("the key in state does not authenticate")
						}
						return nil
					},
				),
			},
			{
				// A refresh reads the mask. It must not replace the secret.
				Config: config("Nightly load"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(state *terraform.State) error {
					secret, err := apiKeyAttr(state, "dataiku_personal_api_key.test", "key")
					if err != nil {
						return err
					}
					if secret != firstSecret {
						return fmt.Errorf("the secret in state changed on a refresh")
					}
					return nil
				},
			},
			{
				ResourceName:            "dataiku_personal_api_key.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"key"},
			},
			{
				// A key cannot be changed, so this makes another and revokes
				// the first.
				Config: config("Hourly load"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_personal_api_key.test", plancheck.ResourceActionReplace),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkPersonalKeysOf(client, login, 1),
					func(state *terraform.State) error {
						id, err := apiKeyAttr(state, "dataiku_personal_api_key.test", "id")
						if err != nil {
							return err
						}
						if id == firstID {
							return fmt.Errorf("the key was not replaced")
						}
						works, err := apiKeyAuthenticates(firstSecret)
						if err != nil {
							return err
						}
						if works {
							return fmt.Errorf("the replaced key still authenticates")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccPersonalAPIKeyForAUserThatDoesNotExist(t *testing.T) {
	testAccSetup(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_personal_api_key" "test" {
  user  = "tfacc-nobody-by-this-login"
  label = "pipeline"
}
`,
				ExpectError: regexp.MustCompile(`(?s)tfacc-nobody-by-this-login.*doesn't\s+exist`),
			},
		},
	})
}

// Deleting a user leaves the user's keys behind. The list is how they are
// found, and import followed by destroy is how they are removed.
func TestAccPersonalAPIKeysListKeysOfADeletedUser(t *testing.T) {
	testAccSetup(t)
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := testAccUserProfiles(t)
	login := randName(t, "gone")
	ctx := context.Background()

	err = client.CreateUser(ctx, dataiku.CreateUserRequest{
		Login: login, DisplayName: "Leaver", SourceType: "LOCAL", Groups: []string{},
		UserProfile: profile, Password: "Tfacc-" + login + "-Pw9",
	})
	if err != nil {
		t.Fatalf("creating user %s: %s", login, err)
	}
	created, err := client.CreatePersonalAPIKey(ctx, login, "left-behind", "")
	if err != nil {
		_ = client.DeleteUser(ctx, login)
		t.Fatalf("creating a key for %s: %s", login, err)
	}
	id := stringFromMap(created, "id")
	t.Cleanup(func() {
		if err := client.DeletePersonalAPIKey(ctx, id); err != nil && !dataiku.IsNotFound(err) {
			t.Errorf("deleting the key left behind: %s", err)
		}
	})
	if err := client.DeleteUser(ctx, login); err != nil {
		t.Fatalf("deleting user %s: %s", login, err)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkPersonalKeysOf(client, login, 0),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
data "dataiku_personal_api_keys" "leaver" {
  user = %q
}
`, login),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.leaver", "keys.#", "1"),
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.leaver", "keys.0.id", id),
					resource.TestCheckResourceAttr("data.dataiku_personal_api_keys.leaver", "keys.0.label", "left-behind"),
					resource.TestCheckNoResourceAttr("data.dataiku_personal_api_keys.leaver", "keys.0.description"),
				),
			},
			{
				// Adopt the key so that destroying it revokes it.
				Config: fmt.Sprintf(`
resource "dataiku_personal_api_key" "left_behind" {
  user  = %q
  label = "left-behind"
}
`, login),
				ResourceName:       "dataiku_personal_api_key.left_behind",
				ImportState:        true,
				ImportStateId:      id,
				ImportStatePersist: true,
			},
			{
				Config: fmt.Sprintf(`
resource "dataiku_personal_api_key" "left_behind" {
  user  = %q
  label = "left-behind"
}
`, login),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// The lifetime of personal keys is an instance setting. A key made while it
// is set expires that many days after it was made.
func TestAccPersonalAPIKeyExpiresWhenTheInstanceSetsALifetime(t *testing.T) {
	testAccSetup(t)
	client, original := testAccKeepGeneralSettings(t)
	profile, _ := testAccUserProfiles(t)
	login := randName(t, "exp")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			checkPersonalKeysOf(client, login, 0),
			checkGeneralSettingsAre(client, original),
		),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "dataiku_general_settings" "key_lifetime" {
  settings_json = jsonencode({
    security = { apiKeysLifetimeDays = 30 }
  })
}

resource "dataiku_user" "service" {
  login        = %[1]q
  display_name = "Service account"
  user_profile = %[2]q
  password     = "Tfacc-%[1]s-Pw9"
}

resource "dataiku_personal_api_key" "test" {
  user  = dataiku_user.service.login
  label = "pipeline"

  depends_on = [dataiku_general_settings.key_lifetime]
}

data "dataiku_personal_api_keys" "of_service" {
  user       = dataiku_user.service.login
  depends_on = [dataiku_personal_api_key.test]
}
`, login, profile),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.dataiku_personal_api_keys.of_service", "keys.0.expires_on",
						"dataiku_personal_api_key.test", "expires_on"),
					func(state *terraform.State) error {
						createdOn, err := apiKeyAttr(state, "dataiku_personal_api_key.test", "created_on")
						if err != nil {
							return err
						}
						expiresOn, err := apiKeyAttr(state, "dataiku_personal_api_key.test", "expires_on")
						if err != nil {
							return err
						}
						created, err := time.Parse(time.RFC3339, createdOn)
						if err != nil {
							return fmt.Errorf("created_on %q: %w", createdOn, err)
						}
						expires, err := time.Parse(time.RFC3339, expiresOn)
						if err != nil {
							return fmt.Errorf("expires_on %q: %w", expiresOn, err)
						}
						if got := expires.Sub(created); got != 30*24*time.Hour {
							return fmt.Errorf("the key expires %s after it was made, want 30 days", got)
						}
						return nil
					},
				),
			},
		},
	})
}
