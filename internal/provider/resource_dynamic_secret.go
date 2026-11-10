package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const (
	dynamicSecretMethodFederationToken = "federation-token"
	dynamicSecretMethodAssumeRole      = "assume-role"
)

var (
	_ resource.Resource                     = &DynamicSecretResource{}
	_ resource.ResourceWithImportState      = &DynamicSecretResource{}
	_ resource.ResourceWithValidateConfig   = &DynamicSecretResource{}
	_ resource.ResourceWithConfigure        = &DynamicSecretResource{}
	_ resource.ResourceWithConfigValidators = &DynamicSecretResource{}
)

func NewDynamicSecretResource() resource.Resource {
	return &DynamicSecretResource{
		resourceBase[api.ClientV2]{
			conjurComponent(
				"conjur_dynamic_secret",
				CapabilitySafesV2),
		},
	}
}

type DynamicSecretResource struct {
	resourceBase[api.ClientV2]
}

type DynamicSecretResourceModel struct {
	Id          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	SafeName    types.String `tfsdk:"safe_name"`
	Issuer      types.String `tfsdk:"issuer"`
	TTL         types.Int32  `tfsdk:"ttl"`
	Annotations types.Map    `tfsdk:"annotations"`
	Method      types.Object `tfsdk:"method"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

// AWSFederationTokenModel is the schema of the "method.aws_federation_token" SingleNestedAttribute.
type AWSFederationTokenModel struct {
	Region       types.String `tfsdk:"region"`
	InlinePolicy types.String `tfsdk:"inline_policy"`
}

// awsFederationTokenAttrTypes mirrors AWSFederationTokenModel to allow the model to round-trip through types.Object.
var awsFederationTokenAttrTypes = map[string]attr.Type{
	"region":        types.StringType,
	"inline_policy": types.StringType,
}

// AWSAssumeRoleModel is the schema of the "method.aws_assume_role" SingleNestedAttribute.
type AWSAssumeRoleModel struct {
	RoleArn      types.String `tfsdk:"role_arn"`
	Region       types.String `tfsdk:"region"`
	InlinePolicy types.String `tfsdk:"inline_policy"`
}

// awsAssumeRoleAttrTypes mirrors AWSAssumeRoleModel to allow the model to round-trip through types.Object.
var awsAssumeRoleAttrTypes = map[string]attr.Type{
	"role_arn":      types.StringType,
	"region":        types.StringType,
	"inline_policy": types.StringType,
}

// DynamicSecretMethodModel is the schema of the "method" SingleNestedAttribute. The resource should always validate that at most,
// only one of its internal attributes is set. A user must never be allowed to define two different methods at the same time,
// since dynamic secrets in Secrets Manager can have only one issuing method.
type DynamicSecretMethodModel struct {
	AWSFederationToken types.Object `tfsdk:"aws_federation_token"`
	AWSAssumeRole      types.Object `tfsdk:"aws_assume_role"`
}

// dynamicSecretMethodAttrTypes mirrors the schema of DynamicSecretMethodModel to allow the model to round-trip through types.Object.
var dynamicSecretMethodAttrTypes = map[string]attr.Type{
	"aws_federation_token": types.ObjectType{AttrTypes: awsFederationTokenAttrTypes},
	"aws_assume_role":      types.ObjectType{AttrTypes: awsAssumeRoleAttrTypes},
}

// AWSFederationTokenParams is the wire shape of the method_params of the "federation-token" method.
type AWSFederationTokenParams struct {
	Region       string `json:"region"`
	InlinePolicy string `json:"inline_policy"`
}

// AWSAssumeRoleParams is the wire shape of the method_params of the "assume-role" method.
type AWSAssumeRoleParams struct {
	RoleArn      string `json:"role_arn"`
	Region       string `json:"region"`
	InlinePolicy string `json:"inline_policy"`
}

func (d DynamicSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CyberArk Secrets Manager dynamic secret. Lives in a safe of type `dynamic` and, instead of storing a value, issues short-lived credentials through an issuer. Available on Secrets Manager, SaaS only.",
		Attributes: map[string]schema.Attribute{
			"id":        secretIDAttribute("dynamic secret"),
			"name":      secretNameAttribute(),
			"safe_name": secretSafeNameAttribute(),
			"issuer": schema.StringAttribute{
				MarkdownDescription: "The ID of the issuer used to generate the dynamic credentials. It can be changed in place.",
				Required:            true,
			},
			"ttl": schema.Int32Attribute{
				MarkdownDescription: "The lifetime of the issued dynamic credentials, in seconds. Secrets Manager validates it against the issuer's `max_ttl`.",
				Optional:            true,
			},
			"annotations": secretAnnotationsAttribute(),
			"created_at":  secretCreatedAtAttribute(),
			"method": schema.SingleNestedAttribute{
				MarkdownDescription: "Contains the dynamic secret generation configuration. Only one configuration block can be specified at a time inside the `method` block. Valid configurations include `aws_federation_token` and `aws_assume_role`.",
				Required:            true,
				Attributes: map[string]schema.Attribute{
					"aws_federation_token": schema.SingleNestedAttribute{
						MarkdownDescription: "Configuration for issuing dynamic credentials through the federation-token method (AWS).",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"region": schema.StringAttribute{
								MarkdownDescription: "The AWS region in which the AWS service should be accessed.",
								Optional:            true,
							},
							"inline_policy": schema.StringAttribute{
								MarkdownDescription: "An AWS IAM policy document that limits the permissions of the issued credentials. Must be valid JSON; the provider validates only the JSON syntax, and the policy itself is validated by AWS when the credentials are retrieved, not by Secrets Manager. Building it with `jsonencode()` is recommended.",
								Optional:            true,
							},
						},
					},
					"aws_assume_role": schema.SingleNestedAttribute{
						MarkdownDescription: "Configuration for issuing dynamic credentials through the assume-role method (AWS).",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"role_arn": schema.StringAttribute{
								MarkdownDescription: "For the assume-role method, specifies the ARN of the IAM role that will be assumed.",
								Required:            true,
							},
							"region": schema.StringAttribute{
								MarkdownDescription: "The AWS region in which the AWS service should be accessed.",
								Optional:            true,
							},
							"inline_policy": schema.StringAttribute{
								MarkdownDescription: "An AWS IAM policy document that limits the permissions of the issued credentials. Must be valid JSON; the provider validates only the JSON syntax, and the policy itself is validated by AWS when the credentials are retrieved, not by Secrets Manager. Building it with `jsonencode()` is recommended.",
								Optional:            true,
							},
						},
					},
				},
			},
		},
	}
}

func (d DynamicSecretResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(
			path.MatchRoot("method").AtName("aws_federation_token"),
			path.MatchRoot("method").AtName("aws_assume_role"),
		),
	}
}

func (d DynamicSecretResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data DynamicSecretResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateDynamicSecretFields(ctx, &data, &resp.Diagnostics)
}

func (d DynamicSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if d.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data DynamicSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateDynamicSecretFields(ctx, &data, &resp.Diagnostics)
	annotations := mapAsStringMap(ctx, data.Annotations, &resp.Diagnostics)
	method, methodParams, ok := buildDynamicSecretMethod(ctx, data.Method, &resp.Diagnostics)
	if !ok {
		return
	}
	safeName, name := data.SafeName.ValueString(), data.Name.ValueString()
	id := formatSecretID(safeName, name)

	createPayload := conjurapi.DynamicSecretCreate{
		Name:         name,
		Issuer:       data.Issuer.ValueString(),
		TTL:          int(data.TTL.ValueInt32()),
		Method:       method,
		MethodParams: methodParams,
		Annotations:  annotations,
	}
	created, err := d.client.CreateDynamicSecret(safeName, createPayload)
	if err != nil {
		AddSecretCreateError(&resp.Diagnostics, "dynamic secret", id, err)
		return
	}

	if err := parseDynamicSecretResponse(ctx, created, &data); err != nil {
		AddCreatedButUnparsedError(&resp.Diagnostics, "dynamic secret", id, err)
		return
	}
	tflog.Trace(ctx, "created dynamic secret resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (d DynamicSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if d.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data DynamicSecretResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := formatSecretID(data.SafeName.ValueString(), data.Name.ValueString())

	secret, err := d.client.GetDynamicSecretMetadata(data.SafeName.ValueString(), data.Name.ValueString())
	if err != nil {
		handleSecretReadError(ctx, resp, "dynamic secret", id, err)
		return
	}

	if err := parseDynamicSecretResponse(ctx, secret, &data); err != nil {
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf(
			"Unable to parse read dynamic secret response, got error: %s",
			sanitizeServerText(err.Error()),
		))
		return
	}
	tflog.Trace(ctx, "read dynamic secret resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (d DynamicSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if d.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var plan DynamicSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateDynamicSecretFields(ctx, &plan, &resp.Diagnostics)
	annotations := mapAsStringMap(ctx, plan.Annotations, &resp.Diagnostics)
	method, methodParams, ok := buildDynamicSecretMethod(ctx, plan.Method, &resp.Diagnostics)
	if !ok {
		return
	}
	safeName, name := plan.SafeName.ValueString(), plan.Name.ValueString()
	id := formatSecretID(safeName, name)

	updatePayload := conjurapi.DynamicSecretUpdate{
		Issuer:       plan.Issuer.ValueString(),
		TTL:          int(plan.TTL.ValueInt32()),
		Method:       method,
		MethodParams: methodParams,
		Annotations:  annotations,
	}
	updated, err := d.client.ReplaceDynamicSecret(safeName, name, updatePayload)
	if err != nil {
		AddSecretUpdateError(&resp.Diagnostics, "dynamic secret", id, err)
		return
	}

	if err := parseDynamicSecretResponse(ctx, updated, &plan); err != nil {
		AddUpdatedButUnparsedError(&resp.Diagnostics, "dynamic secret", id, err)
		return
	}
	tflog.Trace(ctx, "updated dynamic secret resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (d DynamicSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if d.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	deleteSecret(ctx, d.client, req, resp, "dynamic", "dynamic secret")
}

func (d DynamicSecretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSecretState(ctx, req, resp, "dynamic secret")
}

// validateDynamicSecretFields validates the values that are present: null and unknown values are skipped, since presence is enforced by the schema and the ConfigValidators, and unknown values are resolved only at apply time.
func validateDynamicSecretFields(ctx context.Context, data *DynamicSecretResourceModel, diags *diag.Diagnostics) {
	ValidateNonBlank(data.Name, diags, "Secret name")
	ValidateNonBlank(data.SafeName, diags, "Safe name")
	ValidateNonBlank(data.Issuer, diags, "Issuer")
	// the SDK omits a zero TTL from the request, so it would silently not be applied
	ValidateIntInRange(data.TTL, diags, "TTL", 1, math.MaxInt32)
	ValidateMapElementsNonBlank(data.Annotations, diags, "Secret annotations")

	method := modelFromObject[DynamicSecretMethodModel](ctx, data.Method, diags)
	if method == nil {
		return
	}
	if federation := modelFromObject[AWSFederationTokenModel](ctx, method.AWSFederationToken, diags); federation != nil {
		ValidateNonBlank(federation.Region, diags, "AWS federation token region")
		ValidateNonBlank(federation.InlinePolicy, diags, "AWS federation token inline policy")
		validateInlinePolicyJSON(federation.InlinePolicy, diags, "AWS federation token inline policy")
	}
	if assumeRole := modelFromObject[AWSAssumeRoleModel](ctx, method.AWSAssumeRole, diags); assumeRole != nil {
		ValidateNonBlank(assumeRole.RoleArn, diags, "AWS assume role ARN")
		ValidateNonBlank(assumeRole.Region, diags, "AWS assume role region")
		ValidateNonBlank(assumeRole.InlinePolicy, diags, "AWS assume role inline policy")
		validateInlinePolicyJSON(assumeRole.InlinePolicy, diags, "AWS assume role inline policy")
	}
}

// validateInlinePolicyJSON validates that an inline policy which is present is valid JSON. Null, unknown and blank values are skipped, the latter being reported by ValidateNonBlank.
func validateInlinePolicyJSON(val types.String, diags *diag.Diagnostics, fieldName string) {
	if val.IsNull() || val.IsUnknown() || strings.TrimSpace(val.ValueString()) == "" {
		return
	}
	if !json.Valid([]byte(val.ValueString())) {
		diags.AddError("Invalid value", fmt.Sprintf("%s must be a valid JSON document.", fieldName))
	}
}

// buildDynamicSecretMethod converts the method object into the method name and method_params of the API payload.
// It re-checks the "exactly one method block" invariant, which ValidateConfig skips when the block is unknown at plan time: an error is added to diags when none, or (which should be impossible) both, are set.
// Null and blank optional parameters are omitted, role_arn is always sent for the assume-role method. It reports false (with a diagnostic added) when the apply must not proceed.
func buildDynamicSecretMethod(ctx context.Context, methodObj types.Object, diags *diag.Diagnostics) (string, map[string]any, bool) {
	method := modelFromObject[DynamicSecretMethodModel](ctx, methodObj, diags)
	if diags.HasError() {
		return "", nil, false
	}
	if method == nil {
		diags.AddError("Invalid dynamic secret configuration", "Exactly one method block must be specified (aws_federation_token or aws_assume_role).")
		return "", nil, false
	}
	federation := modelFromObject[AWSFederationTokenModel](ctx, method.AWSFederationToken, diags)
	assumeRole := modelFromObject[AWSAssumeRoleModel](ctx, method.AWSAssumeRole, diags)
	if diags.HasError() {
		return "", nil, false
	}

	switch {
	case federation != nil && assumeRole != nil:
		diags.AddError("Invalid dynamic secret configuration", "Both aws_federation_token and aws_assume_role are set in the method block, which should have been rejected during validation. This is a bug in the provider; please report it to the provider developers.")
		return "", nil, false
	case federation != nil:
		params := map[string]any{}
		setDynamicSecretParam(params, "region", federation.Region)
		setDynamicSecretParam(params, "inline_policy", federation.InlinePolicy)
		return dynamicSecretMethodFederationToken, params, true
	case assumeRole != nil:
		params := map[string]any{"role_arn": assumeRole.RoleArn.ValueString()}
		setDynamicSecretParam(params, "region", assumeRole.Region)
		setDynamicSecretParam(params, "inline_policy", assumeRole.InlinePolicy)
		return dynamicSecretMethodAssumeRole, params, true
	}
	diags.AddError("Invalid dynamic secret configuration", "Exactly one method block must be specified (aws_federation_token or aws_assume_role).")
	return "", nil, false
}

// setDynamicSecretParam sets params[key] to val when val is known, non-null and not blank.
func setDynamicSecretParam(params map[string]any, key string, val types.String) {
	if val.IsNull() || val.IsUnknown() || strings.TrimSpace(val.ValueString()) == "" {
		return
	}
	params[key] = val.ValueString()
}

// methodParamsFromMap converts the generic map[string]any returned by the Conjur API into a typed method params struct by marshaling to JSON and back.
// Unknown keys are ignored, and a value which is not a string is an error.
func methodParamsFromMap[T any](m map[string]any) (T, error) {
	var params T
	b, err := json.Marshal(m)
	if err != nil {
		return params, fmt.Errorf("marshal method params: %w", err)
	}
	if err := json.Unmarshal(b, &params); err != nil {
		return params, fmt.Errorf("unmarshal method params: %w", err)
	}
	return params, nil
}

func awsFederationTokenParamsFromMap(m map[string]any) (AWSFederationTokenParams, error) {
	return methodParamsFromMap[AWSFederationTokenParams](m)
}

func awsAssumeRoleParamsFromMap(m map[string]any) (AWSAssumeRoleParams, error) {
	return methodParamsFromMap[AWSAssumeRoleParams](m)
}

// dynamicSecretMethodObject converts the method and method_params of a response into the method object, with the block of the other method set to null.
// An inline policy keeps the formatting it has in prior (the method object from the state or the plan, null after an import) when it is semantically equal to the one from the server.
func dynamicSecretMethodObject(ctx context.Context, params conjurapi.DynamicParams, prior types.Object) (types.Object, error) {
	var priorFederation *AWSFederationTokenModel
	var priorAssumeRole *AWSAssumeRoleModel
	var ignored diag.Diagnostics
	if priorMethod := modelFromObject[DynamicSecretMethodModel](ctx, prior, &ignored); priorMethod != nil {
		priorFederation = modelFromObject[AWSFederationTokenModel](ctx, priorMethod.AWSFederationToken, &ignored)
		priorAssumeRole = modelFromObject[AWSAssumeRoleModel](ctx, priorMethod.AWSAssumeRole, &ignored)
	}

	federationObj, assumeRoleObj := types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes)
	var diags diag.Diagnostics
	switch params.Method {
	case dynamicSecretMethodFederationToken:
		p, err := awsFederationTokenParamsFromMap(params.MethodParams)
		if err != nil {
			return types.ObjectNull(dynamicSecretMethodAttrTypes), err
		}
		priorPolicy := types.StringNull()
		if priorFederation != nil {
			priorPolicy = priorFederation.InlinePolicy
		}
		federationObj, diags = types.ObjectValueFrom(ctx, awsFederationTokenAttrTypes, AWSFederationTokenModel{
			Region:       emptyStringAsNull(p.Region),
			InlinePolicy: preferPriorJSONString(priorPolicy, emptyStringAsNull(p.InlinePolicy)),
		},
		)
	case dynamicSecretMethodAssumeRole:
		p, err := awsAssumeRoleParamsFromMap(params.MethodParams)
		if err != nil {
			return types.ObjectNull(dynamicSecretMethodAttrTypes), err
		}
		priorPolicy := types.StringNull()
		if priorAssumeRole != nil {
			priorPolicy = priorAssumeRole.InlinePolicy
		}
		assumeRoleObj, diags = types.ObjectValueFrom(ctx, awsAssumeRoleAttrTypes, AWSAssumeRoleModel{
			RoleArn:      types.StringValue(p.RoleArn),
			Region:       emptyStringAsNull(p.Region),
			InlinePolicy: preferPriorJSONString(priorPolicy, emptyStringAsNull(p.InlinePolicy)),
		},
		)
	default:
		return types.ObjectNull(dynamicSecretMethodAttrTypes), fmt.Errorf(
			"unsupported dynamic secret method %q: this provider version only supports %q and %q",
			sanitizeServerText(params.Method),
			dynamicSecretMethodFederationToken,
			dynamicSecretMethodAssumeRole,
		)
	}
	if diags.HasError() {
		return types.ObjectNull(dynamicSecretMethodAttrTypes), fmt.Errorf("building method block value: %v", diags)
	}

	obj, diags := types.ObjectValueFrom(ctx, dynamicSecretMethodAttrTypes, DynamicSecretMethodModel{
		AWSFederationToken: federationObj,
		AWSAssumeRole:      assumeRoleObj,
	})
	if diags.HasError() {
		return types.ObjectNull(dynamicSecretMethodAttrTypes), fmt.Errorf("building method value: %v", diags)
	}
	return obj, nil
}

// parseDynamicSecretResponse copies a server response into data. data.SafeName and data.Name must already hold the requested values, and data.Method the prior method (null after an import).
// The ID is built from them, and the name and safe in the response are not read. data is left untouched when an error is returned.
func parseDynamicSecretResponse(ctx context.Context, secret *conjurapi.DynamicSecret, data *DynamicSecretResourceModel) error {
	if secret == nil {
		return fmt.Errorf("the response is empty")
	}
	safeName, name := data.SafeName.ValueString(), data.Name.ValueString()

	annotations, err := secretAnnotationsFromResponse(ctx, secret.Annotations)
	if err != nil {
		return err
	}

	ttl := types.Int32Null()
	if secret.DynamicParams.TTL != nil {
		if *secret.DynamicParams.TTL < math.MinInt32 || *secret.DynamicParams.TTL > math.MaxInt32 {
			return fmt.Errorf("ttl %d in the response is out of range", *secret.DynamicParams.TTL)
		}
		ttl = types.Int32Value(int32(*secret.DynamicParams.TTL))
	}

	method, err := dynamicSecretMethodObject(ctx, secret.DynamicParams, data.Method)
	if err != nil {
		return err
	}

	data.Id = types.StringValue(formatSecretID(safeName, name))
	data.Issuer = emptyStringAsNull(secret.DynamicParams.Issuer)
	data.TTL = ttl
	data.Annotations = annotations
	data.Method = method
	data.CreatedAt = emptyStringAsNull(secret.CreatedAt)
	return nil
}
