package provider

import (
	"context"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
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
