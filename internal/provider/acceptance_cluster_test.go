package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// Every cluster these tests make has an id that starts with this, and the
// sweep after each test removes nothing else.
const testAccClusterPrefix = "tfacc-"

const testAccClusterPlugin = "tf-test-clusters"

// testAccClusterSetup returns a client for looking at what the instance
// stored, and makes sure the test leaves no cluster of its own behind
// whatever happens to it.
func testAccClusterSetup(t *testing.T) (*fakeDSS, *dataiku.Client) {
	t.Helper()
	fake := testAccSetup(t)

	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	clusters, err := client.ListClusters(context.Background())
	if err != nil {
		t.Fatalf("listing clusters: %s", err)
	}
	for _, cluster := range clusters {
		if strings.HasPrefix(cluster.ID, testAccClusterPrefix) || strings.HasPrefix(cluster.Name, testAccClusterPrefix) {
			t.Fatalf("cluster %q (id %q) is left over from an earlier run; delete it first", cluster.Name, cluster.ID)
		}
	}
	t.Cleanup(func() { testAccSweepClusters(context.Background(), t, client) })
	return fake, client
}

// testAccSweepClusters deletes what a failed test left. A delete does not
// stop a cluster first, which is wrong for a real cluster type and exactly
// right here: the test type's stop can be told to fail.
func testAccSweepClusters(ctx context.Context, t *testing.T, client *dataiku.Client) {
	t.Helper()
	clusters, err := client.ListClusters(ctx)
	if err != nil {
		t.Logf("sweeping clusters: %s", err)
		return
	}
	for _, cluster := range clusters {
		if !strings.HasPrefix(cluster.ID, testAccClusterPrefix) && !strings.HasPrefix(cluster.Name, testAccClusterPrefix) {
			continue
		}
		if err := client.DeleteCluster(ctx, cluster.ID); err != nil {
			t.Logf("sweeping cluster %s: %s", cluster.ID, err)
		}
	}
}

// testAccClusterType makes the test cluster type available and returns its
// id. The type comes from the plugin in testdata/tf-test-clusters: it starts
// and stops without touching anything, and can be told to take a while or to
// fail. The fake runs the same rules itself. A real instance gets the plugin
// uploaded, and loses it again afterwards unless it was already there.
func testAccClusterType(t *testing.T, fake *fakeDSS, client *dataiku.Client) string {
	t.Helper()
	if fake != nil {
		fake.mu.Lock()
		fake.clusters.types[fakeClusterTestType] = true
		fake.mu.Unlock()
		return fakeClusterTestType
	}

	ctx := context.Background()
	if _, found, err := client.GetPlugin(ctx, testAccClusterPlugin); err != nil {
		t.Fatalf("looking for the test plugin: %s", err)
	} else if found {
		return fakeClusterTestType
	}

	archive := &bytes.Buffer{}
	writer := zip.NewWriter(archive)
	root := filepath.Join("testdata", testAccClusterPlugin)
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		out, err := writer.Create(filepath.ToSlash(relative))
		if err != nil {
			return err
		}
		_, err = out.Write(content)
		return err
	})
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		t.Fatalf("packing the test plugin: %s", err)
	}

	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	part, err := form.CreateFormFile("file", testAccClusterPlugin+".zip")
	if err == nil {
		_, err = part.Write(archive.Bytes())
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		t.Fatalf("building the upload: %s", err)
	}
	host := strings.TrimSuffix(strings.TrimRight(os.Getenv("DATAIKU_HOST"), "/"), "/public/api")
	request, err := http.NewRequest(http.MethodPost, host+"/public/api/plugins/actions/installFromZip", body)
	if err != nil {
		t.Fatal(err)
	}
	request.SetBasicAuth(os.Getenv("DATAIKU_API_KEY"), "")
	request.Header.Set("Content-Type", form.FormDataContentType())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("uploading the test plugin: %s", err)
	}
	answer, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("uploading the test plugin: HTTP %d: %s", response.StatusCode, answer)
	}

	t.Cleanup(func() {
		// DSS refuses to remove a plugin a cluster still uses.
		testAccSweepClusters(context.Background(), t, client)
		if err := client.DeletePlugin(context.Background(), testAccClusterPlugin, false); err != nil {
			t.Logf("removing the test plugin: %s", err)
		}
	})
	return fakeClusterTestType
}

func testAccClusterDocument(client *dataiku.Client, id string) (map[string]any, error) {
	document, found, err := client.GetCluster(context.Background(), id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("there is no cluster %q on the instance", id)
	}
	return document, nil
}

// checkClusterHolds asserts on the instance, not on state: the value at each
// dotted path of the cluster's document.
func checkClusterHolds(client *dataiku.Client, id string, want map[string]any) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		document, err := testAccClusterDocument(client, id)
		if err != nil {
			return err
		}
		for at, wanted := range want {
			got, present := getPath(document, strings.Split(at, "."))
			if wanted == nil {
				if present && got != nil {
					return fmt.Errorf("cluster %s: %s should be absent, and is %s", id, at, compactJSON(got))
				}
				continue
			}
			if !present || !jsonEqualValues(wanted, got) {
				return fmt.Errorf("cluster %s: %s is %s, want %s", id, at, compactJSON(got), compactJSON(wanted))
			}
		}
		return nil
	}
}

func checkClustersGone(client *dataiku.Client) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		clusters, err := client.ListClusters(context.Background())
		if err != nil {
			return err
		}
		for _, cluster := range clusters {
			if strings.HasPrefix(cluster.ID, testAccClusterPrefix) || strings.HasPrefix(cluster.Name, testAccClusterPrefix) {
				return fmt.Errorf("cluster %q (id %q, state %s) is still on the instance", cluster.Name, cluster.ID, cluster.State)
			}
		}
		return nil
	}
}

// assertClustersGone is for after resource.Test returns, in a test that ends
// on a create that fails. The test framework skips CheckDestroy when nothing
// is in state, so a create that recorded nothing would leave a cluster behind
// and the check that should say so would never run.
func assertClustersGone(t *testing.T, client *dataiku.Client) {
	t.Helper()
	if err := checkClustersGone(client)(nil); err != nil {
		t.Errorf("after the test: %s", err)
	}
}

func checkJSONAttr(resourceName, attribute string, want map[string]any) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s is not in state", resourceName)
		}
		raw, present := rs.Primary.Attributes[attribute]
		if want == nil {
			if present && raw != "" {
				return fmt.Errorf("%s.%s should be unset, and is %s", resourceName, attribute, raw)
			}
			return nil
		}
		got := map[string]any{}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			return fmt.Errorf("%s.%s is not a JSON object: %q", resourceName, attribute, raw)
		}
		if !jsonEqualValues(want, got) {
			return fmt.Errorf("%s.%s is %s, want %s", resourceName, attribute, raw, compactJSON(want))
		}
		return nil
	}
}

// A manual cluster from creation to destroy: what is stored, a rename that
// keeps the id, settings that leave their neighbours alone, and an import.
func TestAccCluster(t *testing.T) {
	_, client := testAccClusterSetup(t)
	const id = "tfacc-manual"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_cluster" "test" {
  name          = "tfacc-manual"
  usable_by_all = true

  settings_json = jsonencode({
    containerSettings = {
      executionConfigsGenericOverrides = {
        kubeConfigPath = "/home/dataiku/.kube/config"
        kubeCtlContext = "analytics"
      }
    }
  })

  permission {
    group = "data_team"
    use   = true
  }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "id", id),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "type", "manual"),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "architecture", "KUBERNETES"),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "NONE"),
					resource.TestMatchResourceAttr("dataiku_cluster.test", "owner", regexp.MustCompile(`^api:.+`)),
					resource.TestCheckNoResourceAttr("dataiku_cluster.test", "started"),
					checkClusterHolds(client, id, map[string]any{
						"name":         "tfacc-manual",
						"type":         "manual",
						"architecture": "KUBERNETES",
						"usableByAll":  true,
						"permissions": []any{
							map[string]any{"group": "data_team", "use": true, "update": false, "manageUsers": false},
						},
						"containerSettings.executionConfigsGenericOverrides.kubeConfigPath": "/home/dataiku/.kube/config",
						"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": "analytics",
						// A neighbour of the two fields above, which a write
						// that sent only those two would have reset.
						"containerSettings.executionConfigsGenericOverrides.createNamespace":  false,
						"containerSettings.executionConfigsGenericOverrides.customSHMValueMB": -1,
					}),
				),
			},
			{
				// Renamed, with a different owner, other rights and another
				// setting. The id is the one thing that stays.
				Config: `
resource "dataiku_cluster" "test" {
  name  = "tfacc-manual-renamed"
  owner = "admin"

  settings_json = jsonencode({
    containerSettings = {
      executionConfigsGenericOverrides = {
        customSHMValueMB = 2
        kubeConfigPath   = "/home/dataiku/.kube/config"
        kubeCtlContext   = null
      }
    }
  })

  permission {
    group  = "readers"
    use    = true
    update = true
  }
  permission {
    group        = "data_team"
    manage_users = true
  }
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_cluster.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "id", id),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "owner", "admin"),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "usable_by_all", "false"),
					checkClusterHolds(client, id, map[string]any{
						"name":        "tfacc-manual-renamed",
						"owner":       "admin",
						"usableByAll": false,
						"permissions": []any{
							map[string]any{"group": "readers", "use": true, "update": true, "manageUsers": false},
							map[string]any{"group": "data_team", "use": false, "update": false, "manageUsers": true},
						},
						"containerSettings.executionConfigsGenericOverrides.customSHMValueMB": 2,
						"containerSettings.executionConfigsGenericOverrides.kubeConfigPath":   "/home/dataiku/.kube/config",
						"containerSettings.executionConfigsGenericOverrides.kubeCtlContext":   nil,
					}),
				),
			},
			{
				ResourceName:      "dataiku_cluster.test",
				ImportState:       true,
				ImportStateId:     id,
				ImportStateVerify: true,
				// Settings are read only once the configuration names some.
				ImportStateVerifyIgnore: []string{"settings_json"},
			},
		},
	})
}

// A setting changed in the DSS interface is drift only when it is one the
// configuration names. The cluster document has hundreds of others.
func TestAccClusterReportsDriftOnManagedSettingsOnly(t *testing.T) {
	_, client := testAccClusterSetup(t)
	const id = "tfacc-drift"
	config := `
resource "dataiku_cluster" "test" {
  name = "tfacc-drift"
  settings_json = jsonencode({
    containerSettings = {
      executionConfigsGenericOverrides = { kubeCtlContext = "analytics" }
    }
  })
}
`
	change := func(at string, value any) func() {
		return func() {
			_, err := client.UpdateCluster(context.Background(), id, func(document map[string]any) error {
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
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: change("containerSettings.executionConfigsGenericOverrides.customSHMValueMB", 9),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: checkClusterHolds(client, id, map[string]any{"containerSettings.executionConfigsGenericOverrides.customSHMValueMB": 9}),
			},
			{
				PreConfig: change("containerSettings.executionConfigsGenericOverrides.kubeCtlContext", "someone-elses"),
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_cluster.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkClusterHolds(client, id, map[string]any{
					"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": "analytics",
					// Putting the managed field back must not undo the other.
					"containerSettings.executionConfigsGenericOverrides.customSHMValueMB": 9,
				}),
			},
		},
	})
}

// DSS creates a second cluster of the same name under another id and says
// nothing. Terraform would then be managing a cluster nobody asked for.
func TestAccClusterRefusesANameAlreadyTaken(t *testing.T) {
	_, client := testAccClusterSetup(t)
	ctx := context.Background()

	inTheWay := func(name, architecture string) string {
		created, err := client.CreateCluster(ctx, map[string]any{
			"name": name, "type": "manual", "architecture": architecture, "params": map[string]any{},
		})
		if err != nil {
			t.Fatalf("creating the cluster that is in the way: %s", err)
		}
		return stringFromMap(created, "id")
	}

	for name, tc := range map[string]struct {
		prepare func() string
		config  string
	}{
		"same name and id": {
			func() string { return inTheWay("tfacc-taken", "KUBERNETES") },
			`name = "tfacc-taken"`,
		},
		// The id of this one is tfacc-taken_by_name, so only its name is in
		// the way.
		"same name under another id": {
			func() string { return inTheWay("tfacc-taken by name", "HADOOP") },
			`name         = "tfacc-taken by name"
  architecture = "HADOOP"`,
		},
		// Renamed since it was created, so only its id is in the way.
		"an id that was once this name": {
			func() string {
				id := inTheWay("tfacc-taken-id", "KUBERNETES")
				_, err := client.UpdateCluster(ctx, id, func(document map[string]any) error {
					document["name"] = "tfacc-renamed-since"
					return nil
				})
				if err != nil {
					t.Fatalf("renaming the cluster that is in the way: %s", err)
				}
				return id
			},
			`name = "tfacc-taken-id"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			existing := tc.prepare()
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      fmt.Sprintf("resource \"dataiku_cluster\" \"test\" {\n  %s\n}\n", tc.config),
						ExpectError: regexp.MustCompile(`cluster\s+already\s+exists`),
					},
				},
			})

			clusters, err := client.ListClusters(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, cluster := range clusters {
				if strings.HasPrefix(cluster.ID, testAccClusterPrefix) {
					ids = append(ids, cluster.ID)
				}
			}
			if len(ids) != 1 || ids[0] != existing {
				t.Errorf("the instance should still have the one cluster %q, and has %v", existing, ids)
			}
			testAccSweepClusters(ctx, t, client)
		})
	}
}

// DSS answers 200 to a field it does not know and drops it. The apply has to
// say so, and an update must not leave the cluster half changed.
func TestAccClusterReportsWhatDSSDidNotStore(t *testing.T) {
	_, client := testAccClusterSetup(t)

	t.Run("on create", func(t *testing.T) {
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: `
resource "dataiku_cluster" "test" {
  name = "tfacc-unknown"
  settings_json = jsonencode({
    containerSettings = { notAFieldOfACluster = true }
  })
}
`,
					ExpectError: regexp.MustCompile(`(?s)did\s+not\s+apply\s+every\s+setting.*containerSettings\.notAFieldOfACluster\s+\(dropped\)`),
				},
			},
		})
		assertClustersGone(t, client)
	})

	t.Run("on update", func(t *testing.T) {
		const id = "tfacc-unknown-update"
		good := `
resource "dataiku_cluster" "test" {
  name = "tfacc-unknown-update"
  settings_json = jsonencode({
    containerSettings = {
      executionConfigsGenericOverrides = { kubeCtlContext = "analytics" }
    }
  })
}
`
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			CheckDestroy:             checkClustersGone(client),
			Steps: []resource.TestStep{
				{Config: good},
				{
					// One change DSS takes and one it drops, in the same write.
					Config: `
resource "dataiku_cluster" "test" {
  name = "tfacc-unknown-update"
  settings_json = jsonencode({
    containerSettings = {
      notAFieldOfACluster = true
      executionConfigsGenericOverrides = { kubeCtlContext = "half-applied" }
    }
  })
}
`,
					ExpectError: regexp.MustCompile(`(?s)did\s+not\s+apply\s+every\s+setting.*previous\s+settings\s+have\s+been\s+put\s+back`),
				},
				{
					PreConfig: func() {
						err := checkClusterHolds(client, id, map[string]any{
							"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": "analytics",
						})(nil)
						if err != nil {
							t.Errorf("after the refused update: %s", err)
						}
					},
					Config: good,
				},
			},
		})
	})
}

// What the plan can refuse without asking the instance.
func TestAccClusterRejectsAtPlanTime(t *testing.T) {
	testAccSetup(t)

	for name, tc := range map[string]struct {
		config string
		want   string
	}{
		"a Kubernetes name DSS would not create": {
			`name = "tfacc_under_score"`,
			`Invalid\s+cluster\s+name`,
		},
		"parameters on a manual cluster": {
			`name = "tfacc-plan"
  config_json = jsonencode({ clusterId = "x" })`,
			`manual\s+cluster\s+has\s+no\s+parameters`,
		},
		"secret parameters on a manual cluster": {
			`name = "tfacc-plan"
  secret_config_json = jsonencode({ token = "x" })`,
			`manual\s+cluster\s+has\s+no\s+parameters`,
		},
		"started on a manual cluster": {
			`name = "tfacc-plan"
  started = true`,
			`manual\s+cluster\s+has\s+nothing\s+to\s+start`,
		},
		"a null parameter": {
			`name = "tfacc-plan"
  type = "pycluster_some-plugin_some-type"
  config_json = jsonencode({ clusterId = "x", region = null })`,
			`(?s)Null\s+parameter.*region`,
		},
		"a parameter in both arguments": {
			`name = "tfacc-plan"
  type = "pycluster_some-plugin_some-type"
  config_json = jsonencode({ connection = { accessKey = "a", secretKey = "b" } })
  secret_config_json = jsonencode({ connection = { secretKey = "b" } })`,
			`(?s)Parameter\s+set\s+twice.*connection\.secretKey`,
		},
		"something in settings_json that is not a settings group": {
			`name = "tfacc-plan"
  settings_json = jsonencode({ usableByAll = true })`,
			`(?s)Not\s+a\s+settings\s+group.*usableByAll`,
		},
		"an architecture DSS does not have": {
			`name = "tfacc-plan"
  architecture = "MESOS"`,
			`Invalid\s+Attribute\s+Value\s+Match`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      fmt.Sprintf("resource \"dataiku_cluster\" \"test\" {\n  %s\n}\n", tc.config),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(tc.want),
					},
				},
			})
		})
	}
}

// A Hadoop cluster may be named anything, and its id is then not its name.
func TestAccClusterWhoseIDIsNotItsName(t *testing.T) {
	_, client := testAccClusterSetup(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_cluster" "test" {
  name         = "tfacc-hadoop cluster"
  architecture = "HADOOP"
  owner        = "admin"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "id", "tfacc-hadoop_cluster"),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "name", "tfacc-hadoop cluster"),
					// A new cluster belongs to the key that made it, whatever
					// the request said. The owner is written afterwards.
					resource.TestCheckResourceAttr("dataiku_cluster.test", "owner", "admin"),
					checkClusterHolds(client, "tfacc-hadoop_cluster", map[string]any{
						"name": "tfacc-hadoop cluster", "architecture": "HADOOP", "owner": "admin",
					}),
				),
			},
			{
				ResourceName:      "dataiku_cluster.test",
				ImportState:       true,
				ImportStateId:     "tfacc-hadoop_cluster",
				ImportStateVerify: true,
			},
		},
	})
}

func testAccStartedClusterConfig(clusterType, extra string) string {
	return fmt.Sprintf(`
resource "dataiku_cluster" "test" {
  name = "tfacc-run"
  type = %q
%s
}
`, clusterType, extra)
}

// A plugin cluster through its life: started, stopped without being deleted,
// started again, and given new parameters while running, which DSS only
// accepts on a stopped cluster.
func TestAccClusterStartsAndStops(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)
	const id = "tfacc-run"

	parameters := func(context string) string {
		return fmt.Sprintf(`
  config_json = jsonencode({
    kubeConfigPath = "/home/dataiku/.kube/config"
    context        = %q
  })
  secret_config_json = jsonencode({ token = "not-a-real-token" })
`, context)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			if err := checkClustersGone(client)(s); err != nil {
				return err
			}
			if fake != nil {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				if len(fake.clusters.deletedWhileRunning) > 0 {
					return fmt.Errorf("deleted without being stopped first: %v", fake.clusters.deletedWhileRunning)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testAccStartedClusterConfig(clusterType, parameters("first")+"  started = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "RUNNING"),
					resource.TestCheckResourceAttr("dataiku_cluster.test", "started", "true"),
					// The token is in the cluster, and not in the argument
					// that plans show.
					checkJSONAttr("dataiku_cluster.test", "config_json", map[string]any{
						"kubeConfigPath": "/home/dataiku/.kube/config", "context": "first",
					}),
					checkClusterHolds(client, id, map[string]any{
						"state": "RUNNING",
						"params.config": map[string]any{
							"kubeConfigPath": "/home/dataiku/.kube/config", "context": "first", "token": "not-a-real-token",
						},
						// What the start wrote.
						"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": "first",
						"data.sawToken": true,
					}),
				),
			},
			{
				// The start changed the cluster's settings. None of them is
				// managed here, so none of it is drift.
				Config: testAccStartedClusterConfig(clusterType, parameters("first")+"  started = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A change that is not to the parameters is no reason to
				// stop a running cluster.
				Config: testAccStartedClusterConfig(clusterType, parameters("first")+"  started = true\n  usable_by_all = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkClusterHolds(client, id, map[string]any{"state": "RUNNING", "usableByAll": true}),
					func(_ *terraform.State) error {
						if fake == nil {
							return nil
						}
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if n := fake.clusters.stops[id]; n != 0 {
							return fmt.Errorf("the cluster was stopped %d time(s) for a change that did not need it", n)
						}
						return nil
					},
				),
			},
			{
				Config: testAccStartedClusterConfig(clusterType, parameters("first")+"  started = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "NONE"),
					// Still there: a stop that does not say otherwise deletes
					// the cluster.
					checkClusterHolds(client, id, map[string]any{"state": "NONE"}),
				),
			},
			{
				Config: testAccStartedClusterConfig(clusterType, parameters("first")+"  started = true"),
				Check:  checkClusterHolds(client, id, map[string]any{"state": "RUNNING"}),
			},
			{
				Config: testAccStartedClusterConfig(clusterType, parameters("second")+"  started = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "RUNNING"),
					checkClusterHolds(client, id, map[string]any{
						"state":                 "RUNNING",
						"params.config.context": "second",
						// Only a restart makes the plugin read its parameters.
						"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": "second",
					}),
					func(_ *terraform.State) error {
						if fake == nil {
							return nil
						}
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if n := fake.clusters.refusedSetupChanges; n != 0 {
							return fmt.Errorf("the parameters were sent to a running cluster %d time(s)", n)
						}
						return nil
					},
				),
			},
		},
	})
}

// Deleting a running cluster through the API does not stop it, so whatever a
// plugin created would be left running with its record gone. A destroy has
// to stop it first, and has to leave it alone when the stop fails.
func TestAccClusterIsNotDeletedWhenItCannotBeStopped(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)
	const id = "tfacc-run"

	config := testAccStartedClusterConfig(clusterType, `
  config_json = jsonencode({
    kubeConfigPath = "/home/dataiku/.kube/config"
    failStop       = true
  })
  started = true
`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Unable\s+to\s+stop.*asked\s+to\s+fail\s+on\s+stop`),
			},
			{
				PreConfig: func() {
					err := checkClusterHolds(client, id, map[string]any{"state": "RUNNING"})(nil)
					if err != nil {
						t.Errorf("after the destroy that could not stop the cluster: %s", err)
					}
					// Nothing can stop this cluster, which is the point of
					// it. Take it away so the test can end.
					if err := client.DeleteCluster(context.Background(), id); err != nil {
						t.Fatal(err)
					}
				},
				Config: `data "dataiku_clusters" "all" {}`,
			},
		},
	})
}

// A start that fails says why, in the plugin's words, and leaves nothing
// behind once the failed resource has been cleaned up.
func TestAccClusterReportsAStartThatFailed(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccStartedClusterConfig(clusterType, `
  config_json = jsonencode({
    kubeConfigPath = "/home/dataiku/.kube/config"
    failStart      = true
  })
  started = true
`),
				ExpectError: regexp.MustCompile(`(?s)Unable\s+to\s+start.*asked\s+to\s+fail\s+on\s+start`),
			},
		},
	})
	assertClustersGone(t, client)
}

// With no opinion on whether the cluster runs, Terraform leaves that to
// whoever starts and stops it, and puts it back the way it found it after a
// change that needs it stopped.
func TestAccClusterStartedByHandIsLeftRunning(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)
	const id = "tfacc-run"

	config := func(context string) string {
		return testAccStartedClusterConfig(clusterType, fmt.Sprintf(`
  config_json = jsonencode({
    kubeConfigPath = "/home/dataiku/.kube/config"
    context        = %q
  })
`, context))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: config("first"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "NONE"),
					resource.TestCheckNoResourceAttr("dataiku_cluster.test", "started"),
				),
			},
			{
				PreConfig: func() {
					if err := client.StartCluster(context.Background(), id); err != nil {
						t.Fatalf("starting the cluster by hand: %s", err)
					}
				},
				Config: config("first"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "RUNNING"),
			},
			{
				Config: config("second"),
				Check: checkClusterHolds(client, id, map[string]any{
					"state":                 "RUNNING",
					"params.config.context": "second",
					"containerSettings.executionConfigsGenericOverrides.kubeCtlContext": "second",
				}),
			},
		},
	})
}

// A cluster the configuration says is running, and that someone stopped, is
// a difference to put right.
func TestAccClusterStoppedByHandIsStartedAgain(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)
	const id = "tfacc-run"

	config := testAccStartedClusterConfig(clusterType, `
  config_json = jsonencode({ kubeConfigPath = "/home/dataiku/.kube/config" })
  started     = true
`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					if err := client.StopCluster(context.Background(), id); err != nil {
						t.Fatalf("stopping the cluster by hand: %s", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_cluster.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: checkClusterHolds(client, id, map[string]any{"state": "RUNNING"}),
			},
		},
	})
}

// Parameters are the whole set: one added or changed in the DSS interface is
// drift, a secret one included, and an apply takes it out again.
func TestAccClusterReportsDriftOnParameters(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)
	const id = "tfacc-run"

	config := testAccStartedClusterConfig(clusterType, `
  config_json = jsonencode({
    kubeConfigPath = "/home/dataiku/.kube/config"
    nested         = { region = "eu-west-1" }
  })
  secret_config_json = jsonencode({
    token  = "not-a-real-token"
    nested = { secretKey = "not-a-real-key" }
  })
`)
	wanted := map[string]any{
		"kubeConfigPath": "/home/dataiku/.kube/config",
		"token":          "not-a-real-token",
		"nested":         map[string]any{"region": "eu-west-1", "secretKey": "not-a-real-key"},
	}
	change := func(at string, value any) func() {
		return func() {
			_, err := client.UpdateCluster(context.Background(), id, func(document map[string]any) error {
				setPath(document, strings.Split(at, "."), value)
				return nil
			})
			if err != nil {
				t.Fatalf("changing %s out of band: %s", at, err)
			}
		}
	}
	isUpdate := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction("dataiku_cluster.test", plancheck.ResourceActionUpdate),
		},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkClusterHolds(client, id, map[string]any{"params.config": wanted}),
					checkJSONAttr("dataiku_cluster.test", "config_json", map[string]any{
						"kubeConfigPath": "/home/dataiku/.kube/config",
						"nested":         map[string]any{"region": "eu-west-1"},
					}),
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// What a refresh makes of it: the new parameter shows, and
				// the secret ones stay out of the argument plans display.
				PreConfig:          change("params.config.addedByHand", "x"),
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkJSONAttr("dataiku_cluster.test", "config_json", map[string]any{
						"kubeConfigPath": "/home/dataiku/.kube/config",
						"nested":         map[string]any{"region": "eu-west-1"},
						"addedByHand":    "x",
					}),
					checkJSONAttr("dataiku_cluster.test", "secret_config_json", map[string]any{
						"token":  "not-a-real-token",
						"nested": map[string]any{"secretKey": "not-a-real-key"},
					}),
				),
			},
			{
				Config:           config,
				ConfigPlanChecks: isUpdate,
				Check:            checkClusterHolds(client, id, map[string]any{"params.config": wanted}),
			},
			{
				PreConfig:          change("params.config.nested.secretKey", "rotated-by-hand"),
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkJSONAttr("dataiku_cluster.test", "config_json", map[string]any{
						"kubeConfigPath": "/home/dataiku/.kube/config",
						"nested":         map[string]any{"region": "eu-west-1"},
					}),
					checkJSONAttr("dataiku_cluster.test", "secret_config_json", map[string]any{
						"token":  "not-a-real-token",
						"nested": map[string]any{"secretKey": "rotated-by-hand"},
					}),
				),
			},
			{
				Config:           config,
				ConfigPlanChecks: isUpdate,
				Check:            checkClusterHolds(client, id, map[string]any{"params.config": wanted}),
			},
			{
				// An import has no way to know which parameters are secret,
				// so all of them arrive in config_json.
				ResourceName:  "dataiku_cluster.test",
				ImportState:   true,
				ImportStateId: id,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d resources, want 1", len(states))
					}
					got := map[string]any{}
					if err := json.Unmarshal([]byte(states[0].Attributes["config_json"]), &got); err != nil {
						return fmt.Errorf("config_json after import: %w", err)
					}
					if !jsonEqualValues(wanted, got) {
						return fmt.Errorf("config_json after import is %s, want %s", compactJSON(got), compactJSON(wanted))
					}
					if v := states[0].Attributes["type"]; v != clusterType {
						return fmt.Errorf("type after import is %q", v)
					}
					return nil
				},
			},
		},
	})
}

// A plugin type has one architecture. DSS stores that one whatever it was
// asked for, and answers 400 to a type it does not know.
func TestAccClusterReportsATypeItCannotBe(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)

	for name, tc := range map[string]struct {
		config string
		want   string
	}{
		"the wrong architecture for the type": {
			fmt.Sprintf(`
  name         = "tfacc-run"
  type         = %q
  architecture = "HADOOP"
`, clusterType),
			`Wrong\s+architecture\s+for\s+this\s+cluster\s+type`,
		},
		"a type no installed plugin has": {
			`
  name = "tfacc-run"
  type = "pycluster_no-such-plugin_no-such-type"
`,
			`(?s)Unable\s+to\s+create.*does\s+not\s+know\s+the\s+cluster\s+type`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      fmt.Sprintf("resource \"dataiku_cluster\" \"test\" {%s}\n", tc.config),
						ExpectError: regexp.MustCompile(tc.want),
					},
				},
			})
			assertClustersGone(t, client)
		})
	}
}

// A type that comes from another resource is not known when the plan is
// validated. What a manual cluster cannot take is then refused at apply,
// before anything is created.
func TestAccClusterRejectsAtApplyWhatThePlanCouldNotSee(t *testing.T) {
	_, client := testAccClusterSetup(t)

	for name, tc := range map[string]struct {
		argument string
		want     string
	}{
		"parameters": {`config_json = jsonencode({ clusterId = "x" })`, `manual\s+cluster\s+has\s+no\s+parameters`},
		"started":    {`started = true`, `manual\s+cluster\s+has\s+nothing\s+to\s+start`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: fmt.Sprintf(`
resource "terraform_data" "type" {
  input = "manual"
}

resource "dataiku_cluster" "test" {
  name = "tfacc-late"
  type = terraform_data.type.output
  %s
}
`, tc.argument),
						ExpectError: regexp.MustCompile(tc.want),
					},
				},
			})
			assertClustersGone(t, client)
		})
	}
}

// A cluster deleted in the DSS interface answers 403 from then on, which
// must read as gone and not as a failure.
func TestAccClusterDeletedByHandIsCreatedAgain(t *testing.T) {
	_, client := testAccClusterSetup(t)
	const id = "tfacc-vanishing"
	config := `
resource "dataiku_cluster" "test" {
  name = "tfacc-vanishing"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					if err := client.DeleteCluster(context.Background(), id); err != nil {
						t.Fatalf("deleting the cluster by hand: %s", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_cluster.test", plancheck.ResourceActionCreate),
					},
				},
				Check: checkClusterHolds(client, id, map[string]any{"name": "tfacc-vanishing"}),
			},
		},
	})
}

// DSS stops a plugin's cluster under the name it has at that moment, not
// the one it was started under. A plugin that named what it created after
// the cluster, as the GKE plugin does, cannot find it once it is renamed.
// So a plugin cluster is replaced: stopped and deleted under the name it was
// started as, then created again.
func TestAccClusterOfAPluginTypeIsReplacedToRename(t *testing.T) {
	fake, client := testAccClusterSetup(t)
	clusterType := testAccClusterType(t, fake, client)

	config := func(name string) string {
		return fmt.Sprintf(`
resource "dataiku_cluster" "test" {
  name = %q
  type = %q

  config_json = jsonencode({
    kubeConfigPath = "/home/dataiku/.kube/config"
    foundByName    = true
  })

  started = true
}
`, name, clusterType)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: config("tfacc-first"),
				Check:  checkClusterHolds(client, "tfacc-first", map[string]any{"state": "RUNNING"}),
			},
			{
				Config: config("tfacc-second"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("dataiku_cluster.test", plancheck.ResourceActionReplace),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "id", "tfacc-second"),
					checkClusterHolds(client, "tfacc-second", map[string]any{"name": "tfacc-second", "state": "RUNNING"}),
					func(_ *terraform.State) error {
						if _, found, err := client.GetCluster(context.Background(), "tfacc-first"); err != nil {
							return err
						} else if found {
							return fmt.Errorf("the cluster under the first name is still there")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccClustersDataSource(t *testing.T) {
	_, client := testAccClusterSetup(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: `
resource "dataiku_cluster" "b" {
  name = "tfacc-list-b"
}
resource "dataiku_cluster" "a" {
  name         = "tfacc-list a"
  architecture = "HADOOP"
}
data "dataiku_clusters" "all" {
  depends_on = [dataiku_cluster.a, dataiku_cluster.b]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkListIsSorted("data.dataiku_clusters.all", "ids"),
					func(s *terraform.State) error {
						attrs := s.RootModule().Resources["data.dataiku_clusters.all"].Primary.Attributes
						found := map[string]map[string]string{}
						for key, value := range attrs {
							parts := strings.SplitN(strings.TrimPrefix(key, "clusters."), ".", 2)
							if !strings.HasPrefix(key, "clusters.") || len(parts) != 2 {
								continue
							}
							if found[parts[0]] == nil {
								found[parts[0]] = map[string]string{}
							}
							found[parts[0]][parts[1]] = value
						}
						want := map[string]map[string]string{
							"tfacc-list-b": {"name": "tfacc-list-b", "type": "manual", "architecture": "KUBERNETES", "state": "NONE"},
							"tfacc-list_a": {"name": "tfacc-list a", "type": "manual", "architecture": "HADOOP", "state": "NONE"},
						}
						for _, entry := range found {
							wanted, ok := want[entry["id"]]
							if !ok {
								continue
							}
							for field, value := range wanted {
								if entry[field] != value {
									return fmt.Errorf("cluster %s: %s is %q, want %q", entry["id"], field, entry[field], value)
								}
							}
							if !strings.HasPrefix(entry["owner"], "api:") {
								return fmt.Errorf("cluster %s: owner is %q", entry["id"], entry["owner"])
							}
							delete(want, entry["id"])
						}
						if len(want) > 0 {
							return fmt.Errorf("not listed: %v", want)
						}
						return nil
					},
				),
			},
		},
	})
}
