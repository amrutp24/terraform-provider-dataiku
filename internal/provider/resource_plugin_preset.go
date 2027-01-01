package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

var (
	_ resource.Resource                     = (*pluginPresetResource)(nil)
	_ resource.ResourceWithConfigure        = (*pluginPresetResource)(nil)
	_ resource.ResourceWithImportState      = (*pluginPresetResource)(nil)
	_ resource.ResourceWithValidateConfig   = (*pluginPresetResource)(nil)
	_ resource.ResourceWithConfigValidators = (*pluginPresetResource)(nil)
)

// NewPluginPresetResource returns dataiku_plugin_preset.
func NewPluginPresetResource() resource.Resource { return &pluginPresetResource{} }

// pluginPresetResource manages one preset of one of a plugin's parameter
// sets: the named bundle of values, a cloud connection for instance, that
// the plugin's components are pointed at.
//
// Presets live in the plugin's settings document with the plugin's own
// configuration and every other preset, so each change is a read-modify-write
// of that document which touches one entry of one list.
type pluginPresetResource struct {
	client *dataiku.Client
}

type pluginPresetResourceModel struct {
	ID              types.String         `tfsdk:"id"`
	PluginID        types.String         `tfsdk:"plugin_id"`
	ParameterSet    types.String         `tfsdk:"parameter_set"`
	Name            types.String         `tfsdk:"name"`
	Description     types.String         `tfsdk:"description"`
	ConfigJSON      jsontypes.Normalized `tfsdk:"config_json"`
	SecretJSON      jsontypes.Normalized `tfsdk:"secret_config_json"`
	SecretJSONWO    jsontypes.Normalized `tfsdk:"secret_config_json_wo"`
	SecretWOVersion types.String         `tfsdk:"secret_config_json_wo_version"`
	UsableByAll     types.Bool           `tfsdk:"usable_by_all"`
	UsableByGroups  types.Set            `tfsdk:"usable_by_groups"`
}

// pluginPresetPrivate is what the resource remembers between applies.
type pluginPresetPrivate struct {
	// SecretKeys are the parameters last sent as secrets. They are not in
	// state when the write-only argument is used, and are needed to remove a
	// secret the configuration has stopped naming.
	SecretKeys []string `json:"secret_keys"`
}

const (
	pluginPresetPrivateKey  = "plugin_preset"
	pluginPresetImportedKey = "imported"
	// dssEncryptedPrefix starts every value DSS stores encrypted.
	dssEncryptedPrefix = "e:AES:"
)

func (r *pluginPresetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plugin_preset"
}

func (r *pluginPresetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A preset of a Dataiku DSS plugin: a named set of values for one of the plugin's " +
			"parameter sets, such as the cloud connection a cluster plugin uses or the credentials of " +
			"a connector. Presets are what **Plugins > Installed > (plugin) > Settings** lists under " +
			"each parameter set.\n\n" +
			"Together with `dataiku_plugin` this lets a new instance get its plugins installed and " +
			"configured in one apply.\n\n" +
			"Only this preset is written. The plugin's other presets and its own settings are left " +
			"alone.\n\n" +
			"DSS is lenient here in ways that hide mistakes: a parameter the parameter set does not " +
			"declare is dropped with a success answer, and a preset naming a parameter set the plugin " +
			"does not have makes DSS answer success and ignore the whole write. The provider checks " +
			"both against what the plugin declares before writing, and reads the preset back " +
			"afterwards.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<plugin_id>/<parameter_set>/<name>`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"plugin_id": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Identifier of the plugin, as `dataiku_plugin` reports it. The plugin has " +
					"to be installed. Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"parameter_set": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Name of the parameter set the preset belongs to, such as " +
					"`connection-info`. An unknown name fails the apply with the names the plugin has. " +
					"Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Name of the preset, unique within its parameter set. It is what other " +
					"settings refer to the preset by. Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Free text shown next to the preset.",
			},
			"config_json": schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The preset's parameters, as a JSON object keyed by parameter name. Use " +
					"`jsonencode()` to build it. Only the parameters named here are managed, and one " +
					"removed from here later is removed from the preset.\n\n" +
					"A parameter the parameter set does not declare fails the apply. DSS does not check " +
					"the type of a value: a string where the plugin expects a list is stored as it is.\n\n" +
					"Password parameters are refused here and go in `secret_config_json_wo` or " +
					"`secret_config_json`.",
			},
			"secret_config_json": schema.StringAttribute{
				Optional:   true,
				Sensitive:  true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The preset's password parameters, as a JSON object keyed by parameter " +
					"name.\n\n" +
					"DSS encrypts these and never returns them, so they are not refreshed and a secret " +
					"changed in the DSS interface is not reported as drift.\n\n" +
					"**This value is stored in Terraform state.** Prefer `secret_config_json_wo`, which is not.",
			},
			"secret_config_json_wo": schema.StringAttribute{
				Optional:   true,
				Sensitive:  true,
				WriteOnly:  true,
				CustomType: jsontypes.NormalizedType{},
				MarkdownDescription: "The same as `secret_config_json`, but never written to plan or state.\n\n" +
					"Nothing is retained, so the provider cannot tell the secrets changed. Bump " +
					"`secret_config_json_wo_version` to make it send them again.\n\n" +
					"Requires Terraform 1.11 or later. Conflicts with `secret_config_json`.",
			},
			"secret_config_json_wo_version": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "An arbitrary marker whose change tells the provider to send " +
					"`secret_config_json_wo` again. Required alongside it.",
			},
			"usable_by_all": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether every user may use the preset. Defaults to `false`, as DSS does.",
			},
			"usable_by_groups": schema.SetAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Groups whose members may use the preset when `usable_by_all` is `false`.",
			},
		},
	}
}

func (r *pluginPresetResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(
			path.MatchRoot("secret_config_json"),
			path.MatchRoot("secret_config_json_wo"),
		),
		resourcevalidator.RequiredTogether(
			path.MatchRoot("secret_config_json_wo"),
			path.MatchRoot("secret_config_json_wo_version"),
		),
		resourcevalidator.PreferWriteOnlyAttribute(
			path.MatchRoot("secret_config_json"),
			path.MatchRoot("secret_config_json_wo"),
		),
	}
}

func (r *pluginPresetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// ValidateConfig catches what can be caught without the instance: arguments
// that are not objects, and one parameter given both as a setting and as a
// secret.
func (r *pluginPresetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config pluginPresetResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings := decodeSettingsObject(config.ConfigJSON, "config_json", &resp.Diagnostics)
	for _, attribute := range []string{"secret_config_json", "secret_config_json_wo"} {
		value := config.SecretJSON
		if attribute == "secret_config_json_wo" {
			value = config.SecretJSONWO
		}
		secrets := decodeSettingsObject(value, attribute, &resp.Diagnostics)
		var both []string
		for _, key := range sortedKeys(secrets) {
			if _, also := settings[key]; also {
				both = append(both, key)
			}
		}
		if len(both) > 0 {
			resp.Diagnostics.AddAttributeError(
				path.Root("config_json"),
				"Parameter set twice",
				fmt.Sprintf("These parameters are in both `config_json` and `%s`: %s. Keep each in one.",
					attribute, strings.Join(both, ", ")),
			)
		}
	}
}

func pluginPresetID(pluginID, parameterSet, name string) string {
	return pluginID + "/" + parameterSet + "/" + name
}

// pluginParameterSet is what a plugin's settings say about one of its
// parameter sets.
type pluginParameterSet struct {
	// kind is the type string presets of this parameter set carry.
	kind string
	// params maps each declared parameter to its type. It is nil when the
	// instance did not describe the parameter set.
	params map[string]string
}

// findPluginParameterSet looks a parameter set up by name in a plugin's
// settings. When there is none by that name it returns the names there are.
func findPluginParameterSet(settings map[string]any, name string) (*pluginParameterSet, []string) {
	var found *pluginParameterSet
	var names []string
	for _, item := range asAnyList(settings["parameterSets"]) {
		set, _ := item.(map[string]any)
		setName, _ := set["name"].(string)
		names = append(names, setName)
		if setName == name {
			kind, _ := set["type"].(string)
			found = &pluginParameterSet{kind: kind}
		}
	}
	if found == nil {
		sort.Strings(names)
		return nil, names
	}
	for _, item := range asAnyList(settings["accessibleParameterSetDescs"]) {
		described, _ := item.(map[string]any)
		if kind, _ := described["elementType"].(string); kind != found.kind {
			continue
		}
		desc, _ := described["desc"].(map[string]any)
		found.params = map[string]string{}
		for _, param := range asAnyList(desc["params"]) {
			declared, _ := param.(map[string]any)
			paramName, _ := declared["name"].(string)
			paramType, _ := declared["type"].(string)
			found.params[paramName] = paramType
		}
	}
	return found, nil
}

// findPluginPreset returns one preset of a plugin's settings, and where it is.
func findPluginPreset(settings map[string]any, kind, name string) (map[string]any, int) {
	for i, item := range asAnyList(settings["presets"]) {
		preset, _ := item.(map[string]any)
		presetKind, _ := preset["type"].(string)
		presetName, _ := preset["name"].(string)
		if presetKind == kind && presetName == name {
			return preset, i
		}
	}
	return nil, -1
}

// pluginPresetWrite is one planned write of a preset.
type pluginPresetWrite struct {
	plan *pluginPresetResourceModel
	// settings and secrets are the parameters to write. secrets is nil when
	// none are being sent this time.
	settings, secrets map[string]any
	// dropped are parameters the previous configuration managed and this one
	// does not, which are removed from the preset.
	dropped []string
	// creating fails the write when the preset is already there.
	creating bool
}

// write puts the preset into the plugin's settings and reads it back. When
// DSS did not store it as sent, the entry is put back as it was.
func (r *pluginPresetResource) write(ctx context.Context, w pluginPresetWrite, diags *diag.Diagnostics) {
	pluginID := w.plan.PluginID.ValueString()
	setName := w.plan.ParameterSet.ValueString()
	name := w.plan.Name.ValueString()

	var groups []string
	if !w.plan.UsableByGroups.IsNull() && !w.plan.UsableByGroups.IsUnknown() {
		diags.Append(w.plan.UsableByGroups.ElementsAs(ctx, &groups, false)...)
		if diags.HasError() {
			return
		}
		sort.Strings(groups)
	}

	var kind string
	var previous map[string]any
	refused := false
	err := r.client.UpdatePluginSettings(ctx, pluginID, func(settings map[string]any) error {
		set, names := findPluginParameterSet(settings, setName)
		if set == nil {
			refused = true
			diags.AddAttributeError(
				path.Root("parameter_set"),
				"Unknown parameter set",
				fmt.Sprintf("Plugin %q has no parameter set named %q. It has: %s.\n\n"+
					"DSS would have answered success to this and stored nothing.",
					pluginID, setName, orNone(names)),
			)
			return errPluginPresetRefused
		}
		kind = set.kind

		// Checked against what the plugin declares, because DSS drops an
		// undeclared parameter and encrypts a password, both in silence.
		if set.params != nil {
			var undeclared, passwords []string
			for _, key := range sortedKeys(w.settings) {
				switch paramType, declared := set.params[key]; {
				case !declared:
					undeclared = append(undeclared, key)
				case paramType == "PASSWORD":
					passwords = append(passwords, key)
				}
			}
			for _, key := range sortedKeys(w.secrets) {
				if _, declared := set.params[key]; !declared {
					undeclared = append(undeclared, key)
				}
			}
			if len(undeclared) > 0 {
				refused = true
				diags.AddAttributeError(
					path.Root("config_json"),
					"Unknown parameter",
					fmt.Sprintf("Parameter set %q of plugin %q does not declare: %s. It declares: %s.\n\n"+
						"DSS would have dropped these and answered success.",
						setName, pluginID, strings.Join(undeclared, ", "), orNone(sortedStringKeys(set.params))),
				)
			}
			if len(passwords) > 0 {
				refused = true
				diags.AddAttributeError(
					path.Root("config_json"),
					"Password in config_json",
					fmt.Sprintf("These parameters are passwords: %s.\n\n"+
						"DSS encrypts a password and never returns it, so one in `config_json` would be "+
						"reported as changed after every apply. Move them to `secret_config_json_wo`, or "+
						"to `secret_config_json`.", strings.Join(passwords, ", ")),
				)
			}
			if refused {
				return errPluginPresetRefused
			}
		}

		existing, at := findPluginPreset(settings, kind, name)
		if existing != nil && w.creating {
			refused = true
			diags.AddError(
				"Preset already exists",
				fmt.Sprintf("Plugin %q already has a preset named %q in parameter set %q. Import it with:\n\n"+
					"  terraform import <address> %s", pluginID, name, setName, pluginPresetID(pluginID, setName, name)),
			)
			return errPluginPresetRefused
		}

		entry := map[string]any{}
		if existing != nil {
			previous, _ = copyValue(existing).(map[string]any)
			entry, _ = copyValue(existing).(map[string]any)
		}
		entry["type"] = kind
		entry["name"] = name
		if w.plan.Description.IsNull() {
			delete(entry, "description")
		} else {
			entry["description"] = w.plan.Description.ValueString()
		}
		entry["defaultPermission"] = map[string]any{"use": w.plan.UsableByAll.ValueBool()}
		permissions := []any{}
		for _, group := range groups {
			permissions = append(permissions, map[string]any{"group": group, "use": true})
		}
		entry["permissions"] = permissions

		config, _ := entry["config"].(map[string]any)
		if config == nil {
			config = map[string]any{}
		}
		for _, key := range w.dropped {
			delete(config, key)
		}
		mergeDocument(config, copyDocument(w.settings))
		mergeDocument(config, copyDocument(w.secrets))
		entry["config"] = config

		presets := asAnyList(settings["presets"])
		if at >= 0 {
			presets[at] = entry
		} else {
			presets = append(presets, entry)
		}
		settings["presets"] = presets
		return nil
	})
	if refused {
		return
	}
	if err != nil {
		diags.AddError(
			"Unable to write the Dataiku plugin preset",
			fmt.Sprintf("Writing preset %q of plugin %q failed: %s", name, pluginID, err),
		)
		return
	}

	settings, err := r.client.GetPluginSettings(ctx, pluginID)
	if err != nil {
		diags.AddError(
			"Unable to read back the Dataiku plugin preset",
			fmt.Sprintf("The write succeeded but reading the settings of plugin %q back failed: %s", pluginID, err),
		)
		return
	}
	stored, _ := findPluginPreset(settings, kind, name)
	var problems []string
	if stored == nil {
		problems = append(problems, "the preset itself (not there after the write)")
	} else {
		config, _ := stored["config"].(map[string]any)
		if config == nil {
			config = map[string]any{}
		}
		problems = append(problems, documentDifferencesDeep(w.settings, config, "")...)
		for _, key := range sortedKeys(w.secrets) {
			if kept, _ := config[key].(string); kept == "" {
				problems = append(problems, key+" (dropped)")
			}
		}
	}
	if len(problems) > 0 {
		detail := fmt.Sprintf("DSS answered success but did not store these as sent:\n\n  %s\n\n"+
			"DSS drops a parameter the parameter set does not declare instead of rejecting it.\n\n",
			strings.Join(problems, "\n  "))
		if restoreErr := r.putBack(ctx, pluginID, kind, name, previous); restoreErr != nil {
			detail += fmt.Sprintf("Putting the preset back as it was also failed: %s", restoreErr)
		} else {
			detail += "The preset has been put back as it was."
		}
		diags.AddError("Dataiku did not apply the preset", detail)
		return
	}

	w.plan.ID = types.StringValue(pluginPresetID(pluginID, setName, name))
}

// errPluginPresetRefused stops a write the provider itself turned down. The
// reason is already in the diagnostics.
var errPluginPresetRefused = fmt.Errorf("refused before writing")

// putBack replaces a preset with an earlier version of itself, or removes it
// when there was none.
func (r *pluginPresetResource) putBack(ctx context.Context, pluginID, kind, name string, previous map[string]any) error {
	return r.client.UpdatePluginSettings(ctx, pluginID, func(settings map[string]any) error {
		kept := []any{}
		for _, item := range asAnyList(settings["presets"]) {
			preset, _ := item.(map[string]any)
			presetKind, _ := preset["type"].(string)
			presetName, _ := preset["name"].(string)
			if presetKind == kind && presetName == name {
				if previous != nil {
					kept = append(kept, previous)
				}
				continue
			}
			kept = append(kept, item)
		}
		settings["presets"] = kept
		return nil
	})
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func sortedStringKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// presetSecretsToSend returns the secrets a write should carry, or nil for
// none, and whether that is because a write-only value is being held back.
//
// The write-only argument is absent from the plan by design, so it is read
// from configuration, and it is sent only when the resource is created or
// its version marker changes: nothing is retained to compare it against.
func presetSecretsToSend(ctx context.Context, req interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, plan pluginPresetResourceModel, state *pluginPresetResourceModel, diags *diag.Diagnostics) (map[string]any, bool) {
	var writeOnly jsontypes.Normalized
	diags.Append(req.GetAttribute(ctx, path.Root("secret_config_json_wo"), &writeOnly)...)
	if diags.HasError() {
		return nil, false
	}
	if !writeOnly.IsNull() && !writeOnly.IsUnknown() {
		if state != nil && plan.SecretWOVersion.Equal(state.SecretWOVersion) {
			return nil, true
		}
		return decodeSettingsObject(writeOnly, "secret_config_json_wo", diags), false
	}
	return decodeSettingsObject(plan.SecretJSON, "secret_config_json", diags), false
}

func (r *pluginPresetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan pluginPresetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	secrets, _ := presetSecretsToSend(ctx, req.Config, plan, nil, &resp.Diagnostics)
	settings := decodeSettingsObject(plan.ConfigJSON, "config_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	r.write(ctx, pluginPresetWrite{plan: &plan, settings: settings, secrets: secrets, creating: true}, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	private, _ := json.Marshal(pluginPresetPrivate{SecretKeys: sortedKeys(secrets)})
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginPresetPrivateKey, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pluginPresetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state pluginPresetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pluginID := state.PluginID.ValueString()
	setName := state.ParameterSet.ValueString()
	name := state.Name.ValueString()

	settings, err := r.client.GetPluginSettings(ctx, pluginID)
	if err != nil {
		if dataiku.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Unable to read the Dataiku plugin preset",
			fmt.Sprintf("Reading the settings of plugin %q failed: %s", pluginID, err),
		)
		return
	}
	set, _ := findPluginParameterSet(settings, setName)
	if set == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	preset, _ := findPluginPreset(settings, set.kind, name)
	if preset == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(pluginPresetID(pluginID, setName, name))
	if description, _ := preset["description"].(string); description != "" || !state.Description.IsNull() {
		state.Description = types.StringValue(description)
	}
	defaultPermission, _ := preset["defaultPermission"].(map[string]any)
	state.UsableByAll = types.BoolValue(boolFromMap(defaultPermission, "use"))

	groups := []string{}
	for _, item := range asAnyList(preset["permissions"]) {
		permission, _ := item.(map[string]any)
		if group, _ := permission["group"].(string); group != "" && boolFromMap(permission, "use") {
			groups = append(groups, group)
		}
	}
	if len(groups) > 0 || !state.UsableByGroups.IsNull() {
		set, diags := types.SetValueFrom(ctx, types.StringType, groups)
		resp.Diagnostics.Append(diags...)
		state.UsableByGroups = set
	}

	config, _ := preset["config"].(map[string]any)
	if config == nil {
		config = map[string]any{}
	}
	imported, diags := req.Private.GetKey(ctx, pluginPresetImportedKey)
	resp.Diagnostics.Append(diags...)
	switch {
	case string(imported) == "true":
		// Everything the preset holds except its secrets, which are the
		// declared passwords and anything DSS stored encrypted.
		adopted := map[string]any{}
		for key, value := range config {
			if set.params[key] == "PASSWORD" {
				continue
			}
			if text, isText := value.(string); isText && strings.HasPrefix(text, dssEncryptedPrefix) {
				continue
			}
			adopted[key] = value
		}
		if len(adopted) > 0 {
			state.ConfigJSON = encodeSettingsObject(adopted, &resp.Diagnostics)
		}
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginPresetImportedKey, []byte("false"))...)
	case !state.ConfigJSON.IsNull():
		shape := decodeSettingsObject(state.ConfigJSON, "config_json", &resp.Diagnostics)
		state.ConfigJSON = encodeSettingsObject(projectDocumentDeep(config, shape), &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *pluginPresetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state pluginPresetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	secrets, heldBack := presetSecretsToSend(ctx, req.Config, plan, &state, &resp.Diagnostics)
	settings := decodeSettingsObject(plan.ConfigJSON, "config_json", &resp.Diagnostics)
	before := decodeSettingsObject(state.ConfigJSON, "config_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var private pluginPresetPrivate
	encoded, diags := req.Private.GetKey(ctx, pluginPresetPrivateKey)
	resp.Diagnostics.Append(diags...)
	if encoded != nil {
		if err := json.Unmarshal(encoded, &private); err != nil {
			resp.Diagnostics.AddError("Unable to read what the preset last held", err.Error())
			return
		}
	}

	// What the configuration has stopped naming is removed. Secrets that are
	// being held back are still named; they are only not being sent again.
	var dropped []string
	for _, key := range sortedKeys(before) {
		if _, still := settings[key]; !still {
			if _, nowSecret := secrets[key]; !nowSecret {
				dropped = append(dropped, key)
			}
		}
	}
	secretKeys := private.SecretKeys
	if !heldBack {
		for _, key := range private.SecretKeys {
			_, still := secrets[key]
			_, nowSetting := settings[key]
			if !still && !nowSetting {
				dropped = append(dropped, key)
			}
		}
		secretKeys = sortedKeys(secrets)
	}

	r.write(ctx, pluginPresetWrite{plan: &plan, settings: settings, secrets: secrets, dropped: dropped}, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, _ := json.Marshal(pluginPresetPrivate{SecretKeys: secretKeys})
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginPresetPrivateKey, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pluginPresetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pluginPresetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pluginID := state.PluginID.ValueString()
	name := state.Name.ValueString()

	err := r.client.UpdatePluginSettings(ctx, pluginID, func(settings map[string]any) error {
		set, _ := findPluginParameterSet(settings, state.ParameterSet.ValueString())
		if set == nil {
			return nil
		}
		kept := []any{}
		for _, item := range asAnyList(settings["presets"]) {
			preset, _ := item.(map[string]any)
			presetKind, _ := preset["type"].(string)
			presetName, _ := preset["name"].(string)
			if presetKind == set.kind && presetName == name {
				continue
			}
			kept = append(kept, item)
		}
		settings["presets"] = kept
		return nil
	})
	// A plugin that has been uninstalled took its presets with it.
	if err != nil && !dataiku.IsNotFound(err) {
		resp.Diagnostics.AddError(
			"Unable to delete the Dataiku plugin preset",
			fmt.Sprintf("Removing preset %q of plugin %q failed: %s", name, pluginID, err),
		)
	}
}

// ImportState takes "<plugin_id>/<parameter_set>/<name>". A preset name may
// hold a slash, so only the first two are separators.
func (r *pluginPresetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError(
			"Invalid import id",
			fmt.Sprintf("Expected <plugin_id>/<parameter_set>/<name>, got %q.", req.ID),
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("plugin_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("parameter_set"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), parts[2])...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginPresetImportedKey, []byte("true"))...)
}
