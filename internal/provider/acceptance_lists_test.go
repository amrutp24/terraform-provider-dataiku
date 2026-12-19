package provider

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// checkListIsSorted checks that a list attribute of strings is in order and
// has no duplicates. The lists feed for_each, where an order that changed
// between two reads of an unchanged instance would be read as a change.
func checkListIsSorted(resourceName, attribute string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s is not in state", resourceName)
		}
		count, err := strconv.Atoi(rs.Primary.Attributes[attribute+".#"])
		if err != nil {
			return fmt.Errorf("%s.%s has no length: %w", resourceName, attribute, err)
		}
		if count == 0 {
			return fmt.Errorf("%s.%s is empty", resourceName, attribute)
		}
		values := make([]string, count)
		for i := range values {
			values[i] = rs.Primary.Attributes[attribute+"."+strconv.Itoa(i)]
		}
		if !sort.StringsAreSorted(values) {
			return fmt.Errorf("%s.%s is not sorted: %v", resourceName, attribute, values)
		}
		for i := 1; i < count; i++ {
			if values[i] == values[i-1] {
				return fmt.Errorf("%s.%s lists %q twice", resourceName, attribute, values[i])
			}
		}
		return nil
	}
}

// checkListedUserIsIn finds a user in the users list and checks that their
// groups include one.
func checkListedUserIsIn(resourceName, login, group string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s is not in state", resourceName)
		}
		attributes := rs.Primary.Attributes
		count, _ := strconv.Atoi(attributes["users.#"])
		for i := 0; i < count; i++ {
			at := "users." + strconv.Itoa(i)
			if attributes[at+".login"] != login {
				continue
			}
			groups, _ := strconv.Atoi(attributes[at+".groups.#"])
			for j := 0; j < groups; j++ {
				if attributes[at+".groups."+strconv.Itoa(j)] == group {
					return nil
				}
			}
			return fmt.Errorf("user %q is listed without group %q", login, group)
		}
		return fmt.Errorf("user %q is not listed", login)
	}
}

// checkListedEntryLacks finds one entry of a list of objects and checks that
// an attribute of it is null, which in state means it is not there at all.
func checkListedEntryLacks(resourceName, list, keyAttribute, keyValue, attribute string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s is not in state", resourceName)
		}
		attributes := rs.Primary.Attributes
		count, _ := strconv.Atoi(attributes[list+".#"])
		for i := 0; i < count; i++ {
			at := list + "." + strconv.Itoa(i) + "."
			if attributes[at+keyAttribute] != keyValue {
				continue
			}
			if value, present := attributes[at+attribute]; present {
				return fmt.Errorf("%s of %q is %q in %s.%s, want null", attribute, keyValue, value, resourceName, list)
			}
			return nil
		}
		return fmt.Errorf("%q is not in %s.%s", keyValue, resourceName, list)
	}
}

// TestAccListDataSources creates one object of each kind and checks that the
// matching list reports it, with the id terraform import takes for it.
func TestAccListDataSources(t *testing.T) {
	testAccSetup(t)
	login := randName(t, "usr")
	group := randName(t, "grp")
	connection := randName(t, "conn")
	env := randName(t, "env")
	label := randName(t, "key")
	profile, _ := testAccUserProfiles(t)
	interpreter := testAccPythonInterpreter(t)

	config := fmt.Sprintf(`
resource "dataiku_group" "test" {
  name        = %[2]q
  description = "listed"
}

# Nothing optional is set on these two. The lists must report what is
# missing as null, the way the resources do, or a for_each import built from
# a list plans a change for every such object.
resource "dataiku_group" "bare" {
  name = "%[2]s_bare"
}

resource "dataiku_user" "bare" {
  login        = "%[1]s_bare"
  display_name = "Bare User"
  password     = "a-long-enough-password-2"
  user_profile = %[6]q
}

resource "dataiku_user" "test" {
  login        = %[1]q
  display_name = "Listed User"
  email        = "listed@example.com"
  password     = "a-long-enough-password-1"
  user_profile = %[6]q
  groups       = [dataiku_group.test.name]
}

resource "dataiku_connection" "test" {
  name        = %[3]q
  type        = "PostgreSQL"
  description = "listed"

  params_json = jsonencode({
    host     = "db.example.com"
    port     = "5432"
    password = "must-not-be-listed"
  })

  usable_by      = "ALLOWED"
  allowed_groups = [dataiku_group.test.name]
}

resource "dataiku_code_env" "test" {
  name                       = %[4]q
  lang                       = "PYTHON"
  python_interpreter         = %[7]q
  install_packages_on_change = false
}

resource "dataiku_global_api_key" "test" {
  label       = %[5]q
  description = "listed"
  groups      = [dataiku_group.test.name]
}

data "dataiku_users" "all" {
  depends_on = [dataiku_user.test, dataiku_user.bare]
}

data "dataiku_groups" "all" {
  depends_on = [dataiku_group.test, dataiku_group.bare]
}

data "dataiku_connections" "all" {
  depends_on = [dataiku_connection.test]
}

data "dataiku_code_envs" "all" {
  depends_on = [dataiku_code_env.test]
}

data "dataiku_global_api_keys" "all" {
  depends_on = [dataiku_global_api_key.test]
}

data "dataiku_plugins" "all" {}
`, login, group, connection, env, label, profile, interpreter)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemAttr("data.dataiku_users.all", "logins.*", login),
					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_users.all", "users.*", map[string]string{
						"login":        login,
						"display_name": "Listed User",
						"email":        "listed@example.com",
						"source_type":  "LOCAL",
						"user_profile": profile,
						"enabled":      "true",
					}),
					// DSS gives a new user a group of their own as well, so the
					// one the configuration names is among the groups, not the
					// whole list.
					checkListedUserIsIn("data.dataiku_users.all", login, group),
					checkListIsSorted("data.dataiku_users.all", "logins"),
					checkListedEntryLacks("data.dataiku_users.all", "users", "login", login+"_bare", "email"),
					checkListedEntryLacks("data.dataiku_groups.all", "groups", "name", group+"_bare", "description"),

					resource.TestCheckTypeSetElemAttr("data.dataiku_groups.all", "names.*", group),
					// The groups an instance ships with are listed too.
					resource.TestCheckTypeSetElemAttr("data.dataiku_groups.all", "names.*", "administrators"),
					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_groups.all", "groups.*", map[string]string{
						"name":        group,
						"description": "listed",
						"source_type": "LOCAL",
						"admin":       "false",
					}),
					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_groups.all", "groups.*", map[string]string{
						"name":  "administrators",
						"admin": "true",
					}),
					checkListIsSorted("data.dataiku_groups.all", "names"),

					resource.TestCheckTypeSetElemAttr("data.dataiku_connections.all", "names.*", connection),
					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_connections.all", "connections.*", map[string]string{
						"name":             connection,
						"type":             "PostgreSQL",
						"description":      "listed",
						"usable_by":        "ALLOWED",
						"allowed_groups.#": "1",
						"allowed_groups.0": group,
					}),
					checkListIsSorted("data.dataiku_connections.all", "names"),
					checkStateHasNoSecret("data.dataiku_connections.all", "must-not-be-listed"),

					resource.TestCheckTypeSetElemAttr("data.dataiku_code_envs.all", "ids.*", "PYTHON/"+env),
					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_code_envs.all", "code_envs.*", map[string]string{
						"id":              "PYTHON/" + env,
						"name":            env,
						"lang":            "PYTHON",
						"deployment_mode": "DESIGN_MANAGED",
					}),
					checkListIsSorted("data.dataiku_code_envs.all", "ids"),

					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_global_api_keys.all", "keys.*", map[string]string{
						"label":       label,
						"description": "listed",
						"admin":       "false",
						"groups.#":    "1",
						"groups.0":    group,
					}),
					resource.TestCheckTypeSetElemAttrPair(
						"data.dataiku_global_api_keys.all", "ids.*", "dataiku_global_api_key.test", "id"),
					resource.TestMatchTypeSetElemNestedAttrs("data.dataiku_global_api_keys.all", "keys.*",
						map[string]*regexp.Regexp{
							"label":      regexp.MustCompile("^" + label + "$"),
							"created_on": regexp.MustCompile(`^20\d\d-\d\d-\d\dT\d\d:\d\d:\d\dZ$`),
						}),
					checkListIsSorted("data.dataiku_global_api_keys.all", "ids"),
					// A key's secret is returned once, at creation, and must
					// not turn up in a list.
					func(state *terraform.State) error {
						secret := state.RootModule().Resources["dataiku_global_api_key.test"].Primary.Attributes["key"]
						if secret == "" {
							return fmt.Errorf("the key resource holds no secret to look for")
						}
						return checkStateHasNoSecret("data.dataiku_global_api_keys.all", secret)(state)
					},

					// A new instance already has plugins of its own.
					resource.TestCheckTypeSetElemAttr("data.dataiku_plugins.all", "ids.*", "builtin-macros"),
					resource.TestCheckTypeSetElemNestedAttrs("data.dataiku_plugins.all", "plugins.*", map[string]string{
						"id":     "builtin-macros",
						"is_dev": "false",
					}),
					checkListIsSorted("data.dataiku_plugins.all", "ids"),
				),
			},
		},
	})
}
