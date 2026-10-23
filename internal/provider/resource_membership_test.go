package provider

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func TestMembershipResource_Schema(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ds := NewMembershipResource()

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

func testGroupMemberConfig() string {
	return fmt.Sprintf(`
%s

resource "conjur_membership" "test" {
  group_id    = %q
  member_kind = %q
  member_id   = %q
}
`, providerApiConfig,
		os.Getenv("TF_CONJUR_GROUP_ID"),
		os.Getenv("TF_CONJUR_MEMBER_KIND"),
		os.Getenv("TF_CONJUR_MEMBER_ID"),
	)
}
