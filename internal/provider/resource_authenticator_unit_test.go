package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api/mocks"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestAuthenticatorResource_Create(t *testing.T) {
	tests := []struct {
		name          string
		data          AuthenticatorResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful JWT authenticator creation",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("test-jwt"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateAuthenticator", mock.MatchedBy(func(auth *conjurapi.AuthenticatorBase) bool {
					return auth.Type == "authn-jwt" && auth.Name == "test-jwt"
				})).Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error during creation",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("error-auth"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateAuthenticator", mock.Anything).Return(nil, fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to create authenticator",
		},
		{
			name: "creation with data and annotations",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("prod-jwt"),
				Enabled: types.BoolValue(true),
				Data: authDataObj(AuthenticatorDataModel{
					Audience: types.StringValue("https://example.com"),
					Issuer:   types.StringValue("https://issuer.com"),
				}),
				Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{
					"env":  types.StringValue("prod"),
					"team": types.StringValue("platform"),
				}),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateAuthenticator", mock.MatchedBy(func(auth *conjurapi.AuthenticatorBase) bool {
					return auth.Type == "authn-jwt" && auth.Name == "prod-jwt" && len(auth.Annotations) == 2
				})).Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "creation with owner",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-oidc"),
				Name:    types.StringValue("oidc-auth"),
				Enabled: types.BoolValue(false),
				Owner: types.ObjectValueMust(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}, map[string]attr.Value{
					"kind": types.StringValue("group"),
					"id":   types.StringValue("admins"),
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateAuthenticator", mock.MatchedBy(func(auth *conjurapi.AuthenticatorBase) bool {
					return auth.Type == "authn-oidc" && auth.Owner != nil && auth.Owner.Kind == "group"
				})).Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "creation with subtype",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("github-jwt"),
				Subtype: types.StringValue("github"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateAuthenticator", mock.MatchedBy(func(auth *conjurapi.AuthenticatorBase) bool {
					return auth.Type == "authn-jwt" && auth.Subtype != nil && *auth.Subtype == "github"
				})).Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &AuthenticatorResource{
				client: mockV2,
			}

			req := resource.CreateRequest{
				Plan: tfsdk.Plan{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}
			resp := &resource.CreateResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeAuthenticatorModel(&tt.data)
			req.Plan.Set(ctx, &tt.data)

			r.Create(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			mockV2.AssertExpectations(t)
		})
	}
}

// TestAuthenticatorResource_Create_ParseFailureAddsReconcileHint verifies that when CreateAuthenticator succeeds server-side but its response can't be decoded, no state is saved and the error tells the user to import or delete the authenticator, while other errors keep the generic message.
func TestAuthenticatorResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.AuthenticatorResponse
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"branch":1}`), &decoded)
	assert.IsType(t, &json.SyntaxError{}, syntaxErr)
	assert.IsType(t, &json.UnmarshalTypeError{}, typeErr)
	tests := []struct {
		name          string
		createErr     error
		expectHint    bool
		errorContains string
	}{
		{name: "response body is not JSON", createErr: syntaxErr, expectHint: true, errorContains: syntaxErr.Error()},
		{name: "response body has the wrong JSON types", createErr: typeErr, expectHint: true, errorContains: typeErr.Error()},
		{name: "server error", createErr: &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}, errorContains: `Unable to create authenticator "authn-jwt:my-jwt": status 500`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateAuthenticator", mock.Anything).Return(&conjurapi.AuthenticatorResponse{}, tt.createErr)
			r := &AuthenticatorResource{client: mockV2}
			req := resource.CreateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getAuthenticatorTestSchema()}}
			resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getAuthenticatorTestSchema()}}
			ctx := context.Background()
			req.Plan.Set(ctx, &AuthenticatorResourceModel{Type: types.StringValue("authn-jwt"), Name: types.StringValue("my-jwt"), Enabled: types.BoolValue(true), Owner: types.ObjectNull(map[string]attr.Type{"kind": types.StringType, "id": types.StringType}), Data: types.ObjectNull(authenticatorDataAttrTypes), Annotations: types.MapNull(types.StringType)})

			r.Create(ctx, req, resp)

			assert.Len(t, resp.Diagnostics.Errors(), 1)
			assertDiagContains(t, resp.Diagnostics, tt.errorContains)
			if tt.expectHint {
				assertDiagContains(t, resp.Diagnostics, `The create request for authenticator "authn-jwt:my-jwt" succeeded, but the response could not be parsed`)
				assertDiagContains(t, resp.Diagnostics, "import it with `terraform import <resource address> \"authn-jwt:my-jwt\"`, or delete it")
			} else {
				assert.NotContains(t, resp.Diagnostics.Errors()[0].Detail(), "succeeded, but the response could not be parsed")
			}
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertExpectations(t)
		})
	}
}

func TestAuthenticatorResource_Read(t *testing.T) {
	tests := []struct {
		name          string
		data          AuthenticatorResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "authenticator exists",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("test-jwt"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetAuthenticator", "authn-jwt", "test-jwt").Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error reading authenticator",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("error-auth"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetAuthenticator", "authn-jwt", "error-auth").Return(
					nil, fmt.Errorf("not found"))
			},
			expectedError: true,
			errorContains: "Unable to read authenticator",
		},
		{
			name: "authenticator with data exists",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-oidc"),
				Name:    types.StringValue("oidc-prod"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetAuthenticator", "authn-oidc", "oidc-prod").Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "authenticator with owner exists",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("jwt-secure"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectValueMust(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}, map[string]attr.Value{
					"kind": types.StringValue("group"),
					"id":   types.StringValue("security"),
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetAuthenticator", "authn-jwt", "jwt-secure").Return(&conjurapi.AuthenticatorResponse{}, nil)
			},
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &AuthenticatorResource{
				client: mockV2,
			}

			req := resource.ReadRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}
			resp := &resource.ReadResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeAuthenticatorModel(&tt.data)
			req.State.Set(ctx, &tt.data)

			r.Read(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			mockV2.AssertExpectations(t)
		})
	}
}

func TestAuthenticatorResource_Update(t *testing.T) {
	tests := []struct {
		name          string
		data          AuthenticatorResourceModel
		state         AuthenticatorResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "enable authenticator",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("test-jwt"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			state: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("test-jwt"),
				Enabled: types.BoolValue(false),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("EnableAuthenticator", "authn-jwt", "test-jwt", true).Return(nil)
			},
			expectedError: false,
		},
		{
			name: "disable authenticator",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-oidc"),
				Name:    types.StringValue("oidc-auth"),
				Enabled: types.BoolValue(false),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			state: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-oidc"),
				Name:    types.StringValue("oidc-auth"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("EnableAuthenticator", "authn-oidc", "oidc-auth", false).Return(nil)
			},
			expectedError: false,
		},
		{
			name: "API error during update",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("error-auth"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			state: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("error-auth"),
				Enabled: types.BoolValue(false),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("EnableAuthenticator", "authn-jwt", "error-auth", true).Return(
					fmt.Errorf("permission denied"))
			},
			expectedError: false,
		},
		{
			name: "update with owner preserved from state",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("jwt-prod"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			state: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("jwt-prod"),
				Enabled: types.BoolValue(false),
				Owner: types.ObjectValueMust(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}, map[string]attr.Value{
					"kind": types.StringValue("group"),
					"id":   types.StringValue("admins"),
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("EnableAuthenticator", "authn-jwt", "jwt-prod", true).Return(nil)
			},
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &AuthenticatorResource{
				client: mockV2,
			}

			req := resource.UpdateRequest{
				Plan: tfsdk.Plan{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}
			resp := &resource.UpdateResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeAuthenticatorModel(&tt.data)
			req.Plan.Set(ctx, &tt.data)
			normalizeAuthenticatorModel(&tt.state)
			req.State.Set(ctx, &tt.state)

			r.Update(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			mockV2.AssertExpectations(t)
		})
	}
}

func TestAuthenticatorResource_Delete(t *testing.T) {
	tests := []struct {
		name          string
		data          AuthenticatorResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful deletion",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("test-jwt"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteAuthenticator", "authn-jwt", "test-jwt").Return(nil)
			},
			expectedError: false,
		},
		{
			name: "API error during deletion",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-oidc"),
				Name:    types.StringValue("error-auth"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteAuthenticator", "authn-oidc", "error-auth").Return(
					fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to delete authenticator",
		},
		{
			name: "404 not found error",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("nonexistent-auth"),
				Enabled: types.BoolValue(true),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteAuthenticator", "authn-jwt", "nonexistent-auth").Return(
					fmt.Errorf("404 Not Found"))
			},
			expectedError: true,
			errorContains: "Unable to delete authenticator",
		},
		{
			name: "deletion of authenticator with annotations",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-jwt"),
				Name:    types.StringValue("prod-jwt"),
				Enabled: types.BoolValue(true),
				Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{
					"env": types.StringValue("prod"),
				}),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteAuthenticator", "authn-jwt", "prod-jwt").Return(nil)
			},
			expectedError: false,
		},
		{
			name: "deletion of disabled authenticator",
			data: AuthenticatorResourceModel{
				Type:    types.StringValue("authn-ldap"),
				Name:    types.StringValue("ldap-auth"),
				Enabled: types.BoolValue(false),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteAuthenticator", "authn-ldap", "ldap-auth").Return(nil)
			},
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &AuthenticatorResource{
				client: mockV2,
			}

			req := resource.DeleteRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}
			resp := &resource.DeleteResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getAuthenticatorTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeAuthenticatorModel(&tt.data)
			req.State.Set(ctx, &tt.data)

			r.Delete(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			mockV2.AssertExpectations(t)
		})
	}
}

func getAuthenticatorTestSchema() schema.Schema {
	r := &AuthenticatorResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	return schemaResp.Schema
}

// normalizeAuthenticatorModel fixes up types.Map/types.List fields left at
// their Go zero value in hand-built AuthenticatorResourceModel test literals
// (see normalizeMap).
func normalizeAuthenticatorModel(data *AuthenticatorResourceModel) {
	data.Annotations = normalizeMap(data.Annotations, types.StringType)
	data.Data = normalizeObject(data.Data, authenticatorDataAttrTypes)
}
