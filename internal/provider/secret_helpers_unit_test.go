package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecretAttributes(t *testing.T) {
	id, ok := secretIDAttribute("dynamic secret").(schema.StringAttribute)
	require.True(t, ok)
	assert.True(t, id.Computed)
	assert.Len(t, id.PlanModifiers, 1)
	assert.Equal(t, "Provider-computed dynamic secret identifier, in the form `<safe_name>/<name>`.", id.MarkdownDescription)

	for name, attribute := range map[string]schema.Attribute{"name": secretNameAttribute(), "safe_name": secretSafeNameAttribute()} {
		t.Run(name, func(t *testing.T) {
			s, ok := attribute.(schema.StringAttribute)
			require.True(t, ok)
			assert.True(t, s.Required)
			assert.Len(t, s.PlanModifiers, 1)
			assert.Contains(t, s.MarkdownDescription, "Changing it causes the existing secret to be deleted, and a new one to be created.")
		})
	}

	annotations, ok := secretAnnotationsAttribute().(schema.MapAttribute)
	require.True(t, ok)
	assert.True(t, annotations.Optional)
	assert.True(t, annotations.Computed)
	assert.NotNil(t, annotations.Default)

	createdAt, ok := secretCreatedAtAttribute().(schema.StringAttribute)
	require.True(t, ok)
	assert.True(t, createdAt.Computed)
	assert.Len(t, createdAt.PlanModifiers, 1)
}

func TestSecretAnnotationsFromResponse(t *testing.T) {
	tests := []struct {
		name     string
		resp     map[string]string
		expected types.Map
	}{
		{name: "annotations from the response", resp: map[string]string{"env": "prod"}, expected: testAnnotations("env", "prod")},
		{name: "no annotations become an empty map, not null", resp: nil, expected: testAnnotations()},
		{name: "empty annotations become an empty map", resp: map[string]string{}, expected: testAnnotations()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := secretAnnotationsFromResponse(context.Background(), tt.resp)
			require.NoError(t, err)
			assert.True(t, tt.expected.Equal(got), "expected %s, got %s", tt.expected, got)
			assert.False(t, got.IsNull())
			assert.False(t, got.IsUnknown())
		})
	}
}

func TestAddSecretCreateError(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		summary        string
		detailContains []string
	}{
		{name: "response decode error", err: &json.SyntaxError{}, summary: "Client Error", detailContains: []string{`The create request for dynamic secret "my-safe/my-secret" succeeded`, "terraform import <resource address> \"my-safe/my-secret\""}},
		{name: "conflict", err: &response.ConjurError{Code: http.StatusConflict, Message: "exists"}, summary: "Secret Already Exists", detailContains: []string{`A dynamic secret "my-safe/my-secret" already exists in Secrets Manager.`, "terraform import <resource address> \"my-safe/my-secret\""}},
		{name: "other error", err: &response.ConjurError{Code: http.StatusInternalServerError, Message: "boom\x1b[31m"}, summary: "Client Error", detailContains: []string{"Unable to create dynamic secret, got error: status 500: "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var diags diag.Diagnostics
			AddSecretCreateError(&diags, "dynamic secret", "my-safe/my-secret", tt.err)
			require.Len(t, diags, 1)
			assert.True(t, diags.HasError())
			assert.Equal(t, tt.summary, diags[0].Summary())
			for _, s := range tt.detailContains {
				assert.Contains(t, diags[0].Detail(), s)
			}
			assert.False(t, hasControlChars(diags[0].Detail()))
		})
	}
}

func TestAddSecretUpdateError(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		summary        string
		detailContains string
	}{
		{name: "response decode error", err: &json.UnmarshalTypeError{Value: "string", Type: reflect.TypeOf(0), Field: "version"}, summary: "Client Error", detailContains: `The update request for dynamic secret "my-safe/my-secret" succeeded`},
		{name: "not found", err: &response.ConjurError{Code: http.StatusNotFound, Message: "gone"}, summary: "Secret Not Found", detailContains: `The dynamic secret "my-safe/my-secret" no longer exists in Secrets Manager, so it cannot be updated.`},
		{name: "other error", err: &response.ConjurError{Code: http.StatusInternalServerError, Message: "boom\x1b[31m"}, summary: "Client Error", detailContains: "Unable to update dynamic secret, got error: status 500: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var diags diag.Diagnostics
			AddSecretUpdateError(&diags, "dynamic secret", "my-safe/my-secret", tt.err)
			require.Len(t, diags, 1)
			assert.True(t, diags.HasError())
			assert.Equal(t, tt.summary, diags[0].Summary())
			assert.Contains(t, diags[0].Detail(), tt.detailContains)
			assert.False(t, hasControlChars(diags[0].Detail()))
		})
	}
}

func TestHandleSecretReadError(t *testing.T) {
	tests := []struct {
		name         string
		err          error
		expectError  bool
		expectRemove bool
		contains     string
	}{
		{name: "not found removes the resource", err: &response.ConjurError{Code: http.StatusNotFound, Message: "gone"}, expectRemove: true, contains: "was not found in Conjur and will be removed from the state"},
		{name: "other error", err: &response.ConjurError{Code: http.StatusInternalServerError, Message: "boom"}, expectError: true, contains: "Unable to read dynamic secret, got error: status 500: boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := managedSecretTestModel()
			resp := &resource.ReadResponse{State: newStateWithSchema(getManagedSecretTestSchema())}
			require.False(t, resp.State.Set(context.Background(), &data).HasError())
			handleSecretReadError(context.Background(), resp, "dynamic secret", "my-safe/my-secret", tt.err)
			assert.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, tt.expectError, resp.Diagnostics.HasError())
			if tt.expectError {
				assertDiagContains(t, resp.Diagnostics, tt.contains)
			} else {
				assertWarningContains(t, resp.Diagnostics, tt.contains)
			}
			assert.Equal(t, tt.expectRemove, resp.State.Raw.IsNull())
		})
	}
}
