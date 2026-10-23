package provider

import (
	"context"
	"testing"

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

	t.Run("Minimum host fields provided", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("api_key"),
					ServiceID: types.StringNull(),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Equal(t, "test-host", host.Name)
		assert.Equal(t, "data", host.Branch)
		assert.Empty(t, host.Type)
		assert.Nil(t, host.Owner)
		assert.Empty(t, host.RestrictedTo)
		assert.Empty(t, host.Annotations)
		assert.Len(t, host.AuthnDescriptors, 1)
		assert.Equal(t, "api_key", host.AuthnDescriptors[0].Type)
		assert.Empty(t, host.AuthnDescriptors[0].ServiceID)
		assert.Nil(t, host.AuthnDescriptors[0].Data)
	})

	t.Run("All host fields provided", func(t *testing.T) {
		restrictedToElements := []types.String{
			types.StringValue("192.168.1.0/24"),
			types.StringValue("10.0.0.0/8"),
		}
		restrictedToList, _ := types.ListValueFrom(ctx, types.StringType, restrictedToElements)

		data := &HostResourceModel{
			Name:         types.StringValue("test-host"),
			Branch:       types.StringValue("data/production"),
			Type:         types.StringValue("jenkins"),
			RestrictedTo: restrictedToList,
			Owner: hostOwnerObj(HostOwnerModel{
				Kind: types.StringValue("group"),
				ID:   types.StringValue("jenkins-admins"),
			}),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringValue("jwt-service"),
					Data: types.MapValueMust(types.StringType, map[string]attr.Value{
						"sub": types.StringValue("test-subject"),
						"aud": types.StringValue("test-audience"),
					}),
				},
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringValue("jenkins"),
				},
			}),
			Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{
				"environment": types.StringValue("production"),
				"team":        types.StringValue("security"),
			}),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Equal(t, "test-host", host.Name)
		assert.Equal(t, "data/production", host.Branch)
		assert.Equal(t, "jenkins", host.Type)

		// Check Owner
		require.NotNil(t, host.Owner)
		assert.Equal(t, "group", host.Owner.Kind)
		assert.Equal(t, "jenkins-admins", host.Owner.Id)

		// Check RestrictedTo
		assert.Len(t, host.RestrictedTo, 2)
		assert.Contains(t, host.RestrictedTo, "192.168.1.0/24")
		assert.Contains(t, host.RestrictedTo, "10.0.0.0/8")

		// Check AuthnDescriptors
		assert.Len(t, host.AuthnDescriptors, 2)

		// First descriptor with claims
		assert.Equal(t, "jwt", host.AuthnDescriptors[0].Type)
		assert.Equal(t, "jwt-service", host.AuthnDescriptors[0].ServiceID)
		require.NotNil(t, host.AuthnDescriptors[0].Data)
		assert.Equal(t, "test-subject", host.AuthnDescriptors[0].Data["sub"])
		assert.Equal(t, "test-audience", host.AuthnDescriptors[0].Data["aud"])

		// Second descriptor without claims
		assert.Equal(t, "jwt", host.AuthnDescriptors[1].Type)
		assert.Equal(t, "jenkins", host.AuthnDescriptors[1].ServiceID)
		assert.Nil(t, host.AuthnDescriptors[1].Data)

		// Check Annotations
		assert.Len(t, host.Annotations, 2)
		assert.Equal(t, "production", host.Annotations["environment"])
		assert.Equal(t, "security", host.Annotations["team"])
	})

	t.Run("Authn descriptor with empty service ID", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("api_key"),
					ServiceID: types.StringValue(""),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Len(t, host.AuthnDescriptors, 1)
		assert.Equal(t, "api_key", host.AuthnDescriptors[0].Type)
		assert.Empty(t, host.AuthnDescriptors[0].ServiceID)
	})

	t.Run("Authn descriptor with empty data", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringValue("jwt-service"),
					Data:      types.MapValueMust(types.StringType, map[string]attr.Value{}),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Len(t, host.AuthnDescriptors, 1)
		assert.Equal(t, "jwt", host.AuthnDescriptors[0].Type)
		assert.Equal(t, "jwt-service", host.AuthnDescriptors[0].ServiceID)
		assert.Nil(t, host.AuthnDescriptors[0].Data) // Should be nil due to empty data check
	})

	t.Run("Authn descriptor with multi-valued claim", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringValue("jwt-service"),
					Data: types.MapValueMust(types.StringType, map[string]attr.Value{
						"aud": types.StringValue(`["app1", "app2", "app3"]`),
						"sub": types.StringValue("single-value"),
						// A comma is a legal URI character (e.g. a query
						// string), and must be preserved unchanged since it
						// has no meaning outside a JSON array value.
						"iss": types.StringValue("https://issuer.example.com/path?a=1,2"),
					}),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		require.NotNil(t, host.AuthnDescriptors[0].Data)
		// A JSON array value is decoded into a []string.
		assert.Equal(t, []string{"app1", "app2", "app3"}, host.AuthnDescriptors[0].Data["aud"])
		// A value that isn't a JSON array is sent unchanged as a scalar string.
		assert.Equal(t, "single-value", host.AuthnDescriptors[0].Data["sub"])
		// A comma inside a value (e.g. a URI query string) is preserved.
		assert.Equal(t, "https://issuer.example.com/path?a=1,2", host.AuthnDescriptors[0].Data["iss"])
	})

	t.Run("Authn descriptor with bracket-leading scalar claim values", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringValue("jwt-service"),
					Data: types.MapValueMust(types.StringType, map[string]attr.Value{
						// Starts with "[" but isn't valid JSON: sent
						// unchanged as a literal string rather than
						// rejected, since there's no way to tell a
						// malformed array apart from an intentional
						// bracket-leading scalar.
						"aud": types.StringValue("[redacted]"),
						// Valid JSON, but not an array of strings (an
						// array of numbers): also sent unchanged.
						"sub": types.StringValue("[1, 2]"),
					}),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		require.NotNil(t, host.AuthnDescriptors[0].Data)
		assert.Equal(t, "[redacted]", host.AuthnDescriptors[0].Data["aud"])
		assert.Equal(t, "[1, 2]", host.AuthnDescriptors[0].Data["sub"])
	})

	t.Run("Unknown fields are empty", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringUnknown(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringUnknown(),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		// Should not be set when unknown
		assert.Empty(t, host.Type)
		assert.Empty(t, host.AuthnDescriptors[0].ServiceID)
	})

	t.Run("Empty restricted_to list", func(t *testing.T) {
		emptyList, _ := types.ListValue(types.StringType, []attr.Value{})

		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringNull(),
				},
			}),
			RestrictedTo: emptyList,
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Empty(t, host.RestrictedTo)
	})

	t.Run("Single restricted_to element", func(t *testing.T) {
		restrictedToElements := []types.String{types.StringValue("127.0.0.1/32")}
		restrictedToList, _ := types.ListValueFrom(context.Background(), types.StringType, restrictedToElements)

		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringNull(),
				},
			}),
			RestrictedTo: restrictedToList,
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Len(t, host.RestrictedTo, 1)
		assert.Equal(t, "127.0.0.1/32", host.RestrictedTo[0])
	})

	t.Run("Empty annotations", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringNull(),
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapValueMust(types.StringType, map[string]attr.Value{}),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Empty(t, host.Annotations)
	})

	t.Run("Multiple authn descriptors", func(t *testing.T) {
		data := &HostResourceModel{
			Name:   types.StringValue("test-host"),
			Branch: types.StringValue("data"),
			Type:   types.StringNull(),
			AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
				{
					Type:      types.StringValue("jwt"),
					ServiceID: types.StringValue("jwt-service"),
					Data: types.MapValueMust(types.StringType, map[string]attr.Value{
						"sub": types.StringValue("user1"),
					}),
				},
				{
					Type:      types.StringValue("api_key"),
					ServiceID: types.StringValue(""),
				},
				{
					Type:      types.StringValue("ldap"),
					ServiceID: types.StringValue("ldap-service"),
					Data:      types.MapValueMust(types.StringType, map[string]attr.Value{}), // Empty data
				},
			}),
			RestrictedTo: types.ListNull(types.StringType),
			Owner:        ownerToObject(nil),
			Annotations:  types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		host := r.buildHostPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, host)
		assert.Len(t, host.AuthnDescriptors, 3)

		// First descriptor with claims
		assert.Equal(t, "jwt", host.AuthnDescriptors[0].Type)
		assert.Equal(t, "jwt-service", host.AuthnDescriptors[0].ServiceID)
		require.NotNil(t, host.AuthnDescriptors[0].Data)
		assert.Equal(t, "user1", host.AuthnDescriptors[0].Data["sub"])

		// Second descriptor without service ID or data
		assert.Equal(t, "api_key", host.AuthnDescriptors[1].Type)
		assert.Empty(t, host.AuthnDescriptors[1].ServiceID)
		assert.Nil(t, host.AuthnDescriptors[1].Data)

		// Third descriptor with empty claims (should result in nil Data)
		assert.Equal(t, "ldap", host.AuthnDescriptors[2].Type)
		assert.Equal(t, "ldap-service", host.AuthnDescriptors[2].ServiceID)
		assert.Nil(t, host.AuthnDescriptors[2].Data)
	})
}
