package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

var (
	_ resource.Resource                     = (*projectGrantResource)(nil)
	_ resource.ResourceWithConfigure        = (*projectGrantResource)(nil)
	_ resource.ResourceWithImportState      = (*projectGrantResource)(nil)
	_ resource.ResourceWithConfigValidators = (*projectGrantResource)(nil)
)

// NewProjectGrantResource returns dataiku_project_grant.
func NewProjectGrantResource() resource.Resource { return &projectGrantResource{} }

// projectGrantResource manages the rights of one group or one user on one
// project, and leaves every other grant on the project alone.
//
// It exists next to dataiku_project_permissions because that one owns the
// whole list. Giving a support group access to every project cannot be done
// with it without also deciding, and from then on enforcing, who else has
// access to each of them.
type projectGrantResource struct {
	client *dataiku.Client
}

type projectGrantResourceModel struct {
	ID         types.String `tfsdk:"id"`
	ProjectKey types.String `tfsdk:"project_key"`
	Group      types.String `tfsdk:"group"`
	User       types.String `tfsdk:"user"`

	Admin                          types.Bool `tfsdk:"admin"`
	EditPermissions                types.Bool `tfsdk:"edit_permissions"`
	ReadProjectContent             types.Bool `tfsdk:"read_project_content"`
	WriteProjectContent            types.Bool `tfsdk:"write_project_content"`
	ExportDatasetsData             types.Bool `tfsdk:"export_datasets_data"`
	ReadDashboards                 types.Bool `tfsdk:"read_dashboards"`
	WriteDashboards                types.Bool `tfsdk:"write_dashboards"`
	ModerateDashboards             types.Bool `tfsdk:"moderate_dashboards"`
	PublishToDataCollections       types.Bool `tfsdk:"publish_to_data_collections"`
	ShareToWorkspaces              types.Bool `tfsdk:"share_to_workspaces"`
	RunScenarios                   types.Bool `tfsdk:"run_scenarios"`
	ManageDashboardAuthorizations  types.Bool `tfsdk:"manage_dashboard_authorizations"`
	ManageExposedElements          types.Bool `tfsdk:"manage_exposed_elements"`
	ManageAdditionalDashboardUsers types.Bool `tfsdk:"manage_additional_dashboard_users"`
	ExecuteApp                     types.Bool `tfsdk:"execute_app"`
}

// projectGrantRight ties a right as DSS names it to the attribute holding it.
type projectGrantRight struct {
	name  string
	value func(*projectGrantResourceModel) *types.Bool
}

var projectGrantRights = []projectGrantRight{
	{"admin", func(m *projectGrantResourceModel) *types.Bool { return &m.Admin }},
	{"editPermissions", func(m *projectGrantResourceModel) *types.Bool { return &m.EditPermissions }},
	{"readProjectContent", func(m *projectGrantResourceModel) *types.Bool { return &m.ReadProjectContent }},
	{"writeProjectContent", func(m *projectGrantResourceModel) *types.Bool { return &m.WriteProjectContent }},
	{"exportDatasetsData", func(m *projectGrantResourceModel) *types.Bool { return &m.ExportDatasetsData }},
	{"readDashboards", func(m *projectGrantResourceModel) *types.Bool { return &m.ReadDashboards }},
	{"writeDashboards", func(m *projectGrantResourceModel) *types.Bool { return &m.WriteDashboards }},
	{"moderateDashboards", func(m *projectGrantResourceModel) *types.Bool { return &m.ModerateDashboards }},
	{"publishToDataCollections", func(m *projectGrantResourceModel) *types.Bool { return &m.PublishToDataCollections }},
	{"shareToWorkspaces", func(m *projectGrantResourceModel) *types.Bool { return &m.ShareToWorkspaces }},
	{"runScenarios", func(m *projectGrantResourceModel) *types.Bool { return &m.RunScenarios }},
	{"manageDashboardAuthorizations", func(m *projectGrantResourceModel) *types.Bool { return &m.ManageDashboardAuthorizations }},
	{"manageExposedElements", func(m *projectGrantResourceModel) *types.Bool { return &m.ManageExposedElements }},
	{"manageAdditionalDashboardUsers", func(m *projectGrantResourceModel) *types.Bool { return &m.ManageAdditionalDashboardUsers }},
	{"executeApp", func(m *projectGrantResourceModel) *types.Bool { return &m.ExecuteApp }},
}

// projectGrantPrivate is kept in private state so that a destroy can put
// back a grant this resource replaced.
type projectGrantPrivate struct {
	// Prior is the entry the group or user had before this resource first
	// wrote one, or nil when it had none.
	Prior map[string]any `json:"prior"`
}

const projectGrantPrivateKey = "project_grant"

func (r *projectGrantResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_grant"
}

func (r *projectGrantResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The rights of one group, or one user, on a Dataiku DSS project.\n\n" +
			"This resource manages a single entry of the project's permissions and leaves every other " +
			"grant alone, including ones made in the DSS interface. That makes it the way to give a " +
			"support or audit group access to many projects with `for_each`, without taking over who " +
			"else can reach each of them. DSS has no permissions on project folders that projects " +
			"inherit, so access to many projects is granted project by project.\n\n" +
			"`dataiku_project_permissions` is the other way to manage access: it owns every group " +
			"grant on a project. Do not use both for groups on the same project. It would remove the " +
			"grant this resource made, and the two would undo each other on every apply.\n\n" +
			"If the group or user already has a grant on the project, this resource replaces it and " +
			"remembers what it was. Destroying the resource puts that earlier grant back. A grant the " +
			"resource made where there was none is removed. A resource that was imported has no record " +
			"of an earlier grant, and removes the grant.\n\n" +
			"DSS does not check that the group or user exists: a grant to a name nobody has is stored " +
			"and does nothing.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<project_key>/group/<group>` or `<project_key>/user/<user>`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"project_key": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Key of the project. Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"group": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Name of the group the rights are granted to. Exactly one of `group` and " +
					"`user` is required. Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"user": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Login of the user the rights are granted to. Exactly one of `group` and " +
					"`user` is required. Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"admin":                             permissionBool("Full administrative rights on the project."),
			"edit_permissions":                  permissionBool("Change the project's own permissions."),
			"read_project_content":              permissionBool("Read datasets, recipes and other project content."),
			"write_project_content":             permissionBool("Create and modify project content."),
			"export_datasets_data":              permissionBool("Export the data of the project's datasets."),
			"read_dashboards":                   permissionBool("View the project's dashboards."),
			"write_dashboards":                  permissionBool("Create and modify the project's dashboards."),
			"moderate_dashboards":               permissionBool("Moderate discussions on the project's dashboards."),
			"publish_to_data_collections":       permissionBool("Publish the project's datasets to data collections."),
			"share_to_workspaces":               permissionBool("Share project objects to workspaces."),
			"run_scenarios":                     permissionBool("Run the project's scenarios."),
			"manage_dashboard_authorizations":   permissionBool("Manage which objects dashboard readers may access."),
			"manage_exposed_elements":           permissionBool("Manage the objects the project exposes to other projects."),
			"manage_additional_dashboard_users": permissionBool("Manage additional dashboard-only users on the project."),
			"execute_app":                       permissionBool("Run the Dataiku application built from this project."),
		},
	}
}

func (r *projectGrantResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(
			path.MatchRoot("group"),
			path.MatchRoot("user"),
		),
	}
}

func (r *projectGrantResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// grantee returns which field of an entry names who the grant is to, and the
// name: ("group", "support") or ("user", "ada").
func (m *projectGrantResourceModel) grantee() (string, string) {
	if !m.User.IsNull() && !m.User.IsUnknown() && m.User.ValueString() != "" {
		return "user", m.User.ValueString()
	}
	return "group", m.Group.ValueString()
}

func projectGrantID(projectKey, kind, name string) string {
	return projectKey + "/" + kind + "/" + name
}

// entry builds the entry DSS stores for this grant.
func (m *projectGrantResourceModel) entry() map[string]any {
	kind, name := m.grantee()
	out := map[string]any{kind: name}
	for _, right := range projectGrantRights {
		out[right.name] = right.value(m).ValueBool()
	}
	return out
}

// record writes the rights an entry holds into the model. A right the entry
// does not carry is one the instance does not have, and reads as not held.
func (m *projectGrantResourceModel) record(entry map[string]any) {
	for _, right := range projectGrantRights {
		held, _ := entry[right.name].(bool)
		*right.value(m) = types.BoolValue(held)
	}
}

// projectGrantEntries returns the entries of a permissions document.
func projectGrantEntries(document map[string]any) []any {
	entries, _ := document["permissions"].([]any)
	return entries
}

// findProjectGrant returns the entry for one group or user, and where it is.
func findProjectGrant(document map[string]any, kind, name string) (map[string]any, int) {
	for i, item := range projectGrantEntries(document) {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if held, _ := entry[kind].(string); held == name {
			return entry, i
		}
	}
	return nil, -1
}

// write puts the planned entry into the project's permissions, in the place
// of the one the group or user had if there was one, and reads back what the
// instance stored. It returns the entry that was replaced, or nil.
func (r *projectGrantResource) write(ctx context.Context, plan *projectGrantResourceModel, diags *diag.Diagnostics) map[string]any {
	projectKey := plan.ProjectKey.ValueString()
	kind, name := plan.grantee()
	wanted := plan.entry()

	var replaced map[string]any
	err := r.client.UpdateProjectPermissions(ctx, projectKey, func(document map[string]any) error {
		entries := projectGrantEntries(document)
		existing, at := findProjectGrant(document, kind, name)
		if existing != nil {
			replaced, _ = copyValue(existing).(map[string]any)
			entries[at] = wanted
		} else {
			entries = append(entries, wanted)
		}
		document["permissions"] = entries
		return nil
	})
	if err != nil {
		diags.AddError(
			"Unable to grant rights on the Dataiku project",
			fmt.Sprintf("Granting rights on project %q to %s %q failed: %s", projectKey, kind, name, err),
		)
		return nil
	}

	document, err := r.client.ProjectPermissionsDocument(ctx, projectKey)
	if err != nil {
		diags.AddError(
			"Unable to read back Dataiku project permissions",
			fmt.Sprintf("Reading permissions of project %q after writing them failed: %s", projectKey, err),
		)
		return nil
	}
	stored, _ := findProjectGrant(document, kind, name)
	if stored == nil {
		diags.AddError(
			"Dataiku did not keep the grant",
			fmt.Sprintf("DSS answered success, but project %q has no grant to %s %q afterwards.", projectKey, kind, name),
		)
		return nil
	}
	// DSS drops a right it does not have and answers success, which an older
	// version would do to a right added since.
	var dropped []string
	for _, right := range projectGrantRights {
		held, _ := stored[right.name].(bool)
		if right.value(plan).ValueBool() != held {
			dropped = append(dropped, fmt.Sprintf("%s (sent %t, stored %t)", right.name, !held, held))
		}
	}
	if len(dropped) > 0 {
		diags.AddError(
			"Dataiku did not apply every right",
			fmt.Sprintf("DSS answered success but did not store these rights on project %q as sent:\n\n  %s\n\n"+
				"DSS drops a right it does not have instead of rejecting it, which is what a version "+
				"older than the right does.", projectKey, strings.Join(dropped, "\n  ")),
		)
		return nil
	}

	plan.ID = types.StringValue(projectGrantID(projectKey, kind, name))
	return replaced
}

func (r *projectGrantResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectGrantResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	replaced := r.write(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	private, err := json.Marshal(projectGrantPrivate{Prior: replaced})
	if err != nil {
		resp.Diagnostics.AddError("Unable to record the previous grant", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, projectGrantPrivateKey, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectGrantResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectGrantResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectKey := state.ProjectKey.ValueString()
	kind, name := state.grantee()
	document, err := r.client.ProjectPermissionsDocument(ctx, projectKey)
	if err != nil {
		if dataiku.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Unable to read Dataiku project permissions",
			fmt.Sprintf("Reading permissions of project %q failed: %s", projectKey, err),
		)
		return
	}

	entry, _ := findProjectGrant(document, kind, name)
	if entry == nil {
		// Somebody removed the grant. The next plan puts it back.
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(projectGrantID(projectKey, kind, name))
	state.record(entry)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectGrantResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectGrantResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// What was there before Terraform was recorded at create and stays as it
	// is: the entry an update replaces is this resource's own.
	r.write(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the grant, or puts back the one it replaced. Every other
// entry on the project is left as it is.
func (r *projectGrantResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectGrantResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var private projectGrantPrivate
	encoded, diags := req.Private.GetKey(ctx, projectGrantPrivateKey)
	resp.Diagnostics.Append(diags...)
	if encoded != nil {
		if err := json.Unmarshal(encoded, &private); err != nil {
			resp.Diagnostics.AddError("Unable to read the recorded previous grant", err.Error())
			return
		}
	}

	projectKey := state.ProjectKey.ValueString()
	kind, name := state.grantee()
	err := r.client.UpdateProjectPermissions(ctx, projectKey, func(document map[string]any) error {
		kept := []any{}
		restored := false
		for _, item := range projectGrantEntries(document) {
			entry, ok := item.(map[string]any)
			if held, _ := entry[kind].(string); ok && held == name {
				// The earlier grant goes back where this one was.
				if private.Prior != nil && !restored {
					kept = append(kept, private.Prior)
					restored = true
				}
				continue
			}
			kept = append(kept, item)
		}
		if private.Prior != nil && !restored {
			kept = append(kept, private.Prior)
		}
		document["permissions"] = kept
		return nil
	})
	if err != nil && !dataiku.IsNotFound(err) {
		resp.Diagnostics.AddError(
			"Unable to remove the grant on the Dataiku project",
			fmt.Sprintf("Removing the grant to %s %q on project %q failed: %s", kind, name, projectKey, err),
		)
	}
}

// ImportState takes "<project_key>/group/<group>" or
// "<project_key>/user/<user>". A group name may itself hold a slash, so only
// the first two are separators.
func (r *projectGrantResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" || (parts[1] != "group" && parts[1] != "user") {
		resp.Diagnostics.AddError(
			"Invalid import id",
			fmt.Sprintf("Expected <project_key>/group/<group> or <project_key>/user/<user>, got %q.", req.ID),
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_key"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(parts[1]), parts[2])...)
}
