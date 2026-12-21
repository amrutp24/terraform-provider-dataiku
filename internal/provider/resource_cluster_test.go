package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

func TestSharedLeafPaths(t *testing.T) {
	a := map[string]any{
		"clusterId":  "x",
		"connection": map[string]any{"accessKey": "a", "secretKey": "b", "inner": map[string]any{"one": 1}},
		"tags":       map[string]any{"team": "data"},
	}
	b := map[string]any{
		"connection": map[string]any{"secretKey": "b", "inner": map[string]any{"two": 2}},
		// An object on one side and a value on the other cannot both be stored.
		"tags":  "none",
		"token": "t",
	}
	got := strings.Join(sharedLeafPaths(a, b), " ")
	if got != "connection.secretKey tags" {
		t.Errorf("shared paths are %q", got)
	}
	if shared := sharedLeafPaths(a, nil); len(shared) != 0 {
		t.Errorf("nothing is shared with an absent document, got %v", shared)
	}
}

func TestDeletePathAndEmptyParents(t *testing.T) {
	document := map[string]any{
		"connection": map[string]any{
			"inline": map[string]any{"secretKey": "s"},
			"mode":   "INLINE",
		},
		"auth":  map[string]any{"token": map[string]any{"value": "t"}},
		"plain": "kept",
	}
	deletePathAndEmptyParents(document, []string{"connection", "inline", "secretKey"})
	deletePathAndEmptyParents(document, []string{"auth", "token", "value"})
	deletePathAndEmptyParents(document, []string{"not", "there"})

	want := map[string]any{"connection": map[string]any{"mode": "INLINE"}, "plain": "kept"}
	if !jsonEqualValues(want, document) {
		t.Errorf("document is %s, want %s", compactJSON(document), compactJSON(want))
	}
}

func TestCopyDocumentSharesNothingWithItsSource(t *testing.T) {
	source := map[string]any{"a": map[string]any{"b": []any{map[string]any{"c": 1}}}}
	copied := copyDocument(source)
	copied["a"].(map[string]any)["b"].([]any)[0].(map[string]any)["c"] = 2
	copied["a"].(map[string]any)["new"] = true

	want := map[string]any{"a": map[string]any{"b": []any{map[string]any{"c": 1}}}}
	if !jsonEqualValues(want, source) {
		t.Errorf("editing the copy changed the source to %s", compactJSON(source))
	}
}

func TestDescribeClusterUsage(t *testing.T) {
	for name, tc := range map[string]struct {
		usage dataiku.ClusterUsage
		want  string
	}{
		"projects":         {dataiku.ClusterUsage{Projects: []string{"SALES", "OPS"}}, "2 project(s): OPS, SALES"},
		"only hidden ones": {dataiku.ClusterUsage{Others: 3}, "3 project(s) or scenario(s) this API key cannot see"},
		"both": {dataiku.ClusterUsage{Projects: []string{"SALES"}, Others: 1},
			"1 project(s): SALES, and by 1 project(s) or scenario(s) this API key cannot see"},
		"more than are worth listing": {
			dataiku.ClusterUsage{Projects: strings.Split("L,K,J,I,H,G,F,E,D,C,B,A", ",")},
			"12 project(s): A, B, C, D, E, F, G, H, I, J and 2 more",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := describeClusterUsage(tc.usage); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// DSS deletes a cluster that projects run on and says nothing. The plan is
// the last moment anyone can be told, and the test framework cannot see a
// warning, so the plan modifier is called directly.
func TestClusterDestroyPlanWarnsWhenTheClusterIsInUse(t *testing.T) {
	ctx := context.Background()
	fake, host := newFakeDSS(t)
	client, err := dataiku.NewClient(dataiku.Config{Host: host, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"analytics", "idle"} {
		if _, err := client.CreateCluster(ctx, map[string]any{
			"name": name, "type": "manual", "architecture": "KUBERNETES", "params": map[string]any{},
		}); err != nil {
			t.Fatal(err)
		}
	}
	fake.mu.Lock()
	fake.clusters.usedBy["analytics"] = []string{"SALES", "OPS"}
	fake.mu.Unlock()

	r := &clusterResource{client: client}
	schemaResp := &resource.SchemaResponse{}
	r.Schema(ctx, resource.SchemaRequest{}, schemaResp)
	stateOf := func(id string) tfsdk.State {
		state := tfsdk.State{Schema: schemaResp.Schema}
		diags := state.Set(ctx, &clusterResourceModel{
			ID:           types.StringValue(id),
			Name:         types.StringValue(id),
			Type:         types.StringValue("manual"),
			Architecture: types.StringValue("KUBERNETES"),
			UsableByAll:  types.BoolValue(false),
			Owner:        types.StringValue("api:fakekeyid"),
			State:        types.StringValue("NONE"),
			Permission:   []clusterPermissionModel{},
		})
		if diags.HasError() {
			t.Fatalf("building the state: %v", diags)
		}
		return state
	}
	destroy := tfsdk.Plan{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil),
	}
	warnings := func(state tfsdk.State, plan tfsdk.Plan) []string {
		resp := &resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("the plan failed: %v", resp.Diagnostics)
		}
		var out []string
		for _, w := range resp.Diagnostics.Warnings() {
			out = append(out, w.Summary()+": "+w.Detail())
		}
		return out
	}

	got := warnings(stateOf("analytics"), destroy)
	if len(got) != 1 || !strings.Contains(got[0], "2 project(s): OPS, SALES") {
		t.Errorf("destroying a cluster two projects use warned %q", got)
	}
	if got := warnings(stateOf("idle"), destroy); len(got) != 0 {
		t.Errorf("destroying a cluster nothing uses warned %q", got)
	}
	if got := warnings(stateOf("gone-already"), destroy); len(got) != 0 {
		t.Errorf("destroying a cluster that is already gone warned %q", got)
	}
	// An update is not a destroy, whatever uses the cluster.
	update := tfsdk.Plan{Schema: schemaResp.Schema, Raw: stateOf("analytics").Raw}
	if got := warnings(stateOf("analytics"), update); len(got) != 0 {
		t.Errorf("an update warned %q", got)
	}
}
