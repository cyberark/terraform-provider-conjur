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
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestMembershipResource_Create(t *testing.T) {
	tests := []struct {
		name          string
		data          membershipResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
		expectedID    string
	}{
		{
			name: "successful creation",
			data: membershipResourceModel{
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/bob"),
			},
			setupMock: func(mockClientV2 *mocks.MockClientV2) {
				expectedMember := &conjurapi.GroupMember{
					ID:   "data/test/bob",
					Kind: "user",
				}
				mockClientV2.On("AddGroupMember", mock.Anything, mock.Anything).
					Return(expectedMember, nil)
			},
			expectedError: false,
			expectedID:    "data/test/test-users:user:data/test/bob",
		},
		{
			name: "api error on add",
			data: membershipResourceModel{
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/bob"),
			},
			setupMock: func(mockClientV2 *mocks.MockClientV2) {
				mockClientV2.On("AddGroupMember", "data/test/test-users", mock.Anything).
					Return(nil, fmt.Errorf("API error"))
			},
			expectedError: true,
			errorContains: "Failed to add group member",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClientV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockClientV2)

			r := &membershipResource{
				client: mockClientV2,
			}

			req := resource.CreateRequest{
				Plan: tfsdk.Plan{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getMembershipTestSchema(),
				},
			}
			resp := &resource.CreateResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getMembershipTestSchema(),
				},
			}

			ctx := context.Background()
			req.Plan.Set(ctx, &tt.data)

			r.Create(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			if !tt.expectedError {
				var result membershipResourceModel
				resp.State.Get(ctx, &result)
				assert.Equal(t, tt.expectedID, result.ID.ValueString())
			}
		})
	}
}

// TestMembershipResource_Create_ParseFailureAddsReconcileHint verifies that when AddGroupMember succeeds server-side but its response can't be parsed, no state is saved and the error tells the user to import or delete the membership.
func TestMembershipResource_Create_ParseFailureAddsReconcileHint(t *testing.T) {
	var decoded conjurapi.GroupMember
	syntaxErr := json.Unmarshal([]byte("<html>"), &decoded)
	typeErr := json.Unmarshal([]byte(`{"id":1}`), &decoded)
	assert.IsType(t, &json.SyntaxError{}, syntaxErr)
	assert.IsType(t, &json.UnmarshalTypeError{}, typeErr)
	tests := []struct {
		name        string
		addErr      error
		expectParse bool
	}{
		{name: "response body is not JSON", addErr: syntaxErr, expectParse: true},
		{name: "response body has the wrong JSON types", addErr: typeErr, expectParse: true},
		{name: "server error keeps generic error", addErr: &response.ConjurError{Code: http.StatusInternalServerError, Message: "Internal Server Error"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClientV2 := mocks.NewMockClientV2(t)
			mockClientV2.On("AddGroupMember", "data/test/test-users", conjurapi.GroupMember{ID: "data/test/bob", Kind: "user"}).Return(nil, tt.addErr)
			r := &membershipResource{client: mockClientV2}
			req := resource.CreateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getMembershipTestSchema()}}
			resp := &resource.CreateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getMembershipTestSchema().Type().TerraformType(context.Background()), nil), Schema: getMembershipTestSchema()}}
			ctx := context.Background()
			req.Plan.Set(ctx, &membershipResourceModel{ID: types.StringUnknown(), GroupID: types.StringValue("data/test/test-users"), MemberKind: types.StringValue("user"), MemberID: types.StringValue("data/test/bob")})

			r.Create(ctx, req, resp)

			if assert.Len(t, resp.Diagnostics.Errors(), 1) {
				detail := resp.Diagnostics.Errors()[0].Detail()
				if tt.expectParse {
					assert.Contains(t, detail, "succeeded, but the response could not be parsed")
					assert.Contains(t, detail, "terraform import <resource address> \"data/test/test-users:user:data/test/bob\"")
					assert.Contains(t, detail, tt.addErr.Error())
				} else {
					assert.Equal(t, "Failed to add group member", resp.Diagnostics.Errors()[0].Summary())
					assert.NotContains(t, detail, "succeeded, but the response could not be parsed")
				}
			}
			assert.True(t, resp.State.Raw.IsNull())
			mockClientV2.AssertExpectations(t)
		})
	}
}

func TestMembershipResource_ImportState_InvalidID(t *testing.T) {
	r := &membershipResource{}
	resp := &resource.ImportStateResponse{State: tfsdk.State{Raw: tftypes.NewValue(getMembershipTestSchema().Type().TerraformType(context.Background()), nil), Schema: getMembershipTestSchema()}}

	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "invalid"}, resp)

	assertDiagOutcome(t, resp.Diagnostics, true, "Expected format: group_id:member_kind:member_id")
}

func TestMembershipResource_Read(t *testing.T) {
	tests := []struct {
		name           string
		data           membershipResourceModel
		setupMock      func(*mocks.MockClientV2)
		expectedError  bool
		shouldRemove   bool
		warningSummary string
	}{
		{
			name: "membership exists",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/bob"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/bob"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				config := conjurapi.Config{
					Account: "conjur",
				}
				mockClient.On("GetConfig").Return(config)
				mockClient.On("RoleMemberships", "conjur:user:data/test/bob").Return(
					[]map[string]any{
						{"roleid": "conjur:group:data/test/test-users"},
						{"roleid": "conjur:group:data/test/other-group"},
					},
					nil,
				)
			},
			expectedError: false,
			shouldRemove:  false,
		},
		{
			name: "membership exists with 'role' field",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/alice"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/alice"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				config := conjurapi.Config{
					Account: "conjur",
				}
				mockClient.On("GetConfig").Return(config)
				mockClient.On("RoleMemberships", "conjur:user:data/test/alice").Return(
					[]map[string]any{
						{"role": "conjur:group:data/test/test-users"},
					},
					nil,
				)
			},
			expectedError: false,
			shouldRemove:  false,
		},
		{
			name: "membership exists with 'id' field",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:host:data/test/server1"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("host"),
				MemberID:   types.StringValue("data/test/server1"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				config := conjurapi.Config{
					Account: "conjur",
				}
				mockClient.On("GetConfig").Return(config)
				mockClient.On("RoleMemberships", "conjur:host:data/test/server1").Return(
					[]map[string]any{
						{"id": "conjur:group:data/test/test-users"},
					},
					nil,
				)
			},
			expectedError: false,
			shouldRemove:  false,
		},
		{
			name: "membership not found - removes from state",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/charlie"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/charlie"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				config := conjurapi.Config{
					Account: "conjur",
				}
				mockClient.On("GetConfig").Return(config)
				mockClient.On("RoleMemberships", "conjur:user:data/test/charlie").Return(
					[]map[string]any{
						{"roleid": "conjur:group:data/test/other-group"},
					},
					nil,
				)
			},
			expectedError:  false,
			shouldRemove:   true,
			warningSummary: "Membership Not Found",
		},
		{
			name: "API error - keeps state",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/dave"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/dave"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				config := conjurapi.Config{
					Account: "conjur",
				}
				mockClient.On("GetConfig").Return(config)
				mockClient.On("RoleMemberships", "conjur:user:data/test/dave").Return(
					nil,
					fmt.Errorf("API connection error"),
				)
			},
			expectedError: true,
			shouldRemove:  false,
		},
		{
			name: "member not found (404) - removes from state",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/gone"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/gone"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				mockClient.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockClient.On("RoleMemberships", "conjur:user:data/test/gone").Return(nil, &response.ConjurError{Code: http.StatusNotFound})
			},
			expectedError:  false,
			shouldRemove:   true,
			warningSummary: "Membership Not Found",
		},
		{
			name: "server error (500) - keeps state",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/erin"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/erin"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				mockClient.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockClient.On("RoleMemberships", "conjur:user:data/test/erin").Return(nil, &response.ConjurError{Code: http.StatusInternalServerError})
			},
			expectedError: true,
			shouldRemove:  false,
		},
		{
			name: "forbidden (403) - keeps state",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/erin"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/erin"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				mockClient.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockClient.On("RoleMemberships", "conjur:user:data/test/erin").Return(nil, &response.ConjurError{Code: http.StatusForbidden})
			},
			expectedError: true,
			shouldRemove:  false,
		},
		{
			name: "empty ID gets populated",
			data: membershipResourceModel{
				ID:         types.StringValue(""),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/frank"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				config := conjurapi.Config{
					Account: "conjur",
				}
				mockClient.On("GetConfig").Return(config)
				mockClient.On("RoleMemberships", "conjur:user:data/test/frank").Return(
					[]map[string]any{
						{"roleid": "conjur:group:data/test/test-users"},
					},
					nil,
				)
			},
			expectedError: false,
			shouldRemove:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := mocks.NewMockClientV2(t)
			tt.setupMock(mockClient)

			r := &membershipResource{
				client: mockClient,
			}

			req := resource.ReadRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getMembershipTestSchema(),
				},
			}
			resp := &resource.ReadResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getMembershipTestSchema(),
				},
			}

			ctx := context.Background()
			req.State.Set(ctx, &tt.data)
			resp.State.Set(ctx, &tt.data)

			r.Read(ctx, req, resp)

			if tt.expectedError {
				assert.True(t, resp.Diagnostics.HasError())
				var result membershipResourceModel
				resp.State.Get(ctx, &result)
				assert.Equal(t, tt.data.ID.ValueString(), result.ID.ValueString())
			} else {
				assert.False(t, resp.Diagnostics.HasError())
				assertWarningSummary(t, resp.Diagnostics, tt.warningSummary)

				if tt.shouldRemove {
					// State should be removed
					var result membershipResourceModel
					diag := resp.State.Get(ctx, &result)
					assert.True(t, diag.HasError() || result.ID.IsNull())
				} else {
					// State should still exist
					var result membershipResourceModel
					resp.State.Get(ctx, &result)
					assert.False(t, result.ID.IsNull())
					assert.NotEmpty(t, result.ID.ValueString())
				}
			}
			mockClient.AssertExpectations(t)
		})
	}
}

func TestMembershipResource_Delete(t *testing.T) {
	tests := []struct {
		name          string
		data          membershipResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful deletion",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/bob"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/bob"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				expectedMember := conjurapi.GroupMember{
					ID:   "data/test/bob",
					Kind: "user",
				}
				mockClient.On("RemoveGroupMember", "data/test/test-users", expectedMember).
					Return([]byte{}, nil)
			},
			expectedError: false,
		},
		{
			name: "successful deletion with host member",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-hosts:host:data/test/server1"),
				GroupID:    types.StringValue("data/test/test-hosts"),
				MemberKind: types.StringValue("host"),
				MemberID:   types.StringValue("data/test/server1"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				expectedMember := conjurapi.GroupMember{
					ID:   "data/test/server1",
					Kind: "host",
				}
				mockClient.On("RemoveGroupMember", "data/test/test-hosts", expectedMember).
					Return([]byte{}, nil)
			},
			expectedError: false,
		},
		{
			name: "successful deletion with group member",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/parent-group:group:data/test/child-group"),
				GroupID:    types.StringValue("data/test/parent-group"),
				MemberKind: types.StringValue("group"),
				MemberID:   types.StringValue("data/test/child-group"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				expectedMember := conjurapi.GroupMember{
					ID:   "data/test/child-group",
					Kind: "group",
				}
				mockClient.On("RemoveGroupMember", "data/test/parent-group", expectedMember).
					Return([]byte{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error on delete",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/alice"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/alice"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				mockClient.On("RemoveGroupMember", "data/test/test-users", mock.MatchedBy(func(m conjurapi.GroupMember) bool {
					return m.ID == "data/test/alice" && m.Kind == "user"
				})).Return(nil, fmt.Errorf("API connection error"))
			},
			expectedError: true,
			errorContains: "Unable to remove group member",
		},
		{
			name: "member not found error",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/charlie"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/charlie"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				mockClient.On("RemoveGroupMember", "data/test/test-users", mock.MatchedBy(func(m conjurapi.GroupMember) bool {
					return m.ID == "data/test/charlie" && m.Kind == "user"
				})).Return(nil, fmt.Errorf("404 Not Found"))
			},
			expectedError: true,
			errorContains: "Unable to remove group member",
		},
		{
			name: "unauthorized error",
			data: membershipResourceModel{
				ID:         types.StringValue("data/test/test-users:user:data/test/dave"),
				GroupID:    types.StringValue("data/test/test-users"),
				MemberKind: types.StringValue("user"),
				MemberID:   types.StringValue("data/test/dave"),
			},
			setupMock: func(mockClient *mocks.MockClientV2) {
				mockClient.On("RemoveGroupMember", "data/test/test-users", mock.MatchedBy(func(m conjurapi.GroupMember) bool {
					return m.ID == "data/test/dave" && m.Kind == "user"
				})).Return(nil, fmt.Errorf("401 Unauthorized"))
			},
			expectedError: true,
			errorContains: "Unable to remove group member",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := mocks.NewMockClientV2(t)
			tt.setupMock(mockClient)

			r := &membershipResource{
				client: mockClient,
			}

			req := resource.DeleteRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getMembershipTestSchema(),
				},
			}
			resp := &resource.DeleteResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getMembershipTestSchema(),
				},
			}

			ctx := context.Background()
			req.State.Set(ctx, &tt.data)

			r.Delete(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			mockClient.AssertExpectations(t)
		})
	}
}

func getMembershipTestSchema() schema.Schema {
	r := &membershipResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	return schemaResp.Schema
}
