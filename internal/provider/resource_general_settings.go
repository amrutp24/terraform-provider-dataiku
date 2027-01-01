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
	_ resource.Resource                   = (*generalSettingsResource)(nil)
	_ resource.ResourceWithConfigure      = (*generalSettingsResource)(nil)
	_ resource.ResourceWithImportState    = (*generalSettingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*generalSettingsResource)(nil)
)

// NewGeneralSettingsResource returns dataiku_general_settings.
func NewGeneralSettingsResource() resource.Resource {
	return &generalSettingsResource{}
}

// generalSettingsResource manages some fields of the instance's general
// settings, the document behind most of Administration > Settings.
//
// The document has over a hundred top-level fields that vary between DSS
// versions, so the fields are named in a JSON object and merged over what the
// instance holds, the way the sign-on resources do it. Unlike those, it is not
// a singleton: two of these naming different fields do not meet.
type generalSettingsResource struct {
	client *dataiku.Client
}

type generalSettingsResourceModel struct {
	ID           types.String         `tfsdk:"id"`
	SettingsJSON jsontypes.Normalized `tfsdk:"settings_json"`
}

const generalSettingsID = "general_settings"

// generalSettingsOwned lists the fields another resource manages, with the
// resource to use. Two resources writing one field would undo each other on
// every apply, and the other resource knows things about its field that this
// one does not: which secrets it holds, what depends on an entry by name.
var generalSettingsOwned = []struct {
	path  []string
	owner string
}{
	{[]string{"ssoSettings"}, "dataiku_sso_settings"},
	{[]string{"ldapSettings"}, "dataiku_ldap_settings"},
	{[]string{"azureADSettings"}, "dataiku_azure_ad_settings"},
	{[]string{"containerSettings", "executionConfigs"}, "dataiku_container_execution_config"},
	{[]string{"containerSettings", "buildConfigs"}, "dataiku_container_image_build_config"},
	{[]string{"containerSettings", "defaultExecutionConfig"}, "dataiku_container_settings"},
	{[]string{"containerSettings", "defaultExecutionConfigForVisualRecipesWorkloads"}, "dataiku_container_settings"},
	{[]string{"containerSettings", "defaultExecutionConfigForExporters"}, "dataiku_container_settings"},
	{[]string{"defaultK8sClusterId"}, "dataiku_container_settings"},
	{[]string{"useImplicitK8sCluster"}, "dataiku_container_settings"},
}

// generalSettingsPrior is one field as it was before this resource first
// wrote it.
type generalSettingsPrior struct {
	Path []string `json:"path"`
	// Had is false when the document did not have the field at all.
	Had   bool `json:"had"`
	Value any  `json:"value,omitempty"`
}

// generalSettingsPrivate is kept in private state so that a destroy can undo
// what this resource did and nothing else. Only the fields it wrote are
// recorded: the whole document would put a copy of every setting of the
// instance into the state file.
type generalSettingsPrivate struct {
	Prior []generalSettingsPrior `json:"prior"`
}

const (
	generalSettingsPrivateKey  = "general_settings"
	generalSettingsImportedKey = "imported"
)

func (r *generalSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_general_settings"
}

func (r *generalSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Fields of a Dataiku DSS instance's general settings, the document behind most of " +
			"**Administration > Settings**: resource limits, cgroups, Spark configurations, global tag " +
			"categories, options for building code environments, session and security policy, and a " +
			"good deal more.\n\n" +
			"Only the fields named in `settings_json` are managed. Every other field keeps the value the " +
			"instance has, and a change to one of them in the DSS interface is not reported as drift. " +
			"A configuration can hold several of these, one for each concern, as long as no two name " +
			"the same field. A field removed from `settings_json` later is left at its last value " +
			"rather than reset.\n\n" +
			"DSS is lenient about what it is sent. A field it does not recognise is dropped and a value " +
			"an enumeration does not have is replaced by the default, both with a success answer, while " +
			"a value of the wrong type has the whole document refused. The provider therefore reads " +
			"the settings back after every write, and when a field was not stored as sent it puts the " +
			"fields it wrote back as they were and fails the apply naming the field.\n\n" +
			"Destroying this resource puts the fields it managed back as they were when Terraform first " +
			"wrote them. A resource that was imported has no record of that and leaves the settings as " +
			"they are.\n\n" +
			"Fields that have a resource of their own are refused here: single sign-on, LDAP and Azure " +
			"AD settings, the container execution and image build configurations, and the default " +
			"cluster and container configurations.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `" + generalSettingsID + "`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"settings_json": schema.StringAttribute{
				Required:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The fields to manage, as a JSON object in the shape DSS uses. Use " +
					"`jsonencode()` to build it. Nested objects are merged field by field, so naming one " +
					"field of an object leaves the others alone.\n\n" +
					"A list replaces the list that was there. DSS fills each entry of a list with " +
					"defaults of its own, so an entry is compared on the fields written here and the " +
					"rest of it is left to DSS. An entry added or removed in the DSS interface is " +
					"reported as drift.\n\n" +
					"Some of the fields, measured on DSS 15.2:\n\n" +
					"- `maxRunningActivities`, `maxRunningActivitiesPerJob`: how many activities run at once.\n" +
					"- `limits`: objects of `{ soft, hard }` such as `attachmentBytes` and `memSampleBytes`.\n" +
					"- `cgroupSettings`: `enabled`, `cgroupsVersion`, `hierarchiesMountPoint`, and an " +
					"object with a `targets` list for each kind of process, such as `pythonRRecipes`, " +
					"`jupyterKernels` and `mlKernels`.\n" +
					"- `sparkSettings.executionConfigs`: a list of `{ name, description, conf }`, where " +
					"`conf` is a list of `{ key, value }`.\n" +
					"- `globalTagsCategories`: a list of `{ name, appliesTo, globalTags }`, where " +
					"`globalTags` is a list of `{ name, color }`.\n" +
					"- `codeEnvs`: `pipInstallExtraOptions`, `condaInstallExtraOptions`, `cranMirrorURL`.\n" +
					"- `security`: `sessionsMaxIdleTimeMinutes`, `sessionsMaxTotalTimeMinutes`, " +
					"`forceSingleSessionPerUser`, `apiKeysLifetimeDays`, `hideErrorStacks` and others.\n\n" +
					"To see the shape of anything else, set it in the DSS interface and import it: " +
					"`terraform import` takes the names of the fields to adopt.\n\n" +
					"A field cannot be removed from the document, so `null` is refused: DSS would put its " +
					"default there. Field names vary between DSS versions, and one this instance does " +
					"not have fails the apply instead of being ignored.",
			},
		},
	}
}

func (r *generalSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// ownedGeneralSettings lists the fields of a settings object that belong to
// another resource, as "field (use resource)".
func ownedGeneralSettings(settings map[string]any) []string {
	var out []string
	for _, owned := range generalSettingsOwned {
		if _, named := getPath(settings, owned.path); named {
			out = append(out, fmt.Sprintf("%s (use %s)", strings.Join(owned.path, "."), owned.owner))
		}
	}
	return out
}

// ValidateConfig refuses at plan time what could only fail or fight at apply:
// a field another resource manages, a field set to null, and a secret.
func (r *generalSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config generalSettingsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings := decodeSettingsObject(config.SettingsJSON, "settings_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() || settings == nil {
		return
	}

	if len(settings) == 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"No settings to manage",
			"`settings_json` is an empty object, so this resource would manage nothing. Name at least one field.",
		)
	}
	if owned := ownedGeneralSettings(settings); len(owned) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"Settings managed by another resource",
			fmt.Sprintf("These fields have a resource of their own:\n\n  %s\n\n"+
				"Two resources writing one field would undo each other on every apply.",
				strings.Join(owned, "\n  ")),
		)
	}
	if nulls := nullFields(settings); len(nulls) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"Null in settings_json",
			fmt.Sprintf("These fields are null: %s.\n\n"+
				"A field cannot be removed from general settings: DSS puts its default back. Set the "+
				"value you want, or leave the field out to stop managing it.",
				strings.Join(nulls, ", ")),
		)
	}
	if secrets := secretFields(settings); len(secrets) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"Secret in settings_json",
			fmt.Sprintf("These fields are secrets: %s.\n\n"+
				"DSS encrypts a secret and never returns it, so it would be reported as changed after "+
				"every apply. This resource does not manage secrets.",
				strings.Join(secrets, ", ")),
		)
	}
}

// apply writes the configured fields over the document the instance holds,
// reads the result back and checks it. It returns the document as it was
// before the write.
//
// When DSS did not store a field as sent, the fields this resource wrote are
// put back before the error is reported. Only those: the rest of the document
// may have been written by another resource in the same apply.
func (r *generalSettingsResource) apply(ctx context.Context, settings map[string]any, diags *diag.Diagnostics) map[string]any {
	var before map[string]any
	err := r.client.UpdateGeneralSettings(ctx, func(document map[string]any) error {
		before = copyDocument(document)
		mergeDocument(document, copyDocument(settings))
		return nil
	})
	if err != nil {
		diags.AddError(
			"Unable to write Dataiku general settings",
			fmt.Sprintf("Writing the settings failed: %s\n\n"+
				"DSS refuses the whole document when one value in it is of the wrong type, a string "+
				"where it wants a number for instance, and does not say which.", err),
		)
		return nil
	}

	stored, err := r.client.GeneralSettings(ctx)
	if err != nil {
		diags.AddError(
			"Unable to read back Dataiku general settings",
			fmt.Sprintf("The write succeeded but reading the settings back failed: %s", err),
		)
		return nil
	}

	if problems := documentDifferencesDeep(settings, stored, ""); len(problems) > 0 {
		detail := fmt.Sprintf("DSS answered success but did not store these fields as sent:\n\n  %s\n\n"+
			"DSS drops a field it does not recognise and replaces a value it does not allow with the "+
			"default, instead of rejecting either. Check the field names and values against this DSS "+
			"version.\n\n", strings.Join(problems, "\n  "))
		if restoreErr := r.restore(ctx, priorOf(before, leafPaths(settings))); restoreErr != nil {
			detail += fmt.Sprintf("Putting the previous values back also failed: %s", restoreErr)
		} else {
			detail += "The previous values have been put back."
		}
		diags.AddError("Dataiku did not apply every setting", detail)
		return nil
	}
	return before
}

// priorOf records what a document holds at each of some paths.
func priorOf(document map[string]any, paths [][]string) []generalSettingsPrior {
	out := make([]generalSettingsPrior, 0, len(paths))
	for _, at := range paths {
		value, had := getPath(document, at)
		out = append(out, generalSettingsPrior{Path: at, Had: had, Value: copyValue(value)})
	}
	return out
}

// restore writes recorded values back into the document.
func (r *generalSettingsResource) restore(ctx context.Context, prior []generalSettingsPrior) error {
	return r.client.UpdateGeneralSettings(ctx, func(document map[string]any) error {
		for _, field := range prior {
			if !field.Had {
				deletePath(document, field.Path)
				continue
			}
			setPath(document, field.Path, copyValue(field.Value))
		}
		return nil
	})
}

// record adds to what a destroy needs: the value each field had before this
// resource first wrote it. A field recorded earlier keeps its record, so that
// what is restored is what was there before Terraform, not before the latest
// change.
func (r *generalSettingsResource) record(previous []byte, before, settings map[string]any) ([]byte, error) {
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
	for _, field := range priorOf(before, leafPaths(settings)) {
		if key := strings.Join(field.Path, "\x00"); !seen[key] {
			seen[key] = true
			private.Prior = append(private.Prior, field)
		}
	}
	return json.Marshal(private)
}

func (r *generalSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan generalSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings := decodeSettingsObject(plan.SettingsJSON, "settings_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Nothing is created on the instance: the settings exist whether or not
	// anything manages them, and this takes over the fields it is given.
	before := r.apply(ctx, settings, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	private, err := r.record(nil, before, settings)
	if err != nil {
		resp.Diagnostics.AddError("Unable to record the previous settings", err.Error())
		return
	}
	plan.ID = types.StringValue(generalSettingsID)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, generalSettingsPrivateKey, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *generalSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state generalSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	document, err := r.client.GeneralSettings(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku general settings", err.Error())
		return
	}
	state.ID = types.StringValue(generalSettingsID)

	// Only the fields the state names are read, so that the hundred this
	// resource does not manage never show up as drift. A resource that has
	// just been imported names none yet, and takes the fields it was asked to
	// adopt, whole.
	imported, diags := req.Private.GetKey(ctx, generalSettingsImportedKey)
	resp.Diagnostics.Append(diags...)
	switch {
	case len(imported) > 0 && string(imported) != "null":
		var paths [][]string
		if err := json.Unmarshal(imported, &paths); err != nil {
			resp.Diagnostics.AddError("Unable to read the fields to import", err.Error())
			return
		}
		adopted := map[string]any{}
		var missing []string
		for _, at := range paths {
			value, has := getPath(document, at)
			if !has {
				missing = append(missing, strings.Join(at, "."))
				continue
			}
			setPath(adopted, at, copyValue(value))
		}
		if len(missing) > 0 {
			resp.Diagnostics.AddError(
				"General settings field not found",
				fmt.Sprintf("The general settings of this instance have no field named: %s.\n\n"+
					"Names are case sensitive and vary between DSS versions.", strings.Join(missing, ", ")),
			)
			return
		}
		state.SettingsJSON = encodeSettingsObject(withoutSecrets(adopted), &resp.Diagnostics)
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, generalSettingsImportedKey, []byte("null"))...)
	case !state.SettingsJSON.IsNull():
		shape := decodeSettingsObject(state.SettingsJSON, "settings_json", &resp.Diagnostics)
		state.SettingsJSON = encodeSettingsObject(projectDocumentDeep(document, shape), &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *generalSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan generalSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings := decodeSettingsObject(plan.SettingsJSON, "settings_json", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	before := r.apply(ctx, settings, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// An imported resource has no record to add to, and gets none here: what
	// the instance held before Terraform is not something an update can know.
	previous, diags := req.Private.GetKey(ctx, generalSettingsPrivateKey)
	resp.Diagnostics.Append(diags...)
	if previous != nil {
		private, err := r.record(previous, before, settings)
		if err != nil {
			resp.Diagnostics.AddError("Unable to record the managed settings", err.Error())
			return
		}
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, generalSettingsPrivateKey, private)...)
	}
	plan.ID = types.StringValue(generalSettingsID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete puts back the fields this resource wrote as they were before it took
// them over. Fields it never managed are not touched, so a change someone
// made to one of them by hand survives the destroy.
func (r *generalSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	encoded, diags := req.Private.GetKey(ctx, generalSettingsPrivateKey)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if encoded == nil {
		resp.Diagnostics.AddWarning(
			"Left the settings as they are",
			"This resource was imported rather than created, so the provider never recorded what "+
				"these settings held beforehand and cannot restore them. They are unchanged on the "+
				"instance; edit them under Administration > Settings if that is not what you want.",
		)
		return
	}

	var private generalSettingsPrivate
	if err := json.Unmarshal(encoded, &private); err != nil {
		resp.Diagnostics.AddError("Unable to read the recorded previous settings", err.Error())
		return
	}
	if err := r.restore(ctx, private.Prior); err != nil {
		resp.Diagnostics.AddError(
			"Unable to restore Dataiku general settings",
			fmt.Sprintf("Putting the settings back as they were failed: %s", err),
		)
	}
}

// ImportState adopts the fields the id names, separated by commas, such as
// "maxRunningActivities,limits" or "security.sessionsMaxIdleTimeMinutes". The
// first read after it fills settings_json with what the instance holds there.
func (r *generalSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var paths [][]string
	named := map[string]any{}
	for _, field := range strings.Split(req.ID, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		at := strings.Split(field, ".")
		paths = append(paths, at)
		setPath(named, at, true)
	}
	if len(paths) == 0 {
		resp.Diagnostics.AddError(
			"No fields to import",
			"The import id is the names of the general settings fields to adopt, separated by commas, "+
				"for example: maxRunningActivities,limits,security.sessionsMaxIdleTimeMinutes",
		)
		return
	}
	if owned := ownedGeneralSettings(named); len(owned) > 0 {
		resp.Diagnostics.AddError(
			"Settings managed by another resource",
			fmt.Sprintf("These fields have a resource of their own:\n\n  %s", strings.Join(owned, "\n  ")),
		)
		return
	}
	encoded, err := json.Marshal(paths)
	if err != nil {
		resp.Diagnostics.AddError("Unable to record the fields to import", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), generalSettingsID)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, generalSettingsImportedKey, encoded)...)
}
