package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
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

func TestHostResource_Create(t *testing.T) {
	jwtData := types.MapValueMust(types.StringType, map[string]attr.Value{"sub": types.StringValue("test"), "aud": types.StringValue(`["a", "b"]`)})
	tests := []struct {
		name          string
		data          HostResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
		stateLen      int
	}{
		{
			name: "creates the workload with annotations only, then adds each descriptor in order",
			data: HostResourceModel{
				Name:        types.StringValue("prod-host"),
				Branch:      types.StringValue("data/production"),
				Type:        types.StringValue("jenkins"),
				Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{"env": types.StringValue("prod"), "team": types.StringValue("platform")}),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{Type: types.StringValue("api_key")},
					{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service"), Data: jwtData},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				create := mockV2.On("CreateWorkload", mock.MatchedBy(func(w conjurapi.Workload) bool {
					return w.Name == "prod-host" && w.Branch == "data/production" && w.Type == "jenkins" && len(w.Annotations) == 2
				})).Return([]byte{}, nil).Once()
				first := mockV2.On("AddAuthnDescriptor", "data/production/prod-host", conjurapi.AuthnDescriptor{Type: "api_key"}).Return(&conjurapi.AuthnDescriptor{Type: "api_key", Data: map[string]any{"value": "secret"}}, nil).Once().NotBefore(create)
				mockV2.On("AddAuthnDescriptor", "data/production/prod-host", conjurapi.AuthnDescriptor{Type: "jwt", ServiceID: "jwt-service", Data: map[string]any{"sub": "test", "aud": []string{"a", "b"}}}).Return(&conjurapi.AuthnDescriptor{}, nil).Once().NotBefore(first)
			},
			stateLen: 2,
		},
		{
			name: "API error creating the workload adds no descriptor",
			data: HostResourceModel{
				Name:             types.StringValue("error-host"),
				Branch:           types.StringValue("data"),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{{Type: types.StringValue("api_key")}}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateWorkload", mock.Anything).Return(nil, fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to create host",
		},
		{
			name: "a failed add keeps the host in state with the descriptors already added",
			data: HostResourceModel{
				Name:   types.StringValue("partial-host"),
				Branch: types.StringValue("data"),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{Type: types.StringValue("api_key")},
					{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service")},
					{Type: types.StringValue("jwt"), ServiceID: types.StringValue("other")},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateWorkload", mock.Anything).Return([]byte{}, nil).Once()
				mockV2.On("AddAuthnDescriptor", "data/partial-host", conjurapi.AuthnDescriptor{Type: "api_key"}).Return(&conjurapi.AuthnDescriptor{}, nil).Once()
				mockV2.On("AddAuthnDescriptor", "data/partial-host", conjurapi.AuthnDescriptor{Type: "jwt", ServiceID: "jwt-service"}).Return(nil, fmt.Errorf("bad service")).Once()
			},
			expectedError: true,
			errorContains: "Unable to add authn descriptor to host",
			stateLen:      1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &HostResource{
				client: mockV2,
			}

			req := resource.CreateRequest{
				Plan: tfsdk.Plan{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getHostTestSchema(),
				},
			}
			resp := &resource.CreateResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getHostTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeHostModel(&tt.data)
			req.Plan.Set(ctx, &tt.data)

			r.Create(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			if tt.stateLen > 0 {
				var result HostResourceModel
				resp.State.Get(ctx, &result)
				assert.Equal(t, tt.data.Name.ValueString(), result.Name.ValueString())
				assert.Equal(t, tt.data.Branch.ValueString(), result.Branch.ValueString())
				assert.Len(t, result.AuthnDescriptors.Elements(), tt.stateLen)
			}

			mockV2.AssertExpectations(t)
		})
	}
}

func TestHostResource_Update(t *testing.T) {
	desc := func(ds ...HostAuthnDescriptor) types.List { return hostDescriptors(ds) }
	apiKey := HostAuthnDescriptor{Type: types.StringValue("api_key")}
	jwt := func(svc, sub string) HostAuthnDescriptor {
		return HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringValue(svc), Data: types.MapValueMust(types.StringType, map[string]attr.Value{"sub": types.StringValue(sub)})}
	}
	jwtAPI := func(svc, sub string) conjurapi.AuthnDescriptor {
		return conjurapi.AuthnDescriptor{Type: "jwt", ServiceID: svc, Data: map[string]any{"sub": sub}}
	}
	tests := []struct {
		name          string
		prior, plan   types.List
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
		stateLen      int
	}{
		{
			name:  "descriptor added",
			prior: desc(apiKey),
			plan:  desc(apiKey, jwt("jwt-service", "a")),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("AddAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "a")).Return(&conjurapi.AuthnDescriptor{}, nil).Once()
			},
			stateLen: 2,
		},
		{
			name:  "descriptor removed",
			prior: desc(apiKey, jwt("jwt-service", "a")),
			plan:  desc(apiKey),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("DeleteAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "a")).Return(nil).Once()
			},
			stateLen: 1,
		},
		{
			name:  "descriptor data changed is replaced",
			prior: desc(jwt("jwt-service", "a")),
			plan:  desc(jwt("jwt-service", "b")),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "b")).Return(&conjurapi.AuthnDescriptor{}, nil).Once()
			},
			stateLen: 1,
		},
		{
			name:      "unchanged descriptors make no calls",
			prior:     desc(apiKey, jwt("jwt-service", "a")),
			plan:      desc(apiKey, jwt("jwt-service", "a")),
			setupMock: func(m *mocks.MockClientV2) {},
			stateLen:  2,
		},
		{
			name:  "changing the service ID deletes the old descriptor and adds the new one",
			prior: desc(jwt("old", "a")),
			plan:  desc(jwt("new", "a")),
			setupMock: func(m *mocks.MockClientV2) {
				del := m.On("DeleteAuthnDescriptor", "data/test-host", jwtAPI("old", "a")).Return(nil).Once()
				m.On("AddAuthnDescriptor", "data/test-host", jwtAPI("new", "a")).Return(&conjurapi.AuthnDescriptor{}, nil).Once().NotBefore(del)
			},
			stateLen: 1,
		},
		{
			name:  "failed delete leaves state as it was",
			prior: desc(apiKey, jwt("jwt-service", "a")),
			plan:  desc(apiKey),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("DeleteAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "a")).Return(fmt.Errorf("permission denied")).Once()
			},
			expectedError: true,
			errorContains: "Unable to delete authn descriptor from host",
			stateLen:      2,
		},
		{
			name:  "failed add after a delete keeps only what was applied",
			prior: desc(apiKey, jwt("old", "a")),
			plan:  desc(apiKey, jwt("new", "a")),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("DeleteAuthnDescriptor", "data/test-host", jwtAPI("old", "a")).Return(nil).Once()
				m.On("AddAuthnDescriptor", "data/test-host", jwtAPI("new", "a")).Return(nil, fmt.Errorf("bad")).Once()
			},
			expectedError: true,
			errorContains: "Unable to add authn descriptor to host",
			stateLen:      1,
		},
		{
			name:  "failed replace leaves the old data in state",
			prior: desc(jwt("jwt-service", "a")),
			plan:  desc(jwt("jwt-service", "b")),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("ReplaceAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "b")).Return(nil, fmt.Errorf("bad")).Once()
			},
			expectedError: true,
			errorContains: "Unable to replace authn descriptor of host",
			stateLen:      1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)
			r := &HostResource{client: mockV2}
			ctx := context.Background()

			plan := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: tt.plan}
			prior := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: tt.prior}
			normalizeHostModel(&plan)
			normalizeHostModel(&prior)
			req := resource.UpdateRequest{Plan: tfsdk.Plan{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getHostTestSchema()}, State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getHostTestSchema()}}
			req.Plan.Set(ctx, &plan)
			req.State.Set(ctx, &prior)
			resp := &resource.UpdateResponse{State: tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil), Schema: getHostTestSchema()}}
			// The framework starts the response state from the prior state.
			resp.State.Set(ctx, &prior)

			r.Update(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			var result HostResourceModel
			resp.State.Get(ctx, &result)
			assert.Len(t, result.AuthnDescriptors.Elements(), tt.stateLen)
			mockV2.AssertExpectations(t)
		})
	}
}

func TestHostResource_Read(t *testing.T) {
	tests := []struct {
		name          string
		data          HostResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		shouldRemove  bool
		errorContains string
	}{
		{
			name: "host exists",
			data: HostResourceModel{
				Name:         types.StringValue("test-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockV2.On("RoleExists", "conjur:host:data/test-host").Return(true, nil)
			},
			expectedError: false,
			shouldRemove:  false,
		},
		{
			name: "host not found - removes from state",
			data: HostResourceModel{
				Name:         types.StringValue("missing-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockV2.On("RoleExists", "conjur:host:data/missing-host").Return(false, nil)
			},
			expectedError: false,
			shouldRemove:  true,
		},
		{
			name: "API error checking existence",
			data: HostResourceModel{
				Name:         types.StringValue("error-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockV2.On("RoleExists", "conjur:host:data/error-host").
					Return(false, fmt.Errorf("connection error"))
			},
			expectedError: true,
			errorContains: "Unable to check if host",
		},
		{
			name: "nested branch path host exists",
			data: HostResourceModel{
				Name:         types.StringValue("server-01"),
				Branch:       types.StringValue("data/production/servers"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockV2.On("RoleExists", "conjur:host:data/production/servers/server-01").Return(true, nil)
			},
			expectedError: false,
			shouldRemove:  false,
		},
		{
			// Regression test: a SPIFFE-ID-named host's name contains its own
			// "spiffe://" colon. Without an explicit account, RoleExists's ID
			// parser (a naive strings.SplitN(id, ":", 3)) would misread that
			// colon as the account/kind boundary instead of defaulting the
			// account, and the lookup would go to the wrong role entirely.
			name: "host named after a SPIFFE ID",
			data: HostResourceModel{
				Name:         types.StringValue("spiffe://prod.example.com/k8s-nodegroup/ns/myapp/sa/myapp"),
				Branch:       types.StringValue("data/swa/trust-domains/prod.example.com/workloads"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("GetConfig").Return(conjurapi.Config{Account: "conjur"})
				mockV2.On("RoleExists", "conjur:host:data/swa/trust-domains/prod.example.com/workloads/spiffe://prod.example.com/k8s-nodegroup/ns/myapp/sa/myapp").Return(true, nil)
			},
			expectedError: false,
			shouldRemove:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &HostResource{
				client: mockV2,
			}

			req := resource.ReadRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getHostTestSchema(),
				},
			}
			resp := &resource.ReadResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getHostTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeHostModel(&tt.data)
			req.State.Set(ctx, &tt.data)

			r.Read(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
			if !tt.expectedError {
				if tt.shouldRemove {
					// State should be removed when host doesn't exist
					var result HostResourceModel
					diag := resp.State.Get(ctx, &result)
					assert.True(t, diag.HasError() || result.Name.IsNull())
				} else {
					// State should still exist
					var result HostResourceModel
					resp.State.Get(ctx, &result)
					assert.False(t, result.Name.IsNull())
					assert.Equal(t, tt.data.Name.ValueString(), result.Name.ValueString())
					assert.Equal(t, tt.data.Branch.ValueString(), result.Branch.ValueString())
				}
			}

			mockV2.AssertExpectations(t)
		})
	}
}

func TestHostResource_Delete(t *testing.T) {
	tests := []struct {
		name          string
		data          HostResourceModel
		setupMock     func(*mocks.MockClientV2)
		expectedError bool
		errorContains string
	}{
		{
			name: "successful deletion",
			data: HostResourceModel{
				Name:         types.StringValue("test-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteWorkload", "data/test-host").Return([]byte{}, nil)
			},
			expectedError: false,
		},
		{
			name: "API error during deletion",
			data: HostResourceModel{
				Name:         types.StringValue("error-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteWorkload", "data/error-host").
					Return(nil, fmt.Errorf("permission denied"))
			},
			expectedError: true,
			errorContains: "Unable to delete host",
		},
		{
			name: "nested branch deletion",
			data: HostResourceModel{
				Name:         types.StringValue("server-01"),
				Branch:       types.StringValue("data/production/servers"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteWorkload", "data/production/servers/server-01").Return([]byte{}, nil)
			},
			expectedError: false,
		},
		{
			name: "404 not found error",
			data: HostResourceModel{
				Name:         types.StringValue("nonexistent-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("DeleteWorkload", "data/nonexistent-host").
					Return(nil, fmt.Errorf("404 Not Found"))
			},
			expectedError: true,
			errorContains: "Unable to delete host",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			tt.setupMock(mockV2)

			r := &HostResource{
				client: mockV2,
			}

			req := resource.DeleteRequest{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getHostTestSchema(),
				},
			}
			resp := &resource.DeleteResponse{
				State: tfsdk.State{
					Raw:    tftypes.NewValue(tftypes.Object{}, nil),
					Schema: getHostTestSchema(),
				},
			}

			ctx := context.Background()
			normalizeHostModel(&tt.data)
			req.State.Set(ctx, &tt.data)

			r.Delete(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)

			mockV2.AssertExpectations(t)
		})
	}
}

func getHostTestSchema() schema.Schema {
	r := &HostResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	return schemaResp.Schema
}

func TestHostResource_ValidateConfig(t *testing.T) {
	tests := []struct {
		name          string
		data          HostResourceModel
		expectedError bool
		errorContains string
	}{
		{
			name: "valid config with data",
			data: HostResourceModel{
				Name:         types.StringValue("test-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("jwt"),
						Data: types.MapValueMust(types.StringType, map[string]attr.Value{
							"sub": types.StringValue("user1"),
						}),
					},
				}),
			},
			expectedError: false,
		},
		{
			name: "valid config with no data",
			data: HostResourceModel{
				Name:         types.StringValue("test-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("api_key"),
					},
				}),
			},
			expectedError: false,
		},
		{
			name: "empty authn_descriptors is rejected",
			data: HostResourceModel{
				Name:             types.StringValue("test-host"),
				Branch:           types.StringValue("data"),
				RestrictedTo:     types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{}),
			},
			expectedError: true,
			errorContains: "At least one authentication descriptor is required",
		},
		{
			name: "valid config with multi-valued claim",
			data: HostResourceModel{
				Name:         types.StringValue("test-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue("jwt"),
						Data: types.MapValueMust(types.StringType, map[string]attr.Value{
							"aud": types.StringValue(`["aud1", "aud2"]`),
						}),
					},
				}),
			},
			expectedError: false,
		},
		{
			name: "missing descriptor type is rejected",
			data: HostResourceModel{
				Name:         types.StringValue("test-host"),
				Branch:       types.StringValue("data"),
				RestrictedTo: types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{
					{
						Type: types.StringValue(""),
					},
				}),
			},
			expectedError: true,
			errorContains: "is missing a type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &HostResource{}
			s := getHostTestSchema()

			// tfsdk.Config has no Set method (a practitioner's config is
			// read-only from the provider's perspective), so build the Raw
			// tftypes.Value via a Plan — which does support Set — and reuse
			// it for the Config, matching the pattern used by the SWA
			// resource unit tests (see buildServerConfigFromPlan).
			plan := newPlanWithSchema(s)
			ctx := context.Background()
			normalizeHostModel(&tt.data)
			plan.Set(ctx, &tt.data)

			req := resource.ValidateConfigRequest{
				Config: tfsdk.Config{
					Raw:    plan.Raw,
					Schema: s,
				},
			}
			resp := &resource.ValidateConfigResponse{}

			r.ValidateConfig(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.expectedError, tt.errorContains)
		})
	}
}

// normalizeHostModel fixes up types.Map/types.List fields left at their Go
// zero value in hand-built HostResourceModel test literals (see normalizeMap).
func normalizeHostModel(data *HostResourceModel) {
	data.Annotations = normalizeMap(data.Annotations, types.StringType)
	data.RestrictedTo = normalizeList(data.RestrictedTo, types.StringType)
	data.Owner = normalizeObject(data.Owner, ownerToObject(nil).AttributeTypes(context.Background()))
	if data.AuthnDescriptors.ElementType(context.Background()) == nil {
		data.AuthnDescriptors = hostDescriptors(nil)
	}
}
