package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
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
	_ resource.Resource                   = (*pluginSettingsResource)(nil)
	_ resource.ResourceWithConfigure      = (*pluginSettingsResource)(nil)
	_ resource.ResourceWithImportState    = (*pluginSettingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pluginSettingsResource)(nil)
)

// NewPluginSettingsResource returns dataiku_plugin_settings.
func NewPluginSettingsResource() resource.Resource { return &pluginSettingsResource{} }

// pluginSettingsResource manages named parameters of a plugin's own
// configuration, the values the plugin takes once for the whole instance.
// Presets are a separate resource: they are separate objects in DSS.
type pluginSettingsResource struct {
	client *dataiku.Client
}

type pluginSettingsResourceModel struct {
	ID         types.String         `tfsdk:"id"`
	PluginID   types.String         `tfsdk:"plugin_id"`
	ConfigJSON jsontypes.Normalized `tfsdk:"config_json"`
}

const (
	pluginSettingsPrivateKey  = "plugin_settings"
	pluginSettingsImportedKey = "imported"
)

func (r *pluginSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plugin_settings"
}

func (r *pluginSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The instance-wide parameters of a Dataiku DSS plugin: what **Plugins > Installed " +
			"> (plugin) > Settings** shows above the presets.\n\n" +
			"Only the parameters named in `config_json` are managed. Every other parameter keeps the " +
			"value the instance has, and the plugin's presets are not touched: those are " +
			"`dataiku_plugin_preset`.\n\n" +
			"Destroying this resource puts the parameters it managed back as they were when Terraform " +
			"first wrote them. A resource that was imported has no record of that and leaves them.\n\n" +
			"Password parameters are not managed. DSS encrypts one and never returns it, and the " +
			"provider refuses a parameter that comes back encrypted instead of reporting it as " +
			"changed after every apply.\n\n" +
			"DSS stores whatever it is given here: it does not check a parameter's name or type " +
			"against what the plugin declares, so a misspelled name is stored and ignored by the plugin.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The plugin identifier. Same value as `plugin_id`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"plugin_id": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Identifier of the plugin, as `dataiku_plugin` reports it. The plugin has " +
					"to be installed. Changing this forces a new resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"config_json": schema.StringAttribute{
				Required:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The parameters to manage, as a JSON object keyed by parameter name. Use " +
					"`jsonencode()` to build it. A parameter removed from here later is left at its last " +
					"value rather than reset.",
			},
		},
	}
}

func (r *pluginSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

func (r *pluginSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config pluginSettingsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings := decodeSettingsObject(config.ConfigJSON, "config_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() || settings == nil {
		return
	}
	if len(settings) == 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("config_json"),
			"No parameters to manage",
			"`config_json` is an empty object, so this resource would manage nothing. Name at least one parameter.",
		)
	}
	if nulls := nullFields(settings); len(nulls) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("config_json"),
			"Null in config_json",
			fmt.Sprintf("These parameters are null: %s. Set the value you want, or leave the parameter "+
				"out to stop managing it.", strings.Join(nulls, ", ")),
		)
	}
}

func pluginConfigOf(settings map[string]any) map[string]any {
	config, _ := settings["config"].(map[string]any)
	if config == nil {
		config = map[string]any{}
		settings["config"] = config
	}
	return config
}

// apply writes the configured parameters over the plugin's configuration and
// reads the result back. It returns the configuration as it was before.
func (r *pluginSettingsResource) apply(ctx context.Context, pluginID string, wanted map[string]any, diags *diag.Diagnostics) map[string]any {
	var before map[string]any
	err := r.client.UpdatePluginSettings(ctx, pluginID, func(settings map[string]any) error {
		config := pluginConfigOf(settings)
		before = copyDocument(config)
		mergeDocument(config, copyDocument(wanted))
		return nil
	})
	if err != nil {
		detail := fmt.Sprintf("Writing the settings of plugin %q failed: %s", pluginID, err)
		if dataiku.IsNotFound(err) {
			detail = fmt.Sprintf("Plugin %q is not installed on this instance. Install it first, with "+
				"`dataiku_plugin` for instance, and refer to its `plugin_id` here so that Terraform "+
				"orders the two.", pluginID)
		}
		diags.AddError("Unable to write Dataiku plugin settings", detail)
		return nil
	}

	settings, err := r.client.GetPluginSettings(ctx, pluginID)
	if err != nil {
		diags.AddError(
			"Unable to read back Dataiku plugin settings",
			fmt.Sprintf("The write succeeded but reading the settings of plugin %q back failed: %s", pluginID, err),
		)
		return nil
	}
	stored := pluginConfigOf(settings)

	var encrypted []string
	for _, key := range sortedKeys(wanted) {
		if text, isText := stored[key].(string); isText && strings.HasPrefix(text, dssEncryptedPrefix) {
			encrypted = append(encrypted, key)
		}
	}
	problems := documentDifferencesDeep(wanted, stored, "")
	if len(encrypted) == 0 && len(problems) == 0 {
		return before
	}

	summary := "Dataiku did not apply every plugin setting"
	detail := fmt.Sprintf("DSS answered success but did not store these parameters of plugin %q as sent:\n\n  %s\n\n",
		pluginID, strings.Join(problems, "\n  "))
	if len(encrypted) > 0 {
		summary = "Password parameter in config_json"
		detail = fmt.Sprintf("These parameters of plugin %q are passwords: %s.\n\n"+
			"DSS encrypts a password and never returns it, so it would be reported as changed after "+
			"every apply. This resource does not manage password parameters; set them in the DSS "+
			"interface.\n\n", pluginID, strings.Join(encrypted, ", "))
	}
	if restoreErr := r.restore(ctx, pluginID, pluginPriorOf(before, wanted)); restoreErr != nil {
		detail += fmt.Sprintf("Putting the previous values back also failed: %s", restoreErr)
	} else {
		detail += "The previous values have been put back."
	}
	diags.AddError(summary, detail)
	return nil
}

// pluginPriorOf records what a plugin's configuration held in each parameter
// a write names.
func pluginPriorOf(before, wanted map[string]any) []generalSettingsPrior {
	out := make([]generalSettingsPrior, 0, len(wanted))
	for _, key := range sortedKeys(wanted) {
		value, had := before[key]
		out = append(out, generalSettingsPrior{Path: []string{key}, Had: had, Value: copyValue(value)})
	}
	return out
}

func (r *pluginSettingsResource) restore(ctx context.Context, pluginID string, prior []generalSettingsPrior) error {
	return r.client.UpdatePluginSettings(ctx, pluginID, func(settings map[string]any) error {
		config := pluginConfigOf(settings)
		for _, field := range prior {
			if !field.Had {
				deletePath(config, field.Path)
				continue
			}
			setPath(config, field.Path, copyValue(field.Value))
		}
		return nil
	})
}

// record adds to what a destroy needs. A parameter recorded earlier keeps its
// record, so that what is restored is what was there before Terraform.
func pluginSettingsRecord(previous []byte, before, wanted map[string]any) ([]byte, error) {
	private := generalSettingsPrivate{}
	if previous != nil {
		if err := json.Unmarshal(previous, &private); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	for _, field := range private.Prior {
		seen[strings.Join(field.Path, "\x00")] = true
	}
	for _, field := range pluginPriorOf(before, wanted) {
		if key := strings.Join(field.Path, "\x00"); !seen[key] {
			seen[key] = true
			private.Prior = append(private.Prior, field)
		}
	}
	return json.Marshal(private)
}

func (r *pluginSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan pluginSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	wanted := decodeSettingsObject(plan.ConfigJSON, "config_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	before := r.apply(ctx, plan.PluginID.ValueString(), wanted, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	private, err := pluginSettingsRecord(nil, before, wanted)
	if err != nil {
		resp.Diagnostics.AddError("Unable to record the previous plugin settings", err.Error())
		return
	}
	plan.ID = plan.PluginID
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginSettingsPrivateKey, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pluginSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state pluginSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pluginID := state.PluginID.ValueString()
	settings, err := r.client.GetPluginSettings(ctx, pluginID)
	if err != nil {
		if dataiku.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Unable to read Dataiku plugin settings",
			fmt.Sprintf("Reading the settings of plugin %q failed: %s", pluginID, err),
		)
		return
	}
	config := pluginConfigOf(settings)
	state.ID = types.StringValue(pluginID)

	imported, diags := req.Private.GetKey(ctx, pluginSettingsImportedKey)
	resp.Diagnostics.Append(diags...)
	switch {
	case string(imported) == "true":
		adopted := map[string]any{}
		for key, value := range config {
			if text, isText := value.(string); isText && strings.HasPrefix(text, dssEncryptedPrefix) {
				continue
			}
			adopted[key] = value
		}
		state.ConfigJSON = encodeSettingsObject(adopted, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginSettingsImportedKey, []byte("false"))...)
	case !state.ConfigJSON.IsNull():
		shape := decodeSettingsObject(state.ConfigJSON, "config_json", &resp.Diagnostics)
		state.ConfigJSON = encodeSettingsObject(projectDocumentDeep(config, shape), &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *pluginSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan pluginSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	wanted := decodeSettingsObject(plan.ConfigJSON, "config_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	before := r.apply(ctx, plan.PluginID.ValueString(), wanted, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// An imported resource has no record to add to, and gets none here.
	previous, diags := req.Private.GetKey(ctx, pluginSettingsPrivateKey)
	resp.Diagnostics.Append(diags...)
	if previous != nil {
		private, err := pluginSettingsRecord(previous, before, wanted)
		if err != nil {
			resp.Diagnostics.AddError("Unable to record the managed plugin settings", err.Error())
			return
		}
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginSettingsPrivateKey, private)...)
	}
	plan.ID = plan.PluginID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pluginSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pluginSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	encoded, diags := req.Private.GetKey(ctx, pluginSettingsPrivateKey)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if encoded == nil {
		resp.Diagnostics.AddWarning(
			"Left the plugin settings as they are",
			"This resource was imported rather than created, so the provider never recorded what "+
				"these parameters held beforehand and cannot restore them. They are unchanged on the instance.",
		)
		return
	}
	var private generalSettingsPrivate
	if err := json.Unmarshal(encoded, &private); err != nil {
		resp.Diagnostics.AddError("Unable to read the recorded previous plugin settings", err.Error())
		return
	}
	// A plugin that has been uninstalled took its settings with it.
	err := r.restore(ctx, state.PluginID.ValueString(), private.Prior)
	if err != nil && !dataiku.IsNotFound(err) {
		resp.Diagnostics.AddError(
			"Unable to restore Dataiku plugin settings",
			fmt.Sprintf("Putting the settings of plugin %q back as they were failed: %s", state.PluginID.ValueString(), err),
		)
	}
}

// ImportState adopts the parameters a plugin holds. The id is the plugin
// identifier.
func (r *pluginSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("plugin_id"), req.ID)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, pluginSettingsImportedKey, []byte("true"))...)
}
