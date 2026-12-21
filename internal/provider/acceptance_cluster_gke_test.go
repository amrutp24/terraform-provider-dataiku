package provider

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// The tests in this file run Dataiku's own GKE plugin against Google Cloud.
// They need DSS on a Compute Engine instance, because the plugin asks the
// metadata server where it is before it does anything else, with gcloud,
// kubectl and gke-gcloud-auth-plugin on the host. dev/README.md has the
// rest of what the host needs.

const testAccGKEPlugin = "gke-clusters"

// testAccGKEConnection is the plugin's connectionInfo parameter, which it
// declares as a preset. Left empty, the plugin uses the project and zone of
// the DSS host.
func testAccGKEConnection() string {
	var fields []string
	for name, variable := range map[string]string{
		"projectId": "DATAIKU_TEST_GKE_PROJECT",
		"zone":      "DATAIKU_TEST_GKE_ZONE",
	} {
		if value := os.Getenv(variable); value != "" {
			fields = append(fields, fmt.Sprintf("%s = %q", name, value))
		}
	}
	return fmt.Sprintf(`{
      mode                = "INLINE"
      inlinedConfig       = { %s }
      inlinedPluginConfig = {}
    }`, strings.Join(fields, ", "))
}

// testAccGKEPluginConfig installs Dataiku's GKE plugin for a test and names
// it in local.gke_plugin.
//
// An instance that has the plugin already keeps it: the tests then use it as
// it is, and do not uninstall it at the end from under whatever else there
// depends on it.
func testAccGKEPluginConfig(t *testing.T) string {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, installed, err := client.GetPlugin(context.Background(), testAccGKEPlugin); err != nil {
		t.Fatal(err)
	} else if installed {
		t.Logf("plugin %s is already installed and is left as it is", testAccGKEPlugin)
		return fmt.Sprintf(`
locals {
  gke_plugin = %q
}
`, testAccGKEPlugin)
	}
	return fmt.Sprintf(`
resource "dataiku_plugin" "gke" {
  plugin_id          = %q
  python_interpreter = %q
}

locals {
  gke_plugin = dataiku_plugin.gke.plugin_id
}
`, testAccGKEPlugin, testAccPythonInterpreter(t))
}

// checkGKEClusterIsReachable asserts on what a start leaves in the cluster:
// a kubeconfig of its own, the context gcloud wrote into it, and what GKE
// said about the cluster.
func checkGKEClusterIsReachable(client *dataiku.Client, id, gkeName string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		document, err := testAccClusterDocument(client, id)
		if err != nil {
			return err
		}
		at := func(path string) string {
			value, _ := getPath(document, strings.Split(path, "."))
			text, _ := value.(string)
			return text
		}
		if state := at("state"); state != dataiku.ClusterStateRunning {
			return fmt.Errorf("the cluster is %s", state)
		}
		if kubeconfig := at("containerSettings.executionConfigsGenericOverrides.kubeConfigPath"); !strings.HasSuffix(kubeconfig, "kube_config") {
			return fmt.Errorf("the kubeconfig is %q; want the one the plugin writes for the cluster", kubeconfig)
		}
		if kubeContext := at("containerSettings.executionConfigsGenericOverrides.kubeCtlContext"); !strings.HasPrefix(kubeContext, "gke_") || !strings.HasSuffix(kubeContext, "_"+gkeName) {
			return fmt.Errorf("the context is %q; want the one gcloud writes for %s", kubeContext, gkeName)
		}
		if name := at("data.cluster.name"); name != gkeName {
			return fmt.Errorf("GKE described the cluster %q; want %q", name, gkeName)
		}
		if status := at("data.cluster.status"); status != "RUNNING" {
			return fmt.Errorf("GKE said the cluster is %q", status)
		}
		return nil
	}
}

// A cluster that exists already, attached, detached and attached again.
// Nothing is created in Google Cloud. The first start binds cluster-admin to
// the host's account in the cluster, which is the plugin's doing and takes
// roles/container.admin.
func TestAccClusterAttachesToGKE(t *testing.T) {
	gkeName := os.Getenv("DATAIKU_TEST_GKE_CLUSTER")
	if gkeName == "" {
		t.Skip("needs DSS on Compute Engine and a GKE cluster it can reach: set DATAIKU_TEST_GKE_CLUSTER (see dev/README.md)")
	}
	if os.Getenv("DATAIKU_HOST") == "" {
		t.Skip("the fake has no GKE plugin")
	}
	_, client := testAccClusterSetup(t)
	const id = "tfacc-gke-attach"

	config := func(started bool) string {
		return testAccGKEPluginConfig(t) + fmt.Sprintf(`
resource "dataiku_cluster" "test" {
  name = %q
  type = "pycluster_${local.gke_plugin}_attach-gke-cluster"

  config_json = jsonencode({
    connectionInfo = %s
    clusterId      = %q
  })

  started = %t
}
`, id, testAccGKEConnection(), gkeName, started)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkClustersGone(client),
		Steps: []resource.TestStep{
			{
				Config: config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "RUNNING"),
					checkGKEClusterIsReachable(client, id, gkeName),
				),
			},
			{
				Config: config(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "state", "NONE"),
					checkClusterHolds(client, id, map[string]any{"state": "NONE", "name": id}),
				),
			},
			{
				Config: config(true),
				Check:  checkGKEClusterIsReachable(client, id, gkeName),
			},
		},
	})
}

// DSS creates a GKE cluster, keeps it while something else about it changes,
// and deletes it on destroy. This is the test that costs money and takes a
// quarter of an hour, so it has a switch of its own.
//
// Its cluster is not named like the others on purpose. The sweep that tidies
// up after them deletes without stopping, and for this type that would leave
// the GKE cluster running with nothing that knows about it. When this test
// fails the cluster is left where it is: stop it in DSS, or look for it with
// gcloud container clusters list.
func TestAccClusterCreatesAGKECluster(t *testing.T) {
	if os.Getenv("DATAIKU_TEST_GKE_CREATE") == "" {
		t.Skip("creates a GKE cluster: set DATAIKU_TEST_GKE_CREATE=1 (see dev/README.md)")
	}
	if os.Getenv("DATAIKU_HOST") == "" {
		t.Skip("the fake has no GKE plugin")
	}
	testAccSetup(t)
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	// The GKE cluster takes the name of the DSS cluster.
	name := "tfgke-" + acctest.RandStringFromCharSet(5, "abcdefghijklmnopqrstuvwxyz")

	nodeAccount := ""
	if account := os.Getenv("DATAIKU_TEST_GKE_NODE_SERVICE_ACCOUNT"); account != "" {
		nodeAccount = fmt.Sprintf("serviceAccount = %q", account)
	}
	// A project short on quota for one machine family can name another.
	machineType := os.Getenv("DATAIKU_TEST_GKE_MACHINE_TYPE")
	if machineType == "" {
		machineType = "e2-standard-4"
	}
	config := func(usableByAll bool) string {
		return testAccGKEPluginConfig(t) + fmt.Sprintf(`
resource "dataiku_cluster" "test" {
  name = %q
  type = "pycluster_${local.gke_plugin}_create-gke-cluster"

  config_json = jsonencode({
    connectionInfo = %s

    # The default network, without asking Compute Engine which one the host
    # is on.
    inheritFromDSSHost = false

    # A list of presets: every node pool has the shape connectionInfo has.
    nodePools = [{
      mode = "INLINE"
      inlinedConfig = {
        machineType        = %q
        numNodes           = 1
        serviceAccountType = "custom"
        %s

        # A small standard disk: the plugin's default counts against SSD
        # quota, which a small project runs out of first.
        diskType   = "pd-standard"
        diskSizeGb = 50
      }
      inlinedPluginConfig = {}
    }]
  })

  usable_by_all = %t
  started       = true
}
`, name, testAccGKEConnection(), machineType, nodeAccount, usableByAll)
	}

	gone := func(_ *terraform.State) error {
		if _, found, err := client.GetCluster(context.Background(), name); err != nil {
			return err
		} else if found {
			return fmt.Errorf("cluster %q is still in DSS", name)
		}
		return nil
	}

	t.Logf("creating GKE cluster %s", name)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             gone,
		Steps: []resource.TestStep{
			{
				Config: config(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "id", name),
					checkGKEClusterIsReachable(client, name, name),
				),
			},
			{
				// Not a change to the parameters, so the cluster keeps running.
				Config: config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkGKEClusterIsReachable(client, name, name),
					checkClusterHolds(client, name, map[string]any{"usableByAll": true}),
				),
			},
		},
	})
}
