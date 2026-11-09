package provider

import "github.com/hashicorp/terraform-plugin-framework/resource"

// isUpdatePlan reports whether a ModifyPlan request is for the update of an existing resource: there is both a prior state and a planned value.
// It is false for creations (including the creation phase of a replacement) and for destroys.
func isUpdatePlan(req resource.ModifyPlanRequest) bool {
	return !req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()
}
