package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                   = &AuthenticatorResource{}
	_ resource.ResourceWithImportState    = &AuthenticatorResource{}
	_ resource.ResourceWithConfigure      = &AuthenticatorResource{}
	_ resource.ResourceWithValidateConfig = &AuthenticatorResource{}
)

func NewAuthenticatorResource() resource.Resource {
	return &AuthenticatorResource{
		resourceBase[api.ClientV2]{
			conjurComponent(
				"conjur_authenticator",
				CapabilityCoreV2,
			),
		},
	}
}

// AuthenticatorResource defines the resource implementation.
type AuthenticatorResource struct {
	resourceBase[api.ClientV2]
}

// AuthenticatorResourceModel describes the resource data model.
type AuthenticatorResourceModel struct {
	Type        types.String `tfsdk:"type"`
	Name        types.String `tfsdk:"name"`
	Subtype     types.String `tfsdk:"subtype"`
	Enabled     types.Bool   `tfsdk:"enabled"`
	Owner       types.Object `tfsdk:"owner"`
	Data        types.Object `tfsdk:"data"`
	Annotations types.Map    `tfsdk:"annotations"`
}

var authenticatorIdentityAttrTypes = map[string]attr.Type{
	"identity_path":      types.StringType,
	"token_app_property": types.StringType,
	"claim_aliases":      types.MapType{ElemType: types.StringType},
	"enforced_claims":    types.ListType{ElemType: types.StringType},
}

var authenticatorDataAttrTypes = map[string]attr.Type{
	"audience":    types.StringType,
	"jwks_uri":    types.StringType,
	"issuer":      types.StringType,
	"ca_cert":     types.StringType,
	"public_keys": types.StringType,
	"identity":    types.ObjectType{AttrTypes: authenticatorIdentityAttrTypes},
}

type AuthenticatorDataModel struct {
	Audience   types.String `tfsdk:"audience"`
	JwksURI    types.String `tfsdk:"jwks_uri"`
	Issuer     types.String `tfsdk:"issuer"`
	CACert     types.String `tfsdk:"ca_cert"`
	PublicKeys types.String `tfsdk:"public_keys"`
	Identity   types.Object `tfsdk:"identity"`
}

type AuthenticatorIdentityModel struct {
	IdentityPath     types.String `tfsdk:"identity_path"`
	TokenAppProperty types.String `tfsdk:"token_app_property"`
	ClaimAliases     types.Map    `tfsdk:"claim_aliases"`
	EnforcedClaims   types.List   `tfsdk:"enforced_claims"`
}

func (r *AuthenticatorResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CyberArk Secrets Manager authenticator resource",

		Attributes: map[string]schema.Attribute{
			"type": schema.StringAttribute{
				MarkdownDescription: "The authenticator type (e.g., jwt, ldap, oidc)",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the authenticator",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"subtype": schema.StringAttribute{
				MarkdownDescription: "Authenticator subtype (e.g., github)",
				Optional:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the authenticator is enabled",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"annotations": schema.MapAttribute{
				MarkdownDescription: "Key-value annotations for the authenticator",
				Optional:            true,
				ElementType:         types.StringType,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplace(),
				},
			},
			"owner": schema.SingleNestedAttribute{
				MarkdownDescription: "Owner of the authenticator",
				Optional:            true,
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{
						MarkdownDescription: "Owner kind (user, group, etc.)",
						Optional:            true,
						Computed:            true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
					"id": schema.StringAttribute{
						MarkdownDescription: "Owner identifier",
						Optional:            true,
						Computed:            true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
				},
			},
			"data": schema.SingleNestedAttribute{
				MarkdownDescription: "Authenticator configuration data",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"audience": schema.StringAttribute{
						MarkdownDescription: "JWT audience",
						Optional:            true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
					"jwks_uri": schema.StringAttribute{
						MarkdownDescription: "JWKS URI",
						Optional:            true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
					"issuer": schema.StringAttribute{
						Optional: true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
					"ca_cert": schema.StringAttribute{
						MarkdownDescription: "CA certificate",
						Optional:            true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
					"public_keys": schema.StringAttribute{
						MarkdownDescription: "Inline JWKS as a JSON string, e.g. `jsonencode({type = \"jwks\", value = {keys = [...]}})`. A hand-written JSON string is accepted too.",
						Optional:            true,
						PlanModifiers: []planmodifier.String{
							stringplanmodifier.RequiresReplace(),
						},
					},
					"identity": schema.SingleNestedAttribute{
						MarkdownDescription: "Identity configuration",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"identity_path": schema.StringAttribute{
								MarkdownDescription: "Identity path",
								Optional:            true,
								PlanModifiers: []planmodifier.String{
									stringplanmodifier.RequiresReplace(),
								},
							},
							"token_app_property": schema.StringAttribute{
								MarkdownDescription: "Token app property",
								Optional:            true,
								PlanModifiers: []planmodifier.String{
									stringplanmodifier.RequiresReplace(),
								},
							},
							"claim_aliases": schema.MapAttribute{
								MarkdownDescription: "Claim aliases mapping",
								Optional:            true,
								ElementType:         types.StringType,
								PlanModifiers: []planmodifier.Map{
									mapplanmodifier.RequiresReplace(),
								},
							},
							"enforced_claims": schema.ListAttribute{
								MarkdownDescription: "List of enforced claims",
								Optional:            true,
								ElementType:         types.StringType,
								PlanModifiers: []planmodifier.List{
									listplanmodifier.RequiresReplace(),
								},
							},
						},
					},
				},
			},
		},
	}
}

func (r *AuthenticatorResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data AuthenticatorResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ValidateContainedIn(data.Type, &resp.Diagnostics, "Authenticator type", []string{"jwt", "aws_iam", "certificate"}, false)
	ValidateNonBlank(data.Name, &resp.Diagnostics, "Authenticator name")
	ValidateContainedIn(data.Subtype, &resp.Diagnostics, "Authenticator subtype", []string{"gitlab", "github_actions", "kubernetes", "jenkins"}, true)
}

func (r *AuthenticatorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data AuthenticatorResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	newAuthenticator := r.buildAuthenticatorPayload(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	authenticatorResp, err := r.client.CreateAuthenticator(newAuthenticator)
	if err != nil {
		AddCreateError(&resp.Diagnostics, "authenticator", data.Type.ValueString()+":"+data.Name.ValueString(), err)
		return
	}

	r.parseAuthenticatorResponse(ctx, authenticatorResp, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Trace(ctx, "created authenticator resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AuthenticatorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data AuthenticatorResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	authenticatorResponse, err := r.client.GetAuthenticator(data.Type.ValueString(), data.Name.ValueString())
	if err != nil {
		AddClientError(&resp.Diagnostics, "read", "authenticator", data.Type.ValueString()+":"+data.Name.ValueString(), err)
		return
	}

	r.parseAuthenticatorResponse(ctx, authenticatorResponse, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Trace(ctx, "read authenticator resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)

}

func (r *AuthenticatorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data AuthenticatorResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state AuthenticatorResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.EnableAuthenticator(data.Type.ValueString(), data.Name.ValueString(), data.Enabled.ValueBool())
	if err != nil {
		resp.Diagnostics.AddWarning("Unable to update the authenticator", fmt.Sprintf("Could not update authenticator for %q: %s", data.Name.ValueString(), err))
	}

	data.Owner = state.Owner // Owner may be set in state via the API response, but not reflected in HCL data so we set it manually

	tflog.Trace(ctx, "updated authenticator resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AuthenticatorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data AuthenticatorResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteAuthenticator(data.Type.ValueString(), data.Name.ValueString())
	if err != nil {
		AddClientError(&resp.Diagnostics, "delete", "authenticator", data.Type.ValueString()+":"+data.Name.ValueString(), err)
		return
	}

	tflog.Trace(ctx, "deleted authenticator resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AuthenticatorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, ":", 2)
	if len(parts) != 2 {
		resp.Diagnostics.AddError(
			"Unexpected Import Identifier",
			"Expected format: <type>:<name>",
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("type"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), parts[1])...)
}

// buildAuthenticatorPayload maps the resource model to an API payload. All
// failures are reported through diagnostics; callers must check it before using
// the result.
func (r *AuthenticatorResource) buildAuthenticatorPayload(ctx context.Context, data *AuthenticatorResourceModel, diagnostics *diag.Diagnostics) *conjurapi.AuthenticatorBase {
	authenticator := conjurapi.AuthenticatorBase{
		Type: data.Type.ValueString(),
		Name: data.Name.ValueString(),
	}

	// Top level optional fields (only set if not null/unknown)
	if strPtr := valueStringPtr(data.Subtype); strPtr != nil {
		authenticator.Subtype = strPtr
	}
	if boolPtr := valueBoolPtr(data.Enabled); boolPtr != nil {
		authenticator.Enabled = boolPtr
	}

	owner, ownerDiags := ownerFromObject(data.Owner)
	diagnostics.Append(ownerDiags...)
	if owner != nil {
		authenticator.Owner = &conjurapi.AuthOwner{Kind: owner.Kind, ID: owner.Id}
	}

	if authenticatorData := buildDataPayload(ctx, data.Data, diagnostics); len(authenticatorData) > 0 {
		authenticator.Data = authenticatorData
	}

	if anns := mapAsStringMap(ctx, data.Annotations, diagnostics); len(anns) > 0 {
		authenticator.Annotations = anns
	}

	return &authenticator
}

// buildDataPayload creates a nested Authenticator.Data object if provided
func buildDataPayload(ctx context.Context, obj types.Object, diagnostics *diag.Diagnostics) map[string]interface{} {
	d := modelFromObject[AuthenticatorDataModel](ctx, obj, diagnostics)
	if d == nil {
		return nil
	}

	payload := map[string]any{}
	addIfNotNull(payload, "audience", d.Audience)
	addIfNotNull(payload, "jwks_uri", d.JwksURI)
	addIfNotNull(payload, "issuer", d.Issuer)
	addIfNotNull(payload, "ca_cert", d.CACert)

	if isSet(d.PublicKeys) {
		var obj any
		if err := json.Unmarshal([]byte(d.PublicKeys.ValueString()), &obj); err != nil {
			diagnostics.AddAttributeError(path.Root("data").AtName("public_keys"), "Invalid public_keys", fmt.Sprintf("invalid JSON in public_keys: %s", err))
		} else {
			payload["public_keys"] = obj
		}
	}

	if id := buildIdentityPayload(ctx, d.Identity, diagnostics); len(id) > 0 {
		payload["identity"] = id
	}

	return payload
}

// buildIdentityPayload creates a nested Authenticator.Data.Identity object if provided
func buildIdentityPayload(ctx context.Context, obj types.Object, diagnostics *diag.Diagnostics) map[string]interface{} {
	identity := modelFromObject[AuthenticatorIdentityModel](ctx, obj, diagnostics)
	if identity == nil {
		return nil
	}
	payload := map[string]any{}

	addIfNotNull(payload, "identity_path", identity.IdentityPath)
	addIfNotNull(payload, "token_app_property", identity.TokenAppProperty)

	if aliases := mapAsStringMap(ctx, identity.ClaimAliases, diagnostics); len(aliases) > 0 {
		payload["claim_aliases"] = aliases
	}
	if claims := listAsStrings(ctx, identity.EnforcedClaims, diagnostics); len(claims) > 0 {
		payload["enforced_claims"] = claims
	}
	return payload
}

// parseAuthenticatorResponse maps the API response to the resource model
func (r *AuthenticatorResource) parseAuthenticatorResponse(ctx context.Context, authenticator *conjurapi.AuthenticatorResponse, data *AuthenticatorResourceModel, diagnostics *diag.Diagnostics) {
	data.Type = types.StringValue(authenticator.Type)
	data.Name = types.StringValue(authenticator.Name)
	data.Subtype = stringOrNull(authenticator.Subtype)
	data.Enabled = boolOrNull(authenticator.Enabled)

	if authenticator.Owner != nil {
		ownerAttrs := map[string]attr.Value{
			"kind": types.StringValue(authenticator.Owner.Kind),
			"id":   types.StringValue(authenticator.Owner.ID),
		}
		data.Owner = types.ObjectValueMust(map[string]attr.Type{
			"kind": types.StringType,
			"id":   types.StringType,
		}, ownerAttrs)
	} else {
		data.Owner = types.ObjectNull(map[string]attr.Type{
			"kind": types.StringType,
			"id":   types.StringType,
		})
	}

	data.Data = parseDataFromMap(ctx, authenticator.Data, diagnostics)

	// The API omits an empty annotations map on the wire the same way it omits
	// a genuinely absent one, so a nil response can't be told apart from
	// "nothing to report here" - only overwrite data.Annotations when the API
	// actually returned something, and otherwise leave whatever the caller
	// already populated it with (the planned value on Create, the prior state
	// on Read) so a planned `annotations = {}` survives instead of getting
	// forced to null and tripping Terraform's "inconsistent result" check.
	if authenticator.Annotations != nil {
		mv, diags := types.MapValueFrom(ctx, types.StringType, authenticator.Annotations)
		diagnostics.Append(diags...)
		data.Annotations = mv
	}
}

// parseDataFromMap maps the API response nested Authenticator.Data object to the resource model
func parseDataFromMap(ctx context.Context, data map[string]any, diagnostics *diag.Diagnostics) types.Object {
	null := types.ObjectNull(authenticatorDataAttrTypes)
	if data == nil {
		return null
	}

	authenticatorData := &AuthenticatorDataModel{
		Audience: stringFromMap(data, "audience"),
		JwksURI:  stringFromMap(data, "jwks_uri"),
		Issuer:   stringFromMap(data, "issuer"),
		CACert:   stringFromMap(data, "ca_cert"),
	}

	if pk, ok := data["public_keys"]; ok {
		raw, err := json.Marshal(pk)
		if err != nil {
			diagnostics.AddAttributeError(path.Root("data").AtName("public_keys"), "Invalid public_keys in API response", fmt.Sprintf("invalid JSON in public_keys: %s", err))
			return null
		}
		authenticatorData.PublicKeys = types.StringValue(string(raw))
	} else {
		authenticatorData.PublicKeys = types.StringNull()
	}

	authenticatorData.Identity = parseIdentityFromMap(ctx, data, diagnostics)

	obj, diags := types.ObjectValueFrom(ctx, authenticatorDataAttrTypes, authenticatorData)
	diagnostics.Append(diags...)
	return obj
}

// parseIdentityFromMap maps the API response nested Authenticator.Data.Identity object to the resource model
func parseIdentityFromMap(ctx context.Context, data map[string]any, diagnostics *diag.Diagnostics) types.Object {
	raw, ok := data["identity"].(map[string]any)
	if !ok {
		return types.ObjectNull(authenticatorIdentityAttrTypes)
	}

	im := AuthenticatorIdentityModel{
		IdentityPath:     stringFromMap(raw, "identity_path"),
		TokenAppProperty: stringFromMap(raw, "token_app_property"),
		ClaimAliases:     types.MapNull(types.StringType),
		EnforcedClaims:   types.ListNull(types.StringType),
	}

	if aliases, ok := raw["claim_aliases"].(map[string]any); ok {
		aliasMap := make(map[string]string, len(aliases))
		for k, v := range aliases {
			if str, ok := v.(string); ok {
				aliasMap[k] = str
			}
		}
		mv, diags := types.MapValueFrom(ctx, types.StringType, aliasMap)
		diagnostics.Append(diags...)
		im.ClaimAliases = mv
	}
	if enforced, ok := raw["enforced_claims"].([]any); ok {
		var claims []string
		for _, v := range enforced {
			if str, ok := v.(string); ok {
				claims = append(claims, str)
			}
		}
		lv, diags := types.ListValueFrom(ctx, types.StringType, claims)
		diagnostics.Append(diags...)
		im.EnforcedClaims = lv
	}
	obj, diags := types.ObjectValueFrom(ctx, authenticatorIdentityAttrTypes, im)
	diagnostics.Append(diags...)
	return obj
}

func addIfNotNull(m map[string]any, key string, v types.String) {
	if isSet(v) {
		m[key] = v.ValueString()
	}
}

func stringFromMap(m map[string]any, key string) types.String {
	if val, ok := m[key].(string); ok {
		return types.StringValue(val)
	}
	return types.StringNull()
}
