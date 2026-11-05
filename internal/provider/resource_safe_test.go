package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/conjur-api-go/conjurapi/response"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Managed safes cannot be deleted, so the live tests only ever create static safes.
const testAccSafeType = "static"

// TestSafeResource_Schema in the unit tests pins the attribute flags; this checks the schema is a valid implementation.
func TestSafeResource_SchemaImplementation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ds := NewSafeResource()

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

func TestAccSafeResource_basic(t *testing.T) {
	testAccSafePreCheck(t)

	name := "tf-acc-safe-" + randSuffix(6)

	steps := []tfresource.TestStep{
		{
			Config: testAccSafeConfigFull(name),
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckResourceAttr("conjur_safe.test", "id", testAccSafeType+"/"+name),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "name", name),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "type", testAccSafeType),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "description", "My Test Safe"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "environment", "test"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "annotations.%", "2"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "annotations.first_key", "firstvalue"),
				tfresource.TestCheckResourceAttrSet("conjur_safe.test", "replicated"),
			),
			ConfigPlanChecks: tfresource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
		},
		{
			ResourceName:      "conjur_safe.test",
			ImportState:       true,
			ImportStateId:     testAccSafeType + "/" + name,
			ImportStateVerify: true,
		},
	}

	for _, badID := range []string{"nosuffix", "/name", testAccSafeType + "/"} {
		steps = append(steps, tfresource.TestStep{
			ResourceName:  "conjur_safe.test",
			ImportState:   true,
			ImportStateId: badID,
			ExpectError:   regexp.MustCompile(`Invalid import ID`),
		})
	}

	steps = append(steps,
		// Dropping description and second_key proves the update (a full replacement) clears omitted fields
		tfresource.TestStep{
			Config: testAccSafeConfigUpdated(name),
			ConfigPlanChecks: tfresource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("conjur_safe.test", plancheck.ResourceActionUpdate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckNoResourceAttr("conjur_safe.test", "description"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "environment", "staging"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "annotations.%", "2"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "annotations.first_key", "updatedvalue"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "annotations.third_key", "thirdvalue"),
				tfresource.TestCheckNoResourceAttr("conjur_safe.test", "annotations.second_key"),
			),
		},
		tfresource.TestStep{
			Config: testAccSafeConfigBasic(name),
			ConfigPlanChecks: tfresource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			Check: tfresource.ComposeTestCheckFunc(
				tfresource.TestCheckNoResourceAttr("conjur_safe.test", "description"),
				tfresource.TestCheckNoResourceAttr("conjur_safe.test", "environment"),
				tfresource.TestCheckResourceAttr("conjur_safe.test", "annotations.%", "0"),
			),
		},
		// annotations = {} and omitted annotations must both plan no changes
		tfresource.TestStep{
			Config:   testAccSafeConfigEmptyAnnotations(name),
			PlanOnly: true,
		},
	)

	for _, tc := range []struct {
		config      string
		expectError string
	}{
		{testAccSafeConfigAnnotationKey(name, ""), `Safe annotation key cannot be empty`},
		{testAccSafeConfigAnnotationKey(name, "  "), `Safe annotation key cannot be empty`},
		{testAccSafeConfigEmptyDescription(name), `Safe description cannot be empty`},
		{testAccSafeConfigBlankEnvironment(name), `Safe environment cannot be empty`},
		{testAccSafeConfigBasic(" "), `Safe name cannot be empty`},
		{testAccSafeConfigType(name, ""), `Safe type cannot be empty`},
		{testAccSafeConfigType(name, testAccSafeType+"/x"), `Invalid safe type`},
	} {
		steps = append(steps, tfresource.TestStep{
			Config:      tc.config,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.expectError),
		})
	}

	steps = append(steps,
		tfresource.TestStep{
			PreConfig: func() {
				if err := testAccSafeClient(t).DeleteSafe(testAccSafeType, name); err != nil {
					t.Fatalf("deleting safe out of band: %v", err)
				}
			},
			Config: testAccSafeConfigBasic(name),
			ConfigPlanChecks: tfresource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("conjur_safe.test", plancheck.ResourceActionCreate)},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			},
			// Check runs before the post-apply refresh, which would otherwise hit the 404 CloudFront cached during the pre-apply refresh (~10s)
			Check: testAccWaitForSafeReadable(testAccSafeType, name),
		},
		tfresource.TestStep{
			Config: testAccSafeConfigBasic(name + "-renamed"),
			ConfigPlanChecks: tfresource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("conjur_safe.test", plancheck.ResourceActionDestroyBeforeCreate)},
			},
			Check: tfresource.TestCheckResourceAttr("conjur_safe.test", "id", testAccSafeType+"/"+name+"-renamed"),
		},
		// Plan only, so no non-static safe (which might not be deletable) is ever created
		tfresource.TestStep{
			Config:             testAccSafeConfigType(name+"-renamed", "managed"),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
			ConfigPlanChecks: tfresource.ConfigPlanChecks{
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction("conjur_safe.test", plancheck.ResourceActionDestroyBeforeCreate)},
			},
		},
	)

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckSafeDestroyed,
		Steps:                    steps,
	})
}

func TestAccSafeResource_alreadyExists(t *testing.T) {
	testAccSafePreCheck(t)

	name := "tf-acc-safe-" + randSuffix(6)

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				PreConfig: func() {
					client := testAccSafeClient(t)
					if _, err := client.CreateSafe(conjurapi.Safe{Type: testAccSafeType, Name: name}); err != nil {
						t.Fatalf("creating safe out of band: %v", err)
					}
					t.Cleanup(func() { _ = client.DeleteSafe(testAccSafeType, name) })
				},
				Config:      testAccSafeConfigBasic(name),
				ExpectError: regexp.MustCompile(`Safe Already Exists`),
			},
		},
	})
}

func randSuffix(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// testAccSafePreCheck skips unless TF_ACC_CONJUR_SAAS_SAFES is set: bin/codecoverage.sh runs every Test function with
// TF_ACC=1 against OSS, where safes are not available.
func testAccSafePreCheck(t *testing.T) {
	if os.Getenv("TF_ACC_CONJUR_SAAS_SAFES") == "" {
		t.Skip("TF_ACC_CONJUR_SAAS_SAFES not set — skipping conjur_safe acceptance test (requires a live Secrets Manager SaaS tenant)")
	}
	for _, k := range []string{"CONJUR_APPLIANCE_URL", "CONJUR_ACCOUNT"} {
		if os.Getenv(k) == "" {
			t.Fatalf("%s must be set for conjur_safe acceptance tests", k)
		}
	}
	if os.Getenv("CONJUR_AUTHN_TOKEN") == "" && (os.Getenv("CONJUR_AUTHN_LOGIN") == "" || os.Getenv("CONJUR_AUTHN_API_KEY") == "") {
		t.Fatalf("CONJUR_AUTHN_TOKEN, or CONJUR_AUTHN_LOGIN and CONJUR_AUTHN_API_KEY, must be set for conjur_safe acceptance tests")
	}
}

func newTestAccSafeClient() (*conjurapi.ClientV2, error) {
	config, err := conjurapi.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("loading Conjur config: %w", err)
	}
	client, err := conjurapi.NewClientFromEnvironment(config)
	if err != nil {
		return nil, fmt.Errorf("creating Conjur client: %w", err)
	}
	return client.V2(), nil
}

func testAccSafeClient(t *testing.T) *conjurapi.ClientV2 {
	t.Helper()
	client, err := newTestAccSafeClient()
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func testAccCheckSafeDestroyed(s *terraform.State) error {
	client, err := newTestAccSafeClient()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "conjur_safe" {
			continue
		}
		safeType, name, found := strings.Cut(rs.Primary.ID, "/")
		if !found {
			return fmt.Errorf("unexpected conjur_safe id %q", rs.Primary.ID)
		}
		_, err := client.GetSafe(safeType, name)
		var conjurErr *response.ConjurError
		if !errors.As(err, &conjurErr) || conjurErr.Code != http.StatusNotFound {
			return fmt.Errorf("safe %q still exists or could not be checked: %v", rs.Primary.ID, err)
		}
	}
	return nil
}

// testAccWaitForSafeReadable polls the safe until a plain read succeeds, for safes recreated right after a read returned 404.
func testAccWaitForSafeReadable(safeType, name string) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		client, err := newTestAccSafeClient()
		if err != nil {
			return err
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			_, err := client.GetSafe(safeType, name)
			var conjurErr *response.ConjurError
			if err == nil || !errors.As(err, &conjurErr) || conjurErr.Code != http.StatusNotFound || time.Now().After(deadline) {
				return err
			}
			time.Sleep(2 * time.Second)
		}
	}
}

// testAccSafeConfigBasic is a static safe with only the required attributes.
func testAccSafeConfigBasic(name string) string {
	return testAccSafeConfigType(name, testAccSafeType)
}

// testAccSafeConfigType is a safe of the given type, used to plan with a managed, empty or invalid type.
func testAccSafeConfigType(name, safeType string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name = %[1]q
  type = %[2]q
}
`, name, safeType)
}

// testAccSafeConfigFull is a static safe with every optional attribute.
func testAccSafeConfigFull(name string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name        = %[1]q
  type        = %[2]q
  description = "My Test Safe"
  environment = "test"
  annotations = {
    first_key  = "firstvalue"
    second_key = "secondvalue"
  }
}
`, name, testAccSafeType)
}

// testAccSafeConfigUpdated is testAccSafeConfigFull with a changed environment and annotations and no description.
func testAccSafeConfigUpdated(name string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name        = %[1]q
  type        = %[2]q
  environment = "staging"
  annotations = {
    first_key = "updatedvalue"
    third_key = "thirdvalue"
  }
}
`, name, testAccSafeType)
}

// testAccSafeConfigEmptyAnnotations is testAccSafeConfigBasic with an explicit annotations = {}.
func testAccSafeConfigEmptyAnnotations(name string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name        = %[1]q
  type        = %[2]q
  annotations = {}
}
`, name, testAccSafeType)
}

// testAccSafeConfigAnnotationKey is a static safe with a single annotation under the given key, used to plan with an empty or blank key.
func testAccSafeConfigAnnotationKey(name, key string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name = %[1]q
  type = %[2]q
  annotations = {
    %[3]q = "x"
  }
}
`, name, testAccSafeType, key)
}

// testAccSafeConfigEmptyDescription is invalid: the description is the empty string.
func testAccSafeConfigEmptyDescription(name string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name        = %[1]q
  type        = %[2]q
  description = ""
}
`, name, testAccSafeType)
}

// testAccSafeConfigBlankEnvironment is invalid: the environment is only whitespace.
func testAccSafeConfigBlankEnvironment(name string) string {
	return fmt.Sprintf(`
provider "conjur" {}

resource "conjur_safe" "test" {
  name        = %[1]q
  type        = %[2]q
  environment = "  "
}
`, name, testAccSafeType)
}
