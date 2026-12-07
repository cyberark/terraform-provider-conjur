package provider

import (
	"context"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostResource_Schema(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ds := NewHostResource()

	schemaRequest := resource.SchemaRequest{}
	schemaResponse := &resource.SchemaResponse{}

	ds.Schema(ctx, schemaRequest, schemaResponse)
	if schemaResponse.Diagnostics.HasError() {
		t.Fatalf("Schema diagnostics had errors: %+v", schemaResponse.Diagnostics)
	}

	if diagnostics := schemaResponse.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatalf("Schema validation failed: %+v", diagnostics)
	}
}

func TestHostResource_buildHostPayload(t *testing.T) {
	r := &HostResource{}
	ctx := context.Background()
	descriptors := hostDescriptors([]HostAuthnDescriptor{{Type: types.StringValue("api_key")}})

	t.Run("Minimum host fields provided", func(t *testing.T) {
		data := &HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), Type: types.StringNull(), AuthnDescriptors: descriptors, Annotations: types.MapNull(types.StringType)}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.Equal(t, "test-host", host.Name)
		assert.Equal(t, "data", host.Branch)
		assert.Empty(t, host.Type)
		assert.Empty(t, host.Annotations)
	})

	t.Run("Type and annotations are sent", func(t *testing.T) {
		data := &HostResourceModel{
			Name:             types.StringValue("test-host"),
			Branch:           types.StringValue("data/production"),
			Type:             types.StringValue("jenkins"),
			AuthnDescriptors: descriptors,
			Annotations:      types.MapValueMust(types.StringType, map[string]attr.Value{"environment": types.StringValue("production"), "team": types.StringValue("security")}),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.Equal(t, "data/production", host.Branch)
		assert.Equal(t, "jenkins", host.Type)
		assert.Equal(t, map[string]string{"environment": "production", "team": "security"}, host.Annotations)
	})

	t.Run("Unknown type is empty", func(t *testing.T) {
		data := &HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), Type: types.StringUnknown(), AuthnDescriptors: descriptors, Annotations: types.MapNull(types.StringType)}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.Empty(t, host.Type)
	})

	t.Run("Empty annotations", func(t *testing.T) {
		data := &HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), Type: types.StringNull(), AuthnDescriptors: descriptors, Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{})}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.Empty(t, host.Annotations)
	})
}

func TestAuthnDescriptorsToAPI(t *testing.T) {
	ctx := context.Background()
	convert := func(t *testing.T, ds ...HostAuthnDescriptor) []conjurapi.AuthnDescriptor {
		var diags diag.Diagnostics
		result := authnDescriptorsToAPI(ctx, hostDescriptors(ds), &diags)
		require.False(t, diags.HasError())
		return result
	}
	data := func(m map[string]attr.Value) types.Map { return types.MapValueMust(types.StringType, m) }

	t.Run("Type only", func(t *testing.T) {
		result := convert(t, HostAuthnDescriptor{Type: types.StringValue("api_key"), ServiceID: types.StringNull()})
		assert.Equal(t, []conjurapi.AuthnDescriptor{{Type: "api_key"}}, result)
	})

	t.Run("Empty service ID", func(t *testing.T) {
		result := convert(t, HostAuthnDescriptor{Type: types.StringValue("api_key"), ServiceID: types.StringValue("")})
		assert.Empty(t, result[0].ServiceID)
	})

	t.Run("Unknown service ID", func(t *testing.T) {
		result := convert(t, HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringUnknown()})
		assert.Empty(t, result[0].ServiceID)
	})

	t.Run("Empty data is nil", func(t *testing.T) {
		result := convert(t, HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service"), Data: data(map[string]attr.Value{})})
		assert.Equal(t, "jwt-service", result[0].ServiceID)
		assert.Nil(t, result[0].Data)
	})

	t.Run("Multiple descriptors keep their order", func(t *testing.T) {
		result := convert(t,
			HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service"), Data: data(map[string]attr.Value{"sub": types.StringValue("user1")})},
			HostAuthnDescriptor{Type: types.StringValue("api_key")},
			HostAuthnDescriptor{Type: types.StringValue("ldap"), ServiceID: types.StringValue("ldap-service")},
		)
		require.Len(t, result, 3)
		assert.Equal(t, "jwt", result[0].Type)
		assert.Equal(t, map[string]any{"sub": "user1"}, result[0].Data)
		assert.Equal(t, "api_key", result[1].Type)
		assert.Equal(t, "ldap-service", result[2].ServiceID)
	})

	t.Run("Multi-valued claim", func(t *testing.T) {
		result := convert(t, HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service"), Data: data(map[string]attr.Value{
			"aud": types.StringValue(`["app1", "app2", "app3"]`),
			"sub": types.StringValue("single-value"),
			// A comma is a legal URI character and has no meaning outside a JSON array value.
			"iss": types.StringValue("https://issuer.example.com/path?a=1,2"),
		})})
		assert.Equal(t, []string{"app1", "app2", "app3"}, result[0].Data["aud"])
		assert.Equal(t, "single-value", result[0].Data["sub"])
		assert.Equal(t, "https://issuer.example.com/path?a=1,2", result[0].Data["iss"])
	})

	t.Run("Bracket-leading scalar claim values", func(t *testing.T) {
		result := convert(t, HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service"), Data: data(map[string]attr.Value{
			// Not valid JSON, or not an array of strings: sent unchanged.
			"aud": types.StringValue("[redacted]"),
			"sub": types.StringValue("[1, 2]"),
		})})
		assert.Equal(t, "[redacted]", result[0].Data["aud"])
		assert.Equal(t, "[1, 2]", result[0].Data["sub"])
	})
}

func TestHostResource_DeprecatedAttributes(t *testing.T) {
	s := getHostTestSchema()
	for _, name := range []string{"restricted_to", "owner"} {
		attr, ok := s.Attributes[name]
		require.True(t, ok, name)
		assert.NotEmpty(t, attr.GetDeprecationMessage(), "%s should be deprecated", name)
	}
	for _, name := range []string{"name", "branch", "type", "annotations", "authn_descriptors"} {
		assert.Empty(t, s.Attributes[name].GetDeprecationMessage(), "%s should not be deprecated", name)
	}
}
