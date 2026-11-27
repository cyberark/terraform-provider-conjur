package provider

import (
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFullyQualifiedID(t *testing.T) {
	tests := []struct {
		name       string
		account    string
		kind       string
		identifier string
		expected   string
	}{
		{
			name:       "simple host identifier",
			account:    "conjur",
			kind:       "host",
			identifier: "data/test-host",
			expected:   "conjur:host:data/test-host",
		},
		{
			name:       "identifier containing its own colon (e.g. a SPIFFE ID)",
			account:    "conjur",
			kind:       "host",
			identifier: "data/swa/trust-domains/prod.example.com/workloads/spiffe://prod.example.com/ns/myapp",
			expected:   "conjur:host:data/swa/trust-domains/prod.example.com/workloads/spiffe://prod.example.com/ns/myapp",
		},
		{
			name:       "different account and kind",
			account:    "myorg",
			kind:       "group",
			identifier: "data/admins",
			expected:   "myorg:group:data/admins",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockV2 := mocks.NewMockClientV2(t)
			mockV2.On("GetConfig").Return(conjurapi.Config{Account: tt.account})

			result := fullyQualifiedID(mockV2, tt.kind, tt.identifier)

			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestBranchQualifiedID(t *testing.T) {
	tests := []struct {
		name     string
		branch   string
		id       string
		expected string
	}{
		{
			name:     "simple branch and name",
			branch:   "data",
			id:       "test-host",
			expected: "data/test-host",
		},
		{
			name:     "nested branch",
			branch:   "data/production/servers",
			id:       "server-01",
			expected: "data/production/servers/server-01",
		},
		{
			name:     "name containing its own slashes (e.g. a SPIFFE ID)",
			branch:   "data/swa/trust-domains/prod.example.com/workloads",
			id:       "spiffe://prod.example.com/ns/myapp/sa/myapp",
			expected: "data/swa/trust-domains/prod.example.com/workloads/spiffe://prod.example.com/ns/myapp/sa/myapp",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := branchQualifiedID(tt.branch, tt.id)

			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestFormatAndParseSafeID(t *testing.T) {
	assert.Equal(t, "managed/my-safe", formatSafeID("managed", "my-safe"))
	assert.Equal(t, "managed/a/b", formatSafeID("managed", "a/b"))

	for _, tt := range []struct{ safeType, name string }{{"managed", "my-safe"}, {"managed", "a/b"}, {"managed", "1safe"}} {
		t.Run(tt.safeType+"/"+tt.name, func(t *testing.T) {
			gotType, gotName, err := parseSafeID(formatSafeID(tt.safeType, tt.name))
			require.NoError(t, err)
			assert.Equal(t, tt.safeType, gotType)
			assert.Equal(t, tt.name, gotName)
		})
	}
}

func TestParseSafeID_ErrorExampleUsesManagedType(t *testing.T) {
	_, _, err := parseSafeID("invalid")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"managed/my-safe"`)
}

func TestFormatSecretID(t *testing.T) {
	assert.Equal(t, "my-safe/my-secret", formatSecretID("my-safe", "my-secret"))
	assert.Equal(t, "team/my-safe/my-secret", formatSecretID("team/my-safe", "my-secret"))
}

func TestParseSecretID(t *testing.T) {
	tests := []struct {
		name         string
		id           string
		expectedSafe string
		expectedName string
		expectErr    bool
	}{
		{name: "simple", id: "my-safe/my-secret", expectedSafe: "my-safe", expectedName: "my-secret"},
		{name: "safe name with slashes", id: "team/my-safe/my-secret", expectedSafe: "team/my-safe", expectedName: "my-secret"},
		{name: "empty", id: "", expectErr: true},
		{name: "no separator", id: "my-secret", expectErr: true},
		{name: "only separator", id: "/", expectErr: true},
		{name: "empty safe name", id: "/my-secret", expectErr: true},
		{name: "empty secret name", id: "my-safe/", expectErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			safeName, name, err := parseSecretID(tt.id)
			if tt.expectErr {
				require.Error(t, err)
				assert.Empty(t, safeName)
				assert.Empty(t, name)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expectedSafe, safeName)
			assert.Equal(t, tt.expectedName, name)
			assert.Equal(t, tt.id, formatSecretID(safeName, name))
		})
	}
}

func TestJoinPath(t *testing.T) {
	tests := []struct {
		name     string
		parent   string
		leaf     string
		expected string
	}{
		{
			name:     "normal case",
			parent:   "apps/backend",
			leaf:     "staging",
			expected: "apps/backend/staging",
		},
		{
			name:     "empty parent",
			parent:   "",
			leaf:     "root",
			expected: "root",
		},
		{
			name:     "parent with trailing slash",
			parent:   "apps/",
			leaf:     "frontend",
			expected: "apps/frontend",
		},
		{
			name:     "leaf with leading slash",
			parent:   "apps",
			leaf:     "/frontend",
			expected: "apps/frontend",
		},
		{
			name:     "both with slashes",
			parent:   "/apps/backend/",
			leaf:     "/staging/",
			expected: "apps/backend/staging",
		},
		{
			name:     "only slashes",
			parent:   "/",
			leaf:     "/",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := joinPath(tt.parent, tt.leaf)
			if result != tt.expected {
				t.Errorf("joinPath(%q, %q) = %q, want %q", tt.parent, tt.leaf, result, tt.expected)
			}
		})
	}
}

func TestSplitParentAndName(t *testing.T) {
	tests := []struct {
		name           string
		id             string
		expectedParent string
		expectedName   string
	}{
		{
			name:           "normal path",
			id:             "apps/backend/staging",
			expectedParent: "apps/backend",
			expectedName:   "staging",
		},
		{
			name:           "single level",
			id:             "root",
			expectedParent: "",
			expectedName:   "root",
		},
		{
			name:           "two levels",
			id:             "apps/backend",
			expectedParent: "apps",
			expectedName:   "backend",
		},
		{
			name:           "with leading/trailing slashes",
			id:             "/apps/backend/staging/",
			expectedParent: "apps/backend",
			expectedName:   "staging",
		},
		{
			name:           "empty string",
			id:             "",
			expectedParent: "",
			expectedName:   "",
		},
		{
			name:           "only slash",
			id:             "/",
			expectedParent: "",
			expectedName:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, name := splitParentAndName(tt.id)
			if parent != tt.expectedParent || name != tt.expectedName {
				t.Errorf("splitParentAndName(%q) = (%q, %q), want (%q, %q)",
					tt.id, parent, name, tt.expectedParent, tt.expectedName)
			}
		})
	}
}

func TestJoinResourceID(t *testing.T) {
	tests := []struct {
		name     string
		branch   string
		id       string
		expected string
	}{
		{name: "normal branch and name", branch: "data/terraform", id: "my-role", expected: "data/terraform/my-role"},
		{name: "empty branch", branch: "", id: "my-role", expected: "my-role"},
		{name: "branch with surrounding slashes", branch: "/data/terraform/", id: "my-role", expected: "data/terraform/my-role"},
		{name: "branch only slashes", branch: "/", id: "my-role", expected: "my-role"},
		{name: "name slashes are preserved", branch: "data", id: "/my-role/", expected: "data//my-role/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, joinResourceID(tt.branch, tt.id))
		})
	}
}

func TestSplitKindQualifiedID(t *testing.T) {
	tests := []struct {
		name       string
		fullID     string
		wantKind   string
		wantBranch string
		wantName   string
		wantErr    bool
	}{
		{
			name:       "Normal with branch",
			fullID:     "host/data/terraform/my-role",
			wantKind:   "host",
			wantBranch: "data/terraform",
			wantName:   "my-role",
			wantErr:    false,
		},
		{
			name:       "No branch",
			fullID:     "variable/my-secret",
			wantKind:   "variable",
			wantBranch: "",
			wantName:   "my-secret",
			wantErr:    false,
		},
		{
			name:    "Single segment (invalid)",
			fullID:  "invalid",
			wantErr: true,
		},
		{
			name:       "Leading slash",
			fullID:     "/host/data/terraform/my-role",
			wantKind:   "",
			wantBranch: "host/data/terraform",
			wantName:   "my-role",
			wantErr:    false,
		},
		{
			name:       "Trailing slash",
			fullID:     "host/data/terraform/my-role/",
			wantKind:   "host",
			wantBranch: "data/terraform/my-role",
			wantName:   "",
			wantErr:    false,
		},
		{
			name:       "Two segments only",
			fullID:     "host/my-role",
			wantKind:   "host",
			wantBranch: "",
			wantName:   "my-role",
			wantErr:    false,
		},
		{
			name:    "Empty string",
			fullID:  "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kind, branch, name, err := splitKindQualifiedID(tt.fullID)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantKind, kind)
			assert.Equal(t, tt.wantBranch, branch)
			assert.Equal(t, tt.wantName, name)
		})
	}
}

func TestSplitGroupMemberID(t *testing.T) {
	t.Run("Valid id", func(t *testing.T) {
		id := "data/test/test-users:host:data/test/bob"
		group, kind, member, err := splitGroupMemberID(id)
		if err != nil {
			t.Fatalf("Expected no error, got %v", err)
		}
		if group != "data/test/test-users" {
			t.Fatalf("Unexpected group: %q", group)
		}
		if kind != "host" {
			t.Fatalf("Unexpected kind: %q", kind)
		}
		if member != "data/test/bob" {
			t.Fatalf("Unexpected member: %q", member)
		}
	})

	t.Run("Invalid ids", func(t *testing.T) {
		cases := []string{
			"", "only:two", "group", "group:user:id:extra",
			"::", ":user:id", "group::id", "group:user:",
		}
		for _, id := range cases {
			if _, _, _, err := splitGroupMemberID(id); err == nil {
				t.Fatalf("Expected error for id %q, got nil", id)
			}
		}
	})
}

func TestSplitServerGroupID(t *testing.T) {
	t.Run("valid id", func(t *testing.T) {
		td, sg, err := splitServerGroupID("prod.example.com/my-sg")
		require.NoError(t, err)
		assert.Equal(t, "prod.example.com", td)
		assert.Equal(t, "my-sg", sg)
	})

	t.Run("missing separator", func(t *testing.T) {
		_, _, err := splitServerGroupID("only-one-part")
		require.Error(t, err)
		assert.EqualError(t, err, "expected format: trust_domain_name/server_group_name, got: only-one-part")
	})
}
