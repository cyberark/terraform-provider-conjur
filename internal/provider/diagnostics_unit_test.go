package provider

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddCreatedButUnparsedError(t *testing.T) {
	var d diag.Diagnostics
	AddCreatedButUnparsedError(&d, "issuer", "my-issuer", errors.New("unexpected end of JSON input"))

	require.Len(t, d, 1)
	assert.True(t, d.HasError())
	assert.Equal(t, "Client Error", d[0].Summary())
	assert.Contains(t, d[0].Detail(), `The create request for issuer "my-issuer" succeeded`)
	assert.Contains(t, d[0].Detail(), "unexpected end of JSON input")
	assert.Contains(t, d[0].Detail(), "The created issuer is not tracked in the Terraform state")
	assert.Contains(t, d[0].Detail(), "`terraform import <resource address> \"my-issuer\"`")
}

func TestAddUpdatedButUnparsedError(t *testing.T) {
	var d diag.Diagnostics
	AddUpdatedButUnparsedError(&d, "policy branch", "prod/app", errors.New("bad body"))

	require.Len(t, d, 1)
	assert.True(t, d.HasError())
	assert.Equal(t, "Client Error", d[0].Summary())
	assert.Contains(t, d[0].Detail(), `The update request for policy branch "prod/app" succeeded`)
	assert.Contains(t, d[0].Detail(), "bad body")
	assert.Contains(t, d[0].Detail(), "terraform apply -refresh-only")
	assert.Contains(t, d[0].Detail(), "reconcile it with Secrets Manager")
}

func TestAddNotFoundRemovedWarning(t *testing.T) {
	tests := []struct {
		noun, id, summary string
	}{
		{noun: "issuer", id: "my-issuer", summary: "Issuer Not Found"},
		{noun: "policy branch", id: "prod/app", summary: "Policy Branch Not Found"},
		{noun: "trust domain", id: "td", summary: "Trust Domain Not Found"},
	}

	for _, tt := range tests {
		t.Run(tt.noun, func(t *testing.T) {
			var d diag.Diagnostics
			AddNotFoundRemovedWarning(&d, tt.noun, tt.id)

			require.Len(t, d, 1)
			assert.False(t, d.HasError())
			assert.Equal(t, tt.summary, d[0].Summary())
			assert.Contains(t, d[0].Detail(), "The "+tt.noun+` "`+tt.id+`" was not found in Conjur and will be removed from the state`)
		})
	}
}

func TestAddAlreadyDeletedWarning(t *testing.T) {
	tests := []struct {
		noun, id, summary string
	}{
		{noun: "issuer", id: "my-issuer", summary: "Issuer Not Found"},
		{noun: "policy branch", id: "prod/app", summary: "Policy Branch Not Found"},
		{noun: "trust domain", id: "td", summary: "Trust Domain Not Found"},
	}

	for _, tt := range tests {
		t.Run(tt.noun, func(t *testing.T) {
			var d diag.Diagnostics
			AddAlreadyDeletedWarning(&d, tt.noun, tt.id)

			require.Len(t, d, 1)
			assert.False(t, d.HasError())
			assert.Equal(t, tt.summary, d[0].Summary())
			assert.Contains(t, d[0].Detail(), "was not found in Conjur anymore")
			assert.Contains(t, d[0].Detail(), `"`+tt.id+`"`)
		})
	}
}

func TestNotFoundSummary(t *testing.T) {
	tests := []struct {
		noun     string
		expected string
	}{
		{noun: "issuer", expected: "Issuer Not Found"},
		{noun: "policy branch", expected: "Policy Branch Not Found"},
		{noun: "trust domain", expected: "Trust Domain Not Found"},
		{noun: "пolicy", expected: "Пolicy Not Found"},
		{noun: "", expected: "Not Found"},
	}

	for _, tt := range tests {
		t.Run(tt.noun, func(t *testing.T) {
			assert.Equal(t, tt.expected, notFoundSummary(tt.noun))
		})
	}
}

func TestUnparsedErrorsSanitizeServerText(t *testing.T) {
	helpers := map[string]func(d *diag.Diagnostics, noun, id string, err error){
		"created": AddCreatedButUnparsedError,
		"updated": AddUpdatedButUnparsedError,
	}

	for name, helper := range helpers {
		t.Run(name, func(t *testing.T) {
			var d diag.Diagnostics
			helper(&d, "issuer", "my-issuer", errors.New("\x1b[31m\r\n\u202e"+strings.Repeat("a", 1024)))

			require.Len(t, d, 1)
			detail := d[0].Detail()
			assert.NotContains(t, detail, "\x1b")
			assert.NotContains(t, detail, "\r")
			assert.NotContains(t, detail, "\u202e")
			assert.Contains(t, detail, "... (truncated)")
		})
	}
}

func TestAddClientError(t *testing.T) {
	apiErr := &response.ConjurError{Code: http.StatusForbidden, Message: "Forbidden"}

	t.Run("includes the identifier and status code", func(t *testing.T) {
		var d diag.Diagnostics
		AddClientError(&d, "read", "group", "data/g", apiErr)

		require.Len(t, d, 1)
		assert.Equal(t, "Client Error", d[0].Summary())
		assert.Equal(t, `Unable to read group "data/g": status 403: Forbidden`, d[0].Detail())
	})

	t.Run("omits the identifier when empty", func(t *testing.T) {
		var d diag.Diagnostics
		AddClientError(&d, "delete", "host", "", errors.New("boom"))

		require.Len(t, d, 1)
		assert.Equal(t, "Unable to delete host: boom", d[0].Detail())
	})
}

func TestAddCreateAndUpdateError(t *testing.T) {
	var decodeErr error
	decodeErr = json.Unmarshal([]byte("<html>"), &struct{}{})
	require.True(t, isResponseDecodeErr(decodeErr))
	plain := errors.New("boom")

	t.Run("create decode error gets the reconcile hint", func(t *testing.T) {
		var d diag.Diagnostics
		AddCreateError(&d, "issuer", "i", decodeErr)
		require.Len(t, d, 1)
		assert.Contains(t, d[0].Detail(), `The create request for issuer "i" succeeded`)
	})
	t.Run("create other error is a plain client error", func(t *testing.T) {
		var d diag.Diagnostics
		AddCreateError(&d, "issuer", "i", plain)
		require.Len(t, d, 1)
		assert.Equal(t, `Unable to create issuer "i": boom`, d[0].Detail())
	})
	t.Run("update decode error gets the reconcile hint", func(t *testing.T) {
		var d diag.Diagnostics
		AddUpdateError(&d, "issuer", "i", decodeErr)
		require.Len(t, d, 1)
		assert.Contains(t, d[0].Detail(), `The update request for issuer "i" succeeded`)
	})
	t.Run("update other error is a plain client error", func(t *testing.T) {
		var d diag.Diagnostics
		AddUpdateError(&d, "issuer", "i", plain)
		require.Len(t, d, 1)
		assert.Equal(t, `Unable to update issuer "i": boom`, d[0].Detail())
	})
}
