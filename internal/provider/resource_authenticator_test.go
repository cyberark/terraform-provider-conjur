package provider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthenticatorResource_Schema(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ds := NewAuthenticatorResource()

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

func TestAuthenticatorResource_buildAuthenticatorPayload(t *testing.T) {
	r := &AuthenticatorResource{}
	ctx := context.Background()

	t.Run("Minimum authenticator fields", func(t *testing.T) {
		data := &AuthenticatorResourceModel{
			Type:        types.StringValue("jwt"),
			Name:        types.StringValue("test-auth"),
			Subtype:     types.StringNull(),
			Enabled:     types.BoolNull(),
			Owner:       types.ObjectNull(map[string]attr.Type{}),
			Data:        types.ObjectNull(authenticatorDataAttrTypes),
			Annotations: types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		result := r.buildAuthenticatorPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, result)
		assert.Equal(t, "jwt", result.Type)
		assert.Equal(t, "test-auth", result.Name)
		assert.Nil(t, result.Subtype)
		assert.Nil(t, result.Enabled)
		assert.Nil(t, result.Owner)
		assert.Nil(t, result.Data)
		assert.Nil(t, result.Annotations)
	})

	t.Run("All authenticator fields", func(t *testing.T) {
		enabled := true
		subtype := "github"
		ownerAttrs := map[string]attr.Value{
			"kind": types.StringValue("group"),
			"id":   types.StringValue("admin-group"),
		}

		data := &AuthenticatorResourceModel{
			Type:    types.StringValue("jwt"),
			Name:    types.StringValue("test-auth"),
			Subtype: types.StringValue("github"),
			Enabled: types.BoolValue(true),
			Owner: types.ObjectValueMust(map[string]attr.Type{
				"kind": types.StringType,
				"id":   types.StringType,
			}, ownerAttrs),
			Data: authDataObj(AuthenticatorDataModel{
				Audience:   types.StringValue("test-audience"),
				JwksURI:    types.StringValue("https://example.com/jwks"),
				Issuer:     types.StringValue("test-issuer"),
				CACert:     types.StringValue("-----BEGIN CERTIFICATE-----"),
				PublicKeys: types.StringValue(`{"key1": "value1", "key2": "value2"}`),
				Identity: authIdentityObj(AuthenticatorIdentityModel{
					IdentityPath:     types.StringValue("/identity/path"),
					TokenAppProperty: types.StringValue("app_property"),
					ClaimAliases: types.MapValueMust(types.StringType, map[string]attr.Value{
						"sub": types.StringValue("subject"),
						"aud": types.StringValue("audience"),
					}),
					EnforcedClaims: types.ListValueMust(types.StringType, []attr.Value{
						types.StringValue("sub"),
						types.StringValue("aud"),
						types.StringValue("exp"),
					}),
				}),
			}),
			Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{
				"environment": types.StringValue("production"),
				"team":        types.StringValue("security"),
			}),
		}

		var diags diag.Diagnostics
		result := r.buildAuthenticatorPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, result)
		assert.Equal(t, "jwt", result.Type)
		assert.Equal(t, "test-auth", result.Name)
		assert.Equal(t, subtype, *result.Subtype)
		assert.Equal(t, enabled, *result.Enabled)

		// Check Owner
		require.NotNil(t, result.Owner)
		assert.Equal(t, "group", result.Owner.Kind)
		assert.Equal(t, "admin-group", result.Owner.ID)

		// Check Data
		require.NotNil(t, result.Data)
		assert.Equal(t, "test-audience", result.Data["audience"])
		assert.Equal(t, "https://example.com/jwks", result.Data["jwks_uri"])
		assert.Equal(t, "test-issuer", result.Data["issuer"])
		assert.Equal(t, "-----BEGIN CERTIFICATE-----", result.Data["ca_cert"])

		// Check PublicKeys JSON unmarshaling
		publicKeysObj := result.Data["public_keys"]
		assert.NotNil(t, publicKeysObj)
		publicKeysMap, ok := publicKeysObj.(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "value1", publicKeysMap["key1"])
		assert.Equal(t, "value2", publicKeysMap["key2"])

		// Check Identity
		identityObj, ok := result.Data["identity"]
		require.True(t, ok)
		identity, ok := identityObj.(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "/identity/path", identity["identity_path"])
		assert.Equal(t, "app_property", identity["token_app_property"])

		claimAliases, ok := identity["claim_aliases"].(map[string]string)
		require.True(t, ok)
		assert.Equal(t, "subject", claimAliases["sub"])
		assert.Equal(t, "audience", claimAliases["aud"])

		enforcedClaims, ok := identity["enforced_claims"].([]string)
		require.True(t, ok)
		assert.Contains(t, enforcedClaims, "sub")
		assert.Contains(t, enforcedClaims, "aud")
		assert.Contains(t, enforcedClaims, "exp")

		// Check Annotations
		assert.Len(t, result.Annotations, 2)
		assert.Equal(t, "production", result.Annotations["environment"])
		assert.Equal(t, "security", result.Annotations["team"])
	})

	t.Run("Unknown fields omitted", func(t *testing.T) {
		data := &AuthenticatorResourceModel{
			Type:        types.StringValue("jwt"),
			Name:        types.StringValue("test-auth"),
			Subtype:     types.StringUnknown(),
			Enabled:     types.BoolUnknown(),
			Owner:       types.ObjectNull(map[string]attr.Type{}),
			Data:        types.ObjectNull(authenticatorDataAttrTypes),
			Annotations: types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		result := r.buildAuthenticatorPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, result)
		assert.Nil(t, result.Subtype)
		assert.Nil(t, result.Enabled)
	})

	t.Run("Invalid public keys", func(t *testing.T) {
		data := &AuthenticatorResourceModel{
			Type: types.StringValue("jwt"),
			Name: types.StringValue("test-auth"),
			Data: authDataObj(AuthenticatorDataModel{
				PublicKeys: types.StringValue("invalid-json"),
			}),
		}

		var diags diag.Diagnostics
		r.buildAuthenticatorPayload(ctx, data, &diags)

		require.True(t, diags.HasError())
		assert.Contains(t, diags.Errors()[0].Detail(), "invalid JSON in public_keys")
	})

	t.Run("Partial authenticator data", func(t *testing.T) {
		data := &AuthenticatorResourceModel{
			Type: types.StringValue("jwt"),
			Name: types.StringValue("test-auth"),
			Data: authDataObj(AuthenticatorDataModel{
				Audience:   types.StringValue("test-audience"),
				JwksURI:    types.StringNull(),
				Issuer:     types.StringValue("test-issuer"),
				CACert:     types.StringNull(),
				PublicKeys: types.StringNull(),
				Identity:   types.ObjectNull(authenticatorIdentityAttrTypes),
			}),
		}

		var diags diag.Diagnostics
		result := r.buildAuthenticatorPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, result)
		require.NotNil(t, result.Data)
		assert.Equal(t, "test-audience", result.Data["audience"])
		assert.Equal(t, "test-issuer", result.Data["issuer"])
		assert.NotContains(t, result.Data, "jwks_uri")
		assert.NotContains(t, result.Data, "ca_cert")
		assert.NotContains(t, result.Data, "public_keys")
		assert.NotContains(t, result.Data, "identity")
	})

	t.Run("EmptyIdentityFields", func(t *testing.T) {
		data := &AuthenticatorResourceModel{
			Type: types.StringValue("jwt"),
			Name: types.StringValue("test-auth"),
			Data: authDataObj(AuthenticatorDataModel{
				Identity: authIdentityObj(AuthenticatorIdentityModel{
					IdentityPath:     types.StringNull(),
					TokenAppProperty: types.StringNull(),
					ClaimAliases:     types.MapValueMust(types.StringType, map[string]attr.Value{}),
					EnforcedClaims:   types.ListValueMust(types.StringType, []attr.Value{}),
				}),
			}),
		}

		var diags diag.Diagnostics
		result := r.buildAuthenticatorPayload(ctx, data, &diags)

		require.False(t, diags.HasError())
		assert.NotNil(t, result)
		// Data should be nil because identity payload would be empty
		assert.Nil(t, result.Data)
	})
}

func TestAuthenticatorResource_parseAuthenticatorResponse(t *testing.T) {
	r := &AuthenticatorResource{}
	ctx := context.Background()

	t.Run("Minimal fields in response", func(t *testing.T) {
		authenticator := &conjurapi.AuthenticatorResponse{
			AuthenticatorBase: conjurapi.AuthenticatorBase{
				Type:        "jwt",
				Name:        "test-auth",
				Subtype:     nil,
				Enabled:     nil,
				Owner:       nil,
				Data:        nil,
				Annotations: nil,
			},
			Branch: "conjur/authn-jwt",
		}

		data := &AuthenticatorResourceModel{}
		var diags diag.Diagnostics
		r.parseAuthenticatorResponse(ctx, authenticator, data, &diags)

		require.False(t, diags.HasError())
		assert.Equal(t, "jwt", data.Type.ValueString())
		assert.Equal(t, "test-auth", data.Name.ValueString())
		assert.True(t, data.Subtype.IsNull())
		assert.True(t, data.Enabled.IsNull())
		assert.True(t, data.Owner.IsNull())
		assert.True(t, data.Data.IsNull())
		assert.True(t, data.Annotations.IsNull())
	})

	// Guards against a regression where a planned `annotations = {}` got
	// clobbered back to null because the API omits an empty map on the wire
	// the same way it omits an absent one, causing "Provider produced
	// inconsistent result after apply".
	t.Run("empty annotations survive an API response with none", func(t *testing.T) {
		authenticator := &conjurapi.AuthenticatorResponse{
			AuthenticatorBase: conjurapi.AuthenticatorBase{
				Type:        "jwt",
				Name:        "test-auth",
				Annotations: nil,
			},
			Branch: "conjur/authn-jwt",
		}

		// Simulates Create: data already holds the planned (non-null, empty)
		// map before the API response is parsed into it.
		data := &AuthenticatorResourceModel{
			Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{}),
		}
		var diags diag.Diagnostics
		r.parseAuthenticatorResponse(ctx, authenticator, data, &diags)

		require.False(t, diags.HasError())
		assert.False(t, data.Annotations.IsNull(), "planned empty map must not be forced to null by an API response with no annotations")
	})

	t.Run("All response fields", func(t *testing.T) {
		enabled := true
		subtype := "service"
		publicKeysObj := map[string]interface{}{
			"key1": "value1",
			"key2": "value2",
		}

		authenticator := &conjurapi.AuthenticatorResponse{
			AuthenticatorBase: conjurapi.AuthenticatorBase{
				Type:    "jwt",
				Name:    "test-auth",
				Subtype: &subtype,
				Enabled: &enabled,
				Owner: &conjurapi.AuthOwner{
					Kind: "group",
					ID:   "admin-group",
				},
				Data: map[string]interface{}{
					"audience":    "test-audience",
					"jwks_uri":    "https://example.com/jwks",
					"issuer":      "test-issuer",
					"ca_cert":     "-----BEGIN CERTIFICATE-----",
					"public_keys": publicKeysObj,
					"identity": map[string]interface{}{
						"identity_path":      "/identity/path",
						"token_app_property": "app_property",
						"claim_aliases": map[string]interface{}{
							"sub": "subject",
							"aud": "audience",
						},
						"enforced_claims": []interface{}{"sub", "aud", "exp"},
					},
				},
				Annotations: map[string]string{
					"environment": "production",
					"team":        "security",
				},
			},
			Branch: "conjur/authn-jwt",
		}

		data := &AuthenticatorResourceModel{}
		var diags diag.Diagnostics
		r.parseAuthenticatorResponse(ctx, authenticator, data, &diags)

		require.False(t, diags.HasError())
		assert.Equal(t, "jwt", data.Type.ValueString())
		assert.Equal(t, "test-auth", data.Name.ValueString())
		assert.Equal(t, "service", data.Subtype.ValueString())
		assert.True(t, data.Enabled.ValueBool())

		// Check Owner
		require.NotNil(t, data.Owner)
		assert.Equal(t, "group", data.Owner.Attributes()["kind"].(types.String).ValueString())
		assert.Equal(t, "admin-group", data.Owner.Attributes()["id"].(types.String).ValueString())

		// Check Data
		require.False(t, data.Data.IsNull())
		var authData AuthenticatorDataModel
		require.False(t, data.Data.As(ctx, &authData, basetypes.ObjectAsOptions{}).HasError())
		assert.Equal(t, "test-audience", authData.Audience.ValueString())
		assert.Equal(t, "https://example.com/jwks", authData.JwksURI.ValueString())
		assert.Equal(t, "test-issuer", authData.Issuer.ValueString())
		assert.Equal(t, "-----BEGIN CERTIFICATE-----", authData.CACert.ValueString())

		// Check PublicKeys JSON marshaling
		publicKeysJSON := authData.PublicKeys.ValueString()
		var parsedKeys map[string]interface{}
		err := json.Unmarshal([]byte(publicKeysJSON), &parsedKeys)
		require.NoError(t, err)
		assert.Equal(t, "value1", parsedKeys["key1"])
		assert.Equal(t, "value2", parsedKeys["key2"])

		// Check Identity
		require.False(t, authData.Identity.IsNull())
		var identity AuthenticatorIdentityModel
		require.False(t, authData.Identity.As(ctx, &identity, basetypes.ObjectAsOptions{}).HasError())
		assert.Equal(t, "/identity/path", identity.IdentityPath.ValueString())
		assert.Equal(t, "app_property", identity.TokenAppProperty.ValueString())

		var claimAliases map[string]string
		require.False(t, identity.ClaimAliases.IsNull())
		diags.Append(identity.ClaimAliases.ElementsAs(ctx, &claimAliases, false)...)
		require.False(t, diags.HasError())
		assert.Equal(t, "subject", claimAliases["sub"])
		assert.Equal(t, "audience", claimAliases["aud"])

		var enforcedClaims []string
		require.False(t, identity.EnforcedClaims.IsNull())
		diags.Append(identity.EnforcedClaims.ElementsAs(ctx, &enforcedClaims, false)...)
		require.False(t, diags.HasError())
		assert.Contains(t, enforcedClaims, "sub")
		assert.Contains(t, enforcedClaims, "aud")
		assert.Contains(t, enforcedClaims, "exp")

		// Check Annotations
		var annotations map[string]string
		require.False(t, data.Annotations.IsNull())
		diags.Append(data.Annotations.ElementsAs(ctx, &annotations, false)...)
		require.False(t, diags.HasError())
		assert.Len(t, annotations, 2)
		assert.Equal(t, "production", annotations["environment"])
		assert.Equal(t, "security", annotations["team"])
	})
}
