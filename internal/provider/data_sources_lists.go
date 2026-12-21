package provider

import (
	"context"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// The data sources here each list every object of one kind on an instance.
//
// They exist for adopting an instance that was built by hand: each returns
// the ids `terraform import` takes for the matching resource, so one `import`
// block with `for_each` brings in every user, group, connection and so on
// without anyone copying names out of the DSS interface.

const listDataSourceIDDescription = "The instance URL the list was read from."

// ---------------------------------------------------------------------------
// dataiku_users
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*usersDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*usersDataSource)(nil)
)

// NewUsersDataSource returns the dataiku_users data source.
func NewUsersDataSource() datasource.DataSource { return &usersDataSource{} }

type usersDataSource struct {
	client *dataiku.Client
}

type usersDataSourceModel struct {
	ID     types.String           `tfsdk:"id"`
	Logins types.List             `tfsdk:"logins"`
	Users  []userSummaryDataModel `tfsdk:"users"`
}

type userSummaryDataModel struct {
	Login       types.String `tfsdk:"login"`
	DisplayName types.String `tfsdk:"display_name"`
	Email       types.String `tfsdk:"email"`
	SourceType  types.String `tfsdk:"source_type"`
	UserProfile types.String `tfsdk:"user_profile"`
	Enabled     types.Bool   `tfsdk:"enabled"`
	Groups      types.List   `tfsdk:"groups"`
}

func (d *usersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_users"
}

func (d *usersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every user of a Dataiku DSS instance, sorted by login. Requires an " +
			"API key with admin rights.\n\n" +
			"`logins` is what `terraform import` takes for `dataiku_user`, so it can drive an `import` " +
			"block with `for_each` to adopt every user at once.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"logins": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Logins of all users, convenient for `for_each`.",
			},
			"users": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per user.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"login":        schema.StringAttribute{Computed: true, MarkdownDescription: "Login of the user."},
						"display_name": schema.StringAttribute{Computed: true, MarkdownDescription: "Human-readable name of the user."},
						"email":        schema.StringAttribute{Computed: true, MarkdownDescription: "Email address of the user. Null when the user has none."},
						"source_type":  schema.StringAttribute{Computed: true, MarkdownDescription: "Where the user is defined, such as `LOCAL` or `LDAP`."},
						"user_profile": schema.StringAttribute{Computed: true, MarkdownDescription: "License profile assigned to the user."},
						"enabled":      schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the user may sign in."},
						"groups": schema.ListAttribute{
							Computed:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "Names of the groups the user belongs to.",
						},
					},
				},
			},
		},
	}
}

func (d *usersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *usersDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	users, err := d.client.ListUsers(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku users", err.Error())
		return
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Login < users[j].Login })

	state := usersDataSourceModel{
		ID:    types.StringValue(d.client.Host()),
		Users: make([]userSummaryDataModel, 0, len(users)),
	}
	logins := make([]string, 0, len(users))
	for _, u := range users {
		logins = append(logins, u.Login)
		state.Users = append(state.Users, userSummaryDataModel{
			Login:       types.StringValue(u.Login),
			DisplayName: types.StringValue(u.DisplayName),
			Email:       nullIfEmpty(u.Email),
			SourceType:  types.StringValue(u.SourceType),
			UserProfile: types.StringValue(u.UserProfile),
			Enabled:     types.BoolValue(u.Enabled),
			Groups:      toStringList(ctx, u.Groups, &resp.Diagnostics),
		})
	}
	state.Logins = toStringList(ctx, logins, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ---------------------------------------------------------------------------
// dataiku_groups
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*groupsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*groupsDataSource)(nil)
)

// NewGroupsDataSource returns the dataiku_groups data source.
func NewGroupsDataSource() datasource.DataSource { return &groupsDataSource{} }

type groupsDataSource struct {
	client *dataiku.Client
}

type groupsDataSourceModel struct {
	ID     types.String            `tfsdk:"id"`
	Names  types.List              `tfsdk:"names"`
	Groups []groupSummaryDataModel `tfsdk:"groups"`
}

type groupSummaryDataModel struct {
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	SourceType  types.String `tfsdk:"source_type"`
	Admin       types.Bool   `tfsdk:"admin"`
}

func (d *groupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_groups"
}

func (d *groupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every group of a Dataiku DSS instance, sorted by name. Requires an " +
			"API key with admin rights.\n\n" +
			"`names` is what `terraform import` takes for `dataiku_group`. The list includes the groups " +
			"a new instance ships with, such as `administrators`, and the per-user groups DSS creates " +
			"on its own, so filter it before importing all of it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"names": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Names of all groups, convenient for `for_each`.",
			},
			"groups": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per group.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":        schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the group."},
						"description": schema.StringAttribute{Computed: true, MarkdownDescription: "Description of the group. Null when it is empty."},
						"source_type": schema.StringAttribute{Computed: true, MarkdownDescription: "Where the group is defined, such as `LOCAL` or `LDAP`."},
						"admin":       schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether members are instance administrators."},
					},
				},
			},
		},
	}
}

func (d *groupsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *groupsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	groups, err := d.client.ListGroups(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku groups", err.Error())
		return
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })

	state := groupsDataSourceModel{
		ID:     types.StringValue(d.client.Host()),
		Groups: make([]groupSummaryDataModel, 0, len(groups)),
	}
	names := make([]string, 0, len(groups))
	for _, g := range groups {
		names = append(names, g.Name)
		state.Groups = append(state.Groups, groupSummaryDataModel{
			Name:        types.StringValue(g.Name),
			Description: nullIfEmpty(g.Description),
			SourceType:  types.StringValue(g.SourceType),
			Admin:       types.BoolValue(g.Admin),
		})
	}
	state.Names = toStringList(ctx, names, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ---------------------------------------------------------------------------
// dataiku_connections
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*connectionsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*connectionsDataSource)(nil)
)

// NewConnectionsDataSource returns the dataiku_connections data source.
func NewConnectionsDataSource() datasource.DataSource { return &connectionsDataSource{} }

type connectionsDataSource struct {
	client *dataiku.Client
}

type connectionsDataSourceModel struct {
	ID          types.String                 `tfsdk:"id"`
	Names       types.List                   `tfsdk:"names"`
	Connections []connectionSummaryDataModel `tfsdk:"connections"`
}

type connectionSummaryDataModel struct {
	Name          types.String `tfsdk:"name"`
	Type          types.String `tfsdk:"type"`
	Description   types.String `tfsdk:"description"`
	UsableBy      types.String `tfsdk:"usable_by"`
	AllowedGroups types.List   `tfsdk:"allowed_groups"`
}

func (d *connectionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_connections"
}

func (d *connectionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every connection of a Dataiku DSS instance, sorted by name. Requires " +
			"an API key with admin rights.\n\n" +
			"`names` is what `terraform import` takes for `dataiku_connection`. The list includes the " +
			"connections a new instance ships with, such as `filesystem_managed`. Connection " +
			"parameters are left out, because they carry credentials.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"names": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Names of all connections, convenient for `for_each`.",
			},
			"connections": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per connection.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":        schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the connection."},
						"type":        schema.StringAttribute{Computed: true, MarkdownDescription: "Type of the connection, such as `PostgreSQL` or `EC2`."},
						"description": schema.StringAttribute{Computed: true, MarkdownDescription: "Description of the connection. Null when it is empty."},
						"usable_by":   schema.StringAttribute{Computed: true, MarkdownDescription: "`ALL`, or `ALLOWED` when only `allowed_groups` may use it."},
						"allowed_groups": schema.ListAttribute{
							Computed:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "Groups allowed to use the connection when `usable_by` is `ALLOWED`.",
						},
					},
				},
			},
		},
	}
}

func (d *connectionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *connectionsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	connections, err := d.client.ListConnections(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku connections", err.Error())
		return
	}
	// DSS answers with an object keyed by name, not a list.
	names := make([]string, 0, len(connections))
	for name := range connections {
		names = append(names, name)
	}
	sort.Strings(names)

	state := connectionsDataSourceModel{
		ID:          types.StringValue(d.client.Host()),
		Connections: make([]connectionSummaryDataModel, 0, len(names)),
	}
	for _, name := range names {
		c := connections[name]
		state.Connections = append(state.Connections, connectionSummaryDataModel{
			Name:          types.StringValue(name),
			Type:          types.StringValue(stringFromMap(c, "type")),
			Description:   nullIfEmpty(stringFromMap(c, "description")),
			UsableBy:      types.StringValue(stringFromMap(c, "usableBy")),
			AllowedGroups: toStringList(ctx, stringSliceFromMap(c, "allowedGroups"), &resp.Diagnostics),
		})
	}
	state.Names = toStringList(ctx, names, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ---------------------------------------------------------------------------
// dataiku_code_envs
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*codeEnvsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*codeEnvsDataSource)(nil)
)

// NewCodeEnvsDataSource returns the dataiku_code_envs data source.
func NewCodeEnvsDataSource() datasource.DataSource { return &codeEnvsDataSource{} }

type codeEnvsDataSource struct {
	client *dataiku.Client
}

type codeEnvsDataSourceModel struct {
	ID       types.String              `tfsdk:"id"`
	IDs      types.List                `tfsdk:"ids"`
	CodeEnvs []codeEnvSummaryDataModel `tfsdk:"code_envs"`
}

type codeEnvSummaryDataModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Lang           types.String `tfsdk:"lang"`
	DeploymentMode types.String `tfsdk:"deployment_mode"`
}

func (d *codeEnvsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_code_envs"
}

func (d *codeEnvsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every code environment of a Dataiku DSS instance, sorted by language " +
			"and name. Requires an API key with admin rights.\n\n" +
			"`ids` is what `terraform import` takes for `dataiku_code_env`: `<lang>/<name>`. A name is " +
			"only unique within a language, which is why the id carries both. The list includes " +
			"environments that plugins created for themselves.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"ids": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Import ids of all code environments, as `<lang>/<name>`, convenient for `for_each`.",
			},
			"code_envs": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per code environment.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":              schema.StringAttribute{Computed: true, MarkdownDescription: "Import id of the environment, `<lang>/<name>`."},
						"name":            schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the environment."},
						"lang":            schema.StringAttribute{Computed: true, MarkdownDescription: "Language of the environment, `PYTHON` or `R`."},
						"deployment_mode": schema.StringAttribute{Computed: true, MarkdownDescription: "How the environment is deployed, such as `DESIGN_MANAGED` or `PLUGIN_MANAGED`."},
					},
				},
			},
		},
	}
}

func (d *codeEnvsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *codeEnvsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	envs, err := d.client.ListCodeEnvs(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku code environments", err.Error())
		return
	}
	sort.Slice(envs, func(i, j int) bool {
		if envs[i].EnvLang != envs[j].EnvLang {
			return envs[i].EnvLang < envs[j].EnvLang
		}
		return envs[i].EnvName < envs[j].EnvName
	})

	state := codeEnvsDataSourceModel{
		ID:       types.StringValue(d.client.Host()),
		CodeEnvs: make([]codeEnvSummaryDataModel, 0, len(envs)),
	}
	ids := make([]string, 0, len(envs))
	for _, e := range envs {
		id := e.EnvLang + "/" + e.EnvName
		ids = append(ids, id)
		state.CodeEnvs = append(state.CodeEnvs, codeEnvSummaryDataModel{
			ID:             types.StringValue(id),
			Name:           types.StringValue(e.EnvName),
			Lang:           types.StringValue(e.EnvLang),
			DeploymentMode: types.StringValue(e.DeploymentMode),
		})
	}
	state.IDs = toStringList(ctx, ids, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ---------------------------------------------------------------------------
// dataiku_global_api_keys
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*globalAPIKeysDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*globalAPIKeysDataSource)(nil)
)

// NewGlobalAPIKeysDataSource returns the dataiku_global_api_keys data source.
func NewGlobalAPIKeysDataSource() datasource.DataSource { return &globalAPIKeysDataSource{} }

type globalAPIKeysDataSource struct {
	client *dataiku.Client
}

type globalAPIKeysDataSourceModel struct {
	ID   types.String                   `tfsdk:"id"`
	IDs  types.List                     `tfsdk:"ids"`
	Keys []globalAPIKeySummaryDataModel `tfsdk:"keys"`
}

type globalAPIKeySummaryDataModel struct {
	ID          types.String `tfsdk:"id"`
	Label       types.String `tfsdk:"label"`
	Description types.String `tfsdk:"description"`
	Admin       types.Bool   `tfsdk:"admin"`
	Groups      types.List   `tfsdk:"groups"`
	CreatedOn   types.String `tfsdk:"created_on"`
}

func (d *globalAPIKeysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_global_api_keys"
}

func (d *globalAPIKeysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every global API key of a Dataiku DSS instance, sorted by id. " +
			"Requires an API key with admin rights.\n\n" +
			"`ids` is what `terraform import` takes for `dataiku_global_api_key`. The secrets are not " +
			"here: DSS returns a key's secret only once, when the key is created. The list includes the " +
			"key the provider itself is using.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"ids": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Ids of all global API keys, convenient for `for_each`.",
			},
			"keys": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per key.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":          schema.StringAttribute{Computed: true, MarkdownDescription: "Id of the key. This is not the secret."},
						"label":       schema.StringAttribute{Computed: true, MarkdownDescription: "Label of the key. Null when it has none."},
						"description": schema.StringAttribute{Computed: true, MarkdownDescription: "Description of the key. Null when it is empty."},
						"admin":       schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the key has instance administrator rights of its own. Always `false` for a key that takes its rights from groups."},
						"groups": schema.ListAttribute{
							Computed:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "Groups the key takes its rights from. Empty for a key that carries its own.",
						},
						"created_on": schema.StringAttribute{Computed: true, MarkdownDescription: "When the key was created, in RFC 3339 format, UTC."},
					},
				},
			},
		},
	}
}

func (d *globalAPIKeysDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *globalAPIKeysDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	keys, err := d.client.ListGlobalAPIKeys(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku global API keys", err.Error())
		return
	}
	sort.Slice(keys, func(i, j int) bool { return stringFromMap(keys[i], "id") < stringFromMap(keys[j], "id") })

	state := globalAPIKeysDataSourceModel{
		ID:   types.StringValue(d.client.Host()),
		Keys: make([]globalAPIKeySummaryDataModel, 0, len(keys)),
	}
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		id := stringFromMap(k, "id")
		ids = append(ids, id)
		permissions, _ := k["globalPermissions"].(map[string]any)
		createdOn := ""
		if millis, ok := k["createdOn"].(float64); ok && millis > 0 {
			createdOn = time.UnixMilli(int64(millis)).UTC().Format(time.RFC3339)
		}
		state.Keys = append(state.Keys, globalAPIKeySummaryDataModel{
			ID:          types.StringValue(id),
			Label:       nullIfEmpty(stringFromMap(k, "label")),
			Description: nullIfEmpty(stringFromMap(k, "description")),
			Admin:       types.BoolValue(boolFromMap(permissions, "admin")),
			Groups:      toStringList(ctx, stringSliceFromMap(k, "groups"), &resp.Diagnostics),
			CreatedOn:   types.StringValue(createdOn),
		})
	}
	state.IDs = toStringList(ctx, ids, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ---------------------------------------------------------------------------
// dataiku_plugins
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*pluginsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*pluginsDataSource)(nil)
)

// NewPluginsDataSource returns the dataiku_plugins data source.
func NewPluginsDataSource() datasource.DataSource { return &pluginsDataSource{} }

type pluginsDataSource struct {
	client *dataiku.Client
}

type pluginsDataSourceModel struct {
	ID      types.String             `tfsdk:"id"`
	IDs     types.List               `tfsdk:"ids"`
	Plugins []pluginSummaryDataModel `tfsdk:"plugins"`
}

type pluginSummaryDataModel struct {
	ID      types.String `tfsdk:"id"`
	Version types.String `tfsdk:"version"`
	Label   types.String `tfsdk:"label"`
	IsDev   types.Bool   `tfsdk:"is_dev"`
}

func (d *pluginsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plugins"
}

func (d *pluginsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every plugin installed on a Dataiku DSS instance, sorted by id.\n\n" +
			"`ids` is what `terraform import` takes for `dataiku_plugin`. The list is not empty on a " +
			"new instance: DSS ships with plugins of its own, which arrive with DSS and are not " +
			"something to import and manage.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"ids": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Ids of all installed plugins, convenient for `for_each`.",
			},
			"plugins": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per installed plugin.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":      schema.StringAttribute{Computed: true, MarkdownDescription: "Id of the plugin."},
						"version": schema.StringAttribute{Computed: true, MarkdownDescription: "Installed version of the plugin."},
						"label":   schema.StringAttribute{Computed: true, MarkdownDescription: "Display name of the plugin."},
						"is_dev":  schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether this is a development plugin, edited on the instance instead of installed from the store or a repository."},
					},
				},
			},
		},
	}
}

func (d *pluginsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *pluginsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	plugins, err := d.client.ListPlugins(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku plugins", err.Error())
		return
	}
	sort.Slice(plugins, func(i, j int) bool { return stringFromMap(plugins[i], "id") < stringFromMap(plugins[j], "id") })

	state := pluginsDataSourceModel{
		ID:      types.StringValue(d.client.Host()),
		Plugins: make([]pluginSummaryDataModel, 0, len(plugins)),
	}
	ids := make([]string, 0, len(plugins))
	for _, p := range plugins {
		id := stringFromMap(p, "id")
		ids = append(ids, id)
		meta, _ := p["meta"].(map[string]any)
		state.Plugins = append(state.Plugins, pluginSummaryDataModel{
			ID:      types.StringValue(id),
			Version: types.StringValue(stringFromMap(p, "version")),
			Label:   types.StringValue(stringFromMap(meta, "label")),
			IsDev:   types.BoolValue(boolFromMap(p, "isDev")),
		})
	}
	state.IDs = toStringList(ctx, ids, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ---------------------------------------------------------------------------
// dataiku_clusters
// ---------------------------------------------------------------------------

var (
	_ datasource.DataSource              = (*clustersDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*clustersDataSource)(nil)
)

// NewClustersDataSource returns the dataiku_clusters data source.
func NewClustersDataSource() datasource.DataSource { return &clustersDataSource{} }

type clustersDataSource struct {
	client *dataiku.Client
}

type clustersDataSourceModel struct {
	ID       types.String              `tfsdk:"id"`
	IDs      types.List                `tfsdk:"ids"`
	Clusters []clusterSummaryDataModel `tfsdk:"clusters"`
}

type clusterSummaryDataModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Type            types.String `tfsdk:"type"`
	Architecture    types.String `tfsdk:"architecture"`
	State           types.String `tfsdk:"state"`
	Owner           types.String `tfsdk:"owner"`
	UsedInProjects  types.Int64  `tfsdk:"used_in_projects"`
	UsedInScenarios types.Int64  `tfsdk:"used_in_scenarios"`
}

func (d *clustersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_clusters"
}

func (d *clustersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every cluster defined on a Dataiku DSS instance, sorted by id.\n\n" +
			"`ids` is what `terraform import` takes for `dataiku_cluster`. A cluster's id is not always " +
			"its name: DSS derives the id when the cluster is created, and a rename does not change it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: listDataSourceIDDescription},
			"ids": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Ids of all clusters, convenient for `for_each`.",
			},
			"clusters": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "One entry per cluster.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":                schema.StringAttribute{Computed: true, MarkdownDescription: "Id of the cluster."},
						"name":              schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the cluster."},
						"type":              schema.StringAttribute{Computed: true, MarkdownDescription: "`manual`, or the plugin cluster type."},
						"architecture":      schema.StringAttribute{Computed: true, MarkdownDescription: "`KUBERNETES` or `HADOOP`."},
						"state":             schema.StringAttribute{Computed: true, MarkdownDescription: "`RUNNING` once started, `NONE` otherwise."},
						"owner":             schema.StringAttribute{Computed: true, MarkdownDescription: "Login of the cluster's owner."},
						"used_in_projects":  schema.Int64Attribute{Computed: true, MarkdownDescription: "How many projects run on the cluster. A project that inherits the instance default counts when this is the default cluster."},
						"used_in_scenarios": schema.Int64Attribute{Computed: true, MarkdownDescription: "How many scenarios start or stop the cluster."},
					},
				},
			},
		},
	}
}

func (d *clustersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSourceConfigure(req, &resp.Diagnostics)
}

func (d *clustersDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	clusters, err := d.client.ListClusters(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to list Dataiku clusters", err.Error())
		return
	}
	sort.Slice(clusters, func(i, j int) bool { return clusters[i].ID < clusters[j].ID })

	state := clustersDataSourceModel{
		ID:       types.StringValue(d.client.Host()),
		Clusters: make([]clusterSummaryDataModel, 0, len(clusters)),
	}
	ids := make([]string, 0, len(clusters))
	for _, c := range clusters {
		ids = append(ids, c.ID)
		state.Clusters = append(state.Clusters, clusterSummaryDataModel{
			ID:              types.StringValue(c.ID),
			Name:            types.StringValue(c.Name),
			Type:            types.StringValue(c.Type),
			Architecture:    types.StringValue(c.Architecture),
			State:           types.StringValue(c.State),
			Owner:           types.StringValue(c.Owner),
			UsedInProjects:  types.Int64Value(int64(c.UsedInProjects)),
			UsedInScenarios: types.Int64Value(int64(c.UsedInScenarios)),
		})
	}
	state.IDs = toStringList(ctx, ids, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
