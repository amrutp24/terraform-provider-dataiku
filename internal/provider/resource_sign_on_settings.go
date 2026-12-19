package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

var (
	_ resource.Resource                     = (*signOnSettingsResource)(nil)
	_ resource.ResourceWithConfigure        = (*signOnSettingsResource)(nil)
	_ resource.ResourceWithImportState      = (*signOnSettingsResource)(nil)
	_ resource.ResourceWithValidateConfig   = (*signOnSettingsResource)(nil)
	_ resource.ResourceWithConfigValidators = (*signOnSettingsResource)(nil)
)

// signOnSettingsSpec is what differs between the three sign-on resources.
// They are one implementation because DSS treats the three documents the same
// way: each is read and written whole, drops what it does not recognise, and
// encrypts its secrets.
type signOnSettingsSpec struct {
	// typeName is the resource type without the provider prefix.
	typeName string
	kind     dataiku.SignOnSettingsKind
	// what names the settings in a message, as in "Unable to read <what>".
	what string
	// where is the page of the DSS interface that shows them.
	where       string
	description string
	// settingsFields and secretFieldsDoc describe the fields each attribute
	// takes, for the schema documentation.
	settingsFields  string
	secretFieldsDoc string
}

var ssoSettingsSpec = signOnSettingsSpec{
	typeName: "sso_settings",
	kind:     dataiku.SignOnSSO,
	what:     "Dataiku single sign-on settings",
	where:    "Administration > Settings > User login and provisioning > SSO",
	description: "Single sign-on for a Dataiku DSS instance: whether users sign in through an identity " +
		"provider, and how DSS talks to it over OpenID Connect, SAML or SPNEGO.\n\n" +
		"Enabling single sign-on changes how every user reaches the instance. The DSS login page " +
		"stays available at `/login/` for local accounts, which is the way back in if the identity " +
		"provider is misconfigured, so keep a local administrator.",
	settingsFields: "Measured on DSS 15.2:\n\n" +
		"- `protocol`: `OPENID`, `SAML` or `SPNEGO`.\n" +
		"- `openIDParams`: `clientId`, `issuer`, `authorizationEndpoint`, `tokenEndpoint`, `jwksUri`, " +
		"`scope`, `prompt`, `tokenEndpointAuthMethod`, `usePKCE`, `useGlobalProxy`, `claimKeyIdentifier`, " +
		"`claimKeyDisplayName`, `claimKeyEmail`, `claimKeyGroups`, `enableGroups`, `lowercaseIdentifier`.\n" +
		"- `samlIDPMetadata`, `samlLoginAttribute`, and `samlSPParams`: `entityId`, `acsURL`, " +
		"`signRequests`, `keystoreFile`, `keyAlias`, `hashingAlgorithm`, `displayNameAttribute`, " +
		"`emailAttribute`, `enableGroups`, `groupsAttribute`, `enableRelayState`.\n" +
		"- `spnegoMode`, `spnegoStripRealm`, `spnegoKrb5File`, `spnegoLoginConfFile`, " +
		"`spnegoPreauthPrincipal`, `spnegoPreauthKeytab`, `spnegoPreauthLogin`.\n" +
		"- `autoProvisionUsersAtLoginTime`, `autoSyncUsersAtLoginTime`, `defaultUserProfile`, " +
		"`authorizedGroups`, `groupProfiles` (a list of `{group, profile}`), `remappingRules` " +
		"(a list of `{ruleFrom, ruleTo}`).",
	secretFieldsDoc: "`openIDParams.clientSecret`, `samlSPParams.keystorePassword` and `spnegoPreauthPassword`",
}

var ldapSettingsSpec = signOnSettingsSpec{
	typeName: "ldap_settings",
	kind:     dataiku.SignOnLDAP,
	what:     "Dataiku LDAP settings",
	where:    "Administration > Settings > User login and provisioning > LDAP",
	description: "LDAP for a Dataiku DSS instance: the directory DSS authenticates users against and " +
		"provisions them from.\n\n" +
		"Enabling LDAP needs a licence that includes it. An instance without one stores the settings " +
		"while `enabled` is `false` and refuses `enabled = true` with **\"Your license does not allow " +
		"you to enable LDAP authentication\"**.",
	settingsFields: "Measured on DSS 15.2:\n\n" +
		"- `url`, `bindDN`, `useTls`, `trustAllCertificates`.\n" +
		"- `userFilter`, `allUsersFilter`, `usernameAttribute`, `displayNameAttribute`, `emailAttribute`.\n" +
		"- `enableGroups`, `groupFilter`, `allGroupsFilter`, `groupNameAttribute`, " +
		"`groupMembershipAttribute`, `groupMembershipUserAttribute`.\n" +
		"- `authenticationEnabled`, `autoImportUsers`, `autoSyncUsersAtLoginTime`, " +
		"`allowOnDemandUsersProvisioning`, `allowOnDemandUsersSync`, `defaultUserProfile`, " +
		"`authorizedGroups`, `groupProfiles` (a list of `{group, profile}`), `remappingRules` " +
		"(a list of `{ruleFrom, ruleTo}`).",
	secretFieldsDoc: "`bindPassword`",
}

var azureADSettingsSpec = signOnSettingsSpec{
	typeName: "azure_ad_settings",
	kind:     dataiku.SignOnAzureAD,
	what:     "Dataiku Azure AD settings",
	where:    "Administration > Settings > User login and provisioning > Azure AD",
	description: "Microsoft Entra ID, which DSS calls Azure AD, as a source of users and groups for a " +
		"Dataiku DSS instance. This is provisioning: it lets DSS look users and their groups up in " +
		"the tenant. Signing in through Entra ID is single sign-on, configured with `dataiku_sso_settings`.",
	settingsFields: "Measured on DSS 15.2:\n\n" +
		"- `credentialsTenantId`, `credentialsClientId`, `credentialMethod` (`OAUTH2_SECRET`, or " +
		"`OAUTH2_CERT` with `credentialsCertificatePath`).\n" +
		"- `loginAttributeRef`, `userQueryFilter`, `groupQueryFilter`, `groupsLimit`, " +
		"`azureADGroupsRetrievableBy`.\n" +
		"- `autoProvisionUsersAtLoginTime`, `autoSyncUsersAtLoginTime`, " +
		"`allowOnDemandUsersProvisioning`, `allowOnDemandUsersSync`, `defaultUserProfile`, " +
		"`useGlobalProxy`, `authorizedGroups`, `groupProfiles` (a list of " +
		"`{group, profile}`), `remappingRules` (a list of `{ruleFrom, ruleTo}`).\n\n" +
		"`trustAllCerts` is in the document but cannot be managed: DSS 15.2 answers success to " +
		"`trustAllCerts = true` and goes on holding `false`, which the provider reports as an error.",
	secretFieldsDoc: "`credentialsClientSecret` and `credentialsCertificatePassword`",
}

// NewSSOSettingsResource returns dataiku_sso_settings.
func NewSSOSettingsResource() resource.Resource {
	return &signOnSettingsResource{spec: ssoSettingsSpec}
}

// NewLDAPSettingsResource returns dataiku_ldap_settings.
func NewLDAPSettingsResource() resource.Resource {
	return &signOnSettingsResource{spec: ldapSettingsSpec}
}

// NewAzureADSettingsResource returns dataiku_azure_ad_settings.
func NewAzureADSettingsResource() resource.Resource {
	return &signOnSettingsResource{spec: azureADSettingsSpec}
}

// signOnSettingsResource manages one of the three sign-on documents.
//
// Each is a singleton with dozens of fields that vary between DSS versions, so
// the fields are named in a JSON object and merged over what the instance
// holds, the way the container configuration resources do it. Typed
// attributes would promise fields that a given version drops without saying.
type signOnSettingsResource struct {
	spec   signOnSettingsSpec
	client *dataiku.Client
}

type signOnSettingsResourceModel struct {
	ID               types.String         `tfsdk:"id"`
	Enabled          types.Bool           `tfsdk:"enabled"`
	SettingsJSON     jsontypes.Normalized `tfsdk:"settings_json"`
	SecretsJSON      jsontypes.Normalized `tfsdk:"secrets_json"`
	SecretsJSONWO    jsontypes.Normalized `tfsdk:"secrets_json_wo"`
	SecretsWOVersion types.String         `tfsdk:"secrets_json_wo_version"`
}

// signOnPrivate is kept in private state so that a destroy can undo what this
// resource did and nothing else.
type signOnPrivate struct {
	// Prior is the whole document as it was before the first write.
	Prior map[string]any `json:"prior"`
	// Managed is every field this resource has ever written, including ones
	// since removed from the configuration, which are still its to put back.
	Managed [][]string `json:"managed"`
}

const signOnPrivateKey = "sign_on"

func (r *signOnSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.spec.typeName
}

func (r *signOnSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: r.spec.description + "\n\n" +
			"These are the settings under **" + r.spec.where + "**. There is one set per instance, so " +
			"this is a singleton: it takes no name, and two of them in one configuration overwrite " +
			"each other.\n\n" +
			"Only the fields named in `settings_json` and the secrets are managed. Every other field " +
			"keeps the value the instance has, and a change to one of them in the DSS interface is not " +
			"reported as drift. A field removed from `settings_json` later is left at its last value " +
			"rather than reset.\n\n" +
			"DSS accepts a settings document whatever is in it: a field it does not recognise is " +
			"dropped and a value it does not allow is replaced by the default, both with a success " +
			"answer. The provider therefore reads the document back after every write, and when a " +
			"field was not stored as sent it restores the previous settings and fails the apply " +
			"naming the field.\n\n" +
			"Destroying this resource puts the fields it managed, and `enabled`, back as they were " +
			"when Terraform first wrote them. A resource that was imported has no record of that and " +
			"leaves the settings as they are.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `" + r.spec.typeName + "`. The instance has exactly one of these.",
				// Without this a reformatted JSON argument would plan as a
				// change: the framework marks every computed attribute unknown
				// as soon as the configuration text differs from state, before
				// the JSON comparison gets to say the two are equivalent.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"enabled": schema.BoolAttribute{
				Required:            true,
				MarkdownDescription: "Whether this is switched on.",
			},
			"settings_json": schema.StringAttribute{
				Optional:   true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The fields to manage, as a JSON object in the shape DSS uses. Use " +
					"`jsonencode()` to build it. Nested objects are merged field by field, so naming one " +
					"field of an object leaves the others alone. A list replaces the list that was there. " +
					"A field set to `null` is removed from the document.\n\n" +
					r.spec.settingsFields + "\n\n" +
					"Field names vary between DSS versions. One this instance does not have fails the " +
					"apply instead of being ignored.\n\n" +
					"`enabled` is its own argument, and secrets go in `secrets_json_wo` or `secrets_json`; " +
					"neither is accepted here.\n\n" +
					"On `terraform import` this is filled with the whole document, secrets left out, so " +
					"that generated configuration starts from what the instance holds.",
			},
			"secrets_json": schema.StringAttribute{
				Optional:   true,
				Sensitive:  true,
				CustomType: jsontypes.NormalizedType{},
				PlanModifiers: []planmodifier.String{
					suppressEquivalentJSONPlanModifier(),
				},
				MarkdownDescription: "The secret fields, as a JSON object in the same shape as " +
					"`settings_json`: " + r.spec.secretFieldsDoc + ".\n\n" +
					"DSS encrypts these and never returns them, so they are not refreshed and a secret " +
					"changed in the DSS interface is not reported as drift.\n\n" +
					"**This value is stored in Terraform state.** Prefer `secrets_json_wo`, which is not.",
			},
			"secrets_json_wo": schema.StringAttribute{
				Optional:   true,
				Sensitive:  true,
				WriteOnly:  true,
				CustomType: jsontypes.NormalizedType{},
				MarkdownDescription: "The same as `secrets_json`, but never written to plan or state.\n\n" +
					"Nothing is retained, so the provider cannot tell the secrets changed. Bump " +
					"`secrets_json_wo_version` to make it send them again.\n\n" +
					"Requires Terraform 1.11 or later. Conflicts with `secrets_json`.",
			},
			"secrets_json_wo_version": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "An arbitrary marker whose change tells the provider to send " +
					"`secrets_json_wo` again. Required alongside it: without one, a rotated secret would " +
					"never reach the instance.",
			},
		},
	}
}

func (r *signOnSettingsResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(
			path.MatchRoot("secrets_json"),
			path.MatchRoot("secrets_json_wo"),
		),
		resourcevalidator.RequiredTogether(
			path.MatchRoot("secrets_json_wo"),
			path.MatchRoot("secrets_json_wo_version"),
		),
		resourcevalidator.PreferWriteOnlyAttribute(
			path.MatchRoot("secrets_json"),
			path.MatchRoot("secrets_json_wo"),
		),
	}
}

func (r *signOnSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResourceConfigure(req, &resp.Diagnostics)
}

// ValidateConfig catches at plan time the two things that would otherwise
// show up as a difference after every apply: `enabled` set in two places, and
// a secret among the fields that are read back.
func (r *signOnSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config signOnSettingsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings := decodeSettingsObject(config.SettingsJSON, "settings_json", &resp.Diagnostics)
	decodeSettingsObject(config.SecretsJSON, "secrets_json", &resp.Diagnostics)
	decodeSettingsObject(config.SecretsJSONWO, "secrets_json_wo", &resp.Diagnostics)
	if resp.Diagnostics.HasError() || settings == nil {
		return
	}

	if _, has := settings["enabled"]; has {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"enabled is set in settings_json",
			"Whether this is switched on is the `enabled` argument. Remove `enabled` from `settings_json`.",
		)
	}
	if secrets := secretFields(settings); len(secrets) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("settings_json"),
			"Secret in settings_json",
			fmt.Sprintf("These fields are secrets: %s.\n\n"+
				"DSS encrypts a secret and never returns it, so one in `settings_json` would be reported "+
				"as changed after every apply. Move them to `secrets_json_wo`, or to `secrets_json`.",
				strings.Join(secrets, ", ")),
		)
	}
}

// decodeSettingsObject parses one of the JSON arguments. A null or unknown
// value is an absent one, and reads as nil.
func decodeSettingsObject(value jsontypes.Normalized, attribute string, diags *diag.Diagnostics) map[string]any {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(value.ValueString()), &out); err != nil {
		diags.AddAttributeError(
			path.Root(attribute),
			"Invalid settings",
			fmt.Sprintf("%s must be a JSON object: %s", attribute, err),
		)
		return nil
	}
	return out
}

// secretsToSend returns the secrets this write should carry, or nil for none.
//
// The write-only argument is absent from the plan by design, so it is read
// from configuration, and it is sent only when the resource is created or its
// version marker changes: nothing is retained to compare it against. The plain
// argument is sent on every write, which costs nothing because DSS holds the
// same secret afterwards.
func secretsToSend(ctx context.Context, config tfsdk.Config, plan signOnSettingsResourceModel, state *signOnSettingsResourceModel, diags *diag.Diagnostics) map[string]any {
	var writeOnly jsontypes.Normalized
	diags.Append(config.GetAttribute(ctx, path.Root("secrets_json_wo"), &writeOnly)...)
	if diags.HasError() {
		return nil
	}
	if !writeOnly.IsNull() && !writeOnly.IsUnknown() {
		if state != nil && plan.SecretsWOVersion.Equal(state.SecretsWOVersion) {
			return nil
		}
		return decodeSettingsObject(writeOnly, "secrets_json_wo", diags)
	}
	return decodeSettingsObject(plan.SecretsJSON, "secrets_json", diags)
}

// apply writes enabled, the configured fields and the secrets over the
// document the instance holds, reads the result back and checks it.
//
// It returns the document as it was before the write. When DSS did not store
// a field as sent, the previous document is put back before the error is
// reported, so that a refused change does not leave sign-on half configured.
func (r *signOnSettingsResource) apply(ctx context.Context, plan *signOnSettingsResourceModel, secrets map[string]any, diags *diag.Diagnostics) map[string]any {
	settings := decodeSettingsObject(plan.SettingsJSON, "settings_json", diags)
	if diags.HasError() {
		return nil
	}
	enabled := plan.Enabled.ValueBool()

	before, err := r.client.UpdateSignOnSettings(ctx, r.spec.kind, func(document map[string]any) error {
		mergeDocument(document, settings)
		mergeDocument(document, secrets)
		document["enabled"] = enabled
		return nil
	})
	if err != nil {
		diags.AddError(
			"Unable to write "+r.spec.what,
			fmt.Sprintf("Writing the settings failed: %s", err),
		)
		return nil
	}

	stored, err := r.client.SignOnSettings(ctx, r.spec.kind)
	if err != nil {
		diags.AddError(
			"Unable to read back "+r.spec.what,
			fmt.Sprintf("The write succeeded but reading the settings back failed: %s", err),
		)
		return nil
	}

	problems := documentDifferences(map[string]any{"enabled": enabled}, stored, "")
	problems = append(problems, documentDifferences(settings, stored, "")...)
	// A secret cannot be compared: DSS returns it encrypted. That it is there
	// at all is what can be checked, and is what a misspelled name fails.
	for _, at := range leafPaths(secrets) {
		wanted, _ := getPath(secrets, at)
		got, present := getPath(stored, at)
		kept, _ := got.(string)
		if wanted != nil && (!present || kept == "") {
			problems = append(problems, strings.Join(at, ".")+" (dropped)")
		}
	}
	if len(problems) > 0 {
		detail := fmt.Sprintf("DSS answered success but did not store these fields as sent:\n\n  %s\n\n"+
			"DSS drops a field it does not recognise and replaces a value it does not allow with the "+
			"default, instead of rejecting either. Check the field names and values against this DSS "+
			"version.\n\n", strings.Join(problems, "\n  "))
		if restoreErr := r.client.ReplaceSignOnSettings(ctx, r.spec.kind, before); restoreErr != nil {
			detail += fmt.Sprintf("Putting the previous settings back also failed: %s", restoreErr)
		} else {
			detail += "The previous settings have been put back."
		}
		diags.AddError("Dataiku did not apply every setting", detail)
		return nil
	}

	plan.ID = types.StringValue(r.spec.typeName)
	return before
}

// record keeps what a destroy needs: the document from before the first
// write, and every field written since.
func (r *signOnSettingsResource) record(previous []byte, before, settings, secrets map[string]any) ([]byte, error) {
	private := signOnPrivate{}
	if previous != nil {
		if err := json.Unmarshal(previous, &private); err != nil {
			return nil, err
		}
	} else {
		private.Prior = before
	}

	seen := map[string]bool{}
	for _, at := range private.Managed {
		seen[strings.Join(at, "\x00")] = true
	}
	for _, at := range append(leafPaths(settings), leafPaths(secrets)...) {
		if key := strings.Join(at, "\x00"); !seen[key] {
			seen[key] = true
			private.Managed = append(private.Managed, at)
		}
	}
	return json.Marshal(private)
}

func (r *signOnSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan signOnSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	secrets := secretsToSend(ctx, req.Config, plan, nil, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Nothing is created on the instance: the settings exist whether or not
	// anything manages them, and this takes over the fields it is given.
	before := r.apply(ctx, &plan, secrets, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	settings := decodeSettingsObject(plan.SettingsJSON, "settings_json", &resp.Diagnostics)
	private, err := r.record(nil, before, settings, secrets)
	if err != nil {
		resp.Diagnostics.AddError("Unable to record the previous settings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, signOnPrivateKey, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *signOnSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state signOnSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	document, err := r.client.SignOnSettings(ctx, r.spec.kind)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read "+r.spec.what, err.Error())
		return
	}

	state.ID = types.StringValue(r.spec.typeName)
	state.Enabled = types.BoolValue(boolFromMap(document, "enabled"))

	// Only the fields the state names are read, so that the dozens this
	// resource does not manage never show up as drift. A resource that has
	// just been imported names none yet, and takes the whole document.
	imported, diags := req.Private.GetKey(ctx, signOnImportedKey)
	resp.Diagnostics.Append(diags...)
	switch {
	case string(imported) == "true":
		state.SettingsJSON = encodeSettingsObject(withoutSecrets(withoutKey(document, "enabled")), &resp.Diagnostics)
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, signOnImportedKey, []byte("false"))...)
	case !state.SettingsJSON.IsNull():
		shape := decodeSettingsObject(state.SettingsJSON, "settings_json", &resp.Diagnostics)
		state.SettingsJSON = encodeSettingsObject(projectDocument(document, shape), &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// signOnImportedKey marks a resource between its import and its first read,
// which is the one read that takes the whole document.
const signOnImportedKey = "imported"

func withoutKey(document map[string]any, key string) map[string]any {
	out := make(map[string]any, len(document))
	for k, v := range document {
		if k != key {
			out[k] = v
		}
	}
	return out
}

func encodeSettingsObject(document map[string]any, diags *diag.Diagnostics) jsontypes.Normalized {
	encoded, err := json.Marshal(document)
	if err != nil {
		diags.AddError("Unable to encode settings", err.Error())
		return jsontypes.NewNormalizedNull()
	}
	return jsontypes.NewNormalizedValue(string(encoded))
}

func (r *signOnSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state signOnSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	secrets := secretsToSend(ctx, req.Config, plan, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	before := r.apply(ctx, &plan, secrets, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// An imported resource has no record to add to, and gets none here: what
	// the instance held before Terraform is not something an update can know.
	previous, diags := req.Private.GetKey(ctx, signOnPrivateKey)
	resp.Diagnostics.Append(diags...)
	if previous != nil {
		settings := decodeSettingsObject(plan.SettingsJSON, "settings_json", &resp.Diagnostics)
		private, err := r.record(previous, before, settings, secrets)
		if err != nil {
			resp.Diagnostics.AddError("Unable to record the managed settings", err.Error())
			return
		}
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, signOnPrivateKey, private)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete puts back the fields this resource wrote, and enabled, as they were
// before it took them over. Fields it never managed are not touched, so a
// change someone made to one of them by hand survives the destroy.
func (r *signOnSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	encoded, diags := req.Private.GetKey(ctx, signOnPrivateKey)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if encoded == nil {
		resp.Diagnostics.AddWarning(
			"Left the settings as they are",
			"This resource was imported rather than created, so the provider never recorded what "+
				"these settings held beforehand and cannot restore them. They are unchanged on the "+
				"instance; edit them under "+r.spec.where+" if that is not what you want.",
		)
		return
	}

	var private signOnPrivate
	if err := json.Unmarshal(encoded, &private); err != nil {
		resp.Diagnostics.AddError("Unable to read the recorded previous settings", err.Error())
		return
	}

	_, err := r.client.UpdateSignOnSettings(ctx, r.spec.kind, func(document map[string]any) error {
		for _, at := range append([][]string{{"enabled"}}, private.Managed...) {
			value, had := getPath(private.Prior, at)
			if !had {
				deletePath(document, at)
				continue
			}
			setPath(document, at, value)
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to restore "+r.spec.what,
			fmt.Sprintf("Putting the settings back as they were failed: %s", err),
		)
	}
}

// ImportState adopts whatever the instance holds. The id is ignored: there is
// only one of these. The first read after it fills settings_json with the
// whole document.
func (r *signOnSettingsResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), r.spec.typeName)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, signOnImportedKey, []byte(`true`))...)
}
