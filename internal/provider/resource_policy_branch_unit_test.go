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

func TestPolicyBranchResource_Create(t *testing.T) {
	tests := []struct {
		name          string
		data          PolicyBranchResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{

		{
			name: "successful branch creation",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("my-branch"),
				Branch: types.StringValue("data/test"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateBranch", mock.MatchedBy(func(b conjurapi.Branch) bool {
					return b.Name == "my-branch" && b.Branch == "data/test"
				})).Return(&conjurapi.Branch{
					Name:   "my-branch",
					Branch: "data/test",
				}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error during branch creation",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("error-branch"),
				Branch: types.StringValue("data/error"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateBranch", mock.Anything).Return(nil, fmt.Errorf("error creating branch"))
			},
			expectedError: true,
			errorContains: "Unable to create policy branch",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &PolicyBranchResource{
				client: mockV2,
			}

			req := resource.CreateRequest{
				Plan: tfsdk.Plan{
					Schema: getPolicyBranchTestSchema(),
				},
			}
			resp := &resource.CreateResponse{
				State: tfsdk.State{
					Schema: getPolicyBranchTestSchema(),
				},
			}

			ctx := context.Background()
			diags := req.Plan.Set(ctx, &tt.data)
			if diags.HasError() {
				t.Fatalf("Failed to set plan data: %v", diags)
			}
			r.Create(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)

			mockV2.AssertExpectations(t)
		})
	}
}

// TestPolicyBranchResource_Create_ParseFailureAddsReconcileHint verifies that when CreateBranch succeeds server-side but its response can't be decoded, no state is saved and the error tells the user to import or delete the branch, while other errors keep the generic message.
func TestPolicyBranchResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.Branch
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"name":1}`), &decoded)
	assert.IsType(t, &json.SyntaxError{}, syntaxErr)
	assert.IsType(t, &json.UnmarshalTypeError{}, typeErr)
	tests := []struct {
		name          string
		createErr     error
		errorContains []string
		notContains   string
	}{
		{name: "response body is not JSON", createErr: syntaxErr, errorContains: []string{`The create request for policy branch "data/test/my-branch" succeeded, but the response could not be parsed`, "import it with `terraform import <resource address> \"data/test/my-branch\"`, or delete it", syntaxErr.Error()}, notContains: "Unable to create policy branch"},
		{name: "response body has the wrong JSON types", createErr: typeErr, errorContains: []string{`The create request for policy branch "data/test/my-branch" succeeded, but the response could not be parsed`, "import it with `terraform import <resource address> \"data/test/my-branch\"`, or delete it", typeErr.Error()}, notContains: "Unable to create policy branch"},
		{name: "server error keeps the generic message", createErr: &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}, errorContains: []string{"Unable to create policy branch"}, notContains: "succeeded, but the response could not be parsed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("CreateBranch", mock.Anything).Return(nil, tt.createErr)
			r := &PolicyBranchResource{client: mockV2}
			req := resource.CreateRequest{Plan: tfsdk.Plan{Schema: getPolicyBranchTestSchema()}}
			resp := &resource.CreateResponse{State: tfsdk.State{Schema: getPolicyBranchTestSchema()}}
			data := PolicyBranchResourceModel{Name: types.StringValue("my-branch"), Branch: types.StringValue("/data/test/"), Owner: types.ObjectNull(map[string]attr.Type{"kind": types.StringType, "id": types.StringType}), Annotations: types.MapNull(types.StringType)}
			ctx := context.Background()
			if diags := req.Plan.Set(ctx, &data); diags.HasError() {
				t.Fatalf("Failed to set plan data: %v", diags)
			}

			r.Create(ctx, req, resp)

			assert.Len(t, resp.Diagnostics.Errors(), 1)
			for _, s := range tt.errorContains {
				assertDiagContains(t, resp.Diagnostics, s)
			}
			assert.NotContains(t, resp.Diagnostics.Errors()[0].Detail(), tt.notContains)
			assert.True(t, resp.State.Raw.IsNull())
			mockV2.AssertExpectations(t)
		})
	}
}

func TestPolicyBranchResource_Read(t *testing.T) {
	tests := []struct {
		name           string
		data           PolicyBranchResourceModel
		setupMock      func(*mocks.MockClientV2)
		expectedError  bool
		errorContains  string
		warningSummary string
	}{
		{
			name: "branch exists",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("valid"),
				Branch: types.StringValue("data/test"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("ReadBranch", "data/test/valid").Return(&conjurapi.Branch{}, nil)
			},
		},
		{
			name: "branch does not exist, no error",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("nonexistent"),
				Branch: types.StringValue("data/test"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("ReadBranch", "data/test/nonexistent").Return(nil, &response.ConjurError{Code: http.StatusNotFound})
			},
			warningSummary: "Policy Branch Not Found",
		},
		{
			name: "API error checking policy branch",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("error-branch"),
				Branch: types.StringValue("data/test"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("ReadBranch", "data/test/error-branch").Return(nil, fmt.Errorf("connection refused"))
			},
			expectedError: true,
			errorContains: "Unable to read policy branch",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &PolicyBranchResource{client: mockV2}

			req := resource.ReadRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getPolicyBranchTestSchema(),
				},
			}
			resp := &resource.ReadResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getPolicyBranchTestSchema(),
				},
			}

			ctx := context.Background()
			req.State.Set(ctx, &tt.data)
			r.Read(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			if !tt.expectedError {
				assertWarningSummary(t, resp.Diagnostics, tt.warningSummary)
			}

			mockV2.AssertExpectations(t)
		})
	}
}

func TestPolicyBranchResource_Delete(t *testing.T) {
	tests := []struct {
		name          string
		data          PolicyBranchResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful branch deletion",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("my-branch"),
				Branch: types.StringValue("data/test"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteBranch", mock.MatchedBy(func(fullID string) bool {
					return fullID == "data/test/my-branch"
				})).Return([]byte("data/test/my-branch"), nil)
			},
		},
		{
			name: "API error during deletion",
			data: PolicyBranchResourceModel{
				Name:   types.StringValue("error-branch"),
				Branch: types.StringValue("data/test"),
				Owner: types.ObjectNull(map[string]attr.Type{
					"kind": types.StringType,
					"id":   types.StringType,
				}),
				Annotations: types.MapNull(types.StringType),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteBranch", mock.Anything).Return(nil, fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to delete policy branch",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)
			r := &PolicyBranchResource{client: mockV2}

			req := resource.DeleteRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getPolicyBranchTestSchema(),
				},
			}
			resp := &resource.DeleteResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getPolicyBranchTestSchema(),
				},
			}

			ctx := context.Background()
			req.State.Set(ctx, &tt.data)
			r.Delete(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)

			mockV2.AssertExpectations(t)
		})
	}
}

func getPolicyBranchTestSchema() schema.Schema {
	r := &PolicyBranchResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	return schemaResp.Schema
}
