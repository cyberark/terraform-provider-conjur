package provider

import (
	"context"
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
	"github.com/stretchr/testify/require"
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
		stateNull     bool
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
			name: "a host without descriptors is created with no descriptor calls",
			data: HostResourceModel{
				Name:             types.StringValue("bare-host"),
				Branch:           types.StringValue("data"),
				AuthnDescriptors: types.ListNull(hostDescriptors(nil).ElementType(context.Background())),
			},
			setupMock: func(mockV2 *mocks.MockClientV2) {
				mockV2.On("CreateWorkload", mock.Anything).Return([]byte{}, nil).Once()
			},
			stateNull: true,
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
			if tt.stateNull {
				var result HostResourceModel
				resp.State.Get(ctx, &result)
				assert.True(t, result.AuthnDescriptors.IsNull(), "an omitted list stays null")
			}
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
		wantWarning   string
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
			name:  "all descriptors removed with an empty list",
			prior: desc(apiKey, jwt("jwt-service", "a")),
			plan:  desc(),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("DeleteAuthnDescriptor", "data/test-host", conjurapi.AuthnDescriptor{Type: "api_key"}).Return(nil).Once()
				m.On("DeleteAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "a")).Return(nil).Once()
			},
			stateLen: 0,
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
			name:  "delete of an already absent descriptor is a warning and the rest still runs",
			prior: desc(apiKey, jwt("jwt-service", "a")),
			plan:  desc(apiKey, jwt("other", "b")),
			setupMock: func(m *mocks.MockClientV2) {
				m.On("DeleteAuthnDescriptor", "data/test-host", jwtAPI("jwt-service", "a")).Return(&response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}).Once()
				m.On("AddAuthnDescriptor", "data/test-host", jwtAPI("other", "b")).Return(&conjurapi.AuthnDescriptor{}, nil).Once()
			},
			stateLen:    2,
			wantWarning: "jwt/jwt-service",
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
			if tt.wantWarning != "" {
				assertWarningContains(t, resp.Diagnostics, tt.wantWarning)
			}
			var result HostResourceModel
			resp.State.Get(ctx, &result)
			assert.Len(t, result.AuthnDescriptors.Elements(), tt.stateLen)
			mockV2.AssertExpectations(t)
		})
	}
}

type hostAnnotationDelete struct {
	key string
	err error
}

// TestHostResource_UpdateAnnotations covers annotation updates: removed keys are
// deleted individually (sorted, all before the PATCH), and one merging PATCH
// carries the planned annotations when a key was added or changed. On failure state
// is the prior state minus the keys already removed. Only the calls listed in
// deletes/patch are registered on the strict mock, so any other call fails the test.
func TestHostResource_UpdateAnnotations(t *testing.T) {
	notFound := &response.ConjurError{Code: http.StatusNotFound, Message: "404 Not Found"}
	apiKey := hostDescriptors([]HostAuthnDescriptor{{Type: types.StringValue("api_key")}})
	tests := []struct {
		name            string
		state, plan     map[string]string
		deletes         []hostAnnotationDelete
		patch           map[string]string
		patchErr        error
		wantAnnotations map[string]string
		wantError       string
		wantWarning     string
	}{
		{name: "annotation value changed", state: map[string]string{"team": "a"}, plan: map[string]string{"team": "b"}, patch: map[string]string{"team": "b"}, wantAnnotations: map[string]string{"team": "b"}},
		{name: "annotation key added", state: map[string]string{"a": "1"}, plan: map[string]string{"a": "1", "b": "2"}, patch: map[string]string{"a": "1", "b": "2"}, wantAnnotations: map[string]string{"a": "1", "b": "2"}},
		{name: "one annotation key removed, rest unchanged", state: map[string]string{"a": "1", "b": "2"}, plan: map[string]string{"a": "1"}, deletes: []hostAnnotationDelete{{key: "b"}}, wantAnnotations: map[string]string{"a": "1"}},
		{name: "all annotation keys removed, null plan", state: map[string]string{"a": "1", "b": "2"}, plan: nil, deletes: []hostAnnotationDelete{{key: "a"}, {key: "b"}}, wantAnnotations: nil},
		{name: "all annotation keys removed, {} plan", state: map[string]string{"a": "1", "b": "2"}, plan: map[string]string{}, deletes: []hostAnnotationDelete{{key: "a"}, {key: "b"}}, wantAnnotations: map[string]string{}},
		{name: "add, change and remove - deletes before PATCH", state: map[string]string{"a": "1", "b": "2", "c": "3", "e": "5"}, plan: map[string]string{"a": "1", "b": "20", "d": "4"}, deletes: []hostAnnotationDelete{{key: "c"}, {key: "e"}}, patch: map[string]string{"a": "1", "b": "20", "d": "4"}, wantAnnotations: map[string]string{"a": "1", "b": "20", "d": "4"}},
		{name: "null to {} makes no calls", state: nil, plan: map[string]string{}, wantAnnotations: map[string]string{}},
		{name: "single 404 is success with warning, PATCH still runs", state: map[string]string{"a": "1", "b": "2"}, plan: map[string]string{"a": "10"}, deletes: []hostAnnotationDelete{{key: "b", err: notFound}}, patch: map[string]string{"a": "10"}, wantAnnotations: map[string]string{"a": "10"}, wantWarning: `"b". They may`},
		{name: "second of three deletes fails", state: map[string]string{"a": "1", "b": "2", "c": "3", "d": "4"}, plan: map[string]string{"d": "4"}, deletes: []hostAnnotationDelete{{key: "a"}, {key: "b", err: fmt.Errorf("permission denied")}}, wantAnnotations: map[string]string{"b": "2", "c": "3", "d": "4"}, wantError: `Unable to remove annotation "b" from host "data/test-host"`},
		{name: "PATCH fails after deletes", state: map[string]string{"a": "1", "b": "2", "c": "3"}, plan: map[string]string{"a": "10", "d": "4"}, deletes: []hostAnnotationDelete{{key: "b"}, {key: "c"}}, patch: map[string]string{"a": "10", "d": "4"}, patchErr: fmt.Errorf("permission denied"), wantAnnotations: map[string]string{"a": "1"}, wantError: `Unable to update host "data/test-host"`},
		{name: "typed 403 on PATCH includes status code", state: map[string]string{"a": "1"}, plan: map[string]string{"a": "2"}, patch: map[string]string{"a": "2"}, patchErr: &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}, wantAnnotations: map[string]string{"a": "1"}, wantError: `Unable to update host "data/test-host": status 403: Forbidden`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls, wantCalls []string
			mockV2 := mocks.NewMockClientV2(t)
			for _, d := range tt.deletes {
				wantCalls = append(wantCalls, "delete "+d.key)
				mockV2.On("DeleteAnnotation", conjurapi.AnnotationKindWorkload, "data/test-host", d.key).Run(func(args mock.Arguments) { calls = append(calls, "delete "+args.String(2)) }).Return(d.err).Once()
			}
			if tt.patch != nil {
				wantCalls = append(wantCalls, "patch")
				mockV2.On("UpdateWorkload", "data/test-host", conjurapi.WorkloadFields{Annotations: tt.patch}).Run(func(mock.Arguments) { calls = append(calls, "patch") }).Return(&conjurapi.Workload{}, tt.patchErr).Once()
			}
			r := &HostResource{client: mockV2}

			ctx := context.Background()
			prior := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: apiKey, Annotations: annMap(tt.state)}
			planned := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: apiKey, Annotations: annMap(tt.plan)}
			normalizeHostModel(&prior)
			normalizeHostModel(&planned)
			req := resource.UpdateRequest{Plan: newPlanWithSchema(getHostTestSchema()), State: newStateWithSchema(getHostTestSchema())}
			require.False(t, req.Plan.Set(ctx, &planned).HasError())
			require.False(t, req.State.Set(ctx, &prior).HasError())
			resp := &resource.UpdateResponse{State: req.State}

			r.Update(ctx, req, resp)

			assertDiagOutcome(t, resp.Diagnostics, tt.wantError != "", tt.wantError)
			if tt.wantWarning == "" {
				assert.Empty(t, resp.Diagnostics.Warnings())
			} else if assert.Len(t, resp.Diagnostics.Warnings(), 1) {
				assertWarningContains(t, resp.Diagnostics, tt.wantWarning)
			}
			assert.Equal(t, wantCalls, calls)

			var result HostResourceModel
			require.False(t, resp.State.Get(ctx, &result).HasError())
			assert.Equal(t, tt.wantAnnotations, annToGo(result.Annotations))
			mockV2.AssertExpectations(t)
		})
	}

	t.Run("annotations are updated before descriptors, and a failed PATCH skips descriptors", func(t *testing.T) {
		jwt := HostAuthnDescriptor{Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service")}
		mockV2 := mocks.NewMockClientV2(t)
		del := mockV2.On("DeleteAnnotation", conjurapi.AnnotationKindWorkload, "data/test-host", "b").Return(nil).Once()
		patch := mockV2.On("UpdateWorkload", "data/test-host", conjurapi.WorkloadFields{Annotations: map[string]string{"a": "2"}}).Return(&conjurapi.Workload{}, nil).Once().NotBefore(del)
		mockV2.On("AddAuthnDescriptor", "data/test-host", conjurapi.AuthnDescriptor{Type: "jwt", ServiceID: "jwt-service"}).Return(&conjurapi.AuthnDescriptor{}, nil).Once().NotBefore(patch)
		r := &HostResource{client: mockV2}

		ctx := context.Background()
		prior := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: apiKey, Annotations: annMap(map[string]string{"a": "1", "b": "2"})}
		planned := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{{Type: types.StringValue("api_key")}, jwt}), Annotations: annMap(map[string]string{"a": "2"})}
		normalizeHostModel(&prior)
		normalizeHostModel(&planned)
		req := resource.UpdateRequest{Plan: newPlanWithSchema(getHostTestSchema()), State: newStateWithSchema(getHostTestSchema())}
		require.False(t, req.Plan.Set(ctx, &planned).HasError())
		require.False(t, req.State.Set(ctx, &prior).HasError())
		resp := &resource.UpdateResponse{State: req.State}

		r.Update(ctx, req, resp)

		assertDiagOutcome(t, resp.Diagnostics, false, "")
		var result HostResourceModel
		require.False(t, resp.State.Get(ctx, &result).HasError())
		assert.Equal(t, map[string]string{"a": "2"}, annToGo(result.Annotations))
		assert.Len(t, result.AuthnDescriptors.Elements(), 2)
	})

	t.Run("a failed annotation PATCH leaves descriptors untouched in state", func(t *testing.T) {
		mockV2 := mocks.NewMockClientV2(t)
		mockV2.On("UpdateWorkload", "data/test-host", conjurapi.WorkloadFields{Annotations: map[string]string{"a": "2"}}).Return(nil, fmt.Errorf("permission denied")).Once()
		r := &HostResource{client: mockV2}

		ctx := context.Background()
		prior := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: apiKey, Annotations: annMap(map[string]string{"a": "1"})}
		planned := HostResourceModel{Name: types.StringValue("test-host"), Branch: types.StringValue("data"), AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{{Type: types.StringValue("api_key")}, {Type: types.StringValue("jwt"), ServiceID: types.StringValue("jwt-service")}}), Annotations: annMap(map[string]string{"a": "2"})}
		normalizeHostModel(&prior)
		normalizeHostModel(&planned)
		req := resource.UpdateRequest{Plan: newPlanWithSchema(getHostTestSchema()), State: newStateWithSchema(getHostTestSchema())}
		require.False(t, req.Plan.Set(ctx, &planned).HasError())
		require.False(t, req.State.Set(ctx, &prior).HasError())
		resp := &resource.UpdateResponse{State: req.State}

		r.Update(ctx, req, resp)

		assertDiagOutcome(t, resp.Diagnostics, true, "Unable to update host")
		var result HostResourceModel
		require.False(t, resp.State.Get(ctx, &result).HasError())
		assert.Equal(t, map[string]string{"a": "1"}, annToGo(result.Annotations))
		assert.Len(t, result.AuthnDescriptors.Elements(), 1)
	})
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
			name: "empty authn_descriptors is valid",
			data: HostResourceModel{
				Name:             types.StringValue("test-host"),
				Branch:           types.StringValue("data"),
				RestrictedTo:     types.ListNull(types.StringType),
				AuthnDescriptors: hostDescriptors([]HostAuthnDescriptor{}),
			},
			expectedError: false,
		},
		{
			name: "omitted authn_descriptors is valid",
			data: HostResourceModel{
				Name:             types.StringValue("test-host"),
				Branch:           types.StringValue("data"),
				RestrictedTo:     types.ListNull(types.StringType),
				AuthnDescriptors: types.ListNull(hostDescriptors(nil).ElementType(context.Background())),
			},
			expectedError: false,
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
