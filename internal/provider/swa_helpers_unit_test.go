package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDoSWARequest_SuccessMatchesWant(t *testing.T) {
	var diags diag.Diagnostics

	ok := doSWARequest("creating trust domain", http.StatusCreated, nil, &diags, http.StatusCreated)

	assert.True(t, ok)
	assert.False(t, diags.HasError())
}

func TestDoSWARequest_SuccessMatchesOneOfMultipleWant(t *testing.T) {
	var diags diag.Diagnostics

	ok := doSWARequest("deleting trust domain", http.StatusNotFound, nil, &diags, http.StatusNoContent, http.StatusNotFound)

	assert.True(t, ok)
	assert.False(t, diags.HasError())
}

func TestDoSWARequest_MismatchAddsError(t *testing.T) {
	var diags diag.Diagnostics

	ok := doSWARequest("creating trust domain", http.StatusConflict, []byte("name already in use"), &diags, http.StatusCreated)

	assert.False(t, ok)
	require.True(t, diags.HasError())
	assertDiagContains(t, diags, "Error creating trust domain")
	assertDiagContains(t, diags, "API returned status 409")
	assertDiagContains(t, diags, "name already in use")
}

func TestDoSWARequest_MismatchAgainstMultipleWant(t *testing.T) {
	var diags diag.Diagnostics

	ok := doSWARequest("deleting trust domain", http.StatusInternalServerError, nil, &diags, http.StatusNoContent, http.StatusNotFound)

	assert.False(t, ok)
	require.True(t, diags.HasError())
	assertDiagContains(t, diags, "Error deleting trust domain")
	assertDiagContains(t, diags, "API returned status 500")
}

func TestDoSWADelete(t *testing.T) {
	tests := []struct {
		name           string
		statusCode     int
		wantOK         bool
		warningSummary string
		errorContains  string
	}{
		{name: "204 is a plain success", statusCode: http.StatusNoContent, wantOK: true},
		{name: "404 succeeds with a warning", statusCode: http.StatusNotFound, wantOK: true, warningSummary: "Trust Domain Not Found"},
		{name: "500 is an error", statusCode: http.StatusInternalServerError, wantOK: false, errorContains: "API returned status 500"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var diags diag.Diagnostics

			ok := doSWADelete("trust domain", "prod.example.org", tt.statusCode, []byte("boom"), &diags)

			assert.Equal(t, tt.wantOK, ok)
			assertDiagOutcome(t, diags, tt.errorContains != "", tt.errorContains)
			assertWarningSummary(t, diags, tt.warningSummary)
			if tt.errorContains != "" {
				assert.Len(t, diags, 1)
				assertDiagContains(t, diags, "Error deleting trust domain")
			}
			if tt.warningSummary != "" {
				assertWarningContains(t, diags, `"prod.example.org"`)
			}
		})
	}
}

func TestSplitSWAID(t *testing.T) {
	tests := []struct {
		name          string
		id            string
		expectedParts int
		format        string
		want          []string
		wantErr       string
	}{
		{
			name:          "two parts",
			id:            "prod.example.com/my-sg",
			expectedParts: 2,
			format:        "trust_domain_name/server_group_name",
			want:          []string{"prod.example.com", "my-sg"},
		},
		{
			name:          "three parts",
			id:            "prod.example.com/my-sg/my-server",
			expectedParts: 3,
			format:        "trust_domain_name/server_group_name/server_name",
			want:          []string{"prod.example.com", "my-sg", "my-server"},
		},
		{
			name:          "last part containing slashes is preserved",
			id:            "prod.example.com/extra/slashes",
			expectedParts: 2,
			format:        "trust_domain_name/server_group_name",
			want:          []string{"prod.example.com", "extra/slashes"},
		},
		{
			name:          "too few parts",
			id:            "prod.example.com/my-sg",
			expectedParts: 3,
			format:        "trust_domain_name/server_group_name/server_name",
			wantErr:       "expected format: trust_domain_name/server_group_name/server_name, got: prod.example.com/my-sg",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts, err := splitSWAID(tt.id, tt.expectedParts, tt.format)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, parts)
		})
	}
}
