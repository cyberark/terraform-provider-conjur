package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/conjur-api-go/conjurapi/contract"
	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api/mocks"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSafeResource_Metadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewSafeResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "conjur"}, resp)
	assert.Equal(t, "conjur_safe", resp.TypeName)
}

// TestSafeResource_Schema pins the attribute flags, plan modifiers and the annotations default. All validation lives in ValidateConfig, so no attribute has schema validators.
func TestSafeResource_Schema(t *testing.T) {
	ctx := context.Background()
	s := getSafeTestSchema()
	requiresReplace := stringplanmodifier.RequiresReplace().Description(ctx)
	hasStringModifier := func(attribute schema.StringAttribute, description string) bool {
		for _, m := range attribute.PlanModifiers {
			if m.Description(ctx) == description {
				return true
			}
		}
		return false
	}

	t.Run("id", func(t *testing.T) {
		attribute, ok := s.Attributes["id"].(schema.StringAttribute)
		require.True(t, ok)
		assert.True(t, attribute.Computed)
		assert.False(t, attribute.Required)
		assert.False(t, attribute.Optional)
	})

	for _, name := range []string{"name", "type"} {
		t.Run(name, func(t *testing.T) {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, attribute.Required)
			assert.False(t, attribute.Optional)
			assert.False(t, attribute.Computed)
			assert.False(t, attribute.Sensitive)
			assert.True(t, hasStringModifier(attribute, requiresReplace))
			assert.Empty(t, attribute.Validators)
		})
	}

	for _, name := range []string{"description", "environment"} {
		t.Run(name, func(t *testing.T) {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, attribute.Optional)
			assert.False(t, attribute.Computed)
			assert.False(t, attribute.Required)
			assert.False(t, hasStringModifier(attribute, requiresReplace))
			assert.Empty(t, attribute.Validators)
		})
	}

	t.Run("annotations", func(t *testing.T) {
		attribute, ok := s.Attributes["annotations"].(schema.MapAttribute)
		require.True(t, ok)
		assert.Equal(t, types.StringType, attribute.ElementType)
		assert.True(t, attribute.Optional)
		assert.True(t, attribute.Computed)
		assert.Empty(t, attribute.Validators)
		require.NotNil(t, attribute.Default)
		dresp := &defaults.MapResponse{}
		attribute.Default.DefaultMap(ctx, defaults.MapRequest{}, dresp)
		assert.Equal(t, types.MapValueMust(types.StringType, map[string]attr.Value{}), dresp.PlanValue)
		assert.False(t, dresp.PlanValue.IsNull())
		assert.False(t, dresp.PlanValue.IsUnknown())
		assert.Empty(t, dresp.PlanValue.Elements())
	})

	t.Run("replicated", func(t *testing.T) {
		attribute, ok := s.Attributes["replicated"].(schema.BoolAttribute)
		require.True(t, ok)
		assert.True(t, attribute.Computed)
		assert.False(t, attribute.Optional)
		assert.False(t, attribute.Required)
		useStateForUnknown := boolplanmodifier.UseStateForUnknown().Description(ctx)
		found := false
		for _, m := range attribute.PlanModifiers {
			if m.Description(ctx) == useStateForUnknown {
				found = true
			}
		}
		assert.True(t, found)
	})
}

// TestValidateSafeFields_Strings covers the string checks in validateSafeFields, which ValidateConfig and apply share.
func TestValidateSafeFields_Strings(t *testing.T) {
	setters := map[string]func(*SafeResourceModel, types.String){
		"name":        func(d *SafeResourceModel, v types.String) { d.Name = v },
		"type":        func(d *SafeResourceModel, v types.String) { d.Type = v },
		"description": func(d *SafeResourceModel, v types.String) { d.Description = v },
		"environment": func(d *SafeResourceModel, v types.String) { d.Environment = v },
	}
	type testCase struct {
		attr          string
		name          string
		value         types.String
		expectError   bool
		errorContains string
	}
	var tests []testCase
	for _, a := range []string{"name", "type", "description", "environment"} {
		blank := "Safe " + a + " cannot be empty."
		tests = append(tests,
			testCase{attr: a, name: "plain value", value: types.StringValue("my-safe")},
			testCase{attr: a, name: "empty", value: types.StringValue(""), expectError: true, errorContains: blank},
			testCase{attr: a, name: "whitespace only", value: types.StringValue("   "), expectError: true, errorContains: blank},
			testCase{attr: a, name: "null", value: types.StringNull()},
			testCase{attr: a, name: "unknown", value: types.StringUnknown()},
		)
	}
	tests = append(tests,
		testCase{attr: "type", name: "any value accepted (no client-side allow-list)", value: types.StringValue("some-new-type")},
		testCase{attr: "type", name: "slash rejected", value: types.StringValue("managed/x"), expectError: true, errorContains: "must not contain '/'"},
	)

	for _, tt := range tests {
		t.Run(tt.attr+"/"+tt.name, func(t *testing.T) {
			data := safeTestModel()
			setters[tt.attr](&data, tt.value)
			var diags diag.Diagnostics

			validateSafeFields(&data, &diags)

			assertDiagOutcome(t, diags, tt.expectError, tt.errorContains)
		})
	}
}

// TestValidateSafeFields_Annotations verifies that annotation keys and values must not be blank and values must not be null.
func TestValidateSafeFields_Annotations(t *testing.T) {
	tests := []struct {
		name          string
		value         types.Map
		expectError   bool
		errorContains string
	}{
		{name: "normal key", value: safeAnnotations("env", "prod")},
		{name: "empty value", value: safeAnnotations("env", ""), expectError: true, errorContains: "Safe annotations value cannot be empty."},
		{name: "whitespace-only value", value: safeAnnotations("env", "   "), expectError: true, errorContains: "Safe annotations value cannot be empty."},
		{name: "null value", value: types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringNull()}), expectError: true, errorContains: `Safe annotations value for key "env" cannot be null.`},
		{name: "unknown value", value: types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringUnknown()})},
		{name: "empty key", value: safeAnnotations("", "prod"), expectError: true, errorContains: "Safe annotations key cannot be empty."},
		{name: "empty key among normal keys", value: safeAnnotations("env", "prod", "", "x"), expectError: true, errorContains: "Safe annotations key cannot be empty."},
		{name: "whitespace-only key", value: safeAnnotations("   ", "x"), expectError: true, errorContains: "Safe annotations key cannot be empty."},
		{name: "tab-only key", value: safeAnnotations("\t", "x"), expectError: true, errorContains: "Safe annotations key cannot be empty."},
		{name: "key with inner space allowed", value: safeAnnotations("my key", "x")},
		{name: "value with inner space allowed", value: safeAnnotations("env", "my value")},
		{name: "empty map", value: safeAnnotations()},
		{name: "null map", value: types.MapNull(types.StringType)},
		{name: "unknown map", value: types.MapUnknown(types.StringType)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := safeTestModel()
			data.Annotations = tt.value
			var diags diag.Diagnostics

			validateSafeFields(&data, &diags)

			assertDiagOutcome(t, diags, tt.expectError, tt.errorContains)
		})
	}
}

func TestSafeResource_ValidateConfig(t *testing.T) {
	base := func(change func(*SafeResourceModel)) SafeResourceModel {
		data := safeTestModel()
		data.Id = types.StringUnknown()
		data.Replicated = types.BoolUnknown()
		if change != nil {
			change(&data)
		}
		return data
	}
	tests := []struct {
		name          string
		data          SafeResourceModel
		expectError   bool
		errorContains []string
	}{
		{name: "valid full config", data: base(nil)},
		{name: "minimal config", data: base(func(d *SafeResourceModel) {
			d.Description = types.StringNull()
			d.Environment = types.StringNull()
			d.Annotations = types.MapNull(types.StringType)
		})},
		{name: "blank name", data: base(func(d *SafeResourceModel) { d.Name = types.StringValue("  ") }), expectError: true, errorContains: []string{"Safe name cannot be empty."}},
		{name: "blank type", data: base(func(d *SafeResourceModel) { d.Type = types.StringValue("") }), expectError: true, errorContains: []string{"Safe type cannot be empty."}},
		{name: "slash in type", data: base(func(d *SafeResourceModel) { d.Type = types.StringValue("managed/x") }), expectError: true, errorContains: []string{"Invalid safe type", "must not contain '/'"}},
		{name: "leading slash in type", data: base(func(d *SafeResourceModel) { d.Type = types.StringValue("/managed") }), expectError: true, errorContains: []string{"Invalid safe type", "must not contain '/'"}},
		{name: "blank description", data: base(func(d *SafeResourceModel) { d.Description = types.StringValue(" ") }), expectError: true, errorContains: []string{"Safe description cannot be empty."}},
		{name: "blank environment", data: base(func(d *SafeResourceModel) { d.Environment = types.StringValue("") }), expectError: true, errorContains: []string{"Safe environment cannot be empty."}},
		{name: "unknown name", data: base(func(d *SafeResourceModel) { d.Name = types.StringUnknown() })},
		{name: "unknown type", data: base(func(d *SafeResourceModel) { d.Type = types.StringUnknown() })},
		{name: "unknown description", data: base(func(d *SafeResourceModel) { d.Description = types.StringUnknown() })},
		{name: "unknown environment", data: base(func(d *SafeResourceModel) { d.Environment = types.StringUnknown() })},
		{name: "unknown annotations map", data: base(func(d *SafeResourceModel) { d.Annotations = types.MapUnknown(types.StringType) })},
		{name: "one unknown annotation element", data: base(func(d *SafeResourceModel) {
			d.Annotations = types.MapValueMust(types.StringType, map[string]attr.Value{"a": types.StringValue("1"), "b": types.StringUnknown()})
		})},
		{name: "blank annotation key", data: base(func(d *SafeResourceModel) { d.Annotations = safeAnnotations(" ", "x") }), expectError: true, errorContains: []string{"Safe annotations key cannot be empty."}},
		{name: "blank annotation value", data: base(func(d *SafeResourceModel) { d.Annotations = safeAnnotations("env", " ") }), expectError: true, errorContains: []string{"Safe annotations value cannot be empty."}},
		{name: "null annotation value", data: base(func(d *SafeResourceModel) {
			d.Annotations = types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringNull()})
		}), expectError: true, errorContains: []string{`Safe annotations value for key "env" cannot be null.`}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &SafeResource{}
			req := resource.ValidateConfigRequest{Config: buildSafeConfigFromModel(tt.data)}
			resp := &resource.ValidateConfigResponse{}

			r.ValidateConfig(context.Background(), req, resp)

			if !tt.expectError {
				assert.False(t, resp.Diagnostics.HasError(), "expected no error diagnostics, got: %v", resp.Diagnostics.Errors())
				return
			}
			require.True(t, resp.Diagnostics.HasError())
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
		})
	}
}

func TestBuildSafePayload(t *testing.T) {
	modified := func(change func(*SafeResourceModel)) SafeResourceModel {
		data := safeTestModel()
		change(&data)
		return data
	}
	tests := []struct {
		name        string
		data        SafeResourceModel
		annotations map[string]string
		expected    conjurapi.Safe
	}{
		{name: "full plan", data: safeTestModel(), annotations: map[string]string{"env": "prod"}, expected: conjurapi.Safe{Type: "managed", Name: "my-safe", Description: "desc", Environment: "prod", Annotations: map[string]string{"env": "prod"}}},
		{name: "empty annotations map is non-nil", data: safeTestModel(), annotations: map[string]string{}, expected: conjurapi.Safe{Type: "managed", Name: "my-safe", Description: "desc", Environment: "prod", Annotations: map[string]string{}}},
		{name: "nil annotations normalized", data: safeTestModel(), annotations: nil, expected: conjurapi.Safe{Type: "managed", Name: "my-safe", Description: "desc", Environment: "prod", Annotations: map[string]string{}}},
		{name: "null description and environment become empty", data: modified(func(d *SafeResourceModel) { d.Description = types.StringNull(); d.Environment = types.StringNull() }), annotations: map[string]string{}, expected: conjurapi.Safe{Type: "managed", Name: "my-safe", Annotations: map[string]string{}}},
		{name: "response-only fields never set", data: modified(func(d *SafeResourceModel) {
			d.Replicated = types.BoolValue(true)
			d.Id = types.StringValue("managed/my-safe")
		}), annotations: map[string]string{}, expected: conjurapi.Safe{Type: "managed", Name: "my-safe", Description: "desc", Environment: "prod", Annotations: map[string]string{}}},
		{name: "multiple annotations", data: safeTestModel(), annotations: map[string]string{"a": "1", "b": "2"}, expected: conjurapi.Safe{Type: "managed", Name: "my-safe", Description: "desc", Environment: "prod", Annotations: map[string]string{"a": "1", "b": "2"}}},
		{name: "name with slash", data: modified(func(d *SafeResourceModel) { d.Name = types.StringValue("team/app") }), annotations: map[string]string{}, expected: conjurapi.Safe{Type: "managed", Name: "team/app", Description: "desc", Environment: "prod", Annotations: map[string]string{}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildSafePayload(&tt.data, tt.annotations)

			assert.Equal(t, tt.expected, got)
			require.NotNil(t, got.Annotations)
			assert.Empty(t, got.CreatedAt)
			assert.Nil(t, got.SecretsCount)
			assert.Nil(t, got.Replicated)
		})
	}
}

// TestParseSafeResponse verifies how a server response is copied into a fresh plan.
func TestParseSafeResponse(t *testing.T) {
	prior := func(change func(*SafeResourceModel)) SafeResourceModel {
		data := SafeResourceModel{
			Id:          types.StringUnknown(),
			Name:        types.StringValue("my-safe"),
			Type:        types.StringValue("managed"),
			Description: types.StringUnknown(),
			Environment: types.StringUnknown(),
			Annotations: types.MapUnknown(types.StringType),
			Replicated:  types.BoolUnknown(),
		}
		if change != nil {
			change(&data)
		}
		return data
	}
	responseFunc := func(change func(*conjurapi.Safe)) *conjurapi.Safe {
		safe := safeServerResponse()
		change(safe)
		return safe
	}
	expected := func(change func(*SafeResourceModel)) SafeResourceModel {
		data := safeTestModel()
		if change != nil {
			change(&data)
		}
		return data
	}
	tests := []struct {
		name          string
		prior         SafeResourceModel
		safe          *conjurapi.Safe
		expected      SafeResourceModel
		expectError   bool
		errorContains string
	}{
		{name: "full response", prior: prior(nil), safe: safeServerResponse(), expected: expected(nil)},
		{name: "missing annotations become {}", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Annotations = nil }), expected: expected(func(d *SafeResourceModel) { d.Annotations = safeAnnotations() })},
		{name: "empty annotations map becomes {}", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Annotations = map[string]string{} }), expected: expected(func(d *SafeResourceModel) { d.Annotations = safeAnnotations() })},
		{name: "empty description becomes null", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Description = "" }), expected: expected(func(d *SafeResourceModel) { d.Description = types.StringNull() })},
		{name: "empty environment becomes null", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Environment = "" }), expected: expected(func(d *SafeResourceModel) { d.Environment = types.StringNull() })},
		{name: "replicated true from server", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Replicated = new(true) }), expected: expected(func(d *SafeResourceModel) { d.Replicated = types.BoolValue(true) })},
		{name: "server replicated overrides prior", prior: prior(func(d *SafeResourceModel) { d.Replicated = types.BoolValue(true) }), safe: responseFunc(func(s *conjurapi.Safe) { s.Replicated = new(false) }), expected: expected(nil)},
		{name: "replicated omitted, prior known true, kept", prior: prior(func(d *SafeResourceModel) { d.Replicated = types.BoolValue(true) }), safe: responseFunc(func(s *conjurapi.Safe) { s.Replicated = nil }), expected: expected(func(d *SafeResourceModel) { d.Replicated = types.BoolValue(true) })},
		{name: "replicated omitted, prior known false, kept", prior: prior(func(d *SafeResourceModel) { d.Replicated = types.BoolValue(false) }), safe: responseFunc(func(s *conjurapi.Safe) { s.Replicated = nil }), expected: expected(func(d *SafeResourceModel) { d.Replicated = types.BoolValue(false) })},
		{name: "replicated omitted, prior unknown, stays unknown", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Replicated = nil }), expected: expected(func(d *SafeResourceModel) { d.Replicated = types.BoolUnknown() })},
		{name: "replicated omitted, prior null, stays null", prior: prior(func(d *SafeResourceModel) { d.Replicated = types.BoolNull() }), safe: responseFunc(func(s *conjurapi.Safe) { s.Replicated = nil }), expected: expected(func(d *SafeResourceModel) { d.Replicated = types.BoolNull() })},
		{name: "name with slash", prior: prior(func(d *SafeResourceModel) { d.Name = types.StringValue("a/b") }), safe: responseFunc(func(s *conjurapi.Safe) { s.Name = "a/b" }), expected: expected(func(d *SafeResourceModel) { d.Id = types.StringValue("managed/a/b"); d.Name = types.StringValue("a/b") })},
		{name: "nil response", prior: prior(nil), safe: nil, expectError: true, errorContains: "the response is empty"},
		{name: "response for another name keeps the requested identity", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Name = "other" }), expected: expected(nil)},
		{name: "response for another type keeps the requested identity", prior: prior(nil), safe: responseFunc(func(s *conjurapi.Safe) { s.Type = "dynamic" }), expected: expected(nil)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.prior

			err := parseSafeResponse(context.Background(), tt.safe, &data)

			if tt.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorContains)
				assert.Equal(t, tt.prior, data)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, data)
			assert.False(t, data.Annotations.IsNull())
			assert.False(t, data.Annotations.IsUnknown())
		})
	}
}

func TestSafeResource_ImportState(t *testing.T) {
	tests := []struct {
		name        string
		id          string
		wantType    string
		wantName    string
		expectError bool
	}{
		{name: "simple", id: "managed/my-safe", wantType: "managed", wantName: "my-safe"},
		{name: "splits on first slash only", id: "managed/a/b", wantType: "managed", wantName: "a/b"},
		{name: "nested path", id: "managed/team/app/db", wantType: "managed", wantName: "team/app/db"},
		{name: "name starts with a digit", id: "managed/1safe", wantType: "managed", wantName: "1safe"},
		{name: "name ends with a digit", id: "managed/safe1", wantType: "managed", wantName: "safe1"},
		{name: "name starts with a dash", id: "managed/-safe", wantType: "managed", wantName: "-safe"},
		{name: "name with underscore", id: "managed/my_safe", wantType: "managed", wantName: "my_safe"},
		{name: "single-character name", id: "managed/a", wantType: "managed", wantName: "a"},
		{name: "no slash", id: "my-safe", expectError: true},
		{name: "empty", id: "", expectError: true},
		{name: "empty type", id: "/my-safe", expectError: true},
		{name: "empty name", id: "managed/", expectError: true},
		{name: "only a slash", id: "/", expectError: true},
		{name: "name starts with a slash", id: "managed//a", wantType: "managed", wantName: "/a"},
		{name: "name ends with a slash", id: "managed/a/", wantType: "managed", wantName: "a/"},
		{name: "nested name ends with a slash", id: "managed/a/b/", wantType: "managed", wantName: "a/b/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := &SafeResource{}
			req := resource.ImportStateRequest{ID: tt.id}
			resp := &resource.ImportStateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getSafeTestSchema().Type().TerraformType(ctx), nil), Schema: getSafeTestSchema()}}

			r.ImportState(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "Invalid import ID")
			if tt.expectError {
				assert.True(t, resp.State.Raw.IsNull(), "state must not be set for a rejected import ID")
				return
			}
			var id, safeType, name types.String
			require.False(t, resp.State.GetAttribute(ctx, path.Root("id"), &id).HasError())
			require.False(t, resp.State.GetAttribute(ctx, path.Root("type"), &safeType).HasError())
			require.False(t, resp.State.GetAttribute(ctx, path.Root("name"), &name).HasError())
			assert.Equal(t, tt.id, id.ValueString())
			assert.Equal(t, tt.wantType, safeType.ValueString())
			assert.Equal(t, tt.wantName, name.ValueString())
		})
	}
}

// TestSafeResource_Create verifies the payload sent to CreateSafe, the state built from the response, and the API error diagnostics.
func TestSafeResource_Create(t *testing.T) {
	conflict := &response.ConjurError{Code: http.StatusConflict, Message: "safe exists"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	plan := safeTestModel()
	plan.Id, plan.Replicated = types.StringUnknown(), types.BoolUnknown()
	minimal := plan
	minimal.Description, minimal.Environment, minimal.Annotations = types.StringNull(), types.StringNull(), safeAnnotations()
	minimalState := SafeResourceModel{
		Id:          types.StringValue("managed/my-safe"),
		Name:        types.StringValue("my-safe"),
		Type:        types.StringValue("managed"),
		Description: types.StringNull(),
		Environment: types.StringNull(),
		Annotations: safeAnnotations(),
		Replicated:  types.BoolValue(true),
	}
	fullState := safeTestModel()
	noReplicatedState := safeTestModel()
	noReplicatedState.Replicated = types.BoolNull()
	tests := []struct {
		name          string
		data          SafeResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectError   bool
		errorContains []string
		expectedState *SafeResourceModel
	}{
		{
			name: "success",
			data: plan,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("CreateSafe", mock.MatchedBy(func(s conjurapi.Safe) bool {
					return s.Type == "managed" && s.Name == "my-safe" && s.Description == "desc" && s.Environment == "prod" && reflect.DeepEqual(s.Annotations, map[string]string{"env": "prod"})
				})).Return(safeServerResponse(), nil)
			},
			expectedState: &fullState,
		},
		{
			name: "success with minimal plan and server defaults",
			data: minimal,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("CreateSafe", mock.MatchedBy(func(s conjurapi.Safe) bool {
					return s.Annotations != nil && len(s.Annotations) == 0 && s.Description == "" && s.Environment == ""
				})).Return(&conjurapi.Safe{Type: "managed", Name: "my-safe", Replicated: new(true)}, nil)
			},
			expectedState: &minimalState,
		},
		{
			name: "replicated omitted on create becomes null",
			data: plan,
			setupMock: func(m *mocks.MockClientV2) {
				s := safeServerResponse()
				s.Replicated = nil
				m.On("CreateSafe", mock.Anything).Return(s, nil)
			},
			expectedState: &noReplicatedState,
		},
		{name: "generic API error", data: plan, setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateSafe", mock.Anything).Return(nil, fmt.Errorf("permission denied"))
		}, expectError: true, errorContains: []string{"Unable to create safe", "permission denied"}},
		{name: "forbidden", data: plan, setupMock: func(m *mocks.MockClientV2) { m.On("CreateSafe", mock.Anything).Return(nil, forbidden) }, expectError: true, errorContains: []string{"Unable to create safe", "status 403: Forbidden"}},
		{name: "already exists (409)", data: plan, setupMock: func(m *mocks.MockClientV2) { m.On("CreateSafe", mock.Anything).Return(nil, conflict) }, expectError: true, errorContains: []string{"Safe Already Exists", "already exists", "terraform import", "managed/my-safe"}},
		{name: "wrapped 409", data: plan, setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateSafe", mock.Anything).Return(nil, fmt.Errorf("creating safe: %w", conflict))
		}, expectError: true, errorContains: []string{"Safe Already Exists", "already exists", "terraform import", "managed/my-safe"}},
		{name: "SDK SaaS gate", data: plan, setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateSafe", mock.Anything).Return(nil, &contract.FeatureNotSupportedError{
				FeatureName: string(contract.CapabilitySafesV2), Platform: "Idira Secrets Manager/Conjur OSS",
			})
		}, expectError: true, errorContains: []string{"Unable to create safe", "is not supported in"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runSafeCreate(newTestSafeResource(mockV2), tt.data)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			if tt.expectError {
				assert.Len(t, resp.Diagnostics.Errors(), 1)
				assert.True(t, resp.State.Raw.IsNull(), "state must not be set on error")
			} else {
				assert.Empty(t, resp.Diagnostics)
			}
			if tt.expectedState != nil {
				var got SafeResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.Equal(t, *tt.expectedState, got)
			}
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSafeResource_Create_ParseFailureAddsReconcileHint verifies that when CreateSafe succeeds server-side but its response can't be used, no state is saved and the error tells the user to import or delete the safe.
func TestSafeResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.Safe
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"replicated":"x"}`), &decoded)
	tests := []struct {
		name          string
		created       *conjurapi.Safe
		createErr     error
		errorContains string
	}{
		{name: "response body is not JSON", createErr: syntaxErr, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", createErr: typeErr, errorContains: typeErr.Error()},
		{name: "nil response and nil error", errorContains: "the response is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planned := safeTestModel()
			planned.Id, planned.Replicated = types.StringUnknown(), types.BoolUnknown()
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateSafe", mock.Anything).Return(tt.created, tt.createErr)

			resp := runSafeCreate(newTestSafeResource(mockV2), planned)

			assertDiagOutcome(t, resp.Diagnostics, true, `The create request for safe "managed/my-safe" succeeded`)
			assertDiagContains(t, resp.Diagnostics, "import it with `terraform import <resource address> \"managed/my-safe\"`, or delete it")
			assertDiagContains(t, resp.Diagnostics, tt.errorContains)
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSafeResource_Read verifies that Read refreshes the state from GetSafe, removes a missing safe, and leaves the state untouched on error.
func TestSafeResource_Read(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	unauthorized := &response.ConjurError{Code: http.StatusUnauthorized, Message: "Unauthorized"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	internal := &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}
	var decoded conjurapi.Safe
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	withState := func(mod func(*SafeResourceModel)) SafeResourceModel {
		m := safeTestModel()
		mod(&m)
		return m
	}
	withResponse := func(mod func(*conjurapi.Safe)) *conjurapi.Safe {
		s := safeServerResponse()
		mod(s)
		return s
	}
	imported := withState(func(m *SafeResourceModel) {
		m.Description, m.Environment, m.Annotations, m.Replicated = types.StringNull(), types.StringNull(), types.MapNull(types.StringType), types.BoolNull()
	})
	full := safeTestModel()
	drifted := withState(func(m *SafeResourceModel) {
		m.Description, m.Annotations, m.Replicated = types.StringValue("changed"), safeAnnotations("env", "dev"), types.BoolValue(true)
	})
	dropped := withState(func(m *SafeResourceModel) {
		m.Description, m.Environment, m.Annotations = types.StringNull(), types.StringNull(), safeAnnotations()
	})
	replicatedTrue := withState(func(m *SafeResourceModel) { m.Replicated = types.BoolValue(true) })
	importedNoReplicated := withState(func(m *SafeResourceModel) { m.Replicated = types.BoolNull() })
	tests := []struct {
		name            string
		data            SafeResourceModel
		setupMock       func(*mocks.MockClientV2)
		expectError     bool
		errorContains   string
		expectRemoved   bool
		warningContains string
		expectedState   *SafeResourceModel
	}{
		{name: "successful read", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(safeServerResponse(), nil) }, expectedState: &full},
		{
			name: "drift is picked up",
			data: safeTestModel(),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("GetSafe", "managed", "my-safe").Return(withResponse(func(s *conjurapi.Safe) {
					s.Description, s.Annotations, s.Replicated = "changed", map[string]string{"env": "dev"}, new(true)
				}), nil)
			},
			expectedState: &drifted,
		},
		{name: "server dropped optional fields", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetSafe", "managed", "my-safe").Return(&conjurapi.Safe{Type: "managed", Name: "my-safe", Replicated: new(false)}, nil)
		}, expectedState: &dropped},
		{name: "replicated omitted, prior state value kept", data: replicatedTrue, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetSafe", "managed", "my-safe").Return(withResponse(func(s *conjurapi.Safe) { s.Replicated = nil }), nil)
		}, expectedState: &replicatedTrue},
		{name: "read after import", data: imported, setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(safeServerResponse(), nil) }, expectedState: &full},
		{name: "read after import, replicated omitted", data: imported, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetSafe", "managed", "my-safe").Return(withResponse(func(s *conjurapi.Safe) { s.Replicated = nil }), nil)
		}, expectedState: &importedNoReplicated},
		{name: "not found", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, notFound) }, expectRemoved: true, warningContains: "Safe Not Found"},
		{name: "wrapped not found", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetSafe", "managed", "my-safe").Return(nil, fmt.Errorf("reading safe: %w", notFound))
		}, expectRemoved: true, warningContains: "Safe Not Found"},
		{name: "unauthorized", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, unauthorized) }, expectError: true, errorContains: "Unable to read safe, got error: status 401: Unauthorized"},
		{name: "forbidden", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, forbidden) }, expectError: true, errorContains: "status 403: Forbidden"},
		{name: "internal error", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, internal) }, expectError: true, errorContains: "status 500: Internal Server Error"},
		{name: "decode error", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, syntaxErr) }, expectError: true, errorContains: "Unable to read safe"},
		{name: "response for another safe keeps the requested identity", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetSafe", "managed", "my-safe").Return(withResponse(func(s *conjurapi.Safe) { s.Name = "other" }), nil)
		}, expectedState: &full},
		{name: "nil response", data: safeTestModel(), setupMock: func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, nil) }, expectError: true, errorContains: "Unable to parse read safe response"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runSafeRead(newTestSafeResource(mockV2), tt.data)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, tt.errorContains)
			assert.Equal(t, tt.expectRemoved, resp.State.Raw.IsNull())
			if tt.warningContains != "" {
				assertWarningContains(t, resp.Diagnostics, tt.warningContains)
			}
			if tt.expectError {
				var state SafeResourceModel
				require.False(t, resp.State.Get(context.Background(), &state).HasError())
				assert.Equal(t, tt.data, state, "state must be left untouched on error")
			}
			if tt.expectedState != nil {
				assert.Empty(t, resp.Diagnostics)
				var got SafeResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.Equal(t, *tt.expectedState, got)
			}
			mockV2.AssertNotCalled(t, "GetSafeExtended", mock.Anything, mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSafeResource_Update verifies the full-replacement payload sent to ReplaceSafe, the state built from the response, and that errors keep the prior state.
func TestSafeResource_Update(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	withModel := func(mod func(*SafeResourceModel)) SafeResourceModel {
		m := safeTestModel()
		mod(&m)
		return m
	}
	withResponse := func(mod func(*conjurapi.Safe)) *conjurapi.Safe {
		s := safeServerResponse()
		mod(s)
		return s
	}
	newDescription := withModel(func(m *SafeResourceModel) { m.Description = types.StringValue("new") })
	noAnnotations := withModel(func(m *SafeResourceModel) { m.Annotations = safeAnnotations() })
	noDescription := withModel(func(m *SafeResourceModel) { m.Description = types.StringNull() })
	noEnvironment := withModel(func(m *SafeResourceModel) { m.Environment = types.StringNull() })
	moreAnnotations := withModel(func(m *SafeResourceModel) { m.Annotations = safeAnnotations("env", "prod", "team", "x") })
	replicatedTrue := withModel(func(m *SafeResourceModel) { m.Replicated = types.BoolValue(true) })
	oldDescription := withModel(func(m *SafeResourceModel) { m.Description = types.StringValue("old") })
	oldDescriptionReplicatedTrue := withModel(func(m *SafeResourceModel) {
		m.Description, m.Replicated = types.StringValue("old"), types.BoolValue(true)
	})
	tests := []struct {
		name          string
		prior         SafeResourceModel
		planned       SafeResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectError   bool
		errorContains []string
		expectedState *SafeResourceModel
	}{
		{
			name:    "description changed, full payload",
			prior:   safeTestModel(),
			planned: newDescription,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceSafe", mock.MatchedBy(func(s conjurapi.Safe) bool {
					return s.Type == "managed" && s.Name == "my-safe" && s.Description == "new" && s.Environment == "prod" && reflect.DeepEqual(s.Annotations, map[string]string{"env": "prod"})
				})).Return(withResponse(func(s *conjurapi.Safe) { s.Description = "new" }), nil)
			},
			expectedState: &newDescription,
		},
		{
			name:    "all annotations removed, payload has empty map",
			prior:   safeTestModel(),
			planned: noAnnotations,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceSafe", mock.MatchedBy(func(s conjurapi.Safe) bool { return s.Annotations != nil && len(s.Annotations) == 0 })).Return(withResponse(func(s *conjurapi.Safe) { s.Annotations = nil }), nil)
			},
			expectedState: &noAnnotations,
		},
		{
			name:    "description removed, sends empty",
			prior:   safeTestModel(),
			planned: noDescription,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceSafe", mock.MatchedBy(func(s conjurapi.Safe) bool { return s.Description == "" && s.Environment == "prod" })).Return(withResponse(func(s *conjurapi.Safe) { s.Description = "" }), nil)
			},
			expectedState: &noDescription,
		},
		{
			name:    "environment removed, sends empty",
			prior:   safeTestModel(),
			planned: noEnvironment,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceSafe", mock.MatchedBy(func(s conjurapi.Safe) bool { return s.Environment == "" && s.Description == "desc" })).Return(withResponse(func(s *conjurapi.Safe) { s.Environment = "" }), nil)
			},
			expectedState: &noEnvironment,
		},
		{
			name:    "annotation added",
			prior:   safeTestModel(),
			planned: moreAnnotations,
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceSafe", mock.MatchedBy(func(s conjurapi.Safe) bool {
					return reflect.DeepEqual(s.Annotations, map[string]string{"env": "prod", "team": "x"})
				})).Return(withResponse(func(s *conjurapi.Safe) { s.Annotations = map[string]string{"env": "prod", "team": "x"} }), nil)
			},
			expectedState: &moreAnnotations,
		},
		{name: "replicated from response", prior: oldDescription, planned: safeTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("ReplaceSafe", mock.Anything).Return(withResponse(func(s *conjurapi.Safe) { s.Replicated = new(true) }), nil)
		}, expectedState: &replicatedTrue},
		{name: "replicated omitted, prior kept", prior: oldDescriptionReplicatedTrue, planned: replicatedTrue, setupMock: func(m *mocks.MockClientV2) {
			m.On("ReplaceSafe", mock.Anything).Return(withResponse(func(s *conjurapi.Safe) { s.Replicated = nil }), nil)
		}, expectedState: &replicatedTrue},
		{name: "generic API error", prior: safeTestModel(), planned: newDescription, setupMock: func(m *mocks.MockClientV2) { m.On("ReplaceSafe", mock.Anything).Return(nil, fmt.Errorf("boom")) }, expectError: true, errorContains: []string{"Unable to update safe, got error: boom"}},
		{name: "404: error, no recreate, no state removal", prior: safeTestModel(), planned: newDescription, setupMock: func(m *mocks.MockClientV2) { m.On("ReplaceSafe", mock.Anything).Return(nil, notFound) }, expectError: true, errorContains: []string{"Safe Not Found", "no longer exists in Secrets Manager", "terraform apply -refresh-only"}},
		{name: "forbidden", prior: safeTestModel(), planned: newDescription, setupMock: func(m *mocks.MockClientV2) { m.On("ReplaceSafe", mock.Anything).Return(nil, forbidden) }, expectError: true, errorContains: []string{"Unable to update safe", "status 403: Forbidden"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runSafeUpdate(newTestSafeResource(mockV2), tt.prior, tt.planned)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			assert.Empty(t, resp.Diagnostics.Warnings())
			assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
			var got SafeResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			if tt.expectError {
				assert.Equal(t, tt.prior, got, "state must be left untouched on error")
			} else {
				assert.Equal(t, *tt.expectedState, got)
			}
			mockV2.AssertNotCalled(t, "CreateSafe", mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSafeResource_Update_ParseFailureAddsRefreshHint verifies that when ReplaceSafe is applied server-side but its response can't be used, the prior state is kept and the error tells the user how to reconcile it.
func TestSafeResource_Update_ParseFailureAddsRefreshHint(t *testing.T) {
	var decoded conjurapi.Safe
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"replicated":"x"}`), &decoded)
	tests := []struct {
		name          string
		updated       *conjurapi.Safe
		updateErr     error
		errorContains string
	}{
		{name: "response body is not JSON", updateErr: syntaxErr, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", updateErr: typeErr, errorContains: typeErr.Error()},
		{name: "nil response and nil error", errorContains: "the response is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prior := safeTestModel()
			planned := safeTestModel()
			planned.Description = types.StringValue("new")
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("ReplaceSafe", mock.Anything).Return(tt.updated, tt.updateErr)

			resp := runSafeUpdate(newTestSafeResource(mockV2), prior, planned)

			assertDiagOutcome(t, resp.Diagnostics, true, `The update request for safe "managed/my-safe" succeeded`)
			assertDiagContains(t, resp.Diagnostics, "terraform apply -refresh-only")
			assertDiagContains(t, resp.Diagnostics, tt.errorContains)
			var got SafeResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			assert.Equal(t, prior, got)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSafeResource_Delete verifies that Delete calls DeleteSafe without any pre-check, and the delete error diagnostics.
func TestSafeResource_Delete(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	forbiddenManaged := &response.ConjurError{Code: http.StatusForbidden, Message: "cannot delete"}
	internal := &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}
	managedErr := []string{`Unable to delete safe "managed/my-safe"`, "status 403: cannot delete", "If this is a 'managed' safe", "terraform state rm <resource address>"}
	tests := []struct {
		name             string
		deleteErr        error
		expectError      bool
		errorContains    []string
		errorNotContains string
		warningContains  string
	}{
		{name: "safe is deleted"},
		{name: "delete 404 (race) is a warning", deleteErr: notFound, warningContains: "Safe Not Found"},
		{name: "delete wrapped 404", deleteErr: fmt.Errorf("deleting safe: %w", notFound), warningContains: "Safe Not Found"},
		{name: "managed safe, 403", deleteErr: forbiddenManaged, expectError: true, errorContains: managedErr},
		{name: "wrapped managed 403", deleteErr: fmt.Errorf("deleting safe: %w", forbiddenManaged), expectError: true, errorContains: managedErr},
		{name: "delete internal error", deleteErr: internal, expectError: true, errorContains: []string{"Unable to delete safe, got error: status 500: Internal Server Error"}, errorNotContains: "terraform state rm"},
		{name: "delete generic error", deleteErr: fmt.Errorf("boom"), expectError: true, errorContains: []string{"Unable to delete safe, got error: boom"}, errorNotContains: "terraform state rm"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("DeleteSafe", "managed", "my-safe").Return(tt.deleteErr).Once()

			resp := runSafeDelete(newTestSafeResource(mockV2), safeTestModel())

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			if tt.errorNotContains != "" {
				for _, d := range resp.Diagnostics.Errors() {
					assert.NotContains(t, d.Detail(), tt.errorNotContains)
				}
			}
			if tt.warningContains != "" {
				assertWarningContains(t, resp.Diagnostics, tt.warningContains)
			} else {
				assert.Empty(t, resp.Diagnostics.Warnings())
			}
			mockV2.AssertNotCalled(t, "GetSafe", mock.Anything, mock.Anything)
			mockV2.AssertNotCalled(t, "GetSafeExtended", mock.Anything, mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSafeResource_ApplyRevalidates verifies that values unknown at plan time and invalid at apply time are rejected before any API call.
func TestSafeResource_ApplyRevalidates(t *testing.T) {
	tests := []struct {
		name          string
		change        func(*SafeResourceModel)
		errorContains []string
	}{
		{name: "blank name", change: func(m *SafeResourceModel) { m.Name = types.StringValue(" ") }, errorContains: []string{"Safe name cannot be empty."}},
		{name: "blank type", change: func(m *SafeResourceModel) { m.Type = types.StringValue("") }, errorContains: []string{"Safe type cannot be empty."}},
		{name: "slash in type", change: func(m *SafeResourceModel) { m.Type = types.StringValue("managed/x") }, errorContains: []string{"Invalid safe type", "must not contain '/'"}},
		{name: "empty annotation key", change: func(m *SafeResourceModel) { m.Annotations = safeAnnotations("", "x") }, errorContains: []string{"Safe annotations key cannot be empty."}},
		{name: "whitespace-only annotation key", change: func(m *SafeResourceModel) { m.Annotations = safeAnnotations("   ", "x") }, errorContains: []string{"Safe annotations key cannot be empty."}},
		{name: "empty annotation value", change: func(m *SafeResourceModel) { m.Annotations = safeAnnotations("env", "") }, errorContains: []string{"Safe annotations value cannot be empty."}},
	}

	for _, tt := range tests {
		data := safeTestModel()
		tt.change(&data)
		t.Run("create/"+tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			resp := runSafeCreate(newTestSafeResource(mockV2), data)
			assertDiagOutcome(t, resp.Diagnostics, true, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertNotCalled(t, "CreateSafe", mock.Anything)
		})
		t.Run("update/"+tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			resp := runSafeUpdate(newTestSafeResource(mockV2), safeTestModel(), data)
			assertDiagOutcome(t, resp.Diagnostics, true, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			var got SafeResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			assert.Equal(t, safeTestModel(), got)
			mockV2.AssertNotCalled(t, "ReplaceSafe", mock.Anything)
		})
	}
}

// TestSafeResource_NilClient verifies that every CRUD operation without a configured client only warns and makes no API call.
func TestSafeResource_NilClient(t *testing.T) {
	tests := []struct {
		name string
		run  func(*SafeResource) diag.Diagnostics
	}{
		{name: "create", run: func(r *SafeResource) diag.Diagnostics { return runSafeCreate(r, safeTestModel()).Diagnostics }},
		{name: "read", run: func(r *SafeResource) diag.Diagnostics { return runSafeRead(r, safeTestModel()).Diagnostics }},
		{name: "update", run: func(r *SafeResource) diag.Diagnostics {
			return runSafeUpdate(r, safeTestModel(), safeTestModel()).Diagnostics
		}},
		{name: "delete", run: func(r *SafeResource) diag.Diagnostics { return runSafeDelete(r, safeTestModel()).Diagnostics }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := tt.run(&SafeResource{})
			assert.False(t, diags.HasError(), "expected no error diagnostics, got: %v", diags.Errors())
			assertWarningContains(t, diags, "Provider client not configured")
		})
	}
}

// TestSafeResource_ErrorDetailIsSanitized verifies that server-supplied text placed into diagnostics is stripped of control and bidi characters and truncated.
func TestSafeResource_ErrorDetailIsSanitized(t *testing.T) {
	serverErr := &response.ConjurError{Code: http.StatusInternalServerError, Message: "boom\x1b[31m\r\n\u202edcba" + strings.Repeat("x", 1024)}
	sanitized := "status 500: boom [31m   dcba"
	tests := []struct {
		name           string
		setupMock      func(*mocks.MockClientV2)
		run            func(*SafeResource) diag.Diagnostics
		detailContains []string
	}{
		{
			name:           "create API error",
			setupMock:      func(m *mocks.MockClientV2) { m.On("CreateSafe", mock.Anything).Return(nil, serverErr) },
			run:            func(r *SafeResource) diag.Diagnostics { return runSafeCreate(r, safeTestModel()).Diagnostics },
			detailContains: []string{"Unable to create safe, got error: " + sanitized, "... (truncated)"},
		},
		{
			name:           "read API error",
			setupMock:      func(m *mocks.MockClientV2) { m.On("GetSafe", "managed", "my-safe").Return(nil, serverErr) },
			run:            func(r *SafeResource) diag.Diagnostics { return runSafeRead(r, safeTestModel()).Diagnostics },
			detailContains: []string{"Unable to read safe, got error: " + sanitized, "... (truncated)"},
		},
		{
			name:      "update API error",
			setupMock: func(m *mocks.MockClientV2) { m.On("ReplaceSafe", mock.Anything).Return(nil, serverErr) },
			run: func(r *SafeResource) diag.Diagnostics {
				planned := safeTestModel()
				planned.Description = types.StringValue("new")
				return runSafeUpdate(r, safeTestModel(), planned).Diagnostics
			},
			detailContains: []string{"Unable to update safe, got error: " + sanitized, "... (truncated)"},
		},
		{
			name:           "delete API error",
			setupMock:      func(m *mocks.MockClientV2) { m.On("DeleteSafe", "managed", "my-safe").Return(serverErr) },
			run:            func(r *SafeResource) diag.Diagnostics { return runSafeDelete(r, safeTestModel()).Diagnostics },
			detailContains: []string{"Unable to delete safe, got error: " + sanitized, "... (truncated)"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			diags := tt.run(newTestSafeResource(mockV2))

			require.Len(t, diags.Errors(), 1)
			detail := diags.Errors()[0].Detail()
			assert.False(t, strings.ContainsFunc(detail, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }), "detail contains control characters: %q", detail)
			for _, s := range tt.detailContains {
				assert.Contains(t, detail, s)
			}
			mockV2.AssertExpectations(t)
		})
	}
}

// getSafeTestSchema returns the schema used to build tfsdk.Plan / tfsdk.State in tests.
func getSafeTestSchema() schema.Schema {
	var resp resource.SchemaResponse
	NewSafeResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func newTestSafeResource(client api.ClientV2) *SafeResource {
	r := NewSafeResource().(*SafeResource)
	r.client = client
	return r
}

// safeAnnotations builds an annotations map from key/value pairs; safeAnnotations() is the empty known map.
func safeAnnotations(kv ...string) types.Map {
	elems := map[string]attr.Value{}
	for i := 0; i+1 < len(kv); i += 2 {
		elems[kv[i]] = types.StringValue(kv[i+1])
	}
	return types.MapValueMust(types.StringType, elems)
}

func safeTestModel() SafeResourceModel {
	return SafeResourceModel{
		Id:          types.StringValue("managed/my-safe"),
		Name:        types.StringValue("my-safe"),
		Type:        types.StringValue("managed"),
		Description: types.StringValue("desc"),
		Environment: types.StringValue("prod"),
		Annotations: safeAnnotations("env", "prod"),
		Replicated:  types.BoolValue(false),
	}
}

func safeServerResponse() *conjurapi.Safe {
	return &conjurapi.Safe{
		Type:        "managed",
		Name:        "my-safe",
		Description: "desc",
		Environment: "prod",
		Annotations: map[string]string{"env": "prod"},
		CreatedAt:   "2026-01-02T03:04:05Z",
		Replicated:  new(false),
	}
}

func runSafeCreate(r *SafeResource, data SafeResourceModel) *resource.CreateResponse {
	req := resource.CreateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}}
	resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getSafeTestSchema().Type().TerraformType(context.Background()), nil), Schema: getSafeTestSchema()}}
	req.Plan.Set(context.Background(), &data)
	r.Create(context.Background(), req, resp)
	return resp
}

func runSafeRead(r *SafeResource, data SafeResourceModel) *resource.ReadResponse {
	req := resource.ReadRequest{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}}
	req.State.Set(context.Background(), &data)
	resp := &resource.ReadResponse{State: tfsdk.State{Raw: req.State.Raw.Copy(), Schema: getSafeTestSchema()}}
	r.Read(context.Background(), req, resp)
	return resp
}

func runSafeUpdate(r *SafeResource, prior, planned SafeResourceModel) *resource.UpdateResponse {
	req := resource.UpdateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}, State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}}
	req.Plan.Set(context.Background(), &planned)
	req.State.Set(context.Background(), &prior)
	resp := &resource.UpdateResponse{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}}
	resp.State.Set(context.Background(), &prior)
	r.Update(context.Background(), req, resp)
	return resp
}

func runSafeDelete(r *SafeResource, data SafeResourceModel) *resource.DeleteResponse {
	req := resource.DeleteRequest{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}}
	req.State.Set(context.Background(), &data)
	resp := &resource.DeleteResponse{State: tfsdk.State{Raw: req.State.Raw.Copy(), Schema: getSafeTestSchema()}}
	r.Delete(context.Background(), req, resp)
	return resp
}

func buildSafeConfigFromModel(data SafeResourceModel) tfsdk.Config {
	plan := tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSafeTestSchema()}
	plan.Set(context.Background(), &data)
	return tfsdk.Config{Raw: plan.Raw, Schema: getSafeTestSchema()}
}
