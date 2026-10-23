package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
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

func TestSecretResource_Create(t *testing.T) {
	tests := []struct {
		name          string
		data          SecretResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful creation with minimal fields",
			data: SecretResourceModel{
				Name:   types.StringValue("db-password"),
				Branch: types.StringValue("/data/test"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateStaticSecret", mock.MatchedBy(func(s conjurapi.StaticSecret) bool {
					return s.Name == "db-password" && s.Branch == "/data/test"
				})).Return(&conjurapi.StaticSecretResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "creation with optional fields",
			data: SecretResourceModel{
				Name:     types.StringValue("api-key"),
				Branch:   types.StringValue("/data/production"),
				Value:    types.StringValue("supersecret"),
				MimeType: types.StringValue("application/json"),
				Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{
					"env":  types.StringValue("prod"),
					"team": types.StringValue("platform"),
				}),
				Permissions: secretPermissions([]SecretPermission{
					{
						Subject: SecretSubject{
							Id:   types.StringValue("user:bob"),
							Kind: types.StringValue("user"),
						},
						Privileges: types.ListValueMust(types.StringType, []attr.Value{
							types.StringValue("read"),
							types.StringValue("execute"),
						}),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateStaticSecret", mock.MatchedBy(func(s conjurapi.StaticSecret) bool {
					return s.Name == "api-key" &&
						s.Branch == "/data/production" &&
						s.MimeType == "application/json" &&
						len(s.Annotations) == 2 &&
						s.Value == "supersecret" &&
						len(s.Permissions) == 1
				})).Return(&conjurapi.StaticSecretResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "creation with value_wo and value_wo_version",
			data: SecretResourceModel{
				Name:           types.StringValue("api-key"),
				Branch:         types.StringValue("/data/production"),
				ValueWO:        types.StringValue("supersecret_wo"),
				ValueWOVersion: types.Int32Value(1),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateStaticSecret", mock.MatchedBy(func(s conjurapi.StaticSecret) bool {
					return s.Name == "api-key" &&
						s.Branch == "/data/production" &&
						s.Value == "supersecret_wo"
				})).Return(&conjurapi.StaticSecretResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error during creation",
			data: SecretResourceModel{
				Name:   types.StringValue("error-secret"),
				Branch: types.StringValue("/data/test"),
				Value:  types.StringValue("secret123"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateStaticSecret", mock.Anything).Return(nil, fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to create secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &SecretResource{
				client: mockV2,
			}

			ctx := context.Background()
			req := resource.CreateRequest{
				Plan: tfsdk.Plan{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
				Config: buildConfigFromModel(tt.data),
			}
			resp := &resource.CreateResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}

			tt.data.Annotations = normalizeMap(tt.data.Annotations, types.StringType)

			tt.data.Permissions = normalizeSecretPermissions(tt.data.Permissions)
			req.Plan.Set(ctx, &tt.data)

			r.Create(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)

			mockV2.AssertExpectations(t)
		})
	}
}

// TestSecretResource_Create_ParseFailureAddsReconcileHint verifies that a create whose response can't be decoded tells the user to import the secret, while other errors keep the generic message.
func TestSecretResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.StaticSecretResponse
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"name":1}`), &decoded)
	assert.IsType(t, &json.SyntaxError{}, syntaxErr)
	assert.IsType(t, &json.UnmarshalTypeError{}, typeErr)
	tests := []struct {
		name          string
		createErr     error
		errorContains []string
	}{
		{name: "response body is not JSON", createErr: syntaxErr, errorContains: []string{`The create request for secret "data/test/db-password" succeeded, but the response could not be parsed`, "import it with `terraform import <resource address> \"data/test/db-password\"`, or delete it", syntaxErr.Error()}},
		{name: "response body has the wrong JSON types", createErr: typeErr, errorContains: []string{`The create request for secret "data/test/db-password" succeeded, but the response could not be parsed`, "import it with `terraform import <resource address> \"data/test/db-password\"`, or delete it", typeErr.Error()}},
		{name: "server error keeps the generic message", createErr: &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}, errorContains: []string{`Unable to create secret "data/test/db-password": status 500`}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := SecretResourceModel{Name: types.StringValue("db-password"), Branch: types.StringValue("/data/test")}
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateStaticSecret", mock.Anything).Return(nil, tt.createErr)

			ctx := context.Background()
			req := resource.CreateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSecretTestSchema()}, Config: buildConfigFromModel(data)}
			data.Annotations = normalizeMap(data.Annotations, types.StringType)
			data.Permissions = normalizeSecretPermissions(data.Permissions)
			req.Plan.Set(ctx, &data)
			resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSecretTestSchema()}}

			(&SecretResource{client: mockV2}).Create(ctx, req, resp)

			assert.Len(t, resp.Diagnostics.Errors(), 1)
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			var conjurError *response.ConjurError
			if errors.As(tt.createErr, &conjurError) {
				assert.NotContains(t, resp.Diagnostics.Errors()[0].Detail(), "succeeded, but the response could not be parsed")
			}
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertExpectations(t)
		})
	}
}

// TestSecretResource_Create_ParseFailureHintNormalizesBranch verifies that the import hint uses the normalized branch, so surrounding slashes or whitespace never produce a "//" in the suggested import ID.
func TestSecretResource_Create_ParseFailureHintNormalizesBranch(t *testing.T) {
	var decoded conjurapi.StaticSecretResponse
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	for _, branch := range []string{"data/test", "data/test/", "/data/test/", " /data/test "} {
		t.Run(branch, func(t *testing.T) {
			data := SecretResourceModel{Name: types.StringValue("db-password"), Branch: types.StringValue(branch)}
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateStaticSecret", mock.Anything).Return(nil, syntaxErr)

			ctx := context.Background()
			req := resource.CreateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSecretTestSchema()}, Config: buildConfigFromModel(data)}
			data.Annotations = normalizeMap(data.Annotations, types.StringType)
			data.Permissions = normalizeSecretPermissions(data.Permissions)
			req.Plan.Set(ctx, &data)
			resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getSecretTestSchema()}}

			(&SecretResource{client: mockV2}).Create(ctx, req, resp)

			assert.Len(t, resp.Diagnostics.Errors(), 1)
			assertDiagContains(t, resp.Diagnostics, "import it with `terraform import <resource address> \"data/test/db-password\"`, or delete it")
			assert.NotContains(t, resp.Diagnostics.Errors()[0].Detail(), "//")
			mockV2.AssertExpectations(t)
		})
	}
}

func TestSecretResource_Read(t *testing.T) {
	tests := []struct {
		name          string
		data          SecretResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "secret exists and value is in model",
			data: SecretResourceModel{
				Name:   types.StringValue("test-secret"),
				Branch: types.StringValue("/data/test"),
				Value:  types.StringValue("secret-value"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetStaticSecretDetails", "/data/test/test-secret").Return(&conjurapi.StaticSecretResponse{}, nil)
				mockV2.On("RetrieveSecret", "data/test/test-secret").Return([]byte("secret-value"), nil)
			},
			expectedError: false,
		},
		{
			name: "secret exists and value is NOT in model",
			data: SecretResourceModel{
				Name:   types.StringValue("test-secret"),
				Branch: types.StringValue("/data/test"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetStaticSecretDetails", "/data/test/test-secret").Return(&conjurapi.StaticSecretResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "secret exists and value_wo is in model",
			data: SecretResourceModel{
				Name:    types.StringValue("test-secret"),
				Branch:  types.StringValue("/data/test"),
				ValueWO: types.StringValue("secret-value-wo"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetStaticSecretDetails", "/data/test/test-secret").Return(&conjurapi.StaticSecretResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error reading secret",
			data: SecretResourceModel{
				Name:   types.StringValue("error-secret"),
				Branch: types.StringValue("/data/test"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetStaticSecretDetails", "/data/test/error-secret").Return(
					nil, fmt.Errorf("connection error"))
			},
			expectedError: true,
			errorContains: "Unable to check if secret",
		},
		{
			name: "secret exists but value cannot be retrieved",
			data: SecretResourceModel{
				Name:   types.StringValue("restricted-secret"),
				Branch: types.StringValue("/data/test"),
				Value:  types.StringValue("secret-value"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetStaticSecretDetails", "/data/test/restricted-secret").Return(&conjurapi.StaticSecretResponse{}, nil)
				mockV2.On("RetrieveSecret", "data/test/restricted-secret").Return(
					nil, fmt.Errorf("403 Forbidden"))
			},
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &SecretResource{
				client: mockV2,
			}

			req := resource.ReadRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}
			resp := &resource.ReadResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}

			ctx := context.Background()
			tt.data.Annotations = normalizeMap(tt.data.Annotations, types.StringType)
			tt.data.Permissions = normalizeSecretPermissions(tt.data.Permissions)
			if d := req.State.Set(ctx, &tt.data); d.HasError() {
				t.Fatalf("%v", d)
			}

			r.Read(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)

			mockV2.AssertExpectations(t)
		})
	}
}

func TestSecretResource_Update(t *testing.T) {
	tests := []struct {
		name          string
		data          SecretResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful value update",
			data: SecretResourceModel{
				Name:   types.StringValue("test-secret"),
				Branch: types.StringValue("/data/test"),
				Value:  types.StringValue("new-secret-value"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("AddSecret", "data/test/test-secret", "new-secret-value").Return(nil)
			},
			expectedError: false,
		},
		{
			name: "update secret with value_wo and value_wo_version",
			data: SecretResourceModel{
				Name:           types.StringValue("api-key"),
				Branch:         types.StringValue("/data/production/app"),
				ValueWO:        types.StringValue("updated-key-wo"),
				ValueWOVersion: types.Int32Value(1),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("AddSecret", "data/production/app/api-key", "updated-key-wo").Return(nil)
			},
			expectedError: false,
		},
		{
			name: "API error during update",
			data: SecretResourceModel{
				Name:   types.StringValue("error-secret"),
				Branch: types.StringValue("/data/test"),
				Value:  types.StringValue("new-value"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("AddSecret", "data/test/error-secret", "new-value").Return(
					fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to set secret value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &SecretResource{
				client: mockV2,
			}

			ctx := context.Background()
			req := resource.UpdateRequest{
				Plan: tfsdk.Plan{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
				Config: buildConfigFromModel(tt.data),
			}
			resp := &resource.UpdateResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}

			tt.data.Annotations = normalizeMap(tt.data.Annotations, types.StringType)

			tt.data.Permissions = normalizeSecretPermissions(tt.data.Permissions)
			req.Plan.Set(ctx, &tt.data)

			r.Update(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			mockV2.AssertExpectations(t)
		})
	}
}

func TestSecretResource_Delete(t *testing.T) {
	tests := []struct {
		name          string
		data          SecretResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful deletion",
			data: SecretResourceModel{
				Name:   types.StringValue("test-secret"),
				Branch: types.StringValue("/data/test"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("LoadPolicy", conjurapi.PolicyModePatch, "data/test", mock.MatchedBy(func(policy io.Reader) bool {
					// Read policy content to verify
					buf := new(strings.Builder)
					_, _ = io.Copy(buf, policy)
					content := buf.String()
					return contains(content, "!delete") && contains(content, "test-secret")
				})).Return(&conjurapi.PolicyResponse{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error during deletion",
			data: SecretResourceModel{
				Name:   types.StringValue("error-secret"),
				Branch: types.StringValue("/data/test"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("LoadPolicy", conjurapi.PolicyModePatch, "data/test", mock.Anything).Return(
					nil, fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to load Secret Delete policy",
		},
		{
			name: "deletion from nested branch",
			data: SecretResourceModel{
				Name:   types.StringValue("api-key"),
				Branch: types.StringValue("/data/production/app"),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("LoadPolicy", conjurapi.PolicyModePatch, "data/production/app", mock.MatchedBy(func(policy io.Reader) bool {
					buf := new(strings.Builder)
					_, _ = io.Copy(buf, policy)
					content := buf.String()
					return contains(content, "!delete") && contains(content, "api-key")
				})).Return(&conjurapi.PolicyResponse{}, nil)
			},
			expectedError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &SecretResource{
				client: mockV2,
			}

			req := resource.DeleteRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}
			resp := &resource.DeleteResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}

			ctx := context.Background()
			tt.data.Annotations = normalizeMap(tt.data.Annotations, types.StringType)
			tt.data.Permissions = normalizeSecretPermissions(tt.data.Permissions)
			if d := req.State.Set(ctx, &tt.data); d.HasError() {
				t.Fatalf("%v", d)
			}

			r.Delete(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)

			mockV2.AssertExpectations(t)
		})
	}
}

func TestSecretResource_ValidateConfig(t *testing.T) {
	tests := []struct {
		name          string
		data          SecretResourceModel
		expectedError bool
		errorContains string
	}{
		{
			name: "value and value_wo both set should conflict",
			data: SecretResourceModel{
				Name:    types.StringValue("test-secret"),
				Branch:  types.StringValue("/data/test"),
				Value:   types.StringValue("secret123"),
				ValueWO: types.StringValue("secret456"),
			},
			expectedError: true,
			errorContains: "Invalid Attribute Combination",
		},
		{
			name: "only value set should be valid",
			data: SecretResourceModel{
				Name:   types.StringValue("test-secret"),
				Branch: types.StringValue("/data/test"),
				Value:  types.StringValue("secret123"),
			},
			expectedError: false,
		},
		{
			name: "only value_wo set should be valid",
			data: SecretResourceModel{
				Name:    types.StringValue("test-secret"),
				Branch:  types.StringValue("/data/test"),
				ValueWO: types.StringValue("secret123"),
			},
			expectedError: false,
		},
		{
			name: "value_wo with version should be valid",
			data: SecretResourceModel{
				Name:           types.StringValue("test-secret"),
				Branch:         types.StringValue("/data/test"),
				ValueWO:        types.StringValue("secret123"),
				ValueWOVersion: types.Int32Value(1),
			},
			expectedError: false,
		},
		{
			name: "neither value nor value_wo set should be valid",
			data: SecretResourceModel{
				Name:   types.StringValue("test-secret"),
				Branch: types.StringValue("/data/test"),
			},
			expectedError: false,
		},
		{
			name: "value_wo_version without value_wo should produce error",
			data: SecretResourceModel{
				Name:           types.StringValue("test-secret"),
				Branch:         types.StringValue("/data/test"),
				ValueWOVersion: types.Int32Value(1),
			},
			expectedError: true,
			errorContains: "value_wo_version",
		},
		{
			name: "value_wo_version with unknown value_wo should be valid (e.g. variable with no default during terraform validate)",
			data: SecretResourceModel{
				Name:           types.StringValue("test-secret"),
				Branch:         types.StringValue("/data/test"),
				ValueWO:        types.StringUnknown(),
				ValueWOVersion: types.Int32Value(1),
			},
			expectedError: false,
		},
		{
			name: "value_wo_version with value but not value_wo should produce error",
			data: SecretResourceModel{
				Name:           types.StringValue("test-secret"),
				Branch:         types.StringValue("/data/test"),
				Value:          types.StringValue("secret123"),
				ValueWOVersion: types.Int32Value(1),
			},
			expectedError: true,
			errorContains: "value_wo_version",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &SecretResource{}

			// Create a config request with the test data
			req := resource.ValidateConfigRequest{
				Config: tfsdk.Config{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getSecretTestSchema(),
				},
			}
			resp := &resource.ValidateConfigResponse{}

			ctx := context.Background()
			// Set Config for validators
			req.Config = buildConfigFromModel(tt.data)

			// Also run ValidateConfig to check value_wo_version requirement
			r.ValidateConfig(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
		})
	}
}

func buildConfigFromModel(data SecretResourceModel) tfsdk.Config {
	// Create Config by setting Plan first, then copying Raw value
	// This ensures req.Config.Get() works properly in ValidateConfig tests
	plan := tfsdk.Plan{
		Raw:    tftypes.NewValue(tftypes.Object{}, nil),
		Schema: getSecretTestSchema(),
	}
	ctx := context.Background()
	data.Annotations = normalizeMap(data.Annotations, types.StringType)
	data.Permissions = normalizeSecretPermissions(data.Permissions)
	plan.Set(ctx, &data)

	return tfsdk.Config{
		Raw:    plan.Raw,
		Schema: getSecretTestSchema(),
	}
}

func getSecretTestSchema() schema.Schema {
	r := &SecretResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	return schemaResp.Schema
}
