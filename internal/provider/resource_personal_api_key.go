package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

var (
	_ resource.Resource                  = (*personalAPIKeyResource)(nil)
	_ resource.ResourceWithConfigure     = (*personalAPIKeyResource)(nil)
	_ resource.ResourceWithImportState   = (*personalAPIKeyResource)(nil)
	_ datasource.DataSource              = (*personalAPIKeysDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*personalAPIKeysDataSource)(nil)
)

// NewPersonalAPIKeyResource returns dataiku_personal_api_key.
func NewPersonalAPIKeyResource() resource.Resource { return &personalAPIKeyResource{} }

type personalAPIKeyResource struct {
	client *dataiku.Client
}

type personalAPIKeyResourceModel struct {
	ID          types.String `tfsdk:"id"`
	User        types.String `tfsdk:"user"`
	Label       types.String `tfsdk:"label"`
	Description types.String `tfsdk:"description"`
	CreatedOn   types.String `tfsdk:"created_on"`
	ExpiresOn   types.String `tfsdk:"expires_on"`
	Key         types.String `tfsdk:"key"`
}

func (r *personalAPIKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_personal_api_key"
}

func (r *personalAPIKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A personal API key of a Dataiku DSS user: a key that acts as that user, with " +
			"the user's own rights. Requires an API key with admin rights.\n\n" +
			"This is how a service account gets a key without anyone signing in as it. To see every " +
			"personal key on the instance, whoever made it, use the `dataiku_personal_api_keys` data " +
			"source. To revoke a key somebody made by hand, import it and destroy it.\n\n" +
			"DSS shows a key's secret once, when the key is created. This resource keeps it in `key`, " +
			"which means **the secret is stored in Terraform state**. Protect the state accordingly. " +
			"A key that was imported has no `key`, because DSS will not give the secret out again.\n\n" +
			"A personal key cannot be changed once made, so changing any argument replaces it, and " +
			"with it the secret.\n\n" +
			"A key does not expire unless the instance says so: the lifetime of personal keys is the " +
			"instance-wide `security.apiKeysLifetimeDays`, which `dataiku_general_settings` can set. " +
			"A key made while that is set expires that many days after it was made. A key made before " +
			"keeps no expiry, so setting a lifetime does nothing about the keys already out there: " +
			"replace them. DSS ignores an expiry asked for on a single key.\n\n" +
			"Deleting a user does not delete the user's keys. They stay in the list until they are " +
			"deleted themselves.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Id of the key, assigned by DSS. This is not the secret.",
				PlanModifiers:       keep,
			},
			"user": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Login of the user the key acts as. The user has to exist. Changing this replaces the key.",
				PlanModifiers:       replace,
			},
			"label": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Label of the key. DSS does not require labels to be unique, so two keys of " +
					"one user may share one. Changing this replaces the key.",
				PlanModifiers: replace,
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "What the key is for. Changing this replaces the key.",
				PlanModifiers:       replace,
			},
			"created_on": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "When the key was created, in RFC 3339 format, UTC.",
				PlanModifiers:       keep,
			},
			"expires_on": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "When the key stops working, in RFC 3339 format, UTC. Null when it does not " +
					"expire.",
				PlanModifiers: keep,
			},
			"key": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "The secret, as DSS returned it when the key was created. Stored in " +
					"state. Null for an imported key.\n\n" +
					"To rotate it, replace the resource: " +
					"`terraform apply -replace=dataiku_personal_api_key.NAME`.",
				PlanModifiers: keep,
			},
		},
	}
}

func (r *personalAPIKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// personalKeyTime turns the milliseconds DSS reports into RFC 3339, and zero
// into null: DSS writes 0 for "never".
func personalKeyTime(key map[string]any, field string) types.String {
	if ms := int64FromMap(key, field); ms > 0 {
		return types.StringValue(time.UnixMilli(ms).UTC().Format(time.RFC3339))
	}
	return types.StringNull()
}

// fill writes what DSS reports about a key into the model. The secret is not
// touched: only the create call ever sees it.
func (m *personalAPIKeyResourceModel) fill(key map[string]any) {
	m.ID = types.StringValue(stringFromMap(key, "id"))
	m.User = types.StringValue(stringFromMap(key, "user"))
	m.Label = types.StringValue(stringFromMap(key, "label"))
	if description := stringFromMap(key, "description"); description != "" || !m.Description.IsNull() {
		m.Description = types.StringValue(description)
	}
	m.CreatedOn = personalKeyTime(key, "createdOn")
	m.ExpiresOn = personalKeyTime(key, "expiresOn")
}

func (r *personalAPIKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan personalAPIKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	user := plan.User.ValueString()
	created, err := r.client.CreatePersonalAPIKey(ctx, user, plan.Label.ValueString(), plan.Description.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to create the Dataiku personal API key",
			fmt.Sprintf("Creating a personal API key for user %q failed: %s", user, err),
		)
		return
	}

	// Save what the create call returned before doing anything else. It is
	// the only response that will ever carry the secret.
	plan.Key = types.StringNull()
	if secret := stringFromMap(created, "key"); secret != "" && strings.Trim(secret, "*") != "" {
		plan.Key = types.StringValue(secret)
	} else {
		resp.Diagnostics.AddWarning(
			"Dataiku did not return the secret for the new personal API key",
			"The key was created, but the response did not carry its secret, so `key` is null. "+
				"DSS will not show it again. Replace the resource to get a key whose secret is known.",
		)
	}
	plan.fill(created)

	// The create response carried the expiry when this was measured. The
	// one for a global key does not, so the key is read once more rather
	// than trusting that to stay so.
	if stored, err := r.client.GetPersonalAPIKey(ctx, plan.ID.ValueString()); err == nil {
		plan.fill(stored)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *personalAPIKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state personalAPIKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetPersonalAPIKey(ctx, state.ID.ValueString())
	if err != nil {
		if dataiku.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Unable to read the Dataiku personal API key",
			fmt.Sprintf("Reading personal API key %q failed: %s", state.ID.ValueString(), err),
		)
		return
	}
	state.fill(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never reached for a change to the key: every argument replaces
// it. It exists because the framework requires one.
func (r *personalAPIKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan personalAPIKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *personalAPIKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state personalAPIKeyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeletePersonalAPIKey(ctx, state.ID.ValueString()); err != nil && !dataiku.IsNotFound(err) {
		resp.Diagnostics.AddError(
			"Unable to delete the Dataiku personal API key",
			fmt.Sprintf("Deleting personal API key %q failed: %s", state.ID.ValueString(), err),
		)
	}
}

// ImportState takes the key's id, which is what dataiku_personal_api_keys
// lists. The secret cannot be imported.
func (r *personalAPIKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// ---------------------------------------------------------------------------
// dataiku_personal_api_keys
// ---------------------------------------------------------------------------

// NewPersonalAPIKeysDataSource returns the dataiku_personal_api_keys data source.
func NewPersonalAPIKeysDataSource() datasource.DataSource { return &personalAPIKeysDataSource{} }

type personalAPIKeysDataSource struct {
	client *dataiku.Client
}

type personalAPIKeysDataSourceModel struct {
	ID   types.String                     `tfsdk:"id"`
	User types.String                     `tfsdk:"user"`
	IDs  types.List                       `tfsdk:"ids"`
	Keys []personalAPIKeySummaryDataModel `tfsdk:"keys"`
}

type personalAPIKeySummaryDataModel struct {
	ID          types.String `tfsdk:"id"`
	User        types.String `tfsdk:"user"`
	Label       types.String `tfsdk:"label"`
	Description types.String `tfsdk:"description"`
	CreatedOn   types.String `tfsdk:"created_on"`
	ExpiresOn   types.String `tfsdk:"expires_on"`
}

func (d *personalAPIKeysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_personal_api_keys"
}

func (d *personalAPIKeysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dsschema.Schema{
		MarkdownDescription: "Lists the personal API keys of every user of a Dataiku DSS instance, sorted by " +
			"user and then by id. Requires an API key with admin rights.\n\n" +
			"This is the audit view DSS does not have a page for: who holds a key, since when, and " +
			"whether it ever expires. It includes keys of users that have since been deleted, which " +
			"DSS leaves behind. Compare `user` with `dataiku_users` to find them.\n\n" +
			"`ids` is what `terraform import` takes for `dataiku_personal_api_key`. The secrets are " +
			"not here: DSS returns a key's secret only once, when the key is created.",
		Attributes: map[string]dsschema.Attribute{
			"id": dsschema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"user": dsschema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "List only the keys of this user. When omitted, every user's keys are listed.",
			},
			"ids": dsschema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Ids of the keys listed, convenient for `for_each`.",
			},
			"keys": dsschema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per key.",
				NestedObject: dsschema.NestedAttributeObject{
					Attributes: map[string]dsschema.Attribute{
						"id":          dsschema.StringAttribute{Computed: true, MarkdownDescription: "Id of the key. This is not the secret."},
						"user":        dsschema.StringAttribute{Computed: true, MarkdownDescription: "Login of the user the key acts as."},
						"label":       dsschema.StringAttribute{Computed: true, MarkdownDescription: "Label of the key. Null when it has none."},
						"description": dsschema.StringAttribute{Computed: true, MarkdownDescription: "Description of the key. Null when it is empty."},
						"created_on":  dsschema.StringAttribute{Computed: true, MarkdownDescription: "When the key was created, in RFC 3339 format, UTC."},
						"expires_on":  dsschema.StringAttribute{Computed: true, MarkdownDescription: "When the key stops working, in RFC 3339 format, UTC. Null when it does not expire."},
					},
				},
			},
		},
	}
}

func (d *personalAPIKeysDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *personalAPIKeysDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config personalAPIKeysDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	keys, err := d.client.ListPersonalAPIKeys(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku personal API keys", err.Error())
		return
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := stringFromMap(keys[i], "user"), stringFromMap(keys[j], "user"); a != b {
			return a < b
		}
		return stringFromMap(keys[i], "id") < stringFromMap(keys[j], "id")
	})

	state := personalAPIKeysDataSourceModel{
		ID:   types.StringValue(d.client.Host()),
		User: config.User,
		Keys: []personalAPIKeySummaryDataModel{},
	}
	ids := []string{}
	for _, key := range keys {
		user := stringFromMap(key, "user")
		if !config.User.IsNull() && user != config.User.ValueString() {
			continue
		}
		ids = append(ids, stringFromMap(key, "id"))
		state.Keys = append(state.Keys, personalAPIKeySummaryDataModel{
			ID:          types.StringValue(stringFromMap(key, "id")),
			User:        types.StringValue(user),
			Label:       nullIfEmpty(stringFromMap(key, "label")),
			Description: nullIfEmpty(stringFromMap(key, "description")),
			CreatedOn:   personalKeyTime(key, "createdOn"),
			ExpiresOn:   personalKeyTime(key, "expiresOn"),
		})
	}
	state.IDs = toStringList(ctx, ids, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
