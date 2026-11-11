package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/conjur-api-go/conjurapi/contract"
	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api/mocks"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	dsPolicy       = `{"Version":"2012-10-17","Statement":[]}`
	dsPrettyPolicy = "{\n  \"Statement\": [],\n  \"Version\": \"2012-10-17\"\n}"
	dsOtherPolicy  = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow"}]}`
	dsRoleArn      = "arn:aws:iam::123456789012:role/my-role"
)

// getDynamicSecretTestSchema returns the schema used to build tfsdk.Plan / tfsdk.State / tfsdk.Config in tests.
func getDynamicSecretTestSchema() schema.Schema {
	var resp resource.SchemaResponse
	NewDynamicSecretResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func newTestDynamicSecretResource(client api.ClientV2) *DynamicSecretResource {
	r := NewDynamicSecretResource().(*DynamicSecretResource)
	r.client = client
	return r
}

// dsFederationMethod builds a method object with only the aws_federation_token block set.
func dsFederationMethod(region, inlinePolicy types.String) types.Object {
	return types.ObjectValueMust(dynamicSecretMethodAttrTypes, map[string]attr.Value{
		"aws_federation_token": types.ObjectValueMust(awsFederationTokenAttrTypes, map[string]attr.Value{"region": region, "inline_policy": inlinePolicy}),
		"aws_assume_role":      types.ObjectNull(awsAssumeRoleAttrTypes),
	})
}

// dsAssumeRoleMethod builds a method object with only the aws_assume_role block set.
func dsAssumeRoleMethod(roleArn, region, inlinePolicy types.String) types.Object {
	return types.ObjectValueMust(dynamicSecretMethodAttrTypes, map[string]attr.Value{
		"aws_federation_token": types.ObjectNull(awsFederationTokenAttrTypes),
		"aws_assume_role":      types.ObjectValueMust(awsAssumeRoleAttrTypes, map[string]attr.Value{"role_arn": roleArn, "region": region, "inline_policy": inlinePolicy}),
	})
}

// dsMethodWith builds a method object from the given blocks.
func dsMethodWith(federation, assumeRole types.Object) types.Object {
	return types.ObjectValueMust(dynamicSecretMethodAttrTypes, map[string]attr.Value{"aws_federation_token": federation, "aws_assume_role": assumeRole})
}

// dynamicSecretTestModel is a fully known model as it is held in the state.
func dynamicSecretTestModel() DynamicSecretResourceModel {
	return DynamicSecretResourceModel{
		Id:          types.StringValue("my-safe/my-secret"),
		Name:        types.StringValue("my-secret"),
		SafeName:    types.StringValue("my-safe"),
		Issuer:      types.StringValue("my-issuer"),
		TTL:         types.Int32Value(3600),
		Annotations: testAnnotations("env", "prod"),
		Method:      dsFederationMethod(types.StringValue("us-east-1"), types.StringValue(dsPolicy)),
		CreatedAt:   types.StringValue("2026-01-02T03:04:05Z"),
	}
}

// dynamicSecretPlannedCreateModel is the model Terraform plans for a creation: the computed attributes are unknown.
func dynamicSecretPlannedCreateModel() DynamicSecretResourceModel {
	data := dynamicSecretTestModel()
	data.Id, data.CreatedAt = types.StringUnknown(), types.StringUnknown()
	return data
}

// dynamicSecretModelWith returns the test model adjusted by change.
func dynamicSecretModelWith(base DynamicSecretResourceModel, change func(*DynamicSecretResourceModel)) DynamicSecretResourceModel {
	if change != nil {
		change(&base)
	}
	return base
}

func dynamicSecretServerResponse() *conjurapi.DynamicSecret {
	return &conjurapi.DynamicSecret{
		Name:          "my-secret",
		Annotations:   map[string]string{"env": "prod"},
		DynamicParams: conjurapi.DynamicParams{Issuer: "my-issuer", IssuerType: "aws", Method: "federation-token", TTL: new(3600), MethodParams: map[string]any{"region": "us-east-1", "inline_policy": dsPolicy}},
		CreatedAt:     "2026-01-02T03:04:05Z",
		Replicated:    new(false),
		Safe:          &conjurapi.SafeDetails{Type: "dynamic", Name: "my-safe"},
	}
}

func dynamicSecretResponseWith(change func(*conjurapi.DynamicSecret)) *conjurapi.DynamicSecret {
	s := dynamicSecretServerResponse()
	if change != nil {
		change(s)
	}
	return s
}

func dynamicSecretConfig(data DynamicSecretResourceModel) tfsdk.Config {
	plan := newPlanWithSchema(getDynamicSecretTestSchema())
	plan.Set(context.Background(), &data)
	return tfsdk.Config{Raw: plan.Raw, Schema: getDynamicSecretTestSchema()}
}

func dynamicSecretPlan(data DynamicSecretResourceModel) tfsdk.Plan {
	plan := newPlanWithSchema(getDynamicSecretTestSchema())
	plan.Set(context.Background(), &data)
	return plan
}

func runDynamicSecretCreate(r *DynamicSecretResource, planned DynamicSecretResourceModel) *resource.CreateResponse {
	req := resource.CreateRequest{Plan: dynamicSecretPlan(planned), Config: dynamicSecretConfig(planned)}
	resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getDynamicSecretTestSchema().Type().TerraformType(context.Background()), nil), Schema: getDynamicSecretTestSchema()}}
	r.Create(context.Background(), req, resp)
	return resp
}

func runDynamicSecretRead(r *DynamicSecretResource, data DynamicSecretResourceModel) *resource.ReadResponse {
	return runResourceRead(r, getDynamicSecretTestSchema(), &data)
}

func runDynamicSecretUpdate(r *DynamicSecretResource, prior, planned DynamicSecretResourceModel) *resource.UpdateResponse {
	req := resource.UpdateRequest{Plan: dynamicSecretPlan(planned), State: newStateWithSchema(getDynamicSecretTestSchema()), Config: dynamicSecretConfig(planned)}
	req.State.Set(context.Background(), &prior)
	resp := &resource.UpdateResponse{State: tfsdk.State{Raw: req.State.Raw.Copy(), Schema: getDynamicSecretTestSchema()}}
	r.Update(context.Background(), req, resp)
	return resp
}

func runDynamicSecretDelete(r *DynamicSecretResource, data DynamicSecretResourceModel) *resource.DeleteResponse {
	return runResourceDelete(r, getDynamicSecretTestSchema(), &data)
}

// dynamicSecretUpdatePlanned builds the model Terraform plans for an update of prior: id and created_at are carried over from the state by UseStateForUnknown, and change is applied on top.
func dynamicSecretUpdatePlanned(prior DynamicSecretResourceModel, change func(*DynamicSecretResourceModel)) DynamicSecretResourceModel {
	data := prior
	if change != nil {
		change(&data)
	}
	return data
}

// dynamicSecretUpdateMatches compares update payloads, treating nil and empty maps as equal, as both are omitted from the request body.
func dynamicSecretUpdateMatches(got, want conjurapi.DynamicSecretUpdate) bool {
	if len(got.Annotations) == 0 && len(want.Annotations) == 0 {
		got.Annotations, want.Annotations = nil, nil
	}
	if len(got.MethodParams) == 0 && len(want.MethodParams) == 0 {
		got.MethodParams, want.MethodParams = nil, nil
	}
	return reflect.DeepEqual(got, want)
}

// dynamicSecretCreateMatches compares create payloads, treating nil and empty maps as equal.
func dynamicSecretCreateMatches(got, want conjurapi.DynamicSecretCreate) bool {
	if len(got.Annotations) == 0 && len(want.Annotations) == 0 {
		got.Annotations, want.Annotations = nil, nil
	}
	if len(got.MethodParams) == 0 && len(want.MethodParams) == 0 {
		got.MethodParams, want.MethodParams = nil, nil
	}
	return reflect.DeepEqual(got, want)
}

// TestDynamicSecretResource_Metadata verifies the resource type name.
func TestDynamicSecretResource_Metadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewDynamicSecretResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "conjur"}, resp)
	assert.Equal(t, "conjur_dynamic_secret", resp.TypeName)
}

// TestDynamicSecretResource_Schema pins the attribute flags and plan modifiers, and that the model and the schema agree on every attribute.
func TestDynamicSecretResource_Schema(t *testing.T) {
	ctx := context.Background()
	s := getDynamicSecretTestSchema()
	requiresReplace := stringplanmodifier.RequiresReplace().Description(ctx)
	hasStringModifier := func(attribute schema.StringAttribute, description string) bool {
		for _, m := range attribute.PlanModifiers {
			if m.Description(ctx) == description {
				return true
			}
		}
		return false
	}

	t.Run("id and created_at are carried over from the state", func(t *testing.T) {
		for _, name := range []string{"id", "created_at"} {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, hasStringModifier(attribute, stringplanmodifier.UseStateForUnknown().Description(ctx)), name)
		}
	})

	t.Run("model tags match the schema attributes", func(t *testing.T) {
		tags := map[string]bool{}
		typ := reflect.TypeFor[DynamicSecretResourceModel]()
		for field := range typ.Fields() {
			tags[field.Tag.Get("tfsdk")] = true
		}
		for name := range s.Attributes {
			assert.True(t, tags[name], "schema attribute %q has no model field", name)
		}
		for tag := range tags {
			assert.Contains(t, s.Attributes, tag, "model tag %q has no schema attribute", tag)
		}
		assert.Len(t, tags, len(s.Attributes))
	})

	t.Run("method attribute types match the schema", func(t *testing.T) {
		method, ok := s.Attributes["method"].(schema.SingleNestedAttribute)
		require.True(t, ok)
		assert.True(t, method.Required)
		assert.Equal(t, types.ObjectType{AttrTypes: dynamicSecretMethodAttrTypes}, method.GetType())
	})

	for _, name := range []string{"id", "created_at"} {
		t.Run(name, func(t *testing.T) {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, attribute.Computed)
			assert.False(t, attribute.Required)
			assert.False(t, attribute.Optional)
		})
	}

	for _, name := range []string{"name", "safe_name"} {
		t.Run(name, func(t *testing.T) {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, attribute.Required)
			assert.True(t, hasStringModifier(attribute, requiresReplace))
		})
	}

	t.Run("issuer is required and updatable in place", func(t *testing.T) {
		attribute, ok := s.Attributes["issuer"].(schema.StringAttribute)
		require.True(t, ok)
		assert.True(t, attribute.Required)
		assert.False(t, attribute.Optional)
		assert.False(t, attribute.Computed)
		assert.False(t, hasStringModifier(attribute, requiresReplace))
	})

	t.Run("ttl", func(t *testing.T) {
		attribute, ok := s.Attributes["ttl"].(schema.Int32Attribute)
		require.True(t, ok)
		assert.True(t, attribute.Optional)
		assert.False(t, attribute.Computed)
	})
}

// TestDynamicSecretResource_ValidateConfig is the place where the dynamic secret validation rules are tested: blank, null and unknown values of every validated attribute.
func TestDynamicSecretResource_ValidateConfig(t *testing.T) {
	str := types.StringValue
	base := func(change func(*DynamicSecretResourceModel)) DynamicSecretResourceModel {
		return dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), change)
	}
	fed := func(region, policy types.String) func(*DynamicSecretResourceModel) {
		return func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(region, policy) }
	}
	assume := func(role, region, policy types.String) func(*DynamicSecretResourceModel) {
		return func(d *DynamicSecretResourceModel) { d.Method = dsAssumeRoleMethod(role, region, policy) }
	}
	tests := []struct {
		name          string
		data          DynamicSecretResourceModel
		errorContains []string
	}{
		{name: "valid federation config", data: base(nil)},
		{name: "valid assume-role config", data: base(assume(str(dsRoleArn), str("us-east-1"), str(dsPolicy)))},
		{name: "minimal config", data: base(func(d *DynamicSecretResourceModel) {
			d.TTL, d.Annotations, d.Method = types.Int32Null(), types.MapNull(types.StringType), dsFederationMethod(types.StringNull(), types.StringNull())
		})},
		{name: "minimal assume-role config", data: base(assume(str(dsRoleArn), types.StringNull(), types.StringNull()))},

		{name: "empty name", data: base(func(d *DynamicSecretResourceModel) { d.Name = str("") }), errorContains: []string{"Secret name cannot be empty."}},
		{name: "whitespace-only name", data: base(func(d *DynamicSecretResourceModel) { d.Name = str(" \t ") }), errorContains: []string{"Secret name cannot be empty."}},
		{name: "null name is left to the framework", data: base(func(d *DynamicSecretResourceModel) { d.Name = types.StringNull() })},
		{name: "unknown name", data: base(func(d *DynamicSecretResourceModel) { d.Name = types.StringUnknown() })},
		{name: "empty safe_name", data: base(func(d *DynamicSecretResourceModel) { d.SafeName = str("") }), errorContains: []string{"Safe name cannot be empty."}},
		{name: "unknown safe_name", data: base(func(d *DynamicSecretResourceModel) { d.SafeName = types.StringUnknown() })},
		{name: "empty issuer", data: base(func(d *DynamicSecretResourceModel) { d.Issuer = str("") }), errorContains: []string{"Issuer cannot be empty."}},
		{name: "whitespace-only issuer", data: base(func(d *DynamicSecretResourceModel) { d.Issuer = str("  ") }), errorContains: []string{"Issuer cannot be empty."}},
		{name: "null issuer is left to the framework", data: base(func(d *DynamicSecretResourceModel) { d.Issuer = types.StringNull() })},
		{name: "unknown issuer", data: base(func(d *DynamicSecretResourceModel) { d.Issuer = types.StringUnknown() })},

		{name: "ttl of 1", data: base(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(1) })},
		{name: "max ttl", data: base(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(math.MaxInt32) })},
		{name: "zero ttl", data: base(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(0) }), errorContains: []string{"TTL must be between 1 and 2147483647 (inclusive). Got: 0"}},
		{name: "negative ttl", data: base(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(-5) }), errorContains: []string{"TTL must be between 1 and"}},
		{name: "null ttl", data: base(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Null() })},
		{name: "unknown ttl", data: base(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Unknown() })},

		{name: "annotations normal", data: base(func(d *DynamicSecretResourceModel) {
			d.Annotations = testAnnotations("env", "prod", "my key", "my value")
		})},
		{name: "annotation empty value", data: base(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("env", "") }), errorContains: []string{"Secret annotations value cannot be empty."}},
		{name: "annotation whitespace-only key", data: base(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("  ", "x") }), errorContains: []string{"Secret annotations key cannot be empty."}},
		{name: "annotation null value", data: base(func(d *DynamicSecretResourceModel) {
			d.Annotations = types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringNull()})
		}), errorContains: []string{`Secret annotations value for key "env" cannot be null.`}},
		{name: "annotation unknown value", data: base(func(d *DynamicSecretResourceModel) {
			d.Annotations = types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringUnknown()})
		})},
		{name: "annotations null map", data: base(func(d *DynamicSecretResourceModel) { d.Annotations = types.MapNull(types.StringType) })},
		{name: "annotations unknown map", data: base(func(d *DynamicSecretResourceModel) { d.Annotations = types.MapUnknown(types.StringType) })},

		{name: "method unknown", data: base(func(d *DynamicSecretResourceModel) { d.Method = types.ObjectUnknown(dynamicSecretMethodAttrTypes) })},
		{name: "method null is left to the framework", data: base(func(d *DynamicSecretResourceModel) { d.Method = types.ObjectNull(dynamicSecretMethodAttrTypes) })},
		{name: "both blocks null", data: base(func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes))
		})},
		{name: "federation block unknown", data: base(func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectUnknown(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes))
		})},
		{name: "assume-role block unknown", data: base(func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectUnknown(awsAssumeRoleAttrTypes))
		})},

		{name: "federation empty region", data: base(fed(str(""), str(dsPolicy))), errorContains: []string{"AWS federation token region cannot be empty."}},
		{name: "federation whitespace-only region", data: base(fed(str("  "), str(dsPolicy))), errorContains: []string{"AWS federation token region cannot be empty."}},
		{name: "federation unknown region", data: base(fed(types.StringUnknown(), str(dsPolicy)))},
		{name: "federation empty inline_policy", data: base(fed(str("us-east-1"), str(""))), errorContains: []string{"AWS federation token inline policy cannot be empty."}},
		{name: "federation whitespace-only inline_policy is reported once", data: base(fed(str("us-east-1"), str("  "))), errorContains: []string{"AWS federation token inline policy cannot be empty."}},
		{name: "federation unknown inline_policy", data: base(fed(str("us-east-1"), types.StringUnknown()))},
		{name: "federation invalid JSON inline_policy", data: base(fed(str("us-east-1"), str("{not json"))), errorContains: []string{"AWS federation token inline policy must be a valid JSON document."}},
		{name: "federation pretty JSON inline_policy", data: base(fed(str("us-east-1"), str(dsPrettyPolicy)))},

		{name: "assume-role empty role_arn", data: base(assume(str(""), str("us-east-1"), str(dsPolicy))), errorContains: []string{"AWS assume role ARN cannot be empty."}},
		{name: "assume-role unknown role_arn", data: base(assume(types.StringUnknown(), str("us-east-1"), str(dsPolicy)))},
		{name: "assume-role empty region", data: base(assume(str(dsRoleArn), str(" "), str(dsPolicy))), errorContains: []string{"AWS assume role region cannot be empty."}},
		{name: "assume-role empty inline_policy", data: base(assume(str(dsRoleArn), str("us-east-1"), str(""))), errorContains: []string{"AWS assume role inline policy cannot be empty."}},
		{name: "assume-role invalid JSON inline_policy", data: base(assume(str(dsRoleArn), str("us-east-1"), str("[1, 2"))), errorContains: []string{"AWS assume role inline policy must be a valid JSON document."}},

		{name: "every blank field is reported", data: base(func(d *DynamicSecretResourceModel) {
			d.Name, d.SafeName, d.Issuer, d.TTL, d.Annotations = str(""), str(""), str(""), types.Int32Value(0), testAnnotations(" ", "")
			d.Method = dsAssumeRoleMethod(str(""), str(""), str(""))
		}), errorContains: []string{"Secret name cannot be empty.", "Safe name cannot be empty.", "Issuer cannot be empty.", "TTL must be between", "Secret annotations key cannot be empty.", "Secret annotations value cannot be empty.", "AWS assume role ARN cannot be empty.", "AWS assume role region cannot be empty.", "AWS assume role inline policy cannot be empty."}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &DynamicSecretResource{}
			req := resource.ValidateConfigRequest{Config: dynamicSecretConfig(tt.data)}
			resp := &resource.ValidateConfigResponse{}

			r.ValidateConfig(context.Background(), req, resp)

			if len(tt.errorContains) == 0 {
				assert.False(t, resp.Diagnostics.HasError(), "expected no error diagnostics, got: %v", resp.Diagnostics.Errors())
				return
			}
			require.True(t, resp.Diagnostics.HasError())
			assert.Equal(t, len(tt.errorContains), resp.Diagnostics.ErrorsCount(), "unexpected diagnostics: %v", resp.Diagnostics.Errors())
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
		})
	}
}

// TestDynamicSecretResource_ConfigValidators verifies that exactly one of the method blocks must be configured.
func TestDynamicSecretResource_ConfigValidators(t *testing.T) {
	str := types.StringValue
	federation := types.ObjectValueMust(awsFederationTokenAttrTypes, map[string]attr.Value{"region": str("us-east-1"), "inline_policy": types.StringNull()})
	assumeRole := types.ObjectValueMust(awsAssumeRoleAttrTypes, map[string]attr.Value{"role_arn": str(dsRoleArn), "region": types.StringNull(), "inline_policy": types.StringNull()})
	tests := []struct {
		name        string
		method      types.Object
		expectError bool
	}{
		{name: "federation only", method: dsMethodWith(federation, types.ObjectNull(awsAssumeRoleAttrTypes))},
		{name: "assume-role only", method: dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), assumeRole)},
		{name: "none", method: dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes)), expectError: true},
		{name: "both", method: dsMethodWith(federation, assumeRole), expectError: true},
		{name: "unknown block, the other null", method: dsMethodWith(types.ObjectUnknown(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes))},
	}

	r := NewDynamicSecretResource().(*DynamicSecretResource)
	validators := r.ConfigValidators(context.Background())
	require.Len(t, validators, 1)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) { d.Method = tt.method })
			req := resource.ValidateConfigRequest{Config: dynamicSecretConfig(data)}
			resp := &resource.ValidateConfigResponse{}

			validators[0].ValidateResource(context.Background(), req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "")
		})
	}
}

// TestBuildDynamicSecretMethod verifies the method name and method_params built from the method object, and the apply-time "exactly one block" check.
func TestBuildDynamicSecretMethod(t *testing.T) {
	str := types.StringValue
	null := types.StringNull()
	federationBlock := types.ObjectValueMust(awsFederationTokenAttrTypes, map[string]attr.Value{"region": str("us-east-1"), "inline_policy": str(dsPolicy)})
	assumeRoleBlock := types.ObjectValueMust(awsAssumeRoleAttrTypes, map[string]attr.Value{"role_arn": str(dsRoleArn), "region": str("eu-west-1"), "inline_policy": str(dsPolicy)})
	tests := []struct {
		name          string
		method        types.Object
		wantMethod    string
		wantParams    map[string]any
		errorContains string
	}{
		{name: "federation with all params", method: dsFederationMethod(str("us-east-1"), str(dsPolicy)), wantMethod: "federation-token", wantParams: map[string]any{"region": "us-east-1", "inline_policy": dsPolicy}},
		{name: "federation with no params", method: dsFederationMethod(null, null), wantMethod: "federation-token", wantParams: map[string]any{}},
		{name: "federation blank params are omitted", method: dsFederationMethod(str(""), str("  ")), wantMethod: "federation-token", wantParams: map[string]any{}},
		{name: "federation unknown params are omitted", method: dsFederationMethod(types.StringUnknown(), types.StringUnknown()), wantMethod: "federation-token", wantParams: map[string]any{}},
		{name: "federation region only", method: dsFederationMethod(str("us-east-1"), null), wantMethod: "federation-token", wantParams: map[string]any{"region": "us-east-1"}},
		{name: "federation policy is sent as written", method: dsFederationMethod(null, str(dsPrettyPolicy)), wantMethod: "federation-token", wantParams: map[string]any{"inline_policy": dsPrettyPolicy}},
		{name: "assume-role with all params", method: dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPolicy)), wantMethod: "assume-role", wantParams: map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1", "inline_policy": dsPolicy}},
		{name: "assume-role role_arn only", method: dsAssumeRoleMethod(str(dsRoleArn), null, null), wantMethod: "assume-role", wantParams: map[string]any{"role_arn": dsRoleArn}},
		{name: "assume-role blank optional params are omitted", method: dsAssumeRoleMethod(str(dsRoleArn), str(" "), str("")), wantMethod: "assume-role", wantParams: map[string]any{"role_arn": dsRoleArn}},
		{name: "no block set", method: dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes)), errorContains: "Exactly one method block must be specified"},
		{name: "unknown blocks", method: dsMethodWith(types.ObjectUnknown(awsFederationTokenAttrTypes), types.ObjectUnknown(awsAssumeRoleAttrTypes)), errorContains: "Exactly one method block must be specified"},
		{name: "both blocks set", method: dsMethodWith(federationBlock, assumeRoleBlock), errorContains: "bug in the provider"},
		{name: "null method", method: types.ObjectNull(dynamicSecretMethodAttrTypes), errorContains: "Exactly one method block must be specified"},
		{name: "unknown method", method: types.ObjectUnknown(dynamicSecretMethodAttrTypes), errorContains: "Exactly one method block must be specified"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var diags diag.Diagnostics

			method, params, ok := buildDynamicSecretMethod(context.Background(), tt.method, &diags)

			if tt.errorContains != "" {
				assertDiagOutcome(t, diags, true, tt.errorContains)
				assert.False(t, ok)
				assert.Empty(t, method)
				assert.Nil(t, params)
				return
			}
			assert.True(t, ok)
			assert.False(t, diags.HasError(), "unexpected diagnostics: %v", diags.Errors())
			assert.Equal(t, tt.wantMethod, method)
			assert.Equal(t, tt.wantParams, params)
		})
	}
}

// TestMethodParamsFromMap verifies the conversion of the generic response params: unknown keys are ignored, values which are not strings are rejected.
func TestMethodParamsFromMap(t *testing.T) {
	t.Run("federation", func(t *testing.T) {
		got, err := awsFederationTokenParamsFromMap(map[string]any{"region": "us-east-1", "inline_policy": dsPolicy, "extra": 5})
		require.NoError(t, err)
		assert.Equal(t, AWSFederationTokenParams{Region: "us-east-1", InlinePolicy: dsPolicy}, got)
	})
	t.Run("assume-role", func(t *testing.T) {
		got, err := awsAssumeRoleParamsFromMap(map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1"})
		require.NoError(t, err)
		assert.Equal(t, AWSAssumeRoleParams{RoleArn: dsRoleArn, Region: "eu-west-1"}, got)
	})
	t.Run("nil map", func(t *testing.T) {
		got, err := awsAssumeRoleParamsFromMap(nil)
		require.NoError(t, err)
		assert.Equal(t, AWSAssumeRoleParams{}, got)
	})
	t.Run("null values", func(t *testing.T) {
		got, err := awsFederationTokenParamsFromMap(map[string]any{"region": nil})
		require.NoError(t, err)
		assert.Equal(t, AWSFederationTokenParams{}, got)
	})
	t.Run("non-string value", func(t *testing.T) {
		_, err := awsFederationTokenParamsFromMap(map[string]any{"region": 5})
		require.Error(t, err)
	})
	t.Run("nested value", func(t *testing.T) {
		_, err := awsAssumeRoleParamsFromMap(map[string]any{"inline_policy": map[string]any{"Version": "2012-10-17"}})
		require.Error(t, err)
	})
	t.Run("unmarshalable value", func(t *testing.T) {
		_, err := awsAssumeRoleParamsFromMap(map[string]any{"region": make(chan int)})
		require.Error(t, err)
	})
}

// TestParseDynamicSecretResponse tests copying a server response into the resource model, including the optional values, and the methods.
func TestParseDynamicSecretResponse(t *testing.T) {
	str := types.StringValue
	null := types.StringNull()
	prior := func(change func(*DynamicSecretResourceModel)) DynamicSecretResourceModel {
		return dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), change)
	}
	expected := func(change func(*DynamicSecretResourceModel)) DynamicSecretResourceModel {
		return dynamicSecretModelWith(dynamicSecretTestModel(), change)
	}
	assumeParams := map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1", "inline_policy": dsPolicy}
	assumeResponse := func(s *conjurapi.DynamicSecret) {
		s.DynamicParams.Method, s.DynamicParams.MethodParams = "assume-role", assumeParams
	}
	importedPrior := prior(func(d *DynamicSecretResourceModel) {
		d.Issuer, d.TTL, d.Annotations, d.Method, d.CreatedAt = types.StringNull(), types.Int32Null(), types.MapNull(types.StringType), types.ObjectNull(dynamicSecretMethodAttrTypes), types.StringNull()
	})
	tests := []struct {
		name          string
		prior         DynamicSecretResourceModel
		secret        *conjurapi.DynamicSecret
		expected      DynamicSecretResourceModel
		errorContains string
	}{
		{name: "full federation response", prior: prior(nil), secret: dynamicSecretServerResponse(), expected: expected(nil)},
		{name: "full assume-role response", prior: prior(func(d *DynamicSecretResourceModel) {
			d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPolicy))
		}), secret: dynamicSecretResponseWith(assumeResponse), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPolicy))
		})},
		{name: "safe omitted in response", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Safe = nil }), expected: expected(nil)},
		{name: "issuer is copied", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Issuer = "other-issuer" }), expected: expected(func(d *DynamicSecretResourceModel) { d.Issuer = str("other-issuer") })},
		{name: "empty issuer becomes null", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Issuer = "" }), expected: expected(func(d *DynamicSecretResourceModel) { d.Issuer = types.StringNull() })},
		{name: "empty created_at becomes null", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.CreatedAt = "" }), expected: expected(func(d *DynamicSecretResourceModel) { d.CreatedAt = types.StringNull() })},
		{name: "ttl nil becomes null", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.TTL = nil }), expected: expected(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Null() })},
		{name: "max int32 ttl", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.TTL = new(math.MaxInt32) }), expected: expected(func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(math.MaxInt32) })},
		{name: "ttl above int32", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.TTL = new(math.MaxInt32 + 1) }), errorContains: "ttl 2147483648 in the response is out of range"},
		{name: "ttl below int32", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.TTL = new(math.MinInt32 - 1) }), errorContains: "out of range"},
		{name: "federation without params", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.MethodParams = nil }), expected: expected(func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(null, null) })},
		{name: "federation empty params become null", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.DynamicParams.MethodParams = map[string]any{"region": "", "inline_policy": ""}
		}), expected: expected(func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(null, null) })},
		{name: "unknown params keys are ignored", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.MethodParams["future_param"] = 42 }), expected: expected(nil)},
		{name: "assume-role without optional params", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.DynamicParams.Method, s.DynamicParams.MethodParams = "assume-role", map[string]any{"role_arn": dsRoleArn}
		}), expected: expected(func(d *DynamicSecretResourceModel) { d.Method = dsAssumeRoleMethod(str(dsRoleArn), null, null) })},

		{name: "inline_policy formatting of the prior is kept when equivalent", prior: prior(func(d *DynamicSecretResourceModel) {
			d.Method = dsFederationMethod(str("us-east-1"), str(dsPrettyPolicy))
		}), secret: dynamicSecretServerResponse(), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Method = dsFederationMethod(str("us-east-1"), str(dsPrettyPolicy))
		})},
		{name: "inline_policy of the server wins when different", prior: prior(func(d *DynamicSecretResourceModel) {
			d.Method = dsFederationMethod(str("us-east-1"), str(dsPrettyPolicy))
		}), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.MethodParams["inline_policy"] = dsOtherPolicy }), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Method = dsFederationMethod(str("us-east-1"), str(dsOtherPolicy))
		})},
		{name: "inline_policy added on the server, prior null", prior: prior(func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(str("us-east-1"), null) }), secret: dynamicSecretServerResponse(), expected: expected(nil)},
		{name: "inline_policy removed on the server, prior set", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { delete(s.DynamicParams.MethodParams, "inline_policy") }), expected: expected(func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(str("us-east-1"), null) })},
		{name: "assume-role inline_policy formatting of the prior is kept", prior: prior(func(d *DynamicSecretResourceModel) {
			d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPrettyPolicy))
		}), secret: dynamicSecretResponseWith(assumeResponse), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPrettyPolicy))
		})},
		{name: "prior of the other method is not used for the policy", prior: prior(func(d *DynamicSecretResourceModel) {
			d.Method = dsFederationMethod(str("us-east-1"), str(dsPrettyPolicy))
		}), secret: dynamicSecretResponseWith(assumeResponse), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPolicy))
		})},
		{name: "prior with unknown policy", prior: prior(func(d *DynamicSecretResourceModel) {
			d.Method = dsFederationMethod(str("us-east-1"), types.StringUnknown())
		}), secret: dynamicSecretServerResponse(), expected: expected(nil)},
		{name: "prior method unknown", prior: prior(func(d *DynamicSecretResourceModel) { d.Method = types.ObjectUnknown(dynamicSecretMethodAttrTypes) }), secret: dynamicSecretServerResponse(), expected: expected(nil)},
		{name: "import with null prior method and annotations", prior: importedPrior, secret: dynamicSecretServerResponse(), expected: expected(nil)},
		{name: "import with null prior method, assume-role", prior: importedPrior, secret: dynamicSecretResponseWith(assumeResponse), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPolicy))
		})},
		{name: "import without annotations on the server becomes {}", prior: importedPrior, secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Annotations = nil }), expected: expected(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations() })},

		{name: "no annotations, prior {}, stays {}", prior: prior(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations() }), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Annotations = nil }), expected: expected(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "no annotations, prior non-empty, becomes {}", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Annotations = nil }), expected: expected(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "server annotations replace prior (drift)", prior: prior(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("env", "dev", "team", "a") }), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Annotations = map[string]string{"env": "prod", "owner": "me"} }), expected: expected(func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("env", "prod", "owner", "me") })},
		{name: "safe name with slash", prior: prior(func(d *DynamicSecretResourceModel) { d.SafeName = str("team/app") }), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Safe.Name = "team/app" }), expected: expected(func(d *DynamicSecretResourceModel) {
			d.Id, d.SafeName = str("team/app/my-secret"), str("team/app")
		})},

		{name: "nil response", prior: prior(nil), secret: nil, errorContains: "the response is empty"},
		{name: "response for another name keeps the requested identity", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Name = "other" }), expected: expected(nil)},
		{name: "response for another safe keeps the requested identity", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Safe.Name = "other-safe" }), expected: expected(nil)},
		{name: "unknown method", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Method = "future-method" }), errorContains: `unsupported dynamic secret method "future-method"`},
		{name: "empty method", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Method = "" }), errorContains: "unsupported dynamic secret method"},
		{name: "non-string method param", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.MethodParams["region"] = 5 }), errorContains: "unmarshal method params"},
		{name: "non-string assume-role param", prior: prior(nil), secret: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.DynamicParams.Method, s.DynamicParams.MethodParams = "assume-role", map[string]any{"role_arn": []string{"x"}}
		}), errorContains: "unmarshal method params"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.prior

			err := parseDynamicSecretResponse(context.Background(), tt.secret, &data)

			if tt.errorContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorContains)
				assert.Equal(t, tt.prior, data, "data must be left untouched on error")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, data)
			assert.False(t, data.Annotations.IsUnknown())
			assert.False(t, data.Method.IsUnknown())
			assert.False(t, data.Id.IsUnknown())
		})
	}
}

// TestDynamicSecretResource_Create verifies the payload sent to CreateDynamicSecret, the state built from the response, and the API error diagnostics.
func TestDynamicSecretResource_Create(t *testing.T) {
	str := types.StringValue
	conflict := &response.ConjurError{Code: http.StatusConflict, Message: "secret exists"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	fullPayload := conjurapi.DynamicSecretCreate{Name: "my-secret", Issuer: "my-issuer", TTL: 3600, Method: "federation-token", MethodParams: map[string]any{"region": "us-east-1", "inline_policy": dsPolicy}, Annotations: map[string]string{"env": "prod"}}
	expectCreate := func(want conjurapi.DynamicSecretCreate, result *conjurapi.DynamicSecret, err error) func(*mocks.MockClientV2) {
		return func(m *mocks.MockClientV2) {
			m.On("CreateDynamicSecret", "my-safe", mock.MatchedBy(func(p conjurapi.DynamicSecretCreate) bool { return dynamicSecretCreateMatches(p, want) })).Return(result, err).Once()
		}
	}
	anyCreate := func(err error) func(*mocks.MockClientV2) {
		return func(m *mocks.MockClientV2) {
			m.On("CreateDynamicSecret", mock.Anything, mock.Anything).Return(nil, err)
		}
	}
	minimal := dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) {
		d.TTL, d.Annotations, d.Method = types.Int32Null(), testAnnotations(), dsFederationMethod(types.StringNull(), types.StringNull())
	})
	minimalState := dynamicSecretModelWith(dynamicSecretTestModel(), func(d *DynamicSecretResourceModel) {
		d.TTL, d.Annotations, d.Method = types.Int32Null(), testAnnotations(), dsFederationMethod(types.StringNull(), types.StringNull())
	})
	assume := dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) {
		d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPrettyPolicy))
	})
	assumeState := dynamicSecretModelWith(dynamicSecretTestModel(), func(d *DynamicSecretResourceModel) {
		d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), str(dsPrettyPolicy))
	})
	full := dynamicSecretTestModel()
	tests := []struct {
		name          string
		data          DynamicSecretResourceModel
		setupMock     func(*mocks.MockClientV2)
		errorSummary  string
		errorContains []string
		expectedState *DynamicSecretResourceModel
		expectNoCall  bool
	}{
		{name: "success with full federation plan", data: dynamicSecretPlannedCreateModel(), setupMock: expectCreate(fullPayload, dynamicSecretServerResponse(), nil), expectedState: &full},
		{name: "success with assume-role, the policy formatting is kept", data: assume, setupMock: expectCreate(conjurapi.DynamicSecretCreate{Name: "my-secret", Issuer: "my-issuer", TTL: 3600, Method: "assume-role", MethodParams: map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1", "inline_policy": dsPrettyPolicy}, Annotations: map[string]string{"env": "prod"}}, dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.DynamicParams.Method, s.DynamicParams.MethodParams = "assume-role", map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1", "inline_policy": dsPolicy}
		}), nil), expectedState: &assumeState},
		{name: "success with minimal plan", data: minimal, setupMock: expectCreate(conjurapi.DynamicSecretCreate{Name: "my-secret", Issuer: "my-issuer", Method: "federation-token"}, dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.Annotations, s.DynamicParams.TTL, s.DynamicParams.MethodParams = nil, nil, nil
		}), nil), expectedState: &minimalState},
		{name: "already exists (409)", data: dynamicSecretPlannedCreateModel(), setupMock: anyCreate(conflict), errorSummary: "Secret Already Exists", errorContains: []string{"A dynamic secret", "already exists", "terraform import", "my-safe/my-secret"}},
		{name: "wrapped 409", data: dynamicSecretPlannedCreateModel(), setupMock: anyCreate(fmt.Errorf("creating secret: %w", conflict)), errorSummary: "Secret Already Exists", errorContains: []string{"already exists", "terraform import"}},
		{name: "generic API error", data: dynamicSecretPlannedCreateModel(), setupMock: anyCreate(fmt.Errorf("connection reset")), errorSummary: "Client Error", errorContains: []string{"Unable to create dynamic secret", "connection reset"}},
		{name: "forbidden", data: dynamicSecretPlannedCreateModel(), setupMock: anyCreate(forbidden), errorSummary: "Client Error", errorContains: []string{"Unable to create dynamic secret", "status 403: Forbidden"}},
		{name: "SDK SaaS gate", data: dynamicSecretPlannedCreateModel(), setupMock: anyCreate(&contract.FeatureNotSupportedError{FeatureName: string(contract.CapabilitySafesV2), Platform: "Idira Secrets Manager/Conjur OSS"}), errorSummary: "Client Error", errorContains: []string{"Unable to create dynamic secret", "is not supported in"}},
		{name: "both method blocks set is a provider bug", data: dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectValueMust(awsFederationTokenAttrTypes, map[string]attr.Value{"region": str("us-east-1"), "inline_policy": types.StringNull()}), types.ObjectValueMust(awsAssumeRoleAttrTypes, map[string]attr.Value{"role_arn": str(dsRoleArn), "region": types.StringNull(), "inline_policy": types.StringNull()}))
		}), setupMock: func(m *mocks.MockClientV2) {}, errorSummary: "Invalid dynamic secret configuration", errorContains: []string{"bug in the provider"}, expectNoCall: true},
		{name: "no method block set at apply", data: dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes))
		}), setupMock: func(m *mocks.MockClientV2) {}, errorSummary: "Invalid dynamic secret configuration", errorContains: []string{"Exactly one method block"}, expectNoCall: true},
		{name: "blank issuer at apply", data: dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) { d.Issuer = str(" ") }), setupMock: func(m *mocks.MockClientV2) {}, errorSummary: "Invalid value", errorContains: []string{"Issuer cannot be empty."}, expectNoCall: true},
		{name: "zero ttl at apply", data: dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(0) }), setupMock: func(m *mocks.MockClientV2) {}, errorSummary: "Invalid value", errorContains: []string{"TTL must be between"}, expectNoCall: true},
		{name: "invalid JSON policy at apply", data: dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(str("us-east-1"), str("{")) }), setupMock: func(m *mocks.MockClientV2) {}, errorSummary: "Invalid value", errorContains: []string{"must be a valid JSON document"}, expectNoCall: true},
		{name: "blank annotation key at apply", data: dynamicSecretModelWith(dynamicSecretPlannedCreateModel(), func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("", "x") }), setupMock: func(m *mocks.MockClientV2) {}, errorSummary: "Invalid value", errorContains: []string{"Secret annotations key cannot be empty."}, expectNoCall: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runDynamicSecretCreate(newTestDynamicSecretResource(mockV2), tt.data)

			if tt.errorSummary != "" {
				require.Len(t, resp.Diagnostics.Errors(), 1, "unexpected diagnostics: %v", resp.Diagnostics)
				assert.Equal(t, tt.errorSummary, resp.Diagnostics.Errors()[0].Summary())
				for _, s := range tt.errorContains {
					assertDiagContains(t, resp.Diagnostics, s)
				}
				assert.True(t, resp.State.Raw.IsNull(), "state must not be set on error")
			} else {
				assert.Empty(t, resp.Diagnostics)
			}
			if tt.expectNoCall {
				mockV2.AssertNotCalled(t, "CreateDynamicSecret", mock.Anything, mock.Anything)
			}
			if tt.expectedState != nil {
				var got DynamicSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.Equal(t, *tt.expectedState, got)
			}
			mockV2.AssertExpectations(t)
		})
	}
}

// TestDynamicSecretResource_Create_ParseFailureAddsReconcileHint verifies that when CreateDynamicSecret succeeds server-side but its response can't be used, no state is saved and the error tells the user to import or delete the secret.
func TestDynamicSecretResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.DynamicSecret
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"name":5}`), &decoded)
	require.Error(t, syntaxErr)
	require.Error(t, typeErr)
	tests := []struct {
		name          string
		created       *conjurapi.DynamicSecret
		createErr     error
		errorContains string
	}{
		{name: "response body is not JSON", createErr: syntaxErr, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", createErr: typeErr, errorContains: typeErr.Error()},
		{name: "nil response and nil error", errorContains: "the response is empty"},
		{name: "response with an unknown method", created: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Method = "future-method" }), errorContains: "unsupported dynamic secret method"},
		{name: "response with an out of range ttl", created: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.TTL = new(math.MaxInt32 + 1) }), errorContains: "out of range"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateDynamicSecret", "my-safe", mock.Anything).Return(tt.created, tt.createErr)

			resp := runDynamicSecretCreate(newTestDynamicSecretResource(mockV2), dynamicSecretPlannedCreateModel())

			assertDiagOutcome(t, resp.Diagnostics, true, `The create request for dynamic secret "my-safe/my-secret" succeeded`)
			assertDiagContains(t, resp.Diagnostics, "import it with `terraform import <resource address> \"my-safe/my-secret\"`, or delete it")
			assertDiagContains(t, resp.Diagnostics, tt.errorContains)
			assert.Len(t, resp.Diagnostics.Errors(), 1)
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertExpectations(t)
		})
	}
}

// TestDynamicSecretResource_Read verifies the state built from GetDynamicSecretMetadata (drift, import), the removal on not found, and that other errors leave the state untouched.
func TestDynamicSecretResource_Read(t *testing.T) {
	str := types.StringValue
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	unauthorized := &response.ConjurError{Code: http.StatusUnauthorized, Message: "Unauthorized"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	internal := &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}
	var decoded conjurapi.DynamicSecret
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	getReturns := func(result *conjurapi.DynamicSecret, err error) func(*mocks.MockClientV2) {
		return func(m *mocks.MockClientV2) {
			m.On("GetDynamicSecretMetadata", "my-safe", "my-secret").Return(result, err)
		}
	}
	imported := DynamicSecretResourceModel{Id: str("my-safe/my-secret"), SafeName: str("my-safe"), Name: str("my-secret"), Issuer: types.StringNull(), TTL: types.Int32Null(), Annotations: types.MapNull(types.StringType), Method: types.ObjectNull(dynamicSecretMethodAttrTypes), CreatedAt: types.StringNull()}
	prettyPrior := dynamicSecretModelWith(dynamicSecretTestModel(), func(d *DynamicSecretResourceModel) {
		d.Method = dsFederationMethod(str("us-east-1"), str(dsPrettyPolicy))
	})
	drifted := dynamicSecretModelWith(dynamicSecretTestModel(), func(d *DynamicSecretResourceModel) {
		d.Issuer, d.TTL, d.Annotations = str("other-issuer"), types.Int32Value(60), testAnnotations("env", "dev", "team", "ops")
		d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), types.StringNull())
	})
	droppedOptional := dynamicSecretModelWith(dynamicSecretTestModel(), func(d *DynamicSecretResourceModel) {
		d.TTL, d.Annotations, d.Method, d.CreatedAt = types.Int32Null(), testAnnotations(), dsFederationMethod(types.StringNull(), types.StringNull()), types.StringNull()
	})
	full := dynamicSecretTestModel()
	importedNoAnnotations := dynamicSecretModelWith(full, func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations() })
	tests := []struct {
		name            string
		data            DynamicSecretResourceModel
		setupMock       func(*mocks.MockClientV2)
		errorContains   string
		expectRemoved   bool
		warningContains string
		expectedState   *DynamicSecretResourceModel
	}{
		{name: "successful read", data: dynamicSecretTestModel(), setupMock: getReturns(dynamicSecretServerResponse(), nil), expectedState: &full},
		{name: "drift is picked up", data: dynamicSecretTestModel(), setupMock: getReturns(dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.Annotations, s.DynamicParams.Issuer, s.DynamicParams.TTL = map[string]string{"env": "dev", "team": "ops"}, "other-issuer", new(60)
			s.DynamicParams.Method, s.DynamicParams.MethodParams = "assume-role", map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1"}
		}), nil), expectedState: &drifted},
		{name: "equivalent policy formatting does not show as drift", data: prettyPrior, setupMock: getReturns(dynamicSecretServerResponse(), nil), expectedState: &prettyPrior},
		{name: "read after import", data: imported, setupMock: getReturns(dynamicSecretServerResponse(), nil), expectedState: &full},
		{name: "read after import, no annotations on the server, state has {} and not null", data: imported, setupMock: getReturns(dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Annotations = nil }), nil), expectedState: &importedNoAnnotations},
		{name: "server dropped optional fields", data: dynamicSecretTestModel(), setupMock: getReturns(&conjurapi.DynamicSecret{Name: "my-secret", DynamicParams: conjurapi.DynamicParams{Issuer: "my-issuer", Method: "federation-token"}, Safe: &conjurapi.SafeDetails{Name: "my-safe"}}, nil), expectedState: &droppedOptional},
		{name: "not found", data: dynamicSecretTestModel(), setupMock: getReturns(nil, notFound), expectRemoved: true, warningContains: "Dynamic Secret Not Found"},
		{name: "wrapped not found", data: dynamicSecretTestModel(), setupMock: getReturns(nil, fmt.Errorf("reading dynamic secret: %w", notFound)), expectRemoved: true, warningContains: "Dynamic Secret Not Found"},
		{name: "unauthorized", data: dynamicSecretTestModel(), setupMock: getReturns(nil, unauthorized), errorContains: "Unable to read dynamic secret, got error: status 401: Unauthorized"},
		{name: "forbidden", data: dynamicSecretTestModel(), setupMock: getReturns(nil, forbidden), errorContains: "Unable to read dynamic secret, got error: status 403: Forbidden"},
		{name: "internal error", data: dynamicSecretTestModel(), setupMock: getReturns(nil, internal), errorContains: "Unable to read dynamic secret, got error: status 500: Internal Server Error"},
		{name: "decode error", data: dynamicSecretTestModel(), setupMock: getReturns(nil, syntaxErr), errorContains: "Unable to read dynamic secret"},
		{name: "response for another secret keeps the requested identity", data: dynamicSecretTestModel(), setupMock: getReturns(dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Name = "other" }), nil), expectedState: &full},
		{name: "response for another safe keeps the requested identity", data: dynamicSecretTestModel(), setupMock: getReturns(dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Safe.Name = "other" }), nil), expectedState: &full},
		{name: "response with an unknown method", data: dynamicSecretTestModel(), setupMock: getReturns(dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Method = "future-method" }), nil), errorContains: "unsupported dynamic secret method"},
		{name: "nil response", data: dynamicSecretTestModel(), setupMock: getReturns(nil, nil), errorContains: "Unable to parse read dynamic secret response"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runDynamicSecretRead(newTestDynamicSecretResource(mockV2), tt.data)

			assertDiagOutcome(t, resp.Diagnostics, tt.errorContains != "", tt.errorContains)
			assert.Equal(t, tt.expectRemoved, resp.State.Raw.IsNull())
			if tt.warningContains != "" {
				assertWarningContains(t, resp.Diagnostics, tt.warningContains)
				assert.Empty(t, resp.Diagnostics.Errors())
			}
			if tt.errorContains != "" {
				var state DynamicSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &state).HasError())
				assert.Equal(t, tt.data, state, "state must be left untouched on error")
			}
			if tt.expectedState != nil {
				assert.Empty(t, resp.Diagnostics)
				var got DynamicSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.Equal(t, *tt.expectedState, got)
			}
			mockV2.AssertExpectations(t)
		})
	}
}

// TestDynamicSecretResource_Update verifies that the PUT payload is built from the plan with every field, the state built from the response, and the error diagnostics.
func TestDynamicSecretResource_Update(t *testing.T) {
	str := types.StringValue
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	base := dynamicSecretTestModel()
	fullParams := map[string]any{"region": "us-east-1", "inline_policy": dsPolicy}
	fullPayload := conjurapi.DynamicSecretUpdate{Issuer: "my-issuer", TTL: 3600, Method: "federation-token", MethodParams: fullParams, Annotations: map[string]string{"env": "prod"}}
	withPayload := func(change func(*conjurapi.DynamicSecretUpdate)) conjurapi.DynamicSecretUpdate {
		p := fullPayload
		change(&p)
		return p
	}
	assumeParams := map[string]any{"role_arn": dsRoleArn, "region": "eu-west-1"}
	assumeResponse := func(s *conjurapi.DynamicSecret) {
		s.DynamicParams.Method, s.DynamicParams.MethodParams = "assume-role", assumeParams
	}
	ttlChanged := dynamicSecretUpdatePlanned(base, func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(7200) })
	issuerChanged := dynamicSecretUpdatePlanned(base, func(d *DynamicSecretResourceModel) { d.Issuer = str("other-issuer") })
	switched := dynamicSecretUpdatePlanned(base, func(d *DynamicSecretResourceModel) {
		d.Method = dsAssumeRoleMethod(str(dsRoleArn), str("eu-west-1"), types.StringNull())
	})
	cleared := dynamicSecretUpdatePlanned(base, func(d *DynamicSecretResourceModel) {
		d.TTL, d.Annotations, d.Method = types.Int32Null(), testAnnotations(), dsFederationMethod(types.StringNull(), types.StringNull())
	})
	annotationsChanged := dynamicSecretUpdatePlanned(base, func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("env", "dev", "team", "x") })
	prettyPolicy := dynamicSecretUpdatePlanned(base, func(d *DynamicSecretResourceModel) {
		d.Method = dsFederationMethod(str("us-east-1"), str(dsPrettyPolicy))
	})
	unchanged := dynamicSecretUpdatePlanned(base, nil)
	expected := func(planned DynamicSecretResourceModel, change func(*DynamicSecretResourceModel)) DynamicSecretResourceModel {
		planned.Id, planned.CreatedAt = str("my-safe/my-secret"), str("2026-01-02T03:04:05Z")
		if change != nil {
			change(&planned)
		}
		return planned
	}
	tests := []struct {
		name          string
		planned       DynamicSecretResourceModel
		payload       conjurapi.DynamicSecretUpdate
		result        *conjurapi.DynamicSecret
		apiErr        error
		errorContains []string
		expectedState DynamicSecretResourceModel
	}{
		{name: "nothing changed: the full payload is still sent", planned: unchanged, payload: fullPayload, result: dynamicSecretServerResponse(), expectedState: base},
		{name: "ttl changed", planned: ttlChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.TTL = 7200 }), result: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.TTL = new(7200) }), expectedState: expected(ttlChanged, nil)},
		{name: "issuer changed in place", planned: issuerChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.Issuer = "other-issuer" }), result: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Issuer = "other-issuer" }), expectedState: expected(issuerChanged, nil)},
		{name: "method switched to assume-role", planned: switched, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.Method, p.MethodParams = "assume-role", assumeParams }), result: dynamicSecretResponseWith(assumeResponse), expectedState: expected(switched, nil)},
		{name: "ttl, annotations and params removed: omitted from the payload, null in the state", planned: cleared, payload: conjurapi.DynamicSecretUpdate{Issuer: "my-issuer", Method: "federation-token"}, result: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) {
			s.Annotations, s.DynamicParams.TTL, s.DynamicParams.MethodParams = nil, nil, nil
		}), expectedState: expected(cleared, nil)},
		{name: "annotations changed", planned: annotationsChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.Annotations = map[string]string{"env": "dev", "team": "x"} }), result: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.Annotations = map[string]string{"env": "dev", "team": "x"} }), expectedState: expected(annotationsChanged, nil)},
		{name: "policy formatting from the plan is sent and kept", planned: prettyPolicy, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) {
			p.MethodParams = map[string]any{"region": "us-east-1", "inline_policy": dsPrettyPolicy}
		}), result: dynamicSecretServerResponse(), expectedState: expected(prettyPolicy, nil)},
		{name: "generic API error", planned: ttlChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.TTL = 7200 }), apiErr: fmt.Errorf("boom"), errorContains: []string{"Unable to update dynamic secret, got error: boom"}},
		{name: "404: error, no state removal", planned: ttlChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.TTL = 7200 }), apiErr: fmt.Errorf("replacing: %w", notFound), errorContains: []string{"Secret Not Found", "no longer exists in Secrets Manager", "terraform apply -refresh-only", `"my-safe/my-secret"`}},
		{name: "forbidden", planned: ttlChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.TTL = 7200 }), apiErr: forbidden, errorContains: []string{"Unable to update dynamic secret", "status 403: Forbidden"}},
		{name: "SDK SaaS gate", planned: ttlChanged, payload: withPayload(func(p *conjurapi.DynamicSecretUpdate) { p.TTL = 7200 }), apiErr: &contract.FeatureNotSupportedError{FeatureName: string(contract.CapabilitySafesV2), Platform: "Idira Secrets Manager/Conjur OSS"}, errorContains: []string{"Unable to update dynamic secret", "is not supported in"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("ReplaceDynamicSecret", "my-safe", "my-secret", mock.MatchedBy(func(u conjurapi.DynamicSecretUpdate) bool { return dynamicSecretUpdateMatches(u, tt.payload) })).Return(tt.result, tt.apiErr).Once()

			resp := runDynamicSecretUpdate(newTestDynamicSecretResource(mockV2), base, tt.planned)

			assertDiagOutcome(t, resp.Diagnostics, len(tt.errorContains) > 0, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			assert.Empty(t, resp.Diagnostics.Warnings())
			assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
			var got DynamicSecretResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			if len(tt.errorContains) > 0 {
				assert.Equal(t, base, got, "state must be left untouched on error")
			} else {
				assert.Equal(t, tt.expectedState, got)
			}
			mockV2.AssertNotCalled(t, "CreateDynamicSecret", mock.Anything, mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestDynamicSecretResource_Update_ParseFailureAddsRefreshHint verifies that when the update is applied server-side but its response can't be used, the prior state is kept and the error tells the user how to reconcile it.
func TestDynamicSecretResource_Update_ParseFailureAddsRefreshHint(t *testing.T) {
	var decoded conjurapi.DynamicSecret
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"name":5}`), &decoded)
	prior := dynamicSecretTestModel()
	planned := dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(7200) })
	tests := []struct {
		name          string
		updated       *conjurapi.DynamicSecret
		updateErr     error
		errorContains string
	}{
		{name: "response body is not JSON", updateErr: syntaxErr, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", updateErr: typeErr, errorContains: typeErr.Error()},
		{name: "nil response and nil error", errorContains: "the response is empty"},
		{name: "response with an unknown method", updated: dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Method = "future-method" }), errorContains: "unsupported dynamic secret method"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("ReplaceDynamicSecret", "my-safe", "my-secret", mock.Anything).Return(tt.updated, tt.updateErr).Once()

			resp := runDynamicSecretUpdate(newTestDynamicSecretResource(mockV2), prior, planned)

			assertDiagOutcome(t, resp.Diagnostics, true, `The update request for dynamic secret "my-safe/my-secret" succeeded`)
			assertDiagContains(t, resp.Diagnostics, "terraform apply -refresh-only")
			assertDiagContains(t, resp.Diagnostics, tt.errorContains)
			assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
			var got DynamicSecretResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			assert.Equal(t, prior, got)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestDynamicSecretResource_Update_ApplyRevalidates verifies that values invalid at apply time are rejected before any API call.
func TestDynamicSecretResource_Update_ApplyRevalidates(t *testing.T) {
	str := types.StringValue
	prior := dynamicSecretTestModel()
	tests := []struct {
		name          string
		planned       DynamicSecretResourceModel
		errorContains string
	}{
		{name: "blank issuer", planned: dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) { d.Issuer = str("  ") }), errorContains: "Issuer cannot be empty."},
		{name: "zero ttl", planned: dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(0) }), errorContains: "TTL must be between"},
		{name: "invalid JSON policy", planned: dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) { d.Method = dsFederationMethod(str("us-east-1"), str("nope")) }), errorContains: "must be a valid JSON document"},
		{name: "blank annotation key", planned: dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) { d.Annotations = testAnnotations("  ", "x") }), errorContains: "Secret annotations key cannot be empty."},
		{name: "no method block", planned: dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectNull(awsFederationTokenAttrTypes), types.ObjectNull(awsAssumeRoleAttrTypes))
		}), errorContains: "Exactly one method block"},
		{name: "both method blocks", planned: dynamicSecretUpdatePlanned(prior, func(d *DynamicSecretResourceModel) {
			d.Method = dsMethodWith(types.ObjectValueMust(awsFederationTokenAttrTypes, map[string]attr.Value{"region": str("us-east-1"), "inline_policy": types.StringNull()}), types.ObjectValueMust(awsAssumeRoleAttrTypes, map[string]attr.Value{"role_arn": str(dsRoleArn), "region": types.StringNull(), "inline_policy": types.StringNull()}))
		}), errorContains: "bug in the provider"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)

			resp := runDynamicSecretUpdate(newTestDynamicSecretResource(mockV2), prior, tt.planned)

			assertDiagOutcome(t, resp.Diagnostics, true, tt.errorContains)
			assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
			var got DynamicSecretResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			assert.Equal(t, prior, got)
			mockV2.AssertNotCalled(t, "ReplaceDynamicSecret", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

// TestDynamicSecretResource_Delete verifies that Delete calls DeleteSecret("dynamic", ...) once without any pre-check, and the delete error diagnostics.
func TestDynamicSecretResource_Delete(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	internal := &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}
	tests := []struct {
		name            string
		deleteErr       error
		errorContains   string
		warningContains string
	}{
		{name: "secret is deleted"},
		{name: "delete 404 (race) is a warning", deleteErr: notFound, warningContains: "Dynamic Secret Not Found"},
		{name: "delete wrapped 404", deleteErr: fmt.Errorf("deleting secret: %w", notFound), warningContains: "Dynamic Secret Not Found"},
		{name: "delete 403", deleteErr: forbidden, errorContains: "Unable to delete dynamic secret, got error: status 403: Forbidden"},
		{name: "delete 500", deleteErr: internal, errorContains: "Unable to delete dynamic secret, got error: status 500: Internal Server Error"},
		{name: "delete generic error", deleteErr: fmt.Errorf("boom"), errorContains: "Unable to delete dynamic secret, got error: boom"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("DeleteSecret", "dynamic", "my-safe", "my-secret").Return(tt.deleteErr).Once()

			resp := runDynamicSecretDelete(newTestDynamicSecretResource(mockV2), dynamicSecretTestModel())

			assertDiagOutcome(t, resp.Diagnostics, tt.errorContains != "", tt.errorContains)
			if tt.errorContains != "" {
				assert.Len(t, resp.Diagnostics.Errors(), 1)
				assert.Empty(t, resp.Diagnostics.Warnings())
			} else if tt.warningContains != "" {
				assertWarningContains(t, resp.Diagnostics, tt.warningContains)
				assert.Len(t, resp.Diagnostics.Warnings(), 1)
			} else {
				assert.Empty(t, resp.Diagnostics)
			}
			mockV2.AssertNotCalled(t, "GetDynamicSecretMetadata", mock.Anything, mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestDynamicSecretResource_ImportState verifies that the import ID is split on the last slash, and that invalid IDs are rejected without touching the state or leaking control characters.
func TestDynamicSecretResource_ImportState(t *testing.T) {
	tests := []struct {
		name         string
		id           string
		wantSafeName string
		wantName     string
		expectError  bool
	}{
		{name: "simple", id: "my-safe/my-secret", wantSafeName: "my-safe", wantName: "my-secret"},
		{name: "nested safe", id: "team/app/my-secret", wantSafeName: "team/app", wantName: "my-secret"},
		{name: "single-character names", id: "a/b", wantSafeName: "a", wantName: "b"},
		{name: "no slash", id: "my-secret", expectError: true},
		{name: "empty", id: "", expectError: true},
		{name: "leading slash only", id: "/my-secret", expectError: true},
		{name: "trailing slash", id: "my-safe/", expectError: true},
		{name: "only a slash", id: "/", expectError: true},
		{name: "control and bidi characters", id: "bad\x1b[2J\u202eid", expectError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := &DynamicSecretResource{}
			req := resource.ImportStateRequest{ID: tt.id}
			resp := &resource.ImportStateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getDynamicSecretTestSchema().Type().TerraformType(ctx), nil), Schema: getDynamicSecretTestSchema()}}

			r.ImportState(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "Invalid import ID")
			if tt.expectError {
				assert.True(t, resp.State.Raw.IsNull(), "state must not be set for a rejected import ID")
				for _, d := range resp.Diagnostics {
					assert.False(t, hasControlChars(d.Summary()+d.Detail()), "diagnostic contains control characters: %q", d.Summary()+d.Detail())
				}
				return
			}
			assert.Empty(t, resp.Diagnostics)
			var got DynamicSecretResourceModel
			require.False(t, resp.State.Get(ctx, &got).HasError())
			assert.Equal(t, tt.id, got.Id.ValueString())
			assert.Equal(t, tt.wantSafeName, got.SafeName.ValueString())
			assert.Equal(t, tt.wantName, got.Name.ValueString())
			assert.True(t, got.Issuer.IsNull())
			assert.True(t, got.TTL.IsNull())
			assert.True(t, got.Annotations.IsNull())
			assert.True(t, got.Method.IsNull())
			assert.True(t, got.CreatedAt.IsNull())
		})
	}
}

// TestDynamicSecretResource_NilClient verifies that every CRUD operation without a configured client only warns and makes no API call.
func TestDynamicSecretResource_NilClient(t *testing.T) {
	changed := dynamicSecretUpdatePlanned(dynamicSecretTestModel(), func(d *DynamicSecretResourceModel) { d.TTL = types.Int32Value(7200) })
	tests := []struct {
		name string
		run  func(*DynamicSecretResource) diag.Diagnostics
	}{
		{name: "create", run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretCreate(r, dynamicSecretPlannedCreateModel()).Diagnostics
		}},
		{name: "read", run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretRead(r, dynamicSecretTestModel()).Diagnostics
		}},
		{name: "update", run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretUpdate(r, dynamicSecretTestModel(), changed).Diagnostics
		}},
		{name: "delete", run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretDelete(r, dynamicSecretTestModel()).Diagnostics
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := tt.run(&DynamicSecretResource{})
			assert.False(t, diags.HasError(), "expected no error diagnostics, got: %v", diags.Errors())
			assertWarningContains(t, diags, "Provider client not configured")
			assert.Len(t, diags.Warnings(), 1)
		})
	}
}

// TestDynamicSecretResource_ErrorDetailIsSanitized verifies that server-supplied text placed into diagnostics is stripped of control and bidi characters.
func TestDynamicSecretResource_ErrorDetailIsSanitized(t *testing.T) {
	serverErr := &response.ConjurError{Code: http.StatusInternalServerError, Message: "boom\x1b[31m\r\n\u202edcba"}
	tests := []struct {
		name      string
		setupMock func(*mocks.MockClientV2)
		run       func(*DynamicSecretResource) diag.Diagnostics
	}{
		{name: "create API error", setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateDynamicSecret", "my-safe", mock.Anything).Return(nil, serverErr)
		}, run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretCreate(r, dynamicSecretPlannedCreateModel()).Diagnostics
		}},
		{name: "read API error", setupMock: func(m *mocks.MockClientV2) {
			m.On("GetDynamicSecretMetadata", "my-safe", "my-secret").Return(nil, serverErr)
		}, run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretRead(r, dynamicSecretTestModel()).Diagnostics
		}},
		{name: "delete API error", setupMock: func(m *mocks.MockClientV2) { m.On("DeleteSecret", "dynamic", "my-safe", "my-secret").Return(serverErr) }, run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretDelete(r, dynamicSecretTestModel()).Diagnostics
		}},
		{name: "read response with a hostile unknown method", setupMock: func(m *mocks.MockClientV2) {
			m.On("GetDynamicSecretMetadata", "my-safe", "my-secret").Return(dynamicSecretResponseWith(func(s *conjurapi.DynamicSecret) { s.DynamicParams.Method = "evil\u202e\x1b[2J\nmethod" }), nil)
		}, run: func(r *DynamicSecretResource) diag.Diagnostics {
			return runDynamicSecretRead(r, dynamicSecretTestModel()).Diagnostics
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			diags := tt.run(newTestDynamicSecretResource(mockV2))

			require.Len(t, diags.Errors(), 1)
			detail := diags.Errors()[0].Detail()
			assert.False(t, hasControlChars(detail), "detail contains control characters: %q", detail)
			mockV2.AssertExpectations(t)
		})
	}
}
