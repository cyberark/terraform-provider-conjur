package provider

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// AddProviderClientNotConfiguredWarning adds the standard warning when the provider client
// is not available (e.g., JWT unknown during plan phase in HCP Terraform).
func AddProviderClientNotConfiguredWarning(d *diag.Diagnostics) {
	d.AddWarning(
		"Provider client not configured",
		"The Conjur provider client is not available. This may occur when the JWT token is unknown during the plan phase (e.g., in HCP Terraform). The operation will be skipped.",
	)
}

// AddUnexpectedConfigureTypeError adds an error when the provider data has an unexpected type.
func AddUnexpectedConfigureTypeError(d *diag.Diagnostics, expected string, got any) {
	d.AddError(
		"Unexpected Configure Type",
		fmt.Sprintf("Expected %s, got: %T", expected, got),
	)
}

// AddCreatedButUnparsedError reports a create that succeeded server-side but whose response couldn't be used. No state is saved, so the error tells the user to import or delete the object instead of leaving it silently untracked. id must be the resource's import ID.
func AddCreatedButUnparsedError(d *diag.Diagnostics, noun, id string, err error) {
	d.AddError("Client Error", fmt.Sprintf("The create request for %s %q succeeded, but the response could not be parsed: %s. The created %s is not tracked in the Terraform state; import it with `terraform import <resource address> %q`, or delete it, before applying again.", noun, id, sanitizeServerText(err.Error()), noun, id))
}

// AddUpdatedButUnparsedError reports an update that was applied server-side but whose response couldn't be used. The state keeps the prior values, so the error tells the user how to reconcile it.
func AddUpdatedButUnparsedError(d *diag.Diagnostics, noun, id string, err error) {
	d.AddError("Client Error", fmt.Sprintf("The update request for %s %q succeeded, but the response could not be parsed: %s. The Terraform state still holds the previous values; run `terraform apply -refresh-only` to reconcile it with Secrets Manager before applying again.", noun, id, sanitizeServerText(err.Error())))
}

// AddNotFoundRemovedWarning warns from Read that the object no longer exists, so it is removed from the state.
func AddNotFoundRemovedWarning(d *diag.Diagnostics, noun, id string) {
	d.AddWarning(notFoundSummary(noun), fmt.Sprintf("The %s %q was not found in Conjur and will be removed from the state. If you did not expect this, please check your Conjur instance to ensure the %s exists and can be managed by the provider identity.", noun, id, noun))
}

// AddAlreadyDeletedWarning warns from Delete that the object was already gone, so the destroy is treated as done.
func AddAlreadyDeletedWarning(d *diag.Diagnostics, noun, id string) {
	d.AddWarning(notFoundSummary(noun), fmt.Sprintf("The %s %q was not found in Conjur anymore, likely because it was already deleted out-of-band, and will be removed from the state.", noun, id))
}

// notFoundSummary returns "<Noun> Not Found" with every word of the noun capitalized.
func notFoundSummary(noun string) string {
	words := strings.Fields(noun)
	for i, w := range words {
		r, size := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(r)) + w[size:]
	}
	return strings.Join(append(words, "Not", "Found"), " ")
}
