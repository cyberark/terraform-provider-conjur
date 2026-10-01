package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/stretchr/testify/assert"
)

func TestIsNotFoundErr(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{name: "nil error", err: nil, expected: false},
		{name: "404", err: &response.ConjurError{Code: http.StatusNotFound}, expected: true},
		{name: "other code", err: &response.ConjurError{Code: http.StatusBadRequest}, expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, isNotFoundErr(tt.err))
		})
	}
}

func TestIsResponseDecodeErr(t *testing.T) {
	var target struct{ A int }
	syntaxErr := json.Unmarshal([]byte("<html>"), &target)
	typeErr := json.Unmarshal([]byte(`{"a":"x"}`), &target)

	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{name: "nil error", err: nil, expected: false},
		{name: "syntax error", err: syntaxErr, expected: true},
		{name: "type error", err: typeErr, expected: true},
		{name: "wrapped syntax error", err: fmt.Errorf("decode: %w", syntaxErr), expected: true},
		{name: "wrapped type error", err: fmt.Errorf("decode: %w", typeErr), expected: true},
		{name: "conjur error", err: &response.ConjurError{Code: http.StatusInternalServerError}, expected: false},
		{name: "plain error with similar text", err: errors.New("invalid character '<'"), expected: false},
		{name: "unexpected EOF", err: io.ErrUnexpectedEOF, expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, isResponseDecodeErr(tt.err))
		})
	}
}

func TestIsConflictErr(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{name: "nil error", err: nil, expected: false},
		{name: "409", err: &response.ConjurError{Code: http.StatusConflict}, expected: true},
		{name: "wrapped 409", err: fmt.Errorf("x: %w", &response.ConjurError{Code: http.StatusConflict}), expected: true},
		{name: "other code", err: &response.ConjurError{Code: http.StatusNotFound}, expected: false},
		{name: "plain error", err: errors.New("409 conflict"), expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, isConflictErr(tt.err))
		})
	}
}

func TestIsForbiddenErr(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{name: "nil error", err: nil, expected: false},
		{name: "403", err: &response.ConjurError{Code: http.StatusForbidden}, expected: true},
		{name: "wrapped 403", err: fmt.Errorf("x: %w", &response.ConjurError{Code: http.StatusForbidden}), expected: true},
		{name: "other code", err: &response.ConjurError{Code: http.StatusNotFound}, expected: false},
		{name: "plain error", err: errors.New("403 forbidden"), expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, isForbiddenErr(tt.err))
		})
	}
}

func TestSanitizeServerText(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{name: "plain text is unchanged", input: "Forbidden", expected: "Forbidden"},
		{name: "empty text is unchanged", input: "", expected: ""},
		{name: "control characters are replaced", input: "a\r\nb\tc\x1b[31md\x00", expected: "a  b c [31md "},
		{name: "bidi controls are replaced", input: "abc\u202edcba", expected: "abc dcba"},
		{name: "invalid UTF-8 is replaced", input: "a\xffb", expected: "a\uFFFDb"},
		{name: "long text is truncated", input: strings.Repeat("x", maxServerTextLength+1), expected: strings.Repeat("x", maxServerTextLength) + "... (truncated)"},
		{name: "truncation does not split a multi-byte rune", input: strings.Repeat("x", maxServerTextLength-1) + "é", expected: strings.Repeat("x", maxServerTextLength-1) + "... (truncated)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, sanitizeServerText(tt.input))
		})
	}
}

func TestServerErrorDetail(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected string
	}{
		{name: "Conjur error includes the status code", err: &response.ConjurError{Code: http.StatusBadGateway, Message: "<html>\nBad Gateway</html>"}, expected: "status 502: <html> Bad Gateway</html>"},
		{name: "other errors are sanitized", err: errors.New("dial tcp:\x1b[31m refused"), expected: "dial tcp: [31m refused"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, serverErrorDetail(tt.err))
		})
	}
}

func TestDiagsToError(t *testing.T) {
	var none diag.Diagnostics
	assert.NoError(t, diagsToError(none))

	var warningsOnly diag.Diagnostics
	warningsOnly.AddWarning("Heads Up", "just a warning")
	assert.NoError(t, diagsToError(warningsOnly))

	var mixed diag.Diagnostics
	mixed.AddError("First", "one")
	mixed.AddWarning("Heads Up", "just a warning")
	mixed.AddError("Second", "two")
	assert.EqualError(t, diagsToError(mixed), "First: one; Second: two")
}
