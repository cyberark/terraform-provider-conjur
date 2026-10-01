package provider

import (
	"context"
	"testing"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/doodlesbykumbi/conjur-policy-go/pkg/conjurpolicy"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestGroupResource_Schema(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ds := NewGroupResource()

	schemaRequest := resource.SchemaRequest{}
	schemaResponse := &resource.SchemaResponse{}

	ds.Schema(ctx, schemaRequest, schemaResponse)
	if schemaResponse.Diagnostics.HasError() {
		t.Fatalf("Schema diagnostics had errors: %+v", schemaResponse.Diagnostics)
	}

	if diagnostics := schemaResponse.Schema.ValidateImplementation(ctx); diagnostics.HasError() {
		t.Fatalf("Schema validation failed: %+v", diagnostics)
	}
}

func TestGroupResource_generateGroupPolicy(t *testing.T) {
	r := &GroupResource{}
	ctx := context.Background()

	t.Run("Minimum group fields provided", func(t *testing.T) {
		data := &GroupResourceModel{
			Name:        types.StringValue("test-group"),
			Branch:      types.StringValue("data"),
			Owner:       types.ObjectNull(groupOwnerAttrTypes),
			Annotations: types.MapNull(types.StringType),
		}

		var diags diag.Diagnostics
		groupPolicy, err := r.generateGroupPolicy(ctx, data, &diags)

		require.NoError(t, err)
		require.False(t, diags.HasError())
		require.NotNil(t, groupPolicy)
		assert.Contains(t, groupPolicy, "!group")
		assert.Contains(t, groupPolicy, "id: test-group")
	})

	t.Run("All group fields provided", func(t *testing.T) {
		data := &GroupResourceModel{
			Name:   types.StringValue("test-group"),
			Branch: types.StringValue("data/production"),
			Owner: ownerToObject(&conjurapi.Owner{
				Kind: "group",
				Id:   "jenkins-admins",
			}),
			Annotations: types.MapValueMust(types.StringType, map[string]attr.Value{
				"environment": types.StringValue("production"),
				"team":        types.StringValue("security"),
			}),
		}

		var diags diag.Diagnostics
		groupPolicy, err := r.generateGroupPolicy(ctx, data, &diags)

		require.NoError(t, err)
		require.False(t, diags.HasError())
		require.NotNil(t, groupPolicy)

		assert.Contains(t, groupPolicy, "!group")
		assert.Contains(t, groupPolicy, "id: test-group")
		assert.Contains(t, groupPolicy, "owner: !group jenkins-admins")
		assert.Contains(t, groupPolicy, "annotations:")
		assert.Contains(t, groupPolicy, "environment: production")
		assert.Contains(t, groupPolicy, "team: security")
	})
}

func TestGroupResource_generateGroupDeletionPolicy(t *testing.T) {
	r := &GroupResource{}

	t.Run("Generate deletion policy", func(t *testing.T) {
		data := &GroupResourceModel{
			Name:   types.StringValue("test-group"),
			Branch: types.StringValue("data"),
		}

		deletionPolicy, err := r.generateGroupDeletionPolicy(data)
		require.NoError(t, err)

		require.NotNil(t, deletionPolicy)
		assert.Contains(t, deletionPolicy, "!delete")
		assert.Contains(t, deletionPolicy, "record: !group test-group")
	})
}

// TestGenerateGroupPolicies_YAMLInjection tests that user input cannot inject additional YAML statements into either the group or the deletion policy
func TestGenerateGroupPolicies_YAMLInjection(t *testing.T) {
	r := &GroupResource{}
	generateGroupPolicy := func(data *GroupResourceModel) (string, error) {
		return r.generateGroupPolicy(context.Background(), data, &diag.Diagnostics{})
	}

	generators := []struct {
		name     string
		generate func(*GroupResourceModel) (string, error)
		wantType conjurpolicy.Resource
	}{
		{name: "group policy", generate: generateGroupPolicy, wantType: conjurpolicy.Group{}},
		{name: "deletion policy", generate: r.generateGroupDeletionPolicy, wantType: conjurpolicy.Delete{}},
	}

	testCases := []struct {
		name        string
		groupName   string
		ownerKind   string
		ownerID     string
		annotations map[string]string
	}{
		{
			name:      "newline injection in name",
			groupName: "group\n- !delete\n  record: !variable injected",
		},
		{
			name:      "YAML tag injection in name",
			groupName: "group: !!str injected",
		},
		{
			name:      "multiline block injection in name",
			groupName: "group\n  - !delete\n    record: !variable injected",
		},
		{
			name:      "newline injection in owner id",
			groupName: "test-group",
			ownerKind: "group",
			ownerID:   "owner\n- !delete\n  record: !variable injected",
		},
		{
			name:      "newline injection in annotation key",
			groupName: "test-group",
			annotations: map[string]string{
				"key\n- !delete\n  record: !variable injected": "value",
			},
		},
		{
			name:      "newline injection in annotation value",
			groupName: "test-group",
			annotations: map[string]string{
				"key": "value\n- !delete\n  record: !variable injected",
			},
		},
		{
			name:      "special characters in name",
			groupName: "group:with:colons|and|pipes",
		},
		{
			name:      "unicode in name",
			groupName: "group-测试-🚀",
		},
		{
			name:      "control characters in name",
			groupName: "group\x00\x01\x02value",
		},
	}

	for _, gen := range generators {
		t.Run(gen.name, func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					data := &GroupResourceModel{
						Name:   types.StringValue(tc.groupName),
						Branch: types.StringValue("data"),
					}

					if tc.ownerKind != "" || tc.ownerID != "" {
						data.Owner = ownerToObject(&conjurapi.Owner{
							Kind: tc.ownerKind,
							Id:   tc.ownerID,
						})
					}

					if tc.annotations != nil {
						mv, diags := types.MapValueFrom(context.Background(), types.StringType, tc.annotations)
						require.False(t, diags.HasError())
						data.Annotations = mv
					}

					policy, err := gen.generate(data)
					require.NoError(t, err, "Policy generation should not fail")

					// Verify the policy string is valid YAML by unmarshalling it back into the policy struct
					var policyStatements conjurpolicy.PolicyStatements
					err = yaml.Unmarshal([]byte(policy), &policyStatements)
					require.NoError(t, err, "Policy should be valid YAML and parseable into PolicyStatements")

					// Verify we have exactly one statement in the parsed YAML, i.e. no injection has occurred
					require.Len(t, policyStatements, 1, "Policy should contain exactly one statement. Policy: %s", policy)
					require.IsType(t, gen.wantType, policyStatements[0], "Statement has an unexpected type. Policy: %s", policy)

					var groupID string
					switch s := policyStatements[0].(type) {
					case conjurpolicy.Group:
						groupID = s.Id
					case conjurpolicy.Delete:
						groupID = s.Record.Id
						assert.Equal(t, conjurpolicy.KindGroup, s.Record.Kind, "Record kind should be Group")
					}

					// Verify the group name in policy matches the input exactly
					assert.Equal(t, tc.groupName, groupID,
						"Group name should match input exactly. Expected: %q, Got: %q. Policy: %s",
						tc.groupName, groupID, policy)
				})
			}
		})
	}
}
