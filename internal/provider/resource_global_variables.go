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
	_ resource.Resource                   = (*globalVariablesResource)(nil)
	_ resource.ResourceWithConfigure      = (*globalVariablesResource)(nil)
	_ resource.ResourceWithImportState    = (*globalVariablesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*globalVariablesResource)(nil)
)

// NewGlobalVariablesResource returns dataiku_global_variables.
func NewGlobalVariablesResource() resource.Resource { return &globalVariablesResource{} }

// globalVariablesResource manages the instance's global variables, the
// document under Administration > Settings > Variables.
//
// There is one document per instance, so the resource is a singleton.
type globalVariablesResource struct {
	client *dataiku.Client
}

type globalVariablesResourceModel struct {
	ID        types.String         `tfsdk:"id"`
	Variables jsontypes.Normalized `tfsdk:"variables"`
}

const (
	globalVariablesID       = "global_variables"
	globalVariablesPriorKey = "prior"
)

func (r *globalVariablesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_global_variables"
}

func (r *globalVariablesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The global variables of a Dataiku DSS instance: the document under " +
			"**Administration > Settings > Variables**, which every project can read as `${name}`. " +
			"It is where a value that differs between instances belongs, such as the name of a bucket " +
			"or of an environment, so that the same project runs unchanged on each of them.\n\n" +
			"This resource is authoritative. DSS replaces the whole document on every write, so a " +
			"variable added in the DSS interface is removed on the next apply. There is one document " +
			"per instance, which makes this a singleton: use at most one `dataiku_global_variables` " +
			"per instance.\n\n" +
			"Destroying it puts the variables back as they were when Terraform first wrote them. " +
			"A resource that was imported has no record of that, and leaves the variables as they are.\n\n" +
			"For variables that belong to one project, use `dataiku_project_variables`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `global_variables`. The instance has exactly one of these.",
				// Without this a reformatted JSON argument would plan as a
				// change: the framework marks every computed attribute unknown
				// as soon as the configuration text differs from state, before
				// the JSON comparison gets to say the two are equivalent.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"variables": schema.StringAttribute{
				Required:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The variables, as a JSON object. Use `jsonencode()` to build it. " +
					"Values can be strings, numbers, booleans, lists or nested objects.\n\n" +
					"A variable cannot be `null`: DSS drops it instead of storing it, at any depth of " +
					"nesting, so the provider rejects one at plan time. A `null` that is an item of a list " +
					"is kept. An object inside a list loses its null members as well, which the plan " +
					"cannot see: the apply fails and the previous variables are put back.\n\n" +
					"Every user who can open a project can read these, so they are not a place for " +
					"credentials.",
			},
		},
	}
}

func (r *globalVariablesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// ValidateConfig rejects a null variable before anything is written. DSS
// answers 200 to one and stores the document without it, which would otherwise
// surface only as a difference after the apply.
func (r *globalVariablesResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config globalVariablesResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Variables.IsNull() || config.Variables.IsUnknown() {
		return
	}
	variables := decodeGlobalVariables(config.Variables, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if nulls := nullFields(variables); len(nulls) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("variables"),
			"Null global variable",
			fmt.Sprintf("These variables are null: %s.\n\n"+
				"DSS does not store a null variable. It drops it and reports success, so the variable "+
				"would be missing from the instance. Leave it out, or give it a value such as an empty string.",
				strings.Join(nulls, ", ")),
		)
	}
}

func decodeGlobalVariables(value jsontypes.Normalized, diags *diag.Diagnostics) map[string]any {
	out := map[string]any{}
	if err := json.Unmarshal([]byte(value.ValueString()), &out); err != nil {
		diags.AddAttributeError(
			path.Root("variables"),
			"Invalid global variables",
			fmt.Sprintf("variables must be a JSON object: %s", err),
		)
		return nil
	}
	return out
}

func encodeGlobalVariables(variables map[string]any, diags *diag.Diagnostics) jsontypes.Normalized {
	if variables == nil {
		variables = map[string]any{}
	}
	encoded, err := json.Marshal(variables)
	if err != nil {
		diags.AddError("Unable to encode Dataiku global variables", err.Error())
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(encoded))
}

// write replaces the document and reads it back, so that anything DSS did not
// keep is reported instead of recorded as applied. before is what the instance
// held, and goes back if the write turns out not to have taken.
func (r *globalVariablesResource) write(ctx context.Context, plan *globalVariablesResourceModel, before map[string]any, diags *diag.Diagnostics) {
	wanted := decodeGlobalVariables(plan.Variables, diags)
	if diags.HasError() {
		return
	}

	if err := r.client.SetGlobalVariables(ctx, wanted); err != nil {
		diags.AddError(
			"Unable to set Dataiku global variables",
			fmt.Sprintf("Writing the instance's global variables failed: %s", err),
		)
		return
	}

	stored, err := r.client.GlobalVariables(ctx)
	if err != nil {
		diags.AddError(
			"Unable to read back Dataiku global variables",
			fmt.Sprintf("The write succeeded but reading the variables back failed: %s", err),
		)
		return
	}
	if !jsonEqualValues(wanted, stored) {
		detail := "DSS answered success but holds a different document from the one sent.\n\n" +
			"  sent:   " + compactJSON(wanted) + "\n" +
			"  stored: " + compactJSON(stored) + "\n\n"
		if restoreErr := r.client.SetGlobalVariables(ctx, before); restoreErr != nil {
			detail += fmt.Sprintf("Putting the previous variables back also failed: %s", restoreErr)
		} else {
			detail += "The previous variables have been put back."
		}
		diags.AddError("Dataiku did not store the global variables as sent", detail)
		return
	}

	plan.ID = types.StringValue(globalVariablesID)
	plan.Variables = encodeGlobalVariables(stored, diags)
}

func (r *globalVariablesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan globalVariablesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Read before writing, so that a destroy can put back what was here. The
	// document exists whether or not anything manages it.
	before, err := r.client.GlobalVariables(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku global variables", err.Error())
		return
	}
	prior, err := json.Marshal(before)
	if err != nil {
		resp.Diagnostics.AddError("Unable to record the previous global variables", err.Error())
		return
	}

	r.write(ctx, &plan, before, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.Private.SetKey(ctx, globalVariablesPriorKey, prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *globalVariablesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state globalVariablesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	variables, err := r.client.GlobalVariables(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku global variables", err.Error())
		return
	}

	state.ID = types.StringValue(globalVariablesID)
	state.Variables = encodeGlobalVariables(variables, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *globalVariablesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan globalVariablesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	before, err := r.client.GlobalVariables(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Dataiku global variables", err.Error())
		return
	}

	r.write(ctx, &plan, before, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete puts the variables back as they were before Terraform took them
// over. Clearing them would be the wrong default on an instance that had
// variables of its own before this resource was added.
func (r *globalVariablesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	encoded, diags := req.Private.GetKey(ctx, globalVariablesPriorKey)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if encoded == nil {
		resp.Diagnostics.AddWarning(
			"Left the global variables as they are",
			"This resource was imported rather than created, so the provider never recorded what the "+
				"variables held beforehand and cannot restore them. They are unchanged on the instance; "+
				"edit them under Administration > Settings > Variables if that is not what you want.",
		)
		return
	}

	prior := map[string]any{}
	if err := json.Unmarshal(encoded, &prior); err != nil {
		resp.Diagnostics.AddError("Unable to read the recorded previous global variables", err.Error())
		return
	}
	if err := r.client.SetGlobalVariables(ctx, prior); err != nil {
		resp.Diagnostics.AddError(
			"Unable to restore Dataiku global variables",
			fmt.Sprintf("Putting the variables back as they were failed: %s", err),
		)
	}
}

// ImportState adopts whatever the instance holds. The id is ignored: there is
// only one of these.
func (r *globalVariablesResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), globalVariablesID)...)
}
