package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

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

// getManagedSecretTestSchema returns the schema used to build tfsdk.Plan / tfsdk.State / tfsdk.Config in tests.
func getManagedSecretTestSchema() schema.Schema {
	var resp resource.SchemaResponse
	NewManagedSecretResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func newTestManagedSecretResource(client api.ClientV2) *ManagedSecretResource {
	r := NewManagedSecretResource().(*ManagedSecretResource)
	r.client = client
	return r
}

// managedSecretTestModel is a fully known model as it is held in the state: value_wo is always null there.
func managedSecretTestModel() ManagedSecretResourceModel {
	return ManagedSecretResourceModel{
		Id:             types.StringValue("my-safe/my-secret"),
		Name:           types.StringValue("my-secret"),
		SafeName:       types.StringValue("my-safe"),
		MimeType:       types.StringValue("text/plain"),
		ValueWO:        types.StringNull(),
		ValueWOVersion: types.Int32Value(1),
		Annotations:    testAnnotations("env", "prod"),
		Version:        types.Int32Value(1),
		CreatedAt:      types.StringValue("2026-01-02T03:04:05Z"),
		LastUpdated:    types.StringValue("2026-01-02T03:04:05Z"),
		Replicated:     types.BoolValue(false),
	}
}

// managedSecretPlannedCreateModel is the model Terraform plans for a creation: the computed attributes are unknown and value_wo is null, as write-only values are never part of the plan.
func managedSecretPlannedCreateModel() ManagedSecretResourceModel {
	data := managedSecretTestModel()
	data.Id, data.Version, data.CreatedAt, data.LastUpdated, data.Replicated = types.StringUnknown(), types.Int32Unknown(), types.StringUnknown(), types.StringUnknown(), types.BoolUnknown()
	return data
}

func managedSecretServerResponse() *conjurapi.ManagedSecret {
	return &conjurapi.ManagedSecret{
		Name:        "my-secret",
		Annotations: map[string]string{"env": "prod"},
		MimeType:    "text/plain",
		CreatedAt:   "2026-01-02T03:04:05Z",
		Version:     1,
		LastUpdated: "2026-01-02T03:04:05Z",
		Replicated:  new(false),
		Safe:        &conjurapi.SafeDetails{Type: "managed", Name: "my-safe"},
	}
}

// managedSecretConfig builds the config for a model. Unlike the plan, the config holds the real write-only value.
func managedSecretConfig(data ManagedSecretResourceModel, valueWO types.String) tfsdk.Config {
	data.ValueWO = valueWO
	plan := newPlanWithSchema(getManagedSecretTestSchema())
	plan.Set(context.Background(), &data)
	return tfsdk.Config{Raw: plan.Raw, Schema: getManagedSecretTestSchema()}
}

// managedSecretPlan builds the plan for a model. Write-only values are nullified in the plan by the framework, so value_wo is always null here.
func managedSecretPlan(data ManagedSecretResourceModel) tfsdk.Plan {
	data.ValueWO = types.StringNull()
	plan := newPlanWithSchema(getManagedSecretTestSchema())
	plan.Set(context.Background(), &data)
	return plan
}

func runManagedSecretCreate(r *ManagedSecretResource, planned ManagedSecretResourceModel, valueWO types.String) *resource.CreateResponse {
	req := resource.CreateRequest{Plan: managedSecretPlan(planned), Config: managedSecretConfig(planned, valueWO)}
	resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getManagedSecretTestSchema().Type().TerraformType(context.Background()), nil), Schema: getManagedSecretTestSchema()}}
	r.Create(context.Background(), req, resp)
	return resp
}

func runManagedSecretRead(r *ManagedSecretResource, data ManagedSecretResourceModel) *resource.ReadResponse {
	return runResourceRead(r, getManagedSecretTestSchema(), &data)
}

func runManagedSecretUpdate(r *ManagedSecretResource, prior, planned ManagedSecretResourceModel, valueWO types.String) *resource.UpdateResponse {
	req := resource.UpdateRequest{Plan: managedSecretPlan(planned), State: newStateWithSchema(getManagedSecretTestSchema()), Config: managedSecretConfig(planned, valueWO)}
	req.State.Set(context.Background(), &prior)
	resp := &resource.UpdateResponse{State: tfsdk.State{Raw: req.State.Raw.Copy(), Schema: getManagedSecretTestSchema()}}
	r.Update(context.Background(), req, resp)
	return resp
}

func runManagedSecretDelete(r *ManagedSecretResource, data ManagedSecretResourceModel) *resource.DeleteResponse {
	return runResourceDelete(r, getManagedSecretTestSchema(), &data)
}

// TestManagedSecretResource_Metadata verifies the resource type name.
func TestManagedSecretResource_Metadata(t *testing.T) {
	resp := &resource.MetadataResponse{}
	NewManagedSecretResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "conjur"}, resp)
	assert.Equal(t, "conjur_managed_secret", resp.TypeName)
}

// TestManagedSecretResource_Schema pins the attribute flags, plan modifiers, the write-only value_wo and the annotations default.
func TestManagedSecretResource_Schema(t *testing.T) {
	ctx := context.Background()
	s := getManagedSecretTestSchema()
	requiresReplace := stringplanmodifier.RequiresReplace().Description(ctx)
	hasStringModifier := func(attribute schema.StringAttribute, description string) bool {
		for _, m := range attribute.PlanModifiers {
			if m.Description(ctx) == description {
				return true
			}
		}
		return false
	}

	useStateForUnknown := stringplanmodifier.UseStateForUnknown().Description(ctx)
	for _, name := range []string{"id", "created_at", "last_updated"} {
		t.Run(name, func(t *testing.T) {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, attribute.Computed)
			assert.False(t, attribute.Required)
			assert.False(t, attribute.Optional)
			assert.False(t, attribute.WriteOnly)
			// id and created_at never change on update, unlike last_updated
			assert.Equal(t, name != "last_updated", hasStringModifier(attribute, useStateForUnknown))
		})
	}

	t.Run("version", func(t *testing.T) {
		attribute, ok := s.Attributes["version"].(schema.Int32Attribute)
		require.True(t, ok)
		assert.True(t, attribute.Computed)
		assert.False(t, attribute.Required)
		assert.False(t, attribute.Optional)
		assert.Empty(t, attribute.PlanModifiers, "the version changes when the value is updated")
	})

	t.Run("replicated", func(t *testing.T) {
		attribute, ok := s.Attributes["replicated"].(schema.BoolAttribute)
		require.True(t, ok)
		assert.True(t, attribute.Computed)
		assert.False(t, attribute.Required)
		assert.False(t, attribute.Optional)
		require.Len(t, attribute.PlanModifiers, 1)
		assert.Equal(t, boolplanmodifier.UseStateForUnknown().Description(ctx), attribute.PlanModifiers[0].Description(ctx))
	})

	for _, name := range []string{"name", "safe_name"} {
		t.Run(name, func(t *testing.T) {
			attribute, ok := s.Attributes[name].(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, attribute.Required)
			assert.False(t, attribute.Optional)
			assert.False(t, attribute.Computed)
			assert.False(t, attribute.WriteOnly)
			assert.True(t, hasStringModifier(attribute, requiresReplace))
		})
	}

	t.Run("mime_type", func(t *testing.T) {
		attribute, ok := s.Attributes["mime_type"].(schema.StringAttribute)
		require.True(t, ok)
		assert.True(t, attribute.Optional)
		assert.False(t, attribute.Computed)
		assert.False(t, attribute.Required)
		assert.False(t, attribute.WriteOnly)
		assert.False(t, hasStringModifier(attribute, requiresReplace))
	})

	t.Run("value_wo", func(t *testing.T) {
		attribute, ok := s.Attributes["value_wo"].(schema.StringAttribute)
		require.True(t, ok)
		assert.True(t, attribute.Optional)
		assert.True(t, attribute.WriteOnly)
		assert.False(t, attribute.Computed)
		assert.False(t, attribute.Required)
		assert.False(t, hasStringModifier(attribute, requiresReplace))
	})

	t.Run("value_wo_version", func(t *testing.T) {
		attribute, ok := s.Attributes["value_wo_version"].(schema.Int32Attribute)
		require.True(t, ok)
		assert.True(t, attribute.Optional)
		assert.False(t, attribute.Computed)
		assert.False(t, attribute.Required)
		assert.False(t, attribute.WriteOnly)
	})

	t.Run("annotations", func(t *testing.T) {
		attribute, ok := s.Attributes["annotations"].(schema.MapAttribute)
		require.True(t, ok)
		assert.Equal(t, types.StringType, attribute.ElementType)
		assert.True(t, attribute.Optional)
		assert.True(t, attribute.Computed)
		assert.False(t, attribute.Required)
		require.NotNil(t, attribute.Default)
		dresp := &defaults.MapResponse{}
		attribute.Default.DefaultMap(ctx, defaults.MapRequest{}, dresp)
		assert.Equal(t, types.MapValueMust(types.StringType, map[string]attr.Value{}), dresp.PlanValue)
		assert.False(t, dresp.PlanValue.IsNull())
		assert.False(t, dresp.PlanValue.IsUnknown())
		assert.Empty(t, dresp.PlanValue.Elements())
	})
}

// TestDetectManagedSecretChanges verifies which parts (metadata, value) are reported as changed. plan.ValueWO holds the value from the config, as write-only values are never part of the plan.
func TestDetectManagedSecretChanges(t *testing.T) {
	value := types.StringValue("new-secret")
	withTeam := testAnnotations("env", "prod", "team", "a")
	tests := []struct {
		name         string
		modifyPlan   func(*ManagedSecretResourceModel)
		modifyState  func(*ManagedSecretResourceModel)
		wantMetadata bool
		wantValue    bool
	}{
		{name: "nothing changed", modifyPlan: func(p *ManagedSecretResourceModel) {}},
		{name: "only mime_type changed", modifyPlan: func(p *ManagedSecretResourceModel) { p.MimeType = types.StringValue("application/json") }, wantMetadata: true},
		{name: "mime_type set to null", modifyPlan: func(p *ManagedSecretResourceModel) { p.MimeType = types.StringNull() }, wantMetadata: true},
		{name: "mime_type set from null", modifyState: func(s *ManagedSecretResourceModel) { s.MimeType = types.StringNull() }, wantMetadata: true},
		{name: "annotation added", modifyPlan: func(p *ManagedSecretResourceModel) { p.Annotations = withTeam }, wantMetadata: true},
		{name: "annotation removed", modifyPlan: func(p *ManagedSecretResourceModel) { p.Annotations = testAnnotations() }, wantMetadata: true},
		{name: "annotation value changed", modifyPlan: func(p *ManagedSecretResourceModel) { p.Annotations = testAnnotations("env", "dev") }, wantMetadata: true},
		{name: "annotation key renamed", modifyPlan: func(p *ManagedSecretResourceModel) { p.Annotations = testAnnotations("stage", "prod") }, wantMetadata: true},
		{name: "annotations null to empty", modifyPlan: func(p *ManagedSecretResourceModel) { p.Annotations = testAnnotations() }, modifyState: func(s *ManagedSecretResourceModel) { s.Annotations = types.MapNull(types.StringType) }, wantMetadata: true},
		{name: "annotations empty in both", modifyPlan: func(p *ManagedSecretResourceModel) { p.Annotations = testAnnotations() }, modifyState: func(s *ManagedSecretResourceModel) { s.Annotations = testAnnotations() }},
		{name: "value with bumped version", modifyPlan: func(p *ManagedSecretResourceModel) { p.ValueWO, p.ValueWOVersion = value, types.Int32Value(2) }, wantValue: true},
		{name: "value with the same version", modifyPlan: func(p *ManagedSecretResourceModel) { p.ValueWO = value }},
		{name: "bumped version without value", modifyPlan: func(p *ManagedSecretResourceModel) { p.ValueWOVersion = types.Int32Value(2) }},
		{name: "value with null state version after import", modifyPlan: func(p *ManagedSecretResourceModel) { p.ValueWO, p.ValueWOVersion = value, types.Int32Value(1) }, modifyState: func(s *ManagedSecretResourceModel) { s.ValueWOVersion = types.Int32Null() }, wantValue: true},
		{name: "value with both versions null", modifyPlan: func(p *ManagedSecretResourceModel) { p.ValueWO, p.ValueWOVersion = value, types.Int32Null() }, modifyState: func(s *ManagedSecretResourceModel) { s.ValueWOVersion = types.Int32Null() }},
		{name: "value with version removed", modifyPlan: func(p *ManagedSecretResourceModel) { p.ValueWO, p.ValueWOVersion = value, types.Int32Null() }, wantValue: true},
		{name: "metadata and value both changed", modifyPlan: func(p *ManagedSecretResourceModel) {
			p.MimeType, p.ValueWO, p.ValueWOVersion = types.StringValue("application/json"), value, types.Int32Value(2)
		}, wantMetadata: true, wantValue: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, state := managedSecretTestModel(), managedSecretTestModel()
			if tt.modifyPlan != nil {
				tt.modifyPlan(&plan)
			}
			if tt.modifyState != nil {
				tt.modifyState(&state)
			}
			metadataChanged, valueChanged := detectManagedSecretChanges(&plan, &state)
			assert.Equal(t, tt.wantMetadata, metadataChanged, "metadataChanged")
			assert.Equal(t, tt.wantValue, valueChanged, "valueChanged")
		})
	}
}

// TestBuildManagedSecretUpdate verifies the ReplaceManagedSecret payload, in particular that the value is only sent when requested.
func TestBuildManagedSecretUpdate(t *testing.T) {
	annotations := map[string]string{"env": "prod", "team": "a"}
	tests := []struct {
		name         string
		modifyData   func(*ManagedSecretResourceModel)
		annotations  map[string]string
		includeValue bool
		want         conjurapi.ManagedSecretUpdate
	}{
		{name: "full payload with value", modifyData: func(d *ManagedSecretResourceModel) { d.ValueWO = types.StringValue("s3cret") }, annotations: annotations, includeValue: true, want: conjurapi.ManagedSecretUpdate{Value: "s3cret", MimeType: "text/plain", Annotations: annotations}},
		{name: "value is not sent when includeValue is false", modifyData: func(d *ManagedSecretResourceModel) { d.ValueWO = types.StringValue("s3cret") }, annotations: annotations, includeValue: false, want: conjurapi.ManagedSecretUpdate{MimeType: "text/plain", Annotations: annotations}},
		{name: "includeValue with null value", annotations: annotations, includeValue: true, want: conjurapi.ManagedSecretUpdate{MimeType: "text/plain", Annotations: annotations}},
		{name: "null mime_type", modifyData: func(d *ManagedSecretResourceModel) { d.MimeType = types.StringNull() }, annotations: annotations, want: conjurapi.ManagedSecretUpdate{Annotations: annotations}},
		{name: "nil annotations", annotations: nil, want: conjurapi.ManagedSecretUpdate{MimeType: "text/plain"}},
		{name: "empty annotations", annotations: map[string]string{}, want: conjurapi.ManagedSecretUpdate{MimeType: "text/plain", Annotations: map[string]string{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := managedSecretTestModel()
			if tt.modifyData != nil {
				tt.modifyData(&data)
			}
			got := buildManagedSecretUpdate(&data, tt.annotations, tt.includeValue)
			assert.Equal(t, tt.want, got)
			if !tt.includeValue {
				assert.Empty(t, got.Value)
			}
		})
	}
}

// TestParseManagedSecretResponse tests copying a server response into the resource model, including the optional values.
func TestParseManagedSecretResponse(t *testing.T) {
	prior := func(change func(*ManagedSecretResourceModel)) ManagedSecretResourceModel {
		data := managedSecretPlannedCreateModel()
		if change != nil {
			change(&data)
		}
		return data
	}
	responseFunc := func(change func(*conjurapi.ManagedSecret)) *conjurapi.ManagedSecret {
		secret := managedSecretServerResponse()
		change(secret)
		return secret
	}
	expected := func(change func(*ManagedSecretResourceModel)) ManagedSecretResourceModel {
		data := managedSecretTestModel()
		if change != nil {
			change(&data)
		}
		return data
	}
	tests := []struct {
		name          string
		prior         ManagedSecretResourceModel
		secret        *conjurapi.ManagedSecret
		expected      ManagedSecretResourceModel
		expectError   bool
		errorContains string
	}{
		{name: "full response", prior: prior(nil), secret: managedSecretServerResponse(), expected: expected(nil)},
		{name: "safe omitted in response", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Safe = nil }), expected: expected(nil)},
		{name: "version is copied", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Version = 7 }), expected: expected(func(d *ManagedSecretResourceModel) { d.Version = types.Int32Value(7) })},
		{name: "replicated true from secret", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = new(true) }), expected: expected(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(true) })},
		{name: "replicated false from secret", prior: prior(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(true) }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = new(false) }), expected: expected(nil)},
		{name: "replicated from safe when omitted on secret", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = nil; s.Safe.Replicated = true }), expected: expected(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(true) })},
		{name: "secret replicated takes precedence over safe", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = new(false); s.Safe.Replicated = true }), expected: expected(nil)},
		{name: "replicated omitted, prior unknown, becomes null", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = nil; s.Safe = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolNull() })},
		{name: "replicated omitted, prior known true, kept", prior: prior(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(true) }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = nil; s.Safe = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(true) })},
		{name: "replicated omitted, prior known false, kept", prior: prior(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(false) }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = nil; s.Safe = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolValue(false) })},
		{name: "replicated omitted, prior null, stays null", prior: prior(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolNull() }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Replicated = nil; s.Safe = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Replicated = types.BoolNull() })},
		{name: "empty mime becomes null", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.MimeType = "" }), expected: expected(func(d *ManagedSecretResourceModel) { d.MimeType = types.StringNull() })},
		{name: "empty created_at becomes null", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.CreatedAt = "" }), expected: expected(func(d *ManagedSecretResourceModel) { d.CreatedAt = types.StringNull() })},
		{name: "empty last_updated becomes null", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.LastUpdated = "" }), expected: expected(func(d *ManagedSecretResourceModel) { d.LastUpdated = types.StringNull() })},
		{name: "no annotations, prior null, becomes {}", prior: prior(func(d *ManagedSecretResourceModel) { d.Annotations = types.MapNull(types.StringType) }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Annotations = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "empty annotations map, prior null, becomes {}", prior: prior(func(d *ManagedSecretResourceModel) { d.Annotations = types.MapNull(types.StringType) }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Annotations = map[string]string{} }), expected: expected(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "no annotations, prior {}, stays {}", prior: prior(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Annotations = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "empty annotations map, prior {}, stays {}", prior: prior(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Annotations = map[string]string{} }), expected: expected(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "server annotations replace prior (drift)", prior: prior(func(d *ManagedSecretResourceModel) {
			d.Annotations = testAnnotations("env", "dev", "team", "a")
		}), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Annotations = map[string]string{"env": "prod", "owner": "me"} }), expected: expected(func(d *ManagedSecretResourceModel) {
			d.Annotations = testAnnotations("env", "prod", "owner", "me")
		})},
		{name: "no annotations, prior non-empty, becomes {}", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Annotations = nil }), expected: expected(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() })},
		{name: "safe name with slash", prior: prior(func(d *ManagedSecretResourceModel) { d.SafeName = types.StringValue("team/app") }), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Safe.Name = "team/app" }), expected: expected(func(d *ManagedSecretResourceModel) {
			d.Id = types.StringValue("team/app/my-secret")
			d.SafeName = types.StringValue("team/app")
		})},
		{name: "nil response", prior: prior(nil), secret: nil, expectError: true, errorContains: "the response is empty"},
		{name: "response for another name keeps the requested identity", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Name = "other" }), expected: expected(nil)},
		{name: "response for another safe keeps the requested identity", prior: prior(nil), secret: responseFunc(func(s *conjurapi.ManagedSecret) { s.Safe.Name = "other-safe" }), expected: expected(nil)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.prior

			err := parseManagedSecretResponse(context.Background(), tt.secret, &data)

			if tt.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorContains)
				assert.Equal(t, tt.prior, data)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, data)
			assert.True(t, data.ValueWO.IsNull())
			assert.False(t, data.Annotations.IsUnknown())
		})
	}
}

// TestManagedSecretResource_ValidateConfig is the single place where the managed secret validation rules are tested: blank, null and unknown values of every validated attribute, and the annotation key/value rules.
func TestManagedSecretResource_ValidateConfig(t *testing.T) {
	str := types.StringValue
	annotationsOf := func(kv map[string]attr.Value) types.Map { return types.MapValueMust(types.StringType, kv) }
	base := func(change func(*ManagedSecretResourceModel)) ManagedSecretResourceModel {
		data := managedSecretPlannedCreateModel()
		if change != nil {
			change(&data)
		}
		return data
	}
	tests := []struct {
		name          string
		data          ManagedSecretResourceModel
		valueWO       types.String
		errorContains []string
	}{
		{name: "valid full config", data: base(nil), valueWO: str("s3cr3t")},
		{name: "minimal config with null optional values", data: base(func(d *ManagedSecretResourceModel) {
			d.MimeType, d.ValueWOVersion, d.Annotations = types.StringNull(), types.Int32Null(), types.MapNull(types.StringType)
		}), valueWO: types.StringNull()},
		{name: "minimal config with empty annotations", data: base(func(d *ManagedSecretResourceModel) {
			d.MimeType, d.Annotations = types.StringNull(), testAnnotations()
		}), valueWO: types.StringNull()},

		{name: "name with inner spaces", data: base(func(d *ManagedSecretResourceModel) { d.Name = str("my secret") }), valueWO: str("v")},
		{name: "empty name", data: base(func(d *ManagedSecretResourceModel) { d.Name = str("") }), valueWO: str("v"), errorContains: []string{"Secret name cannot be empty."}},
		{name: "whitespace-only name", data: base(func(d *ManagedSecretResourceModel) { d.Name = str(" \t\n ") }), valueWO: str("v"), errorContains: []string{"Secret name cannot be empty."}},
		{name: "null name is left to the framework", data: base(func(d *ManagedSecretResourceModel) { d.Name = types.StringNull() }), valueWO: str("v")},
		{name: "unknown name", data: base(func(d *ManagedSecretResourceModel) { d.Name = types.StringUnknown() }), valueWO: str("v")},

		{name: "safe_name with inner spaces", data: base(func(d *ManagedSecretResourceModel) { d.SafeName = str("my safe") }), valueWO: str("v")},
		{name: "empty safe_name", data: base(func(d *ManagedSecretResourceModel) { d.SafeName = str("") }), valueWO: str("v"), errorContains: []string{"Safe name cannot be empty."}},
		{name: "whitespace-only safe_name", data: base(func(d *ManagedSecretResourceModel) { d.SafeName = str("   ") }), valueWO: str("v"), errorContains: []string{"Safe name cannot be empty."}},
		{name: "null safe_name is left to the framework", data: base(func(d *ManagedSecretResourceModel) { d.SafeName = types.StringNull() }), valueWO: str("v")},
		{name: "unknown safe_name", data: base(func(d *ManagedSecretResourceModel) { d.SafeName = types.StringUnknown() }), valueWO: str("v")},

		{name: "mime_type with parameters", data: base(func(d *ManagedSecretResourceModel) { d.MimeType = str("text/plain; charset=utf-8") }), valueWO: str("v")},
		{name: "empty mime_type", data: base(func(d *ManagedSecretResourceModel) { d.MimeType = str("") }), valueWO: str("v"), errorContains: []string{"MIME type cannot be empty."}},
		{name: "whitespace-only mime_type", data: base(func(d *ManagedSecretResourceModel) { d.MimeType = str(" ") }), valueWO: str("v"), errorContains: []string{"MIME type cannot be empty."}},
		{name: "null mime_type", data: base(func(d *ManagedSecretResourceModel) { d.MimeType = types.StringNull() }), valueWO: str("v")},
		{name: "unknown mime_type", data: base(func(d *ManagedSecretResourceModel) { d.MimeType = types.StringUnknown() }), valueWO: str("v")},

		{name: "value_wo with surrounding whitespace", data: base(nil), valueWO: str("  padded value\n")},
		{name: "empty value_wo", data: base(nil), valueWO: str(""), errorContains: []string{"Secret value cannot be empty."}},
		{name: "whitespace-only value_wo", data: base(nil), valueWO: str(" \t "), errorContains: []string{"Secret value cannot be empty."}},
		{name: "null value_wo is left to ModifyPlan", data: base(nil), valueWO: types.StringNull()},
		{name: "unknown value_wo", data: base(nil), valueWO: types.StringUnknown()},

		{name: "annotations normal", data: base(func(d *ManagedSecretResourceModel) {
			d.Annotations = testAnnotations("env", "prod", "team", "a")
		}), valueWO: str("v")},
		{name: "annotation key and value with inner spaces", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations("my key", "my value") }), valueWO: str("v")},
		{name: "annotation empty value", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations("env", "") }), valueWO: str("v"), errorContains: []string{"Secret annotations value cannot be empty."}},
		{name: "annotation whitespace-only value", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations("env", " \t ") }), valueWO: str("v"), errorContains: []string{"Secret annotations value cannot be empty."}},
		{name: "annotation null value", data: base(func(d *ManagedSecretResourceModel) {
			d.Annotations = annotationsOf(map[string]attr.Value{"env": types.StringNull()})
		}), valueWO: str("v"), errorContains: []string{`Secret annotations value for key "env" cannot be null.`}},
		{name: "annotation unknown value", data: base(func(d *ManagedSecretResourceModel) {
			d.Annotations = annotationsOf(map[string]attr.Value{"env": types.StringUnknown()})
		}), valueWO: str("v")},
		{name: "annotation one unknown and one valid value", data: base(func(d *ManagedSecretResourceModel) {
			d.Annotations = annotationsOf(map[string]attr.Value{"a": str("1"), "b": types.StringUnknown()})
		}), valueWO: str("v")},
		{name: "annotation empty key", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations("", "x") }), valueWO: str("v"), errorContains: []string{"Secret annotations key cannot be empty."}},
		{name: "annotation whitespace-only key", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations("  ", "x") }), valueWO: str("v"), errorContains: []string{"Secret annotations key cannot be empty."}},
		{name: "annotations empty map", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = testAnnotations() }), valueWO: str("v")},
		{name: "annotations null map", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = types.MapNull(types.StringType) }), valueWO: str("v")},
		{name: "annotations unknown map", data: base(func(d *ManagedSecretResourceModel) { d.Annotations = types.MapUnknown(types.StringType) }), valueWO: str("v")},

		{name: "blank name and blank value_wo are both reported", data: base(func(d *ManagedSecretResourceModel) { d.Name = str(" ") }), valueWO: str(""), errorContains: []string{"Secret name cannot be empty.", "Secret value cannot be empty."}},
		{name: "every blank field is reported", data: base(func(d *ManagedSecretResourceModel) {
			d.Name, d.SafeName, d.MimeType, d.Annotations = str(""), str(""), str(""), testAnnotations(" ", "")
		}), valueWO: str(""), errorContains: []string{"Secret name cannot be empty.", "Safe name cannot be empty.", "MIME type cannot be empty.", "Secret value cannot be empty.", "Secret annotations key cannot be empty.", "Secret annotations value cannot be empty."}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &ManagedSecretResource{}
			req := resource.ValidateConfigRequest{Config: managedSecretConfig(tt.data, tt.valueWO)}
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

// TestManagedSecretResource_ModifyPlan verifies that the secret value is required when the secret is created, and when value_wo_version is changed in an update (including setting it for the first time, as after an import). value_wo is write-only, so it is checked in the config, and an unknown value (for example one derived from another resource's computed output) is a valid plan, since it is resolved at apply time.
func TestManagedSecretResource_ModifyPlan(t *testing.T) {
	ctx := context.Background()
	nullObject := tftypes.NewValue(getManagedSecretTestSchema().Type().TerraformType(ctx), nil)
	existing := managedSecretTestModel()
	versionBumped := managedSecretUpdatePlanned(existing, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(2) })
	versionUnknown := managedSecretUpdatePlanned(existing, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Unknown() })
	versionRemoved := managedSecretUpdatePlanned(existing, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Null() })
	imported := managedSecretTestModel()
	imported.ValueWOVersion = types.Int32Null()
	importedUnchanged := managedSecretUpdatePlanned(imported, nil)
	importedVersionSet := managedSecretUpdatePlanned(imported, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(1) })
	metadataChanged := managedSecretUpdatePlanned(existing, func(m *ManagedSecretResourceModel) { m.MimeType = types.StringValue("application/json") })

	tests := []struct {
		name       string
		stateModel *ManagedSecretResourceModel
		planModel  *ManagedSecretResourceModel
		valueWO    types.String
		expectErr  bool
		errDetail  string
	}{
		{name: "create with value_wo set", planModel: new(managedSecretPlannedCreateModel()), valueWO: types.StringValue("s3cr3t")},
		{name: "create with value_wo null", planModel: new(managedSecretPlannedCreateModel()), valueWO: types.StringNull(), expectErr: true, errDetail: "value_wo is required when creating a managed secret."},
		// An unknown value_wo means the value is derived from something that is only known at apply time. It is a valid creation plan, so it must not be rejected.
		{name: "create with value_wo unknown", planModel: new(managedSecretPlannedCreateModel()), valueWO: types.StringUnknown()},
		{name: "create with empty value_wo is left to ValidateConfig", planModel: new(managedSecretPlannedCreateModel()), valueWO: types.StringValue("")},
		{name: "update with value_wo null", stateModel: &existing, planModel: &existing, valueWO: types.StringNull()},
		{name: "update with value_wo set", stateModel: &existing, planModel: &existing, valueWO: types.StringValue("new")},
		{name: "destroy", stateModel: &existing, valueWO: types.StringNull()},
		{name: "update with unchanged version and value_wo null", stateModel: &existing, planModel: &metadataChanged, valueWO: types.StringNull()},
		{name: "update with unchanged version and value_wo set", stateModel: &existing, planModel: &metadataChanged, valueWO: types.StringValue("new")},
		{name: "update with version bump and value_wo null", stateModel: &existing, planModel: &versionBumped, valueWO: types.StringNull(), expectErr: true, errDetail: "value_wo is required when value_wo_version is changed"},
		{name: "update with version bump and value_wo set", stateModel: &existing, planModel: &versionBumped, valueWO: types.StringValue("new")},
		{name: "update with version bump and value_wo unknown", stateModel: &existing, planModel: &versionBumped, valueWO: types.StringUnknown()},
		{name: "update with unknown version and value_wo null", stateModel: &existing, planModel: &versionUnknown, valueWO: types.StringNull()},
		{name: "update with version removed and value_wo null", stateModel: &existing, planModel: &versionRemoved, valueWO: types.StringNull()},
		// An imported secret has a null value_wo_version in the state.
		{name: "imported, version set and value_wo null", stateModel: &imported, planModel: &importedVersionSet, valueWO: types.StringNull(), expectErr: true, errDetail: "value_wo is required when value_wo_version is changed"},
		{name: "imported, version set and value_wo set", stateModel: &imported, planModel: &importedVersionSet, valueWO: types.StringValue("new")},
		{name: "imported, version left unset and value_wo null", stateModel: &imported, planModel: &importedUnchanged, valueWO: types.StringNull()},
		// During a replacement Terraform plans the creation half with an empty prior state, so it must behave as a create.
		{name: "replacement create half with value_wo null", planModel: new(managedSecretPlannedCreateModel()), valueWO: types.StringNull(), expectErr: true, errDetail: "value_wo is required when creating a managed secret."},
		{name: "replacement create half with value_wo set", planModel: new(managedSecretPlannedCreateModel()), valueWO: types.StringValue("s3cr3t")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := resource.ModifyPlanRequest{State: tfsdk.State{Raw: nullObject, Schema: getManagedSecretTestSchema()}, Plan: tfsdk.Plan{Raw: nullObject, Schema: getManagedSecretTestSchema()}}
			configModel := existing
			if tt.stateModel != nil {
				req.State = newStateWithSchema(getManagedSecretTestSchema())
				require.False(t, req.State.Set(ctx, tt.stateModel).HasError())
			}
			if tt.planModel != nil {
				req.Plan = managedSecretPlan(*tt.planModel)
				configModel = *tt.planModel
			}
			req.Config = managedSecretConfig(configModel, tt.valueWO)
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}

			ManagedSecretResource{}.ModifyPlan(ctx, req, resp)

			if !tt.expectErr {
				assert.False(t, resp.Diagnostics.HasError(), "expected no error diagnostics, got: %v", resp.Diagnostics.Errors())
				return
			}
			require.Equal(t, 1, resp.Diagnostics.ErrorsCount(), "unexpected diagnostics: %v", resp.Diagnostics.Errors())
			assertDiagContains(t, resp.Diagnostics, "Missing secret value")
			assertDiagContains(t, resp.Diagnostics, tt.errDetail)
			withPath, ok := resp.Diagnostics.Errors()[0].(diag.DiagnosticWithPath)
			require.True(t, ok, "expected the error to be attached to an attribute")
			assert.Equal(t, path.Root("value_wo"), withPath.Path())
		})
	}
}

// managedSecretAssertNoValueInDiags asserts that the secret value does not appear in any diagnostic.
func managedSecretAssertNoValueInDiags(t *testing.T, diags diag.Diagnostics, value string) {
	t.Helper()
	for _, d := range diags {
		assert.NotContains(t, d.Summary(), value)
		assert.NotContains(t, d.Detail(), value)
	}
}

// TestManagedSecretResource_Create verifies the payload sent to CreateManagedSecret, the state built from the response (value_wo stays null), and the API error diagnostics.
func TestManagedSecretResource_Create(t *testing.T) {
	conflict := &response.ConjurError{Code: http.StatusConflict, Message: "secret exists"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	minimal := managedSecretPlannedCreateModel()
	minimal.MimeType, minimal.ValueWOVersion, minimal.Annotations = types.StringNull(), types.Int32Null(), testAnnotations()
	minimalState := managedSecretTestModel()
	minimalState.MimeType, minimalState.ValueWOVersion, minimalState.Annotations = types.StringNull(), types.Int32Null(), testAnnotations()
	minimalState.Version, minimalState.Replicated = types.Int32Value(7), types.BoolValue(true)
	fullState := managedSecretTestModel()
	tests := []struct {
		name           string
		data           ManagedSecretResourceModel
		valueWO        types.String
		setupMock      func(*mocks.MockClientV2)
		expectError    bool
		errorSummary   string
		errorContains  []string
		expectedState  *ManagedSecretResourceModel
		expectNoCreate bool
	}{
		{
			name:    "success with full plan",
			data:    managedSecretPlannedCreateModel(),
			valueWO: types.StringValue("s3cr3t"),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("CreateManagedSecret", "my-safe", conjurapi.ManagedSecretCreate{Name: "my-secret", Value: "s3cr3t", MimeType: "text/plain", Annotations: map[string]string{"env": "prod"}}).Return(managedSecretServerResponse(), nil)
			},
			expectedState: &fullState,
		},
		{
			name:    "success with minimal plan and no server metadata",
			data:    minimal,
			valueWO: types.StringValue("s3cr3t"),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("CreateManagedSecret", "my-safe", mock.MatchedBy(func(p conjurapi.ManagedSecretCreate) bool {
					return p.Name == "my-secret" && p.Value == "s3cr3t" && p.MimeType == "" && len(p.Annotations) == 0
				})).Return(&conjurapi.ManagedSecret{Name: "my-secret", Version: 7, Replicated: new(true), CreatedAt: "2026-01-02T03:04:05Z", LastUpdated: "2026-01-02T03:04:05Z", Safe: &conjurapi.SafeDetails{Type: "managed", Name: "my-safe"}}, nil)
			},
			expectedState: &minimalState,
		},
		{name: "value_wo missing from the config", data: managedSecretPlannedCreateModel(), valueWO: types.StringNull(), setupMock: func(m *mocks.MockClientV2) {}, expectError: true, errorSummary: "Missing secret value", errorContains: []string{"bug in the provider"}, expectNoCreate: true},
		{name: "already exists (409)", data: managedSecretPlannedCreateModel(), valueWO: types.StringValue("s3cr3t"), setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateManagedSecret", mock.Anything, mock.Anything).Return(nil, conflict)
		}, expectError: true, errorSummary: "Secret Already Exists", errorContains: []string{"already exists", "terraform import", "my-safe/my-secret"}},
		{name: "wrapped 409", data: managedSecretPlannedCreateModel(), valueWO: types.StringValue("s3cr3t"), setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateManagedSecret", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("creating secret: %w", conflict))
		}, expectError: true, errorSummary: "Secret Already Exists", errorContains: []string{"already exists", "terraform import", "my-safe/my-secret"}},
		{name: "generic API error", data: managedSecretPlannedCreateModel(), valueWO: types.StringValue("s3cr3t"), setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateManagedSecret", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("connection reset"))
		}, expectError: true, errorSummary: "Client Error", errorContains: []string{"Unable to create managed secret", "connection reset"}},
		{name: "forbidden", data: managedSecretPlannedCreateModel(), valueWO: types.StringValue("s3cr3t"), setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateManagedSecret", mock.Anything, mock.Anything).Return(nil, forbidden)
		}, expectError: true, errorSummary: "Client Error", errorContains: []string{"Unable to create managed secret", "status 403: Forbidden"}},
		{name: "SDK SaaS gate", data: managedSecretPlannedCreateModel(), valueWO: types.StringValue("s3cr3t"), setupMock: func(m *mocks.MockClientV2) {
			m.On("CreateManagedSecret", mock.Anything, mock.Anything).Return(nil, &contract.FeatureNotSupportedError{FeatureName: string(contract.CapabilitySafesV2), Platform: "Idira Secrets Manager/Conjur OSS"})
		}, expectError: true, errorSummary: "Client Error", errorContains: []string{"Unable to create managed secret", "is not supported in"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runManagedSecretCreate(newTestManagedSecretResource(mockV2), tt.data, tt.valueWO)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "")
			if tt.expectError {
				require.Len(t, resp.Diagnostics.Errors(), 1)
				assert.Equal(t, tt.errorSummary, resp.Diagnostics.Errors()[0].Summary())
				for _, s := range tt.errorContains {
					assertDiagContains(t, resp.Diagnostics, s)
				}
				assert.True(t, resp.State.Raw.IsNull(), "state must not be set on error")
				managedSecretAssertNoValueInDiags(t, resp.Diagnostics, "s3cr3t")
			} else {
				assert.Empty(t, resp.Diagnostics)
			}
			if tt.expectNoCreate {
				mockV2.AssertNotCalled(t, "CreateManagedSecret", mock.Anything, mock.Anything)
			}
			if tt.expectedState != nil {
				var got ManagedSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.True(t, got.ValueWO.IsNull(), "value_wo must never be persisted to the state")
				assert.Equal(t, *tt.expectedState, got)
			}
			mockV2.AssertExpectations(t)
		})
	}
}

// TestManagedSecretResource_Create_ParseFailureAddsReconcileHint verifies that when CreateManagedSecret succeeds server-side but its response can't be used, no state is saved and the error tells the user to import or delete the secret.
func TestManagedSecretResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.ManagedSecret
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"version":"x"}`), &decoded)
	require.Error(t, syntaxErr)
	require.Error(t, typeErr)
	tests := []struct {
		name          string
		created       *conjurapi.ManagedSecret
		createErr     error
		errorContains string
	}{
		{name: "response body is not JSON", createErr: syntaxErr, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", createErr: typeErr, errorContains: typeErr.Error()},
		{name: "nil response and nil error", errorContains: "the response is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateManagedSecret", "my-safe", mock.Anything).Return(tt.created, tt.createErr)

			resp := runManagedSecretCreate(newTestManagedSecretResource(mockV2), managedSecretPlannedCreateModel(), types.StringValue("s3cr3t"))

			assertDiagOutcome(t, resp.Diagnostics, true, `The create request for managed secret "my-safe/my-secret" succeeded`)
			assertDiagContains(t, resp.Diagnostics, "import it with `terraform import <resource address> \"my-safe/my-secret\"`, or delete it")
			assertDiagContains(t, resp.Diagnostics, tt.errorContains)
			assert.Len(t, resp.Diagnostics.Errors(), 1)
			assert.True(t, resp.State.Raw.IsNull())
			managedSecretAssertNoValueInDiags(t, resp.Diagnostics, "s3cr3t")
			mockV2.AssertExpectations(t)
		})
	}
}

// TestManagedSecretResource_Create_ApplyRevalidates verifies that the field validation also runs at apply time and stops Create before any API call.
func TestManagedSecretResource_Create_ApplyRevalidates(t *testing.T) {
	blankKey := managedSecretPlannedCreateModel()
	blankKey.Annotations = testAnnotations("", "x")
	tests := []struct {
		name          string
		data          ManagedSecretResourceModel
		valueWO       types.String
		errorContains string
	}{
		{name: "blank value_wo", data: managedSecretPlannedCreateModel(), valueWO: types.StringValue("   "), errorContains: "Secret value cannot be empty."},
		{name: "blank annotation key", data: blankKey, valueWO: types.StringValue("s3cr3t"), errorContains: "Secret annotations key cannot be empty."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)

			resp := runManagedSecretCreate(newTestManagedSecretResource(mockV2), tt.data, tt.valueWO)

			assertDiagOutcome(t, resp.Diagnostics, true, tt.errorContains)
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertNotCalled(t, "CreateManagedSecret", mock.Anything, mock.Anything)
		})
	}
}

// TestManagedSecretResource_Read verifies the state built from GetManagedSecretMetadata (drift, import, dropped optional fields), the removal on not found, and that other errors leave the state untouched.
func TestManagedSecretResource_Read(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	unauthorized := &response.ConjurError{Code: http.StatusUnauthorized, Message: "Unauthorized"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	internal := &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}
	var decoded conjurapi.ManagedSecret
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	withState := func(mod func(*ManagedSecretResourceModel)) ManagedSecretResourceModel {
		m := managedSecretTestModel()
		mod(&m)
		return m
	}
	withResponse := func(mod func(*conjurapi.ManagedSecret)) *conjurapi.ManagedSecret {
		s := managedSecretServerResponse()
		mod(s)
		return s
	}
	imported := ManagedSecretResourceModel{Id: types.StringValue("my-safe/my-secret"), SafeName: types.StringValue("my-safe"), Name: types.StringValue("my-secret"), MimeType: types.StringNull(), ValueWO: types.StringNull(), ValueWOVersion: types.Int32Null(), Annotations: types.MapNull(types.StringType), Version: types.Int32Null(), CreatedAt: types.StringNull(), LastUpdated: types.StringNull(), Replicated: types.BoolNull()}
	full := managedSecretTestModel()
	importedFull := withState(func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Null() })
	drifted := withState(func(m *ManagedSecretResourceModel) {
		m.MimeType, m.Annotations, m.Version, m.LastUpdated, m.Replicated = types.StringValue("application/json"), testAnnotations("env", "dev", "team", "ops"), types.Int32Value(2), types.StringValue("2026-02-03T04:05:06Z"), types.BoolValue(true)
	})
	emptyAnnotations := withState(func(m *ManagedSecretResourceModel) { m.Annotations = testAnnotations() })
	nullAnnotations := withState(func(m *ManagedSecretResourceModel) { m.Annotations = types.MapNull(types.StringType) })
	importedNoAnnotations := withState(func(m *ManagedSecretResourceModel) {
		m.ValueWOVersion, m.Annotations = types.Int32Null(), testAnnotations()
	})
	droppedEmptyAnnotations := withState(func(m *ManagedSecretResourceModel) {
		m.MimeType, m.Annotations, m.CreatedAt, m.LastUpdated = types.StringNull(), testAnnotations(), types.StringNull(), types.StringNull()
	})
	replicatedTrue := withState(func(m *ManagedSecretResourceModel) { m.Replicated = types.BoolValue(true) })
	importedNoReplicated := withState(func(m *ManagedSecretResourceModel) {
		m.ValueWOVersion, m.Replicated = types.Int32Null(), types.BoolNull()
	})
	tests := []struct {
		name            string
		data            ManagedSecretResourceModel
		setupMock       func(*mocks.MockClientV2)
		expectError     bool
		errorContains   string
		expectRemoved   bool
		warningContains string
		expectedState   *ManagedSecretResourceModel
	}{
		{name: "successful read", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(managedSecretServerResponse(), nil)
		}, expectedState: &full},
		{name: "drift is picked up", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) {
				s.MimeType, s.Annotations, s.Version, s.LastUpdated, s.Replicated = "application/json", map[string]string{"env": "dev", "team": "ops"}, 2, "2026-02-03T04:05:06Z", new(true)
			}), nil)
		}, expectedState: &drifted},
		{name: "read after import", data: imported, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(managedSecretServerResponse(), nil)
		}, expectedState: &importedFull},
		{name: "server dropped optional fields, prior empty annotations", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(&conjurapi.ManagedSecret{Name: "my-secret", Version: 1, Safe: &conjurapi.SafeDetails{Name: "my-safe", Replicated: false}}, nil)
		}, expectedState: &droppedEmptyAnnotations},
		{name: "server dropped optional fields, prior null annotations", data: nullAnnotations, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(&conjurapi.ManagedSecret{Name: "my-secret", Version: 1, Safe: &conjurapi.SafeDetails{Name: "my-safe", Replicated: false}}, nil)
		}, expectedState: &droppedEmptyAnnotations},
		{name: "read after import, no annotations on the server, state has {} and not null", data: imported, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Annotations = nil }), nil)
		}, expectedState: &importedNoAnnotations},
		{name: "annotations removed on the server, prior non-empty", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Annotations = nil }), nil)
		}, expectedState: &emptyAnnotations},
		{name: "replicated omitted everywhere, prior state value kept", data: replicatedTrue, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Replicated, s.Safe = nil, nil }), nil)
		}, expectedState: &replicatedTrue},
		{name: "replicated taken from the safe when omitted on the secret", data: replicatedTrue, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Replicated = nil }), nil)
		}, expectedState: &full},
		{name: "read after import, replicated omitted everywhere", data: imported, setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Replicated, s.Safe = nil, nil }), nil)
		}, expectedState: &importedNoReplicated},
		{name: "not found", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, notFound)
		}, expectRemoved: true, warningContains: "Managed Secret Not Found"},
		{name: "wrapped not found", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, fmt.Errorf("reading managed secret: %w", notFound))
		}, expectRemoved: true, warningContains: "Managed Secret Not Found"},
		{name: "unauthorized", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, unauthorized)
		}, expectError: true, errorContains: "Unable to read managed secret, got error: status 401: Unauthorized"},
		{name: "forbidden", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, forbidden)
		}, expectError: true, errorContains: "Unable to read managed secret, got error: status 403: Forbidden"},
		{name: "internal error", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, internal)
		}, expectError: true, errorContains: "Unable to read managed secret, got error: status 500: Internal Server Error"},
		{name: "decode error", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, syntaxErr)
		}, expectError: true, errorContains: "Unable to read managed secret"},
		{name: "response for another secret keeps the requested identity", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Name = "other" }), nil)
		}, expectedState: &full},
		{name: "response for another safe keeps the requested identity", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(withResponse(func(s *conjurapi.ManagedSecret) { s.Safe.Name = "other" }), nil)
		}, expectedState: &full},
		{name: "nil response", data: managedSecretTestModel(), setupMock: func(m *mocks.MockClientV2) {
			m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, nil)
		}, expectError: true, errorContains: "Unable to parse read managed secret response"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			resp := runManagedSecretRead(newTestManagedSecretResource(mockV2), tt.data)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, tt.errorContains)
			assert.Equal(t, tt.expectRemoved, resp.State.Raw.IsNull())
			if tt.warningContains != "" {
				assertWarningContains(t, resp.Diagnostics, tt.warningContains)
				assert.Empty(t, resp.Diagnostics.Errors())
			}
			if tt.expectError {
				var state ManagedSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &state).HasError())
				assert.Equal(t, tt.data, state, "state must be left untouched on error")
			}
			if tt.expectedState != nil {
				assert.Empty(t, resp.Diagnostics)
				var got ManagedSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.Equal(t, *tt.expectedState, got)
				assert.True(t, got.ValueWO.IsNull(), "the write-only value must never be in the state")
			}
			mockV2.AssertExpectations(t)
		})
	}
}

// TestManagedSecretResource_ImportThenPlan verifies that the state of an imported secret without server annotations has an empty annotations map, so that the default {} of the configuration produces no diff and no update call.
func TestManagedSecretResource_ImportThenPlan(t *testing.T) {
	imported := managedSecretTestModel()
	imported.MimeType, imported.ValueWOVersion, imported.Annotations = types.StringNull(), types.Int32Null(), types.MapNull(types.StringType)
	mockV2 := mocks.NewMockClientV2(t)
	mockV2.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(&conjurapi.ManagedSecret{Name: "my-secret", Version: 1, CreatedAt: "2026-01-02T03:04:05Z", LastUpdated: "2026-01-02T03:04:05Z", Replicated: new(false)}, nil)

	resp := runManagedSecretRead(newTestManagedSecretResource(mockV2), imported)

	require.False(t, resp.Diagnostics.HasError(), "unexpected diagnostics: %v", resp.Diagnostics)
	var state ManagedSecretResourceModel
	require.False(t, resp.State.Get(context.Background(), &state).HasError())
	assert.False(t, state.Annotations.IsNull())
	assert.True(t, state.Annotations.Equal(testAnnotations()), "expected an empty map, got %s", state.Annotations)
	// the plan of a configuration without annotations, mime_type and value_wo_version: the default of annotations is {}
	plan := state
	plan.Annotations = testAnnotations()
	metadataChanged, valueChanged := detectManagedSecretChanges(&plan, &state)
	assert.False(t, metadataChanged)
	assert.False(t, valueChanged)
}

// managedSecretUpdatePlanned builds the model Terraform plans for an update of prior: id, created_at and replicated are carried over from the state by UseStateForUnknown, the other computed attributes are unknown, and change is applied on top.
func managedSecretUpdatePlanned(prior ManagedSecretResourceModel, change func(*ManagedSecretResourceModel)) ManagedSecretResourceModel {
	data := prior
	data.Version, data.LastUpdated = types.Int32Unknown(), types.StringUnknown()
	if change != nil {
		change(&data)
	}
	return data
}

// managedSecretUpdateExpected is the state expected after a successful update that was answered with msUpdateResponse(version, lastUpdated), given the planned model.
func managedSecretUpdateExpected(planned ManagedSecretResourceModel, version int32, lastUpdated string) ManagedSecretResourceModel {
	planned.Id, planned.Version, planned.CreatedAt, planned.LastUpdated, planned.Replicated = types.StringValue("my-safe/my-secret"), types.Int32Value(version), types.StringValue("2026-01-02T03:04:05Z"), types.StringValue(lastUpdated), types.BoolValue(false)
	return planned
}

// msUpdateResponse is the default server response with the given version and last update time, adjusted by change.
func msUpdateResponse(version int, lastUpdated string, change func(*conjurapi.ManagedSecret)) *conjurapi.ManagedSecret {
	s := managedSecretServerResponse()
	s.Version, s.LastUpdated = version, lastUpdated
	if change != nil {
		change(s)
	}
	return s
}

// managedSecretUpdateMatches compares update payloads, treating nil and empty annotations as equal, as both are omitted from the request body.
func managedSecretUpdateMatches(got, want conjurapi.ManagedSecretUpdate) bool {
	if len(got.Annotations) == 0 && len(want.Annotations) == 0 {
		got.Annotations, want.Annotations = nil, nil
	}
	return reflect.DeepEqual(got, want)
}

// managedSecretUpdateAPI registers the expected ReplaceManagedSecret call on the mock, or nothing when no API call is expected (replace is nil).
func managedSecretUpdateAPI(m *mocks.MockClientV2, replace *conjurapi.ManagedSecretUpdate, result *conjurapi.ManagedSecret, apiErr error) {
	if replace != nil {
		m.On("ReplaceManagedSecret", "my-safe", "my-secret", mock.MatchedBy(func(u conjurapi.ManagedSecretUpdate) bool { return managedSecretUpdateMatches(u, *replace) })).Return(result, apiErr).Once()
	}
}

// TestManagedSecretResource_Update verifies how Update picks the API call from the detected changes, the payloads sent, the state built from the response (or kept from the prior state), and the error diagnostics.
func TestManagedSecretResource_Update(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	const later = "2026-02-03T04:05:06Z"
	base := managedSecretTestModel()
	withModel := func(m ManagedSecretResourceModel, mod func(*ManagedSecretResourceModel)) ManagedSecretResourceModel {
		mod(&m)
		return m
	}
	priorNoMime := withModel(base, func(m *ManagedSecretResourceModel) { m.MimeType = types.StringNull() })
	priorNoVersion := withModel(base, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Null() })
	unchanged := managedSecretUpdatePlanned(base, nil)
	versionBumped := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(2) })
	versionBumpedNoMime := managedSecretUpdatePlanned(priorNoMime, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(2) })
	versionSet := managedSecretUpdatePlanned(priorNoVersion, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(1) })
	mimeChanged := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) { m.MimeType = types.StringValue("application/json") })
	mimeRemoved := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) { m.MimeType = types.StringNull() })
	annotationAdded := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) {
		m.Annotations = testAnnotations("env", "prod", "team", "x")
	})
	annotationChanged := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) { m.Annotations = testAnnotations("env", "dev") })
	annotationsRemoved := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) { m.Annotations = testAnnotations() })
	bothChanged := managedSecretUpdatePlanned(base, func(m *ManagedSecretResourceModel) {
		m.MimeType, m.ValueWOVersion = types.StringValue("application/json"), types.Int32Value(2)
	})
	jsonMime := func(m *conjurapi.ManagedSecret) { m.MimeType = "application/json" }
	tests := []struct {
		name          string
		prior         ManagedSecretResourceModel
		planned       ManagedSecretResourceModel
		valueWO       types.String
		replace       *conjurapi.ManagedSecretUpdate
		result        *conjurapi.ManagedSecret
		apiErr        error
		expectError   bool
		errorContains []string
		expectedState ManagedSecretResourceModel
	}{
		{name: "nothing changed, no value_wo: no API call, computed values kept", prior: base, planned: unchanged, valueWO: types.StringNull(), expectedState: base},
		{name: "nothing changed, value_wo with the same version: no API call", prior: base, planned: unchanged, valueWO: types.StringValue("same-secret"), expectedState: base},
		{name: "value only, mime configured: ReplaceManagedSecret with the full plan", prior: base, planned: versionBumped, valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", MimeType: "text/plain", Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(2, later, nil), expectedState: managedSecretUpdateExpected(versionBumped, 2, later)},
		{name: "value only, mime not configured: ReplaceManagedSecret with the value", prior: priorNoMime, planned: versionBumpedNoMime, valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(2, later, func(m *conjurapi.ManagedSecret) { m.MimeType = "" }), expectedState: managedSecretUpdateExpected(versionBumpedNoMime, 2, later)},
		{name: "mime changed, unchanged value_wo is not sent", prior: base, planned: mimeChanged, valueWO: types.StringValue("same-secret"), replace: &conjurapi.ManagedSecretUpdate{MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(1, later, jsonMime), expectedState: managedSecretUpdateExpected(mimeChanged, 1, later)},
		{name: "replicated omitted by the server keeps the value from the plan", prior: base, planned: mimeChanged, valueWO: types.StringNull(), replace: &conjurapi.ManagedSecretUpdate{MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(1, later, func(m *conjurapi.ManagedSecret) {
			m.MimeType, m.Replicated, m.Safe = "application/json", nil, nil
		}), expectedState: managedSecretUpdateExpected(mimeChanged, 1, later)},
		{name: "annotation added", prior: base, planned: annotationAdded, valueWO: types.StringValue("same-secret"), replace: &conjurapi.ManagedSecretUpdate{MimeType: "text/plain", Annotations: map[string]string{"env": "prod", "team": "x"}}, result: msUpdateResponse(1, later, func(m *conjurapi.ManagedSecret) { m.Annotations = map[string]string{"env": "prod", "team": "x"} }), expectedState: managedSecretUpdateExpected(annotationAdded, 1, later)},
		{name: "annotation changed", prior: base, planned: annotationChanged, valueWO: types.StringNull(), replace: &conjurapi.ManagedSecretUpdate{MimeType: "text/plain", Annotations: map[string]string{"env": "dev"}}, result: msUpdateResponse(1, later, func(m *conjurapi.ManagedSecret) { m.Annotations = map[string]string{"env": "dev"} }), expectedState: managedSecretUpdateExpected(annotationChanged, 1, later)},
		{name: "all annotations removed, empty map in the state", prior: base, planned: annotationsRemoved, valueWO: types.StringNull(), replace: &conjurapi.ManagedSecretUpdate{MimeType: "text/plain"}, result: msUpdateResponse(1, later, func(m *conjurapi.ManagedSecret) { m.Annotations = nil }), expectedState: managedSecretUpdateExpected(annotationsRemoved, 1, later)},
		{name: "mime removed, empty mime in the payload and null in the state", prior: base, planned: mimeRemoved, valueWO: types.StringValue("same-secret"), replace: &conjurapi.ManagedSecretUpdate{Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(1, later, func(m *conjurapi.ManagedSecret) { m.MimeType = "" }), expectedState: managedSecretUpdateExpected(mimeRemoved, 1, later)},
		{name: "metadata and value changed: full payload", prior: base, planned: bothChanged, valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(2, later, jsonMime), expectedState: managedSecretUpdateExpected(bothChanged, 2, later)},
		{name: "version bumped without value_wo: no value sent, no API call", prior: base, planned: versionBumped, valueWO: types.StringNull(), expectedState: withModel(base, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(2) })},
		{name: "state without version (after import), version planned: value is sent", prior: priorNoVersion, planned: versionSet, valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", MimeType: "text/plain", Annotations: map[string]string{"env": "prod"}}, result: msUpdateResponse(2, later, nil), expectedState: managedSecretUpdateExpected(versionSet, 2, later)},
		{name: "generic API error, payload with the value", prior: base, planned: bothChanged, valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, apiErr: fmt.Errorf("boom"), expectError: true, errorContains: []string{"Unable to update managed secret, got error: boom"}},
		{name: "404 on replace: error, no state removal", prior: base, planned: mimeChanged, valueWO: types.StringNull(), replace: &conjurapi.ManagedSecretUpdate{MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, apiErr: notFound, expectError: true, errorContains: []string{"Secret Not Found", "no longer exists in Secrets Manager", "terraform apply -refresh-only", `"my-safe/my-secret"`}},
		{name: "404 on value-only replace: error, no state removal", prior: base, planned: versionBumped, valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", MimeType: "text/plain", Annotations: map[string]string{"env": "prod"}}, apiErr: fmt.Errorf("replacing: %w", notFound), expectError: true, errorContains: []string{"Secret Not Found", "no longer exists in Secrets Manager", "terraform apply -refresh-only"}},
		{name: "forbidden", prior: base, planned: mimeChanged, valueWO: types.StringValue("same-secret"), replace: &conjurapi.ManagedSecretUpdate{MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, apiErr: forbidden, expectError: true, errorContains: []string{"Unable to update managed secret", "status 403: Forbidden"}},
		{name: "SDK SaaS gate", prior: base, planned: mimeChanged, valueWO: types.StringNull(), replace: &conjurapi.ManagedSecretUpdate{MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}, apiErr: &contract.FeatureNotSupportedError{FeatureName: string(contract.CapabilitySafesV2), Platform: "Idira Secrets Manager/Conjur OSS"}, expectError: true, errorContains: []string{"Unable to update managed secret", "is not supported in"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			managedSecretUpdateAPI(mockV2, tt.replace, tt.result, tt.apiErr)

			resp := runManagedSecretUpdate(newTestManagedSecretResource(mockV2), tt.prior, tt.planned, tt.valueWO)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "")
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			assert.Empty(t, resp.Diagnostics.Warnings())
			if !tt.valueWO.IsNull() {
				for _, d := range resp.Diagnostics {
					assert.NotContains(t, d.Summary()+d.Detail(), tt.valueWO.ValueString(), "the secret value must not leak into diagnostics")
				}
			}
			assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
			var got ManagedSecretResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			if tt.expectError {
				assert.Equal(t, tt.prior, got, "state must be left untouched on error")
			} else {
				assert.Equal(t, tt.expectedState, got)
			}
			assert.True(t, got.ValueWO.IsNull(), "value_wo must never be stored in the state")
			if tt.replace == nil {
				mockV2.AssertNotCalled(t, "ReplaceManagedSecret", mock.Anything, mock.Anything, mock.Anything)
			}
			mockV2.AssertNotCalled(t, "CreateManagedSecret", mock.Anything, mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestManagedSecretResource_Update_ParseFailureAddsRefreshHint verifies that when the update is applied server-side but its response can't be used, the prior state is kept and the error tells the user how to reconcile it, for a metadata change and a value-only change.
func TestManagedSecretResource_Update_ParseFailureAddsRefreshHint(t *testing.T) {
	var decoded conjurapi.ManagedSecret
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"version":"x"}`), &decoded)
	prior := managedSecretTestModel()
	variants := []struct {
		name    string
		planned ManagedSecretResourceModel
		valueWO types.String
		replace *conjurapi.ManagedSecretUpdate
	}{
		{name: "ReplaceManagedSecret", planned: managedSecretUpdatePlanned(prior, func(m *ManagedSecretResourceModel) { m.MimeType = types.StringValue("application/json") }), valueWO: types.StringNull(), replace: &conjurapi.ManagedSecretUpdate{MimeType: "application/json", Annotations: map[string]string{"env": "prod"}}},
		{name: "ReplaceManagedSecret value only", planned: managedSecretUpdatePlanned(prior, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(2) }), valueWO: types.StringValue("new-secret"), replace: &conjurapi.ManagedSecretUpdate{Value: "new-secret", MimeType: "text/plain", Annotations: map[string]string{"env": "prod"}}},
	}
	tests := []struct {
		name          string
		updated       *conjurapi.ManagedSecret
		updateErr     error
		errorContains string
	}{
		{name: "response body is not JSON", updateErr: syntaxErr, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", updateErr: typeErr, errorContains: typeErr.Error()},
		{name: "nil response and nil error", errorContains: "the response is empty"},
	}

	for _, v := range variants {
		for _, tt := range tests {
			t.Run(v.name+"/"+tt.name, func(t *testing.T) {
				mockV2 := mocks.NewMockClientV2(t)
				managedSecretUpdateAPI(mockV2, v.replace, tt.updated, tt.updateErr)

				resp := runManagedSecretUpdate(newTestManagedSecretResource(mockV2), prior, v.planned, v.valueWO)

				assertDiagOutcome(t, resp.Diagnostics, true, `The update request for managed secret "my-safe/my-secret" succeeded`)
				assertDiagContains(t, resp.Diagnostics, "terraform apply -refresh-only")
				assertDiagContains(t, resp.Diagnostics, tt.errorContains)
				for _, d := range resp.Diagnostics {
					assert.NotContains(t, d.Summary()+d.Detail(), "new-secret", "the secret value must not leak into diagnostics")
				}
				assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
				var got ManagedSecretResourceModel
				require.False(t, resp.State.Get(context.Background(), &got).HasError())
				assert.Equal(t, prior, got)
				mockV2.AssertExpectations(t)
			})
		}
	}
}

// TestManagedSecretResource_Update_ApplyRevalidates verifies that values invalid at apply time are rejected before any API call (the rules themselves are covered by the ValidateConfig tests).
func TestManagedSecretResource_Update_ApplyRevalidates(t *testing.T) {
	prior := managedSecretTestModel()
	tests := []struct {
		name          string
		planned       ManagedSecretResourceModel
		valueWO       types.String
		errorContains string
	}{
		{name: "blank value_wo in the config with a bumped version", planned: managedSecretUpdatePlanned(prior, func(m *ManagedSecretResourceModel) { m.ValueWOVersion = types.Int32Value(2) }), valueWO: types.StringValue("   "), errorContains: "Secret value cannot be empty."},
		{name: "blank annotation key in the plan", planned: managedSecretUpdatePlanned(prior, func(m *ManagedSecretResourceModel) { m.Annotations = testAnnotations("   ", "x") }), valueWO: types.StringNull(), errorContains: "Secret annotations key cannot be empty."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)

			resp := runManagedSecretUpdate(newTestManagedSecretResource(mockV2), prior, tt.planned, tt.valueWO)

			assertDiagOutcome(t, resp.Diagnostics, true, tt.errorContains)
			assert.False(t, resp.State.Raw.IsNull(), "state must not be removed")
			var got ManagedSecretResourceModel
			require.False(t, resp.State.Get(context.Background(), &got).HasError())
			assert.Equal(t, prior, got)
			mockV2.AssertNotCalled(t, "ReplaceManagedSecret", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

// TestManagedSecretResource_Delete verifies that Delete calls DeleteSecret("managed", ...) once without any pre-check, and the delete error diagnostics.
func TestManagedSecretResource_Delete(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	forbidden := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}
	internal := &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}
	tests := []struct {
		name            string
		deleteErr       error
		expectError     bool
		errorContains   string
		warningContains string
	}{
		{name: "secret is deleted"},
		{name: "delete 404 (race) is a warning", deleteErr: notFound, warningContains: "Managed Secret Not Found"},
		{name: "delete wrapped 404", deleteErr: fmt.Errorf("deleting secret: %w", notFound), warningContains: "Managed Secret Not Found"},
		{name: "delete 403", deleteErr: forbidden, expectError: true, errorContains: "Unable to delete managed secret, got error: status 403: Forbidden"},
		{name: "delete 500", deleteErr: internal, expectError: true, errorContains: "Unable to delete managed secret, got error: status 500: Internal Server Error"},
		{name: "delete generic error", deleteErr: fmt.Errorf("boom"), expectError: true, errorContains: "Unable to delete managed secret, got error: boom"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("DeleteSecret", "managed", "my-safe", "my-secret").Return(tt.deleteErr).Once()

			resp := runManagedSecretDelete(newTestManagedSecretResource(mockV2), managedSecretTestModel())

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, tt.errorContains)
			if tt.expectError {
				assert.Len(t, resp.Diagnostics.Errors(), 1)
				assert.Empty(t, resp.Diagnostics.Warnings())
			} else if tt.warningContains != "" {
				assertWarningContains(t, resp.Diagnostics, tt.warningContains)
				assert.Len(t, resp.Diagnostics.Warnings(), 1)
			} else {
				assert.Empty(t, resp.Diagnostics)
			}
			mockV2.AssertNotCalled(t, "GetManagedSecretMetadata", mock.Anything, mock.Anything)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestManagedSecretResource_ImportState verifies that the import ID is split on the last slash, and that invalid IDs are rejected without touching the state or leaking control characters.
func TestManagedSecretResource_ImportState(t *testing.T) {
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
		{name: "dashes, underscores and digits", id: "my-safe_1/my_secret-2", wantSafeName: "my-safe_1", wantName: "my_secret-2"},
		{name: "starts with digits and dashes", id: "1-safe/-2secret", wantSafeName: "1-safe", wantName: "-2secret"},
		{name: "no slash", id: "my-secret", expectError: true},
		{name: "empty", id: "", expectError: true},
		{name: "leading slash only", id: "/my-secret", expectError: true},
		{name: "trailing slash", id: "my-safe/", expectError: true},
		{name: "only a slash", id: "/", expectError: true},
		{name: "control and bidi characters", id: "bad\x1b[2J\u202eid", expectError: true},
		{name: "control and bidi characters with trailing slash", id: "bad\x1b[2J\u202e/", expectError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := &ManagedSecretResource{}
			req := resource.ImportStateRequest{ID: tt.id}
			resp := &resource.ImportStateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getManagedSecretTestSchema().Type().TerraformType(ctx), nil), Schema: getManagedSecretTestSchema()}}

			r.ImportState(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectError, "Invalid import ID")
			if tt.expectError {
				assert.True(t, resp.State.Raw.IsNull(), "state must not be set for a rejected import ID")
				for _, d := range resp.Diagnostics {
					text := d.Summary() + d.Detail()
					assert.False(t, hasControlChars(text), "diagnostic contains control characters: %q", text)
				}
				return
			}
			assert.Empty(t, resp.Diagnostics)
			var got ManagedSecretResourceModel
			require.False(t, resp.State.Get(ctx, &got).HasError())
			assert.Equal(t, tt.id, got.Id.ValueString())
			assert.Equal(t, tt.wantSafeName, got.SafeName.ValueString())
			assert.Equal(t, tt.wantName, got.Name.ValueString())
			assert.True(t, got.MimeType.IsNull())
			assert.True(t, got.ValueWO.IsNull())
			assert.True(t, got.ValueWOVersion.IsNull())
			assert.True(t, got.Annotations.IsNull())
			assert.True(t, got.Version.IsNull())
			assert.True(t, got.CreatedAt.IsNull())
			assert.True(t, got.LastUpdated.IsNull())
			assert.True(t, got.Replicated.IsNull())
		})
	}
}

// TestManagedSecretResource_NilClient verifies that every CRUD operation without a configured client only warns and makes no API call.
func TestManagedSecretResource_NilClient(t *testing.T) {
	changed := managedSecretTestModel()
	changed.Annotations = testAnnotations("env", "dev")
	tests := []struct {
		name string
		run  func(*ManagedSecretResource) diag.Diagnostics
	}{
		{name: "create", run: func(r *ManagedSecretResource) diag.Diagnostics {
			return runManagedSecretCreate(r, managedSecretPlannedCreateModel(), types.StringValue("secret")).Diagnostics
		}},
		{name: "read", run: func(r *ManagedSecretResource) diag.Diagnostics {
			return runManagedSecretRead(r, managedSecretTestModel()).Diagnostics
		}},
		{name: "update", run: func(r *ManagedSecretResource) diag.Diagnostics {
			return runManagedSecretUpdate(r, managedSecretTestModel(), changed, types.StringNull()).Diagnostics
		}},
		{name: "delete", run: func(r *ManagedSecretResource) diag.Diagnostics {
			return runManagedSecretDelete(r, managedSecretTestModel()).Diagnostics
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := tt.run(&ManagedSecretResource{})
			assert.False(t, diags.HasError(), "expected no error diagnostics, got: %v", diags.Errors())
			assertWarningContains(t, diags, "Provider client not configured")
			assert.Len(t, diags.Warnings(), 1)
		})
	}
}

// TestManagedSecretResource_ErrorDetailIsSanitized verifies that server-supplied text placed into diagnostics is stripped of control and bidi characters and truncated.
func TestManagedSecretResource_ErrorDetailIsSanitized(t *testing.T) {
	serverErr := &response.ConjurError{Code: http.StatusInternalServerError, Message: "boom\x1b[31m\r\n\u202edcba" + strings.Repeat("x", 1024)}
	sanitized := "status 500: boom [31m   dcba"
	changed := managedSecretTestModel()
	changed.Annotations = testAnnotations("env", "dev")
	tests := []struct {
		name           string
		setupMock      func(*mocks.MockClientV2)
		run            func(*ManagedSecretResource) diag.Diagnostics
		detailContains []string
	}{
		{
			name: "create API error",
			setupMock: func(m *mocks.MockClientV2) {
				m.On("CreateManagedSecret", "my-safe", mock.Anything).Return(nil, serverErr)
			},
			run: func(r *ManagedSecretResource) diag.Diagnostics {
				return runManagedSecretCreate(r, managedSecretPlannedCreateModel(), types.StringValue("secret")).Diagnostics
			},
			detailContains: []string{"Unable to create managed secret, got error: " + sanitized, "... (truncated)"},
		},
		{
			name: "read API error",
			setupMock: func(m *mocks.MockClientV2) {
				m.On("GetManagedSecretMetadata", "my-safe", "my-secret").Return(nil, serverErr)
			},
			run: func(r *ManagedSecretResource) diag.Diagnostics {
				return runManagedSecretRead(r, managedSecretTestModel()).Diagnostics
			},
			detailContains: []string{"Unable to read managed secret, got error: " + sanitized, "... (truncated)"},
		},
		{
			name: "update API error",
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceManagedSecret", "my-safe", "my-secret", mock.Anything).Return(nil, serverErr)
			},
			run: func(r *ManagedSecretResource) diag.Diagnostics {
				return runManagedSecretUpdate(r, managedSecretTestModel(), changed, types.StringNull()).Diagnostics
			},
			detailContains: []string{"Unable to update managed secret, got error: " + sanitized, "... (truncated)"},
		},
		{
			name:      "delete API error",
			setupMock: func(m *mocks.MockClientV2) { m.On("DeleteSecret", "managed", "my-safe", "my-secret").Return(serverErr) },
			run: func(r *ManagedSecretResource) diag.Diagnostics {
				return runManagedSecretDelete(r, managedSecretTestModel()).Diagnostics
			},
			detailContains: []string{"Unable to delete managed secret, got error: " + sanitized, "... (truncated)"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			diags := tt.run(newTestManagedSecretResource(mockV2))

			require.Len(t, diags.Errors(), 1)
			detail := diags.Errors()[0].Detail()
			assert.False(t, hasControlChars(detail), "detail contains control characters: %q", detail)
			for _, s := range tt.detailContains {
				assert.Contains(t, detail, s)
			}
			mockV2.AssertExpectations(t)
		})
	}
}
