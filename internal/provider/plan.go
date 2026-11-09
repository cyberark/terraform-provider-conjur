package provider

import "github.com/hashicorp/terraform-plugin-framework/resource"

// isCreatePlan reports whether a ModifyPlan request is for the creation of a resource: there is a planned value, but no prior state.
// Replacements are also reported as creations, as Terraform plans their creation phase with a null prior state.
func isCreatePlan(req resource.ModifyPlanRequest) bool {
	return req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()
}

// isUpdatePlan reports whether a ModifyPlan request is for the update of an existing resource: there is both a prior state and a planned value.
// It is false for creations (including the creation phase of a replacement) and for destroys.
func isUpdatePlan(req resource.ModifyPlanRequest) bool {
	return !req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()
}
