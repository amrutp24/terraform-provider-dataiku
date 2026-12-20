package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

var (
	_ resource.Resource                   = (*clusterResource)(nil)
	_ resource.ResourceWithConfigure      = (*clusterResource)(nil)
	_ resource.ResourceWithImportState    = (*clusterResource)(nil)
	_ resource.ResourceWithValidateConfig = (*clusterResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*clusterResource)(nil)
)

// NewClusterResource returns the dataiku_cluster resource.
func NewClusterResource() resource.Resource { return &clusterResource{} }

type clusterResource struct {
	client *dataiku.Client
}

type clusterResourceModel struct {
	ID               types.String             `tfsdk:"id"`
	Name             types.String             `tfsdk:"name"`
	Type             types.String             `tfsdk:"type"`
	Architecture     types.String             `tfsdk:"architecture"`
	ConfigJSON       jsontypes.Normalized     `tfsdk:"config_json"`
	SecretConfigJSON jsontypes.Normalized     `tfsdk:"secret_config_json"`
	SettingsJSON     jsontypes.Normalized     `tfsdk:"settings_json"`
	UsableByAll      types.Bool               `tfsdk:"usable_by_all"`
	Owner            types.String             `tfsdk:"owner"`
	Started          types.Bool               `tfsdk:"started"`
	State            types.String             `tfsdk:"state"`
	Permission       []clusterPermissionModel `tfsdk:"permission"`
}

type clusterPermissionModel struct {
	Group       types.String `tfsdk:"group"`
	Use         types.Bool   `tfsdk:"use"`
	Update      types.Bool   `tfsdk:"update"`
	ManageUsers types.Bool   `tfsdk:"manage_users"`
}

const (
	clusterTypeManual       = "manual"
	clusterArchKubernetes   = "KUBERNETES"
	clusterArchHadoop       = "HADOOP"
	clusterSettingsSuffix   = "Settings"
	clusterConfigAttribute  = "config_json"
	clusterSecretsAttribute = "secret_config_json"
)

// kubernetesClusterName is what DSS accepts as the name of a Kubernetes
// cluster when it is created. A rename is not checked at all, so the provider
// holds every name to it.
var kubernetesClusterName = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)

func (r *clusterResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cluster"
}

func (r *clusterResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A cluster under **Administration > Clusters**: a named set of Kubernetes or " +
			"Hadoop settings that the instance, or a single project, can be told to run on. Requires an API " +
			"key with admin rights.\n\n" +
			"There are two kinds, set by `type`.\n\n" +
			"A `manual` cluster is settings and nothing else. It suits a cluster that already exists and " +
			"that the DSS host can already reach: point `settings_json` at a kubeconfig and DSS uses it.\n\n" +
			"Every other type comes from a plugin, such as the EKS, GKE and AKS cluster plugins. It takes " +
			"the parameters that plugin defines in `config_json`, and it is started and stopped. Starting " +
			"is when the plugin does its work: attaching to a cluster, or creating one. Set `started` to " +
			"have Terraform do that. The plugin has to be installed first, which `dataiku_plugin` does.\n\n" +
			"To make a cluster the one the instance uses by default, give its `id` to " +
			"`default_k8s_cluster_id` on `dataiku_container_settings`.\n\n" +
			"DSS accepts a cluster document whatever is in it: a field it does not recognise is dropped " +
			"with a success answer. The provider therefore reads the cluster back after every write, and " +
			"when something was not stored as sent it fails the apply naming the field. On an update it " +
			"puts the previous document back first.\n\n" +
			"Destroying a running cluster stops it first. DSS itself does not: deleting a running cluster " +
			"through the API leaves whatever the plugin created running, with nothing left that knows " +
			"about it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "The cluster's id, which is what `dataiku_container_settings` and " +
					"project settings refer to. DSS derives it from the name when the cluster is created and " +
					"it never changes afterwards, even when the cluster is renamed.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Name of the cluster. For a Kubernetes cluster it may hold letters, " +
					"digits and dashes only.\n\n" +
					"Changing it renames a `manual` cluster in place and leaves its `id` as it was. A " +
					"cluster of a plugin type is replaced instead. DSS hands the plugin the cluster's " +
					"current name when it stops it, and a plugin that named what it created after the " +
					"cluster, as the GKE plugin does, then looks for something that is not there.\n\n" +
					"DSS does not keep names unique: creating a second cluster with a name already in use " +
					"succeeds and gives it an id with a suffix. The provider refuses to create one whose " +
					"name or id is taken.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(
						func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							var clusterType types.String
							resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("type"), &clusterType)...)
							resp.RequiresReplace = !clusterType.IsNull() && !clusterType.IsUnknown() &&
								clusterType.ValueString() != clusterTypeManual
						},
						"A cluster of a plugin type is replaced when its name changes.",
						"A cluster of a plugin type is replaced when its name changes.",
					),
				},
			},
			"type": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(clusterTypeManual),
				MarkdownDescription: "The kind of cluster. `manual`, the default, or a type a plugin " +
					"provides, written `pycluster_<plugin id>_<type id>`: for example " +
					"`pycluster_eks-clusters_attach-eks-cluster`. Changing it forces a new cluster.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"architecture": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(clusterArchKubernetes),
				MarkdownDescription: "`KUBERNETES`, the default, or `HADOOP`. A plugin type has one " +
					"architecture and only that one is accepted for it. Changing it forces a new cluster.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.OneOf(clusterArchKubernetes, clusterArchHadoop),
				},
			},
			clusterConfigAttribute: schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The parameters of a plugin cluster type, as a JSON object. Use " +
					"`jsonencode()` to build it. Which parameters there are is up to the plugin: they are " +
					"the fields of the form DSS shows when a cluster of that type is created by hand.\n\n" +
					"This is the whole set. A parameter removed from here is removed from the cluster. " +
					"Together with `secret_config_json` it is what DSS stores as the cluster's " +
					"`params.config`.\n\n" +
					"DSS checks none of it: a parameter the plugin does not have is stored as it is, and a " +
					"required one may be left out. A mistake shows up when the cluster is started.\n\n" +
					"A parameter the plugin declares as a preset, such as `connectionInfo` in the EKS and " +
					"GKE plugins, is an object of its own shape: `{ mode = \"INLINE\", inlinedConfig = { ... }, " +
					"inlinedPluginConfig = {} }` to give the values here, or `{ mode = \"PRESET\", name = " +
					"\"...\" }` to use one defined in the plugin's settings. Both `inlinedConfig` and " +
					"`inlinedPluginConfig` have to be there. Written flat, as `{ region = \"...\" }`, the " +
					"object is stored as it is and the plugin is handed an empty one, so it falls back to " +
					"whatever the DSS host is configured with and says nothing.\n\n" +
					"A parameter cannot be `null`. DSS drops a null instead of storing it, so the provider " +
					"rejects one at plan time.\n\n" +
					"DSS refuses to change the parameters of a running cluster. When they change, the " +
					"provider stops the cluster, writes them, and starts it again if it was running.\n\n" +
					"Not accepted on a `manual` cluster, which has no parameters.",
			},
			clusterSecretsAttribute: schema.StringAttribute{
				Optional:   true,
				Sensitive:  true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "Parameters to keep out of plan output, as a JSON object in the same " +
					"shape as `config_json`. It is laid over `config_json` before the parameters are sent, " +
					"so a credential nested inside an object goes here under the same keys, and the rest of " +
					"that object stays in `config_json`. A parameter may be in one of the two, not both.\n\n" +
					"DSS returns these parameters in clear text to an admin key, so a change made to one of " +
					"them in the DSS interface is reported as drift.\n\n" +
					"**This value is stored in Terraform state.**",
			},
			"settings_json": schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The cluster's settings to manage, as a JSON object in the shape DSS " +
					"uses. Use `jsonencode()` to build it. The top-level keys are the settings groups of the " +
					"cluster document: `containerSettings`, `overrideContainerSettings`, `sparkSettings`, " +
					"`overrideSparkSettings`, `hadoopSettings`, `hiveSettings`, `impalaSettings` and their " +
					"`override` counterparts.\n\n" +
					"Only the fields named here are managed. Nested objects are merged field by field, so " +
					"naming one field of an object leaves the others alone. A list replaces the list that " +
					"was there. A field set to `null` is removed. Every other field keeps the value the " +
					"cluster has, a change to one of them in the DSS interface is not reported as drift, " +
					"and a field removed from here later is left at its last value.\n\n" +
					"For a manual Kubernetes cluster the fields that matter are under " +
					"`containerSettings.executionConfigsGenericOverrides`: `kubeConfigPath` and " +
					"`kubeCtlContext` say which cluster this is.\n\n" +
					"A plugin type writes those same fields itself when the cluster starts, and switches " +
					"`overrideContainerSettings.enabled` on. Leave to the plugin what the plugin sets, or " +
					"every start will be reported as drift.",
			},
			"usable_by_all": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether every user may run on this cluster. Defaults to `false`, as in DSS.",
			},
			"owner": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Login of the cluster's owner. Left out, it is whoever created the " +
					"cluster, which for a cluster made by Terraform is the API key: `api:<key id>`. DSS " +
					"does not check that the login exists.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"started": schema.BoolAttribute{
				Optional: true,
				MarkdownDescription: "Whether the cluster should be running. `true` starts it when it is " +
					"not, `false` stops it when it is. Left out, Terraform neither starts nor stops it, " +
					"which is what to use for a cluster that scenarios or people start and stop.\n\n" +
					"Starting waits for the plugin to finish, for up to an hour. A type that creates a " +
					"cluster takes as long as the cloud provider does. If a load balancer in front of DSS " +
					"closes the connection meanwhile, the provider keeps checking until the cluster is " +
					"running.\n\n" +
					"Stopping keeps the cluster's definition. For a type that created its cluster, stopping " +
					"is what deletes it.\n\n" +
					"Not accepted on a `manual` cluster, which has nothing to start.",
			},
			"state": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The state DSS reports: `RUNNING` once started, `NONE` otherwise.",
			},
		},
		Blocks: map[string]schema.Block{
			"permission": schema.ListNestedBlock{
				MarkdownDescription: "Rights on the cluster granted to one group. DSS does not check that " +
					"the group exists.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"group": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Name of the group these rights are granted to.",
							Validators: []validator.String{
								stringvalidator.LengthAtLeast(1),
							},
						},
						"use":          permissionBool("Run on the cluster."),
						"update":       permissionBool("Change the cluster's settings, and start and stop it."),
						"manage_users": permissionBool("Change who has rights on the cluster."),
					},
				},
			},
		},
	}
}

func (r *clusterResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// ValidateConfig catches at plan time what DSS would accept and then not do.
func (r *clusterResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config clusterResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	parameters := decodeSettingsObject(config.ConfigJSON, clusterConfigAttribute, &resp.Diagnostics)
	secrets := decodeSettingsObject(config.SecretConfigJSON, clusterSecretsAttribute, &resp.Diagnostics)
	settings := decodeSettingsObject(config.SettingsJSON, "settings_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// An unknown type or architecture is decided later; one left out takes
	// its default.
	manual := config.Type.IsNull() || (!config.Type.IsUnknown() && config.Type.ValueString() == clusterTypeManual)
	kubernetes := config.Architecture.IsNull() ||
		(!config.Architecture.IsUnknown() && config.Architecture.ValueString() == clusterArchKubernetes)

	if kubernetes && !config.Name.IsNull() && !config.Name.IsUnknown() &&
		!kubernetesClusterName.MatchString(config.Name.ValueString()) {
		resp.Diagnostics.AddAttributeError(
			path.Root("name"),
			"Invalid cluster name",
			fmt.Sprintf("%q is not a name a Kubernetes cluster can have: only letters, digits and dashes are allowed.",
				config.Name.ValueString()),
		)
	}

	if manual {
		rejectOnManualCluster(&config, &resp.Diagnostics)
	}

	for attribute, document := range map[string]map[string]any{
		clusterConfigAttribute:  parameters,
		clusterSecretsAttribute: secrets,
	} {
		if nulls := nullFields(document); len(nulls) > 0 {
			resp.Diagnostics.AddAttributeError(
				path.Root(attribute),
				"Null parameter",
				fmt.Sprintf("These parameters are null: %s.\n\n"+
					"DSS does not store a null parameter. It drops it and reports success, so the cluster "+
					"would never match the configuration. Leave the parameter out instead.",
					strings.Join(nulls, ", ")),
			)
		}
	}

	if both := sharedLeafPaths(parameters, secrets); len(both) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root(clusterSecretsAttribute),
			"Parameter set twice",
			fmt.Sprintf("These parameters are in both `config_json` and `secret_config_json`: %s. "+
				"Keep each in one of the two.", strings.Join(both, ", ")),
		)
	}

	var foreign []string
	for _, key := range sortedKeys(settings) {
		if !strings.HasSuffix(key, clusterSettingsSuffix) {
			foreign = append(foreign, key)
		}
	}
	if len(foreign) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"Not a settings group",
			fmt.Sprintf("These keys are not settings groups of a cluster: %s.\n\n"+
				"`settings_json` takes the groups whose names end in Settings, such as "+
				"`containerSettings`. The name, type, architecture, owner, rights and parameters of a "+
				"cluster are arguments of their own, and its state is `started`.",
				strings.Join(foreign, ", ")),
		)
	}
}

// rejectOnManualCluster refuses the arguments that only mean something for a
// plugin cluster type. DSS would take each of them and do nothing.
//
// A type that comes from another resource is not known when the plan is
// made. Terraform validates the configuration again at apply, with the type
// known, so this still runs before anything is created.
func rejectOnManualCluster(model *clusterResourceModel, diags *diag.Diagnostics) {
	for _, argument := range []struct {
		name string
		set  bool
	}{
		{clusterConfigAttribute, !model.ConfigJSON.IsNull()},
		{clusterSecretsAttribute, !model.SecretConfigJSON.IsNull()},
	} {
		if argument.set {
			diags.AddAttributeError(
				path.Root(argument.name),
				"A manual cluster has no parameters",
				"`"+argument.name+"` holds the parameters of a plugin cluster type. DSS drops them on a "+
					"`manual` cluster and reports success. Set `type` to the plugin's cluster type, or "+
					"describe the cluster in `settings_json`.",
			)
		}
	}
	if !model.Started.IsNull() {
		diags.AddAttributeError(
			path.Root("started"),
			"A manual cluster has nothing to start",
			"Starting is what a plugin cluster type does. DSS answers success to starting a `manual` "+
				"cluster and leaves it as it was. Remove `started`, or set `type` to the plugin's "+
				"cluster type.",
		)
	}
}

// sharedLeafPaths lists the fields two documents both set, by dotted path. A
// field that is an object in one and a value in the other counts: the two
// cannot both be stored.
func sharedLeafPaths(a, b map[string]any) []string {
	var out []string
	for _, key := range sortedKeys(a) {
		other, present := b[key]
		if !present {
			continue
		}
		left, leftIsObject := a[key].(map[string]any)
		right, rightIsObject := other.(map[string]any)
		if leftIsObject && rightIsObject {
			for _, inner := range sharedLeafPaths(left, right) {
				out = append(out, key+"."+inner)
			}
			continue
		}
		out = append(out, key)
	}
	return out
}

// ModifyPlan says, before a destroy is confirmed, what still runs on the
// cluster. DSS deletes a cluster that is in use without a word and leaves
// everything that named it pointing at nothing.
func (r *clusterResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.client == nil || !req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var state clusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || state.ID.IsNull() {
		return
	}

	usage, err := r.client.ClusterUsage(ctx, state.ID.ValueString())
	if err != nil || usage.Total() == 0 {
		// A cluster that is already gone, or an instance that cannot be
		// reached at plan time, is not something to stop a destroy over.
		return
	}
	resp.Diagnostics.AddWarning(
		"The cluster is in use",
		fmt.Sprintf("Cluster %q is used by %s.\n\n"+
			"DSS deletes a cluster that is in use without complaint. Whatever names it, including the "+
			"instance default if this is the default cluster, will name a cluster that does not exist, "+
			"and containerized work there fails until that is changed.",
			state.ID.ValueString(), describeClusterUsage(usage)),
	)
}

func describeClusterUsage(usage dataiku.ClusterUsage) string {
	var parts []string
	if n := len(usage.Projects); n > 0 {
		projects := append([]string{}, usage.Projects...)
		sort.Strings(projects)
		const shown = 10
		listed := projects
		if n > shown {
			listed = projects[:shown]
		}
		part := fmt.Sprintf("%d project(s): %s", n, strings.Join(listed, ", "))
		if n > shown {
			part += fmt.Sprintf(" and %d more", n-shown)
		}
		parts = append(parts, part)
	}
	if usage.Others > 0 {
		parts = append(parts, fmt.Sprintf("%d project(s) or scenario(s) this API key cannot see", usage.Others))
	}
	return strings.Join(parts, ", and by ")
}

// clusterConfig is the parameters a plan asks for: config_json with
// secret_config_json laid over it.
func clusterConfig(model *clusterResourceModel, diags *diag.Diagnostics) map[string]any {
	parameters := decodeSettingsObject(model.ConfigJSON, clusterConfigAttribute, diags)
	secrets := decodeSettingsObject(model.SecretConfigJSON, clusterSecretsAttribute, diags)
	out := map[string]any{}
	mergeDocument(out, parameters)
	mergeDocument(out, secrets)
	return out
}

func clusterPermissions(model *clusterResourceModel) []any {
	out := make([]any, 0, len(model.Permission))
	for _, p := range model.Permission {
		out = append(out, map[string]any{
			"group":       p.Group.ValueString(),
			"use":         p.Use.ValueBool(),
			"update":      p.Update.ValueBool(),
			"manageUsers": p.ManageUsers.ValueBool(),
		})
	}
	return out
}

// storedClusterConfig reads a cluster's parameters out of its document.
func storedClusterConfig(document map[string]any) map[string]any {
	config, _ := getPath(document, []string{"params", "config"})
	out, _ := config.(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func isManualCluster(model *clusterResourceModel) bool {
	return model.Type.ValueString() == clusterTypeManual
}

// applyClusterPlan lays a plan over a cluster document.
func applyClusterPlan(document map[string]any, plan *clusterResourceModel, config, settings map[string]any) {
	document["name"] = plan.Name.ValueString()
	document["usableByAll"] = plan.UsableByAll.ValueBool()
	document["permissions"] = clusterPermissions(plan)
	if !plan.Owner.IsNull() && !plan.Owner.IsUnknown() {
		document["owner"] = plan.Owner.ValueString()
	}
	if !isManualCluster(plan) {
		// Always an object, even an empty one. A plugin cluster with no
		// params at all fails to start with "Internal error".
		document["params"] = map[string]any{"config": config}
	}
	mergeDocument(document, settings)
}

// clusterProblems lists what a cluster document holds that is not what the
// plan asked for.
func clusterProblems(stored map[string]any, plan *clusterResourceModel, config, settings map[string]any) []string {
	wanted := map[string]any{
		"name":        plan.Name.ValueString(),
		"usableByAll": plan.UsableByAll.ValueBool(),
	}
	if !plan.Owner.IsNull() && !plan.Owner.IsUnknown() {
		wanted["owner"] = plan.Owner.ValueString()
	}
	problems := documentDifferences(wanted, stored, "")

	if sent, kept := clusterPermissions(plan), flattenClusterPermissionsAsSent(stored); !jsonEqualValues(sent, kept) {
		problems = append(problems, fmt.Sprintf("permissions (sent %s, stored %s)", compactJSON(sent), compactJSON(kept)))
	}

	if !isManualCluster(plan) {
		kept := storedClusterConfig(stored)
		differences := documentDifferences(config, kept, "params.config")
		if len(differences) == 0 && !jsonEqualValues(config, kept) {
			differences = []string{fmt.Sprintf("params.config (stored with fields that were not sent: %s)", compactJSON(kept))}
		}
		problems = append(problems, differences...)
	}

	return append(problems, documentDifferences(settings, stored, "")...)
}

// flattenClusterPermissionsAsSent reads the rights out of a document in the
// shape they are sent in, so the two can be compared.
func flattenClusterPermissionsAsSent(document map[string]any) []any {
	out := []any{}
	for _, entry := range asAnyList(document["permissions"]) {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"group":       stringFromMap(item, "group"),
			"use":         boolFromMap(item, "use"),
			"update":      boolFromMap(item, "update"),
			"manageUsers": boolFromMap(item, "manageUsers"),
		})
	}
	return out
}

func asAnyList(v any) []any {
	list, _ := v.([]any)
	return list
}

// write puts a plan onto a cluster that exists, reads the result back and
// checks it. It returns the document as stored.
//
// With restore set, a document that did not take the plan is replaced by the
// one from before the write. A create has nothing worth putting back.
func (r *clusterResource) write(ctx context.Context, id string, plan *clusterResourceModel, restore bool, diags *diag.Diagnostics) map[string]any {
	config := clusterConfig(plan, diags)
	settings := decodeSettingsObject(plan.SettingsJSON, "settings_json", diags)
	if diags.HasError() {
		return nil
	}

	before, err := r.client.UpdateCluster(ctx, id, func(document map[string]any) error {
		applyClusterPlan(document, plan, config, settings)
		return nil
	})
	if err != nil {
		diags.AddError(
			"Unable to write Dataiku cluster",
			fmt.Sprintf("Writing cluster %q failed: %s", id, err),
		)
		return nil
	}

	stored, found, err := r.client.GetCluster(ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("the cluster is no longer there")
	}
	if err != nil {
		diags.AddError(
			"Unable to read back Dataiku cluster",
			fmt.Sprintf("The write succeeded but reading cluster %q back failed: %s", id, err),
		)
		return nil
	}

	problems := clusterProblems(stored, plan, config, settings)
	if len(problems) == 0 {
		return stored
	}

	detail := fmt.Sprintf("DSS answered success but did not store these fields as sent:\n\n  %s\n\n"+
		"DSS drops a field it does not recognise instead of rejecting it. Check the field names and "+
		"values against this DSS version.", strings.Join(problems, "\n  "))
	if restore {
		if restoreErr := r.client.ReplaceCluster(ctx, id, before); restoreErr != nil {
			detail += fmt.Sprintf("\n\nPutting the previous settings back also failed: %s", restoreErr)
		} else {
			detail += "\n\nThe previous settings have been put back."
		}
	}
	diags.AddError("Dataiku did not apply every setting", detail)
	return nil
}

// fillComputed sets what only the instance knows. An owner the plan names is
// left as planned: a new cluster belongs to whoever created it until the
// write that follows says otherwise.
func fillComputed(model *clusterResourceModel, document map[string]any) {
	model.ID = types.StringValue(stringFromMap(document, "id"))
	model.State = types.StringValue(stringFromMap(document, "state"))
	if model.Owner.IsNull() || model.Owner.IsUnknown() {
		model.Owner = types.StringValue(stringFromMap(document, "owner"))
	}
}

func clusterIsRunning(document map[string]any) bool {
	return stringFromMap(document, "state") == dataiku.ClusterStateRunning
}

// reconcileRunning starts or stops a cluster so that it is in the state the
// plan asks for, and returns the document afterwards. was is whether it was
// running before this apply touched it, which is what a plan with no opinion
// goes back to.
func (r *clusterResource) reconcileRunning(ctx context.Context, id string, plan *clusterResourceModel, was bool, document map[string]any, diags *diag.Diagnostics) map[string]any {
	want := was
	if !plan.Started.IsNull() && !plan.Started.IsUnknown() {
		want = plan.Started.ValueBool()
	}
	running := clusterIsRunning(document)
	if want == running {
		return document
	}

	if want {
		if err := r.client.StartCluster(ctx, id); err != nil {
			diags.AddError(
				"Unable to start Dataiku cluster",
				fmt.Sprintf("Starting cluster %q failed: %s\n\n"+
					"The message is the cluster plugin's own. The cluster is defined on the instance and "+
					"is not running.", id, err),
			)
			return nil
		}
	} else if err := r.client.StopCluster(ctx, id); err != nil {
		diags.AddError(
			"Unable to stop Dataiku cluster",
			fmt.Sprintf("Stopping cluster %q failed: %s\n\nThe message is the cluster plugin's own.", id, err),
		)
		return nil
	}

	after, found, err := r.client.GetCluster(ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("the cluster is no longer there")
	}
	if err != nil {
		diags.AddError("Unable to read back Dataiku cluster", fmt.Sprintf("Reading cluster %q failed: %s", id, err))
		return nil
	}
	if clusterIsRunning(after) != want {
		diags.AddError(
			"Dataiku cluster is not in the state asked for",
			fmt.Sprintf("DSS answered success, and cluster %q reports the state %q.",
				id, stringFromMap(after, "state")),
		)
		return nil
	}
	return after
}

func (r *clusterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan clusterResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	config := clusterConfig(&plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	name := plan.Name.ValueString()

	// DSS would make a second cluster of the same name under another id and
	// say nothing.
	existing, err := r.client.ListClusters(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku clusters", err.Error())
		return
	}
	for _, cluster := range existing {
		if cluster.ID == name || cluster.Name == name {
			resp.Diagnostics.AddError(
				"Dataiku cluster already exists",
				fmt.Sprintf("The instance already has a cluster named %q, with the id %q. DSS would create a "+
					"second one under another id instead of refusing. Import the existing cluster with "+
					"`terraform import`, or choose another name.", cluster.Name, cluster.ID),
			)
			return
		}
	}

	definition := map[string]any{
		"name":         name,
		"type":         plan.Type.ValueString(),
		"architecture": plan.Architecture.ValueString(),
		"params":       map[string]any{},
		"usableByAll":  plan.UsableByAll.ValueBool(),
		"permissions":  clusterPermissions(&plan),
	}
	if !isManualCluster(&plan) {
		definition["params"] = map[string]any{"config": config}
	}
	created, err := r.client.CreateCluster(ctx, definition)
	if err != nil {
		detail := fmt.Sprintf("Creating cluster %q failed: %s", name, err)
		if !isManualCluster(&plan) && dataiku.StatusCode(err) == 400 {
			detail += fmt.Sprintf("\n\nDSS answers this way when it does not know the cluster type. %q has to "+
				"be a type of a plugin that is installed, written pycluster_<plugin id>_<type id>.",
				plan.Type.ValueString())
		}
		resp.Diagnostics.AddError("Unable to create Dataiku cluster", detail)
		return
	}
	id := stringFromMap(created, "id")

	// Record the cluster before doing anything else to it, so that a failure
	// below leaves something Terraform knows about and can remove.
	fillComputed(&plan, created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A plugin type has one architecture, and DSS stores that one whatever
	// was asked for.
	if got := stringFromMap(created, "architecture"); got != plan.Architecture.ValueString() {
		resp.Diagnostics.AddAttributeError(
			path.Root("architecture"),
			"Wrong architecture for this cluster type",
			fmt.Sprintf("The cluster type %q is a %s type, and the configuration says %s. Set `architecture` "+
				"to %q.", plan.Type.ValueString(), orUnset(got), plan.Architecture.ValueString(), got),
		)
		return
	}

	stored := r.write(ctx, id, &plan, false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	stored = r.reconcileRunning(ctx, id, &plan, false, stored, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	fillComputed(&plan, stored)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func orUnset(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func (r *clusterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state clusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	document, found, err := r.client.GetCluster(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to read Dataiku cluster",
			fmt.Sprintf("Reading cluster %q failed: %s", id, err),
		)
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	fillComputed(&state, document)
	state.Owner = types.StringValue(stringFromMap(document, "owner"))
	state.Name = types.StringValue(stringFromMap(document, "name"))
	state.Type = types.StringValue(stringFromMap(document, "type"))
	state.Architecture = types.StringValue(stringFromMap(document, "architecture"))
	state.UsableByAll = types.BoolValue(boolFromMap(document, "usableByAll"))

	state.Permission = []clusterPermissionModel{}
	for _, entry := range asAnyList(document["permissions"]) {
		item, ok := entry.(map[string]any)
		// A grant with no group is not one this resource can express.
		if !ok || stringFromMap(item, "group") == "" {
			continue
		}
		state.Permission = append(state.Permission, clusterPermissionModel{
			Group:       types.StringValue(stringFromMap(item, "group")),
			Use:         types.BoolValue(boolFromMap(item, "use")),
			Update:      types.BoolValue(boolFromMap(item, "update")),
			ManageUsers: types.BoolValue(boolFromMap(item, "manageUsers")),
		})
	}

	// Only a configuration that says whether the cluster runs is told
	// whether it does.
	if !state.Started.IsNull() {
		state.Started = types.BoolValue(clusterIsRunning(document))
	}

	r.readConfig(&state, document, &resp.Diagnostics)

	// Only the settings the state names are read, so that the hundreds this
	// resource does not manage never show up as drift.
	if !state.SettingsJSON.IsNull() {
		shape := decodeSettingsObject(state.SettingsJSON, "settings_json", &resp.Diagnostics)
		state.SettingsJSON = encodeSettingsObject(projectDocument(document, shape), &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// readConfig refreshes the two parameter arguments.
//
// While the cluster holds exactly what the state says, the state is left as
// written. Otherwise the parameters the state keeps secret are read into
// secret_config_json and every other one into config_json, which is also how
// an imported cluster gets its parameters.
func (r *clusterResource) readConfig(state *clusterResourceModel, document map[string]any, diags *diag.Diagnostics) {
	stored := storedClusterConfig(document)
	if jsonEqualValues(clusterConfig(state, diags), stored) || diags.HasError() {
		return
	}

	secretShape := decodeSettingsObject(state.SecretConfigJSON, clusterSecretsAttribute, diags)
	if secretShape != nil {
		state.SecretConfigJSON = encodeSettingsObject(projectDocument(stored, secretShape), diags)
	}

	visible := copyDocument(stored)
	for _, at := range leafPaths(secretShape) {
		deletePathAndEmptyParents(visible, at)
	}
	if len(visible) == 0 && state.ConfigJSON.IsNull() {
		return
	}
	state.ConfigJSON = encodeSettingsObject(visible, diags)
}

func (r *clusterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state clusterResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	config := clusterConfig(&plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	current, found, err := r.client.GetCluster(ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("the cluster is no longer there")
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to read Dataiku cluster",
			fmt.Sprintf("Reading cluster %q failed: %s", id, err),
		)
		return
	}
	wasRunning := clusterIsRunning(current)

	// DSS refuses to change the parameters of a running cluster, so it is
	// stopped for the change and started again afterwards.
	stoppedForChange := false
	if wasRunning && !isManualCluster(&plan) && !jsonEqualValues(config, storedClusterConfig(current)) {
		if err := r.client.StopCluster(ctx, id); err != nil {
			resp.Diagnostics.AddError(
				"Unable to stop Dataiku cluster",
				fmt.Sprintf("The parameters of cluster %q changed, and DSS only accepts that on a cluster "+
					"that is stopped. Stopping it failed: %s", id, err),
			)
			return
		}
		stoppedForChange = true
	}

	stored := r.write(ctx, id, &plan, true, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		stored = r.reconcileRunning(ctx, id, &plan, wasRunning, stored, &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		if stoppedForChange {
			resp.Diagnostics.AddWarning(
				"The cluster was left stopped",
				fmt.Sprintf("Cluster %q was running and was stopped to change its parameters. It has not "+
					"been started again.", id),
			)
		}
		return
	}

	plan.ID = state.ID
	fillComputed(&plan, stored)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete stops the cluster if it is running, then removes it.
//
// The stop is the part that matters. DSS deletes a running cluster without
// asking its plugin to stop it, and for a type that created its cluster that
// leaves the real one running and billed, with its record gone.
func (r *clusterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state clusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	document, found, err := r.client.GetCluster(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to read Dataiku cluster",
			fmt.Sprintf("Reading cluster %q before deleting it failed: %s", id, err),
		)
		return
	}
	if !found {
		return
	}

	if clusterIsRunning(document) {
		if err := r.client.StopCluster(ctx, id); err != nil {
			resp.Diagnostics.AddError(
				"Unable to stop Dataiku cluster",
				fmt.Sprintf("Cluster %q is running and has to be stopped before it is deleted, or whatever "+
					"its plugin created would be left behind. Stopping it failed: %s\n\n"+
					"The cluster has not been deleted.", id, err),
			)
			return
		}
	}

	if err := r.client.DeleteCluster(ctx, id); err != nil {
		resp.Diagnostics.AddError(
			"Unable to delete Dataiku cluster",
			fmt.Sprintf("Deleting cluster %q failed: %s", id, err),
		)
	}
}

// ImportState adopts a cluster by its id. Its parameters arrive in
// config_json on the first read. Its settings are not read until
// settings_json names some.
func (r *clusterResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}
