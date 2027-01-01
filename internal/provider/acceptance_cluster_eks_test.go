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

// The test in this file runs Dataiku's own EKS plugin against AWS. The
// plugin runs eksctl on the DSS host, so the host needs kubectl,
// aws-iam-authenticator and the AWS CLI on its path, and credentials that
// may create a cluster. An EC2 instance with a role gives it those without
// a key anywhere. dev/README.md has the rest of what the host needs.

const testAccEKSPlugin = "eks-clusters"

// testAccEKSPreset writes one of the plugin's preset parameters inline.
// Written flat instead, DSS stores it and hands the plugin nothing.
func testAccEKSPreset(fields ...string) string {
	return fmt.Sprintf(`{
      mode                = "INLINE"
      inlinedConfig       = { %s }
      inlinedPluginConfig = {}
    }`, strings.Join(fields, ", "))
}

// testAccEKSPluginConfig installs Dataiku's EKS plugin for a test and names
// it in local.eks_plugin. An instance that has the plugin already keeps it.
func testAccEKSPluginConfig(t *testing.T) string {
	t.Helper()
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, installed, err := client.GetPlugin(context.Background(), testAccEKSPlugin); err != nil {
		t.Fatal(err)
	} else if installed {
		t.Logf("plugin %s is already installed and is left as it is", testAccEKSPlugin)
		return fmt.Sprintf(`
locals {
  eks_plugin = %q
}
`, testAccEKSPlugin)
	}
	return fmt.Sprintf(`
resource "dataiku_plugin" "eks" {
  plugin_id          = %q
  python_interpreter = %q
}

locals {
  eks_plugin = dataiku_plugin.eks.plugin_id
}
`, testAccEKSPlugin, testAccPythonInterpreter(t))
}

// checkEKSClusterIsReachable asserts on what a start leaves in the cluster:
// a kubeconfig of its own, the context eksctl wrote into it, and what EKS
// said about the cluster.
func checkEKSClusterIsReachable(client *dataiku.Client, id, region string) resource.TestCheckFunc {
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
		// eksctl names the context identity@cluster.region.eksctl.io.
		want := "@" + id + "."
		if region != "" {
			want += region + ".eksctl.io"
		}
		if kubeContext := at("containerSettings.executionConfigsGenericOverrides.kubeCtlContext"); !strings.Contains(kubeContext, want) {
			return fmt.Errorf("the context is %q; want the one eksctl writes for %s", kubeContext, id)
		}
		if name := at("data.cluster.Name"); name != id {
			return fmt.Errorf("EKS described the cluster %q; want %q", name, id)
		}
		if status := at("data.cluster.Status"); status != "ACTIVE" {
			return fmt.Errorf("EKS said the cluster is %q", status)
		}
		return nil
	}
}

// testAccEKSCreateConfig is a cluster the plugin creates, with one small
// node in a network eksctl makes for it.
func testAccEKSCreateConfig(t *testing.T, name, region string, usableByAll, started bool) string {
	t.Helper()
	// Left unset, the plugin asks the instance metadata of the DSS host.
	var connection []string
	if region != "" {
		connection = append(connection, fmt.Sprintf("region = %q", region))
	}
	machineType := os.Getenv("DATAIKU_TEST_EKS_MACHINE_TYPE")
	if machineType == "" {
		machineType = "t3.medium"
	}
	return testAccEKSPluginConfig(t) + fmt.Sprintf(`
resource "dataiku_cluster" "test" {
  name = %q
  type = "pycluster_${local.eks_plugin}_create-eks-cluster"

  config_json = jsonencode({
    connectionInfo = %s

    # Nothing named, so eksctl makes a network for the cluster. The plugin
    # reads this parameter without checking it is there, so it has to be
    # sent even when it is empty.
    networkingSettings = %s

    # The plugin's own defaults are three m7i.4xlarge with 200 GB each.
    nodePool = %s

    installMetricsServer = true
  })

  usable_by_all = %t
  started       = %t
}
`, name,
		testAccEKSPreset(connection...),
		testAccEKSPreset(),
		testAccEKSPreset(
			fmt.Sprintf("machineType = %q", machineType),
			"numNodes = 1",
			"numNodesAutoscaling = false",
			"diskSizeGb = 30",
		),
		usableByAll, started)
}

// DSS creates an EKS cluster, keeps it while something else about it
// changes, and deletes it on destroy. It costs money and takes about half
// an hour, so it has a switch of its own.
//
// Its cluster is not named like the others on purpose. The sweep that tidies
// up after them deletes without stopping, and for this type that would leave
// the EKS cluster running with nothing that knows about it. When this test
// fails the cluster is left where it is: stop it in DSS, or look for it with
// eksctl get cluster.
func TestAccClusterCreatesAnEKSCluster(t *testing.T) {
	if os.Getenv("DATAIKU_TEST_EKS_CREATE") == "" {
		t.Skip("creates an EKS cluster: set DATAIKU_TEST_EKS_CREATE=1 (see dev/README.md)")
	}
	if os.Getenv("DATAIKU_HOST") == "" {
		t.Skip("the fake has no EKS plugin")
	}
	testAccSetup(t)
	client, err := testAccAdminClient()
	if err != nil {
		t.Fatal(err)
	}
	// The EKS cluster takes the id of the DSS cluster.
	name := "tfeks-" + acctest.RandStringFromCharSet(5, "abcdefghijklmnopqrstuvwxyz")

	region := os.Getenv("DATAIKU_TEST_EKS_REGION")
	config := func(usableByAll bool) string {
		return testAccEKSCreateConfig(t, name, region, usableByAll, true)
	}

	gone := func(_ *terraform.State) error {
		if _, found, err := client.GetCluster(context.Background(), name); err != nil {
			return err
		} else if found {
			return fmt.Errorf("cluster %q is still in DSS", name)
		}
		return nil
	}

	t.Logf("creating EKS cluster %s", name)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             gone,
		Steps: []resource.TestStep{
			{
				Config: config(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("dataiku_cluster.test", "id", name),
					checkEKSClusterIsReachable(client, name, region),
				),
			},
			{
				// Not a change to the parameters, so the cluster keeps running.
				Config: config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkEKSClusterIsReachable(client, name, region),
					checkClusterHolds(client, name, map[string]any{"usableByAll": true}),
				),
			},
		},
	})
}
