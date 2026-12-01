package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

var (
	_ resource.Resource                     = (*pluginResource)(nil)
	_ resource.ResourceWithConfigure        = (*pluginResource)(nil)
	_ resource.ResourceWithImportState      = (*pluginResource)(nil)
	_ resource.ResourceWithConfigValidators = (*pluginResource)(nil)
)

// NewPluginResource returns the dataiku_plugin resource.
func NewPluginResource() resource.Resource { return &pluginResource{} }

type pluginResource struct {
	client *dataiku.Client
}

type pluginResourceModel struct {
	ID                types.String `tfsdk:"id"`
	PluginID          types.String `tfsdk:"plugin_id"`
	GitRepositoryURL  types.String `tfsdk:"git_repository_url"`
	GitCheckout       types.String `tfsdk:"git_checkout"`
	GitSubpath        types.String `tfsdk:"git_subpath"`
	UpdateTrigger     types.String `tfsdk:"update_trigger"`
	PythonInterpreter types.String `tfsdk:"python_interpreter"`
	ForceDelete       types.Bool   `tfsdk:"force_delete"`
	Version           types.String `tfsdk:"version"`
	CodeEnvName       types.String `tfsdk:"code_env_name"`
}

func (r *pluginResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plugin"
}

func (r *pluginResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A plugin installed on a Dataiku DSS instance, from the Dataiku plugin store or from a git " +
			"repository. Requires an API key with admin rights, and an instance that can reach the store or " +
			"the repository.\n\n" +
			"With no `git_repository_url` the plugin comes from the store, at whatever version the store " +
			"has when it is installed. With one, it comes from that repository at `git_checkout`, which is " +
			"how to pin a version.\n\n" +
			"Most plugins need a code environment before their components run. Set `python_interpreter` " +
			"and the provider builds the environment the plugin declares and selects it.\n\n" +
			"This resource does not manage a plugin's settings, parameter sets or presets.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The plugin id. Same value as `plugin_id`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"plugin_id": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Identifier of the plugin, for example `googlesheets`. For a store plugin " +
					"it is the last part of the plugin's store URL. For a git plugin it must be the `id` in " +
					"the repository's `plugin.json`, because that is what DSS installs it as. Changing this " +
					"forces a new plugin.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"git_repository_url": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "URL of a git repository to install the plugin from instead of the " +
					"store. The instance must be able to reach it. Changing this, or adding or removing it, " +
					"forces a new plugin.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"git_checkout": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Branch, tag or commit to install. Required with `git_repository_url`. " +
					"Changing it updates the plugin in place, to an older version as readily as a newer " +
					"one, and rebuilds its code environment if it has one.",
			},
			"git_subpath": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Directory inside the repository that holds `plugin.json`, when it is " +
					"not at the root. Changing this forces a new plugin.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"update_trigger": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "For a store plugin. The store has no versions to pin: an install " +
					"takes what is current and then stays there. Change this value, to anything, and the " +
					"next apply updates the plugin to the store's current version and rebuilds its code " +
					"environment if it has one. A date works well.",
			},
			"python_interpreter": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Python interpreter to build the plugin's code environment with, for " +
					"example `PYTHON312`. It has to be one the DSS host has installed. Leave it unset and " +
					"no code environment is built.\n\n" +
					"Adding this to a plugin that has no code environment builds one in place. Changing or " +
					"removing it afterwards forces a new plugin, which is how the environment gets rebuilt " +
					"on another interpreter.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(
						func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = !req.StateValue.IsNull()
						},
						"Changing or removing the interpreter of an existing code environment forces a new plugin.",
						"Changing or removing the interpreter of an existing code environment forces a new plugin.",
					),
				},
			},
			"force_delete": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Delete the plugin even while something on the instance still uses " +
					"it. Defaults to `false`, in which case DSS refuses and the destroy fails.",
			},
			"version": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The version installed, as the plugin reports it.",
			},
			"code_env_name": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Name of the code environment the plugin uses. Null when it has none. " +
					"DSS deletes this environment along with the plugin.",
			},
		},
	}
}

func (r *pluginResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.RequiredTogether(path.MatchRoot("git_repository_url"), path.MatchRoot("git_checkout")),
		resourcevalidator.Conflicting(path.MatchRoot("git_repository_url"), path.MatchRoot("update_trigger")),
	}
}

func (r *pluginResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

func gitSource(model *pluginResourceModel) (dataiku.PluginGitSource, bool) {
	if model.GitRepositoryURL.IsNull() || model.GitRepositoryURL.ValueString() == "" {
		return dataiku.PluginGitSource{}, false
	}
	return dataiku.PluginGitSource{
		RepositoryURL: model.GitRepositoryURL.ValueString(),
		Checkout:      model.GitCheckout.ValueString(),
		Subpath:       model.GitSubpath.ValueString(),
	}, true
}

func (r *pluginResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan pluginResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.PluginID.ValueString()

	source, fromGit := gitSource(&plan)
	var err error
	if fromGit {
		err = r.client.InstallPluginFromGit(ctx, source)
	} else {
		err = r.client.InstallPluginFromStore(ctx, id)
	}
	if errors.Is(err, dataiku.ErrPluginAlreadyInstalled) {
		resp.Diagnostics.AddError(
			"Dataiku plugin is already installed",
			fmt.Sprintf("%s\n\nTo manage the plugin that is already there, import it: "+
				"terraform import dataiku_plugin.NAME %s", err, id),
		)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to install Dataiku plugin", err.Error())
		return
	}

	// A git install takes its id from the repository's plugin.json, so it
	// can succeed and still not be the plugin this resource names.
	_, found, err := r.client.GetPlugin(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku plugin after installing it", err.Error())
		return
	}
	if !found {
		detail := fmt.Sprintf("The install reported success and no plugin with the id %q is on the instance.", id)
		if fromGit {
			detail += " The repository's plugin.json probably declares a different id. Whatever it " +
				"declares is installed now: find it under Applications, Plugins, Installed, remove it, " +
				"and set plugin_id to match."
		}
		resp.Diagnostics.AddError("Dataiku plugin is missing after installation", detail)
		return
	}

	// Record the plugin before building anything on top of it, so a failure
	// below leaves something Terraform knows about and can remove.
	plan.ID = types.StringValue(id)
	plan.CodeEnvName = types.StringNull()
	resp.Diagnostics.Append(r.readInto(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if interpreter := plan.PythonInterpreter.ValueString(); interpreter != "" {
		resp.Diagnostics.Append(r.buildCodeEnv(ctx, id, interpreter)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(r.readInto(ctx, &plan)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *pluginResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state pluginResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, found, err := r.client.GetPlugin(ctx, state.PluginID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku plugin", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(r.readInto(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *pluginResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state pluginResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.PluginID.ValueString()

	updated := false
	if source, fromGit := gitSource(&plan); fromGit {
		if !plan.GitCheckout.Equal(state.GitCheckout) {
			if err := r.client.UpdatePluginFromGit(ctx, id, source); err != nil {
				resp.Diagnostics.AddError("Unable to update Dataiku plugin", err.Error())
				return
			}
			updated = true
		}
	} else if !plan.UpdateTrigger.Equal(state.UpdateTrigger) {
		if err := r.client.UpdatePluginFromStore(ctx, id); err != nil {
			resp.Diagnostics.AddError("Unable to update Dataiku plugin", err.Error())
			return
		}
		updated = true
	}

	settings, err := r.client.GetPluginSettings(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku plugin settings", err.Error())
		return
	}
	hasCodeEnv := stringFromMap(settings, "codeEnvName") != ""

	switch interpreter := plan.PythonInterpreter.ValueString(); {
	case hasCodeEnv && updated:
		// A new version can declare new requirements. Rebuilding is what
		// installs them.
		if err := r.client.UpdatePluginCodeEnv(ctx, id); err != nil {
			resp.Diagnostics.AddError(
				"Unable to update the Dataiku plugin's code environment",
				fmt.Sprintf("The plugin itself was updated. %s", err),
			)
			return
		}
	case !hasCodeEnv && interpreter != "":
		resp.Diagnostics.Append(r.buildCodeEnv(ctx, id, interpreter)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	resp.Diagnostics.Append(r.readInto(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *pluginResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pluginResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.PluginID.ValueString()

	// Deleting a plugin that is not there answers 500, so look first.
	_, found, err := r.client.GetPlugin(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku plugin before deleting it", err.Error())
		return
	}
	if !found {
		return
	}
	if err := r.client.DeletePlugin(ctx, id, state.ForceDelete.ValueBool()); err != nil {
		resp.Diagnostics.AddError(
			"Unable to delete Dataiku plugin",
			fmt.Sprintf("%s\n\nIf something on the instance still uses the plugin, set force_delete = true, "+
				"apply, and destroy again.", err),
		)
	}
}

func (r *pluginResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("plugin_id"), req, resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	// Nothing on the instance holds this, and without it the first plan after
	// an import would show a change.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("force_delete"), false)...)
}

// buildCodeEnv builds the code environment the plugin declares and makes the
// plugin use it. Only for a plugin that has none: building a second time
// leaves two.
func (r *pluginResource) buildCodeEnv(ctx context.Context, id, interpreter string) diag.Diagnostics {
	var diags diag.Diagnostics

	name, err := r.client.CreatePluginCodeEnv(ctx, id, interpreter)
	if err != nil {
		diags.AddError(
			"Unable to build the Dataiku plugin's code environment",
			fmt.Sprintf("The plugin is installed and has no code environment. %s\n\n"+
				"python_interpreter is %q. DSS answers this way when the host does not have that "+
				"interpreter installed.", err, interpreter),
		)
		return diags
	}
	if err := r.client.SetPluginCodeEnv(ctx, id, name); err != nil {
		diags.AddError(
			"Unable to select the Dataiku plugin's code environment",
			fmt.Sprintf("The code environment %q was built and the plugin was not told to use it: %s\n\n"+
				"Select it in the plugin's settings in DSS, or delete it under Administration, Code Envs. "+
				"Applying again would build a second one.", name, err),
		)
	}
	return diags
}

// readInto refreshes the attributes the instance knows: the version and the
// code environment. Where the plugin came from is not recorded by DSS, so the
// source attributes are left as they are.
func (r *pluginResource) readInto(ctx context.Context, model *pluginResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	id := model.PluginID.ValueString()

	plugin, found, err := r.client.GetPlugin(ctx, id)
	if err != nil {
		diags.AddError("Unable to read Dataiku plugin", err.Error())
		return diags
	}
	if !found {
		diags.AddError("Dataiku plugin disappeared", fmt.Sprintf("The plugin %q is no longer installed.", id))
		return diags
	}
	settings, err := r.client.GetPluginSettings(ctx, id)
	if err != nil {
		diags.AddError("Unable to read Dataiku plugin settings", err.Error())
		return diags
	}

	model.ID = types.StringValue(id)
	model.Version = nullIfEmpty(stringFromMap(plugin, "version"))
	model.CodeEnvName = nullIfEmpty(stringFromMap(settings, "codeEnvName"))
	return diags
}
