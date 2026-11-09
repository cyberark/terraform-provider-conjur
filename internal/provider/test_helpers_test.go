package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"unicode"

	"github.com/cyberark/conjur-api-go/conjurapi"
	apimocks "github.com/cyberark/terraform-provider-conjur/internal/conjur/api/mocks"
	swaclient "github.com/cyberark/terraform-provider-conjur/internal/swa/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	frameworkprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	frameworkschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// normalizeMap returns m unchanged if it carries a concrete element type
// (built via types.MapNull/MapValue/MapUnknown/...), otherwise an explicit
// null map of elemType. Table-driven test literals often leave types.Map
// fields at their Go zero value, which has no element type; the
// framework's reflection layer (used by tfsdk.Plan.Set/State.Set to build a
// synthetic request) rejects that zero value because it can't match it
// against the schema's declared element type. A hand-built literal is the
// only place this can happen: real plan/config data from Terraform is
// always a well-formed Null, Unknown, or Value.
func normalizeMap(m types.Map, elemType attr.Type) types.Map {
	if m.ElementType(context.Background()) == nil {
		return types.MapNull(elemType)
	}
	return m
}

// normalizeList is the types.List counterpart to normalizeMap.
func normalizeList(l types.List, elemType attr.Type) types.List {
	if l.ElementType(context.Background()) == nil {
		return types.ListNull(elemType)
	}
	return l
}

// contains reports whether substr is within str.
// Shared across unit test files in this package to avoid duplication.
func contains(str, substr string) bool {
	return strings.Contains(str, substr)
}

func makeHTTPResponse(statusCode int) *http.Response {
	return &http.Response{StatusCode: statusCode}
}

func assertDiagContains(t *testing.T, diags diag.Diagnostics, expectedSubstring string) {
	t.Helper()
	for _, d := range diags.Errors() {
		if contains(d.Summary(), expectedSubstring) || contains(d.Detail(), expectedSubstring) {
			return
		}
	}
	t.Fatalf("expected diagnostics to contain %q", expectedSubstring)
}

// assertDiagOutcome asserts the expectedError/errorContains expectation shared by the
// table-driven tests in this package: either no error diagnostics at all, or at least one
// error whose summary or detail contains errorContains (skipped when errorContains is empty).
func assertDiagOutcome(t *testing.T, diags diag.Diagnostics, expectError bool, errorContains string) {
	t.Helper()
	if !expectError {
		assert.False(t, diags.HasError(), "expected no error diagnostics, got: %v", diags.Errors())
		return
	}
	if !assert.True(t, diags.HasError(), "expected an error diagnostic, got none") {
		return
	}
	if errorContains != "" {
		assertDiagContains(t, diags, errorContains)
	}
}

func assertWarningContains(t *testing.T, diags diag.Diagnostics, expectedSubstring string) {
	t.Helper()
	for _, d := range diags.Warnings() {
		if contains(d.Summary(), expectedSubstring) || contains(d.Detail(), expectedSubstring) {
			return
		}
	}
	t.Fatalf("expected warning diagnostics to contain %q", expectedSubstring)
}

// assertWarningSummary asserts that diags holds exactly one warning with the given summary, or no warnings at all when summary is empty.
func assertWarningSummary(t *testing.T, diags diag.Diagnostics, summary string) {
	t.Helper()
	if summary == "" {
		assert.Empty(t, diags.Warnings(), "expected no warning diagnostics")
		return
	}
	if assert.Len(t, diags.Warnings(), 1, "expected exactly one warning diagnostic") {
		assert.Equal(t, summary, diags.Warnings()[0].Summary())
	}
}

// newPlanWithSchema creates a tfsdk.Plan initialized with the given schema.
func newPlanWithSchema(s schema.Schema) tfsdk.Plan {
	return tfsdk.Plan{
		Raw:    tftypes.NewValue(tftypes.Object{}, nil),
		Schema: s,
	}
}

// newStateWithSchema creates a tfsdk.State initialized with the given schema.
func newStateWithSchema(s schema.Schema) tfsdk.State {
	return tfsdk.State{
		Raw:    tftypes.NewValue(tftypes.Object{}, nil),
		Schema: s,
	}
}

// testAnnotations builds an annotations map from key/value pairs; testAnnotations() is the empty known map.
func testAnnotations(kv ...string) types.Map {
	elems := map[string]attr.Value{}
	for i := 0; i+1 < len(kv); i += 2 {
		elems[kv[i]] = types.StringValue(kv[i+1])
	}
	return types.MapValueMust(types.StringType, elems)
}

// hasControlChars reports whether text contains control or bidi control characters.
func hasControlChars(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) })
}

// runResourceRead runs r.Read with data as the state, and returns the response, whose state starts as a copy of it.
func runResourceRead(r resource.Resource, s schema.Schema, data any) *resource.ReadResponse {
	req := resource.ReadRequest{State: newStateWithSchema(s)}
	req.State.Set(context.Background(), data)
	resp := &resource.ReadResponse{State: tfsdk.State{Raw: req.State.Raw.Copy(), Schema: s}}
	r.Read(context.Background(), req, resp)
	return resp
}

// runResourceDelete runs r.Delete with data as the state, and returns the response, whose state starts as a copy of it.
func runResourceDelete(r resource.Resource, s schema.Schema, data any) *resource.DeleteResponse {
	req := resource.DeleteRequest{State: newStateWithSchema(s)}
	req.State.Set(context.Background(), data)
	resp := &resource.DeleteResponse{State: tfsdk.State{Raw: req.State.Raw.Copy(), Schema: s}}
	r.Delete(context.Background(), req, resp)
	return resp
}

// swaTestProvider implements provider.Provider with a mock SWA client injected,
// bypassing real Conjur authentication for lifecycle tests.
type swaTestProvider struct {
	t interface {
		mock.TestingT
		Cleanup(func())
	}
	mockClient swaclient.ClientWithResponsesInterface
}

var _ frameworkprovider.Provider = &swaTestProvider{}

func (p *swaTestProvider) Metadata(_ context.Context, _ frameworkprovider.MetadataRequest, resp *frameworkprovider.MetadataResponse) {
	resp.TypeName = "conjur"
	resp.Version = "test"
}

func (p *swaTestProvider) Schema(_ context.Context, _ frameworkprovider.SchemaRequest, resp *frameworkprovider.SchemaResponse) {
	resp.Schema = frameworkschema.Schema{}
}

func (p *swaTestProvider) Configure(_ context.Context, _ frameworkprovider.ConfigureRequest, resp *frameworkprovider.ConfigureResponse) {
	mockConjur := apimocks.NewMockClientV2(p.t)
	mockConjur.On("GetConfig").Return(conjurapi.Config{
		ApplianceURL: "https://myorg-secretsmanager.cyberark.cloud",
		Environment:  conjurapi.EnvironmentSaaS,
	})
	clients := &providerClients{conjurClient: mockConjur, swaClient: p.mockClient}
	resp.ResourceData = clients
}

func (p *swaTestProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewTrustDomainResource,
		NewServerGroupResource,
		NewServerResource,
		NewNodeGroupResource,
	}
}

func (p *swaTestProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return nil
}

// swaTestProviderFactories returns a provider factory that injects mockClient
// into all SWA resources, bypassing real Conjur authentication.
func swaTestProviderFactories(t interface {
	mock.TestingT
	Cleanup(func())
}, mockClient swaclient.ClientWithResponsesInterface) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"conjur": providerserver.NewProtocol6WithError(&swaTestProvider{t: t, mockClient: mockClient}),
	}
}

// The helpers below build the types.List / types.Object values that replaced
// native Go slices and pointers in the resource models, normalizing zero-value
// Map/List/Object fields in hand-built literals first (see normalizeMap).

func hostDescriptors(ds []HostAuthnDescriptor) types.List {
	for i := range ds {
		ds[i].Data = normalizeMap(ds[i].Data, types.StringType)
	}
	l, _ := types.ListValueFrom(context.Background(), types.ObjectType{AttrTypes: map[string]attr.Type{
		"type":       types.StringType,
		"service_id": types.StringType,
		"data":       types.MapType{ElemType: types.StringType},
	}}, ds)
	return l
}

func hostOwnerObj(o HostOwnerModel) types.Object {
	return ownerToObject(&conjurapi.Owner{Kind: o.Kind.ValueString(), Id: o.ID.ValueString()})
}

func secretPermissions(ps []SecretPermission) types.List {
	for i := range ps {
		ps[i].Privileges = normalizeList(ps[i].Privileges, types.StringType)
	}
	l, _ := types.ListValueFrom(context.Background(), secretPermissionObjectType, ps)
	return l
}

func authIdentityObj(m AuthenticatorIdentityModel) types.Object {
	m.ClaimAliases = normalizeMap(m.ClaimAliases, types.StringType)
	m.EnforcedClaims = normalizeList(m.EnforcedClaims, types.StringType)
	o, _ := types.ObjectValueFrom(context.Background(), authenticatorIdentityAttrTypes, m)
	return o
}

func authDataObj(m AuthenticatorDataModel) types.Object {
	if m.Identity.IsNull() && len(m.Identity.AttributeTypes(context.Background())) == 0 {
		m.Identity = types.ObjectNull(authenticatorIdentityAttrTypes)
	}
	o, d := types.ObjectValueFrom(context.Background(), authenticatorDataAttrTypes, m)
	if d.HasError() {
		panic(d)
	}
	return o
}

// normalizeObject replaces a zero-value types.Object with a typed null.
func normalizeObject(o types.Object, attrTypes map[string]attr.Type) types.Object {
	if o.IsNull() && len(o.AttributeTypes(context.Background())) == 0 {
		return types.ObjectNull(attrTypes)
	}
	return o
}

// normalizeSecretPermissions replaces a zero-value permissions list with a typed null.
func normalizeSecretPermissions(l types.List) types.List {
	if l.ElementType(context.Background()) == nil {
		return types.ListNull(secretPermissionObjectType)
	}
	return l
}
