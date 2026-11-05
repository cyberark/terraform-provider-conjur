package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                   = &SafeResource{}
	_ resource.ResourceWithConfigure      = &SafeResource{}
	_ resource.ResourceWithImportState    = &SafeResource{}
	_ resource.ResourceWithValidateConfig = &SafeResource{}
)

func NewSafeResource() resource.Resource {
	return &SafeResource{
		resourceBase[api.ClientV2]{
			conjurComponent(
				"conjur_safe",
				CapabilitySafesV2,
			),
		},
	}
}

type SafeResource struct {
	resourceBase[api.ClientV2]
}

type SafeResourceModel struct {
	Id          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Type        types.String `tfsdk:"type"`
	Description types.String `tfsdk:"description"`
	Environment types.String `tfsdk:"environment"`
	Annotations types.Map    `tfsdk:"annotations"`
	Replicated  types.Bool   `tfsdk:"replicated"`
}

func (r *SafeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CyberArk Secrets Manager safe resource. Available on Secrets Manager, SaaS only. Changing `name` or `type` replaces the safe. Deleting a safe, including when it is replaced, also deletes all the secrets stored in it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Provider-computed safe identifier, in the form `<type>/<name>`.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The safe's name. Changing it causes the existing safe to be deleted, and a new one to be created.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "The safe's type, e.g. `static`. Valid types are validated by Secrets Manager. Must not contain `/`. Changing it causes the existing safe to be deleted, and a new one to be created.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the safe. Must not be blank when set.",
				Optional:            true,
			},
			"environment": schema.StringAttribute{
				MarkdownDescription: "The environment the safe belongs to. Must not be blank when set.",
				Optional:            true,
			},
			"annotations": schema.MapAttribute{
				MarkdownDescription: "Key-value annotations for the safe. Keys must not be empty or whitespace-only.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				Default:             mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
			},
			"replicated": schema.BoolAttribute{
				MarkdownDescription: "Whether the safe is replicated.",
				Computed:            true,
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *SafeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data SafeResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateSafeFields(&data, &resp.Diagnostics)
}

func (r *SafeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	data, annotations, ok := r.planForApply(ctx, req.Plan, &resp.Diagnostics)
	if !ok {
		return
	}
	id := formatSafeID(data.Type.ValueString(), data.Name.ValueString())

	created, err := r.client.CreateSafe(buildSafePayload(&data, annotations))
	if err != nil {
		if isResponseDecodeErr(err) {
			AddCreatedButUnparsedError(&resp.Diagnostics, "safe", id, err)
			return
		}
		if isConflictErr(err) {
			resp.Diagnostics.AddError("Safe Already Exists", fmt.Sprintf("A safe %q already exists in Secrets Manager. To manage it with Terraform, import it with `terraform import <resource address> %q`.", id, id))
			return
		}
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to create safe, got error: %s", serverErrorDetail(err)))
		return
	}

	if err := parseSafeResponse(ctx, created, &data); err != nil {
		AddCreatedButUnparsedError(&resp.Diagnostics, "safe", id, err)
		return
	}
	if data.Replicated.IsUnknown() {
		data.Replicated = types.BoolNull()
	}
	tflog.Trace(ctx, "created safe resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *SafeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data SafeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := formatSafeID(data.Type.ValueString(), data.Name.ValueString())

	safe, err := r.client.GetSafe(data.Type.ValueString(), data.Name.ValueString())
	if err != nil {
		if isNotFoundErr(err) {
			AddNotFoundRemovedWarning(&resp.Diagnostics, "safe", id)
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to read safe, got error: %s", serverErrorDetail(err)))
		return
	}

	if err := parseSafeResponse(ctx, safe, &data); err != nil {
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to parse read safe response, got error: %s", sanitizeServerText(err.Error())))
		return
	}
	tflog.Trace(ctx, "read safe resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *SafeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	data, annotations, ok := r.planForApply(ctx, req.Plan, &resp.Diagnostics)
	if !ok {
		return
	}
	id := formatSafeID(data.Type.ValueString(), data.Name.ValueString())

	updated, err := r.client.ReplaceSafe(buildSafePayload(&data, annotations))
	if err != nil {
		if isResponseDecodeErr(err) {
			AddUpdatedButUnparsedError(&resp.Diagnostics, "safe", id, err)
			return
		}
		if isNotFoundErr(err) {
			resp.Diagnostics.AddError("Safe Not Found", fmt.Sprintf("The safe %q no longer exists in Secrets Manager, so it cannot be updated. Run `terraform apply -refresh-only` to remove it from the state, then apply again if you wish to recreate it.", id))
			return
		}
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to update safe, got error: %s", serverErrorDetail(err)))
		return
	}

	if err := parseSafeResponse(ctx, updated, &data); err != nil {
		AddUpdatedButUnparsedError(&resp.Diagnostics, "safe", id, err)
		return
	}
	tflog.Trace(ctx, "updated safe resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *SafeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data SafeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	safeType, name := data.Type.ValueString(), data.Name.ValueString()
	id := formatSafeID(safeType, name)

	err := r.client.DeleteSafe(safeType, name)
	if err != nil {
		if isNotFoundErr(err) {
			AddAlreadyDeletedWarning(&resp.Diagnostics, "safe", id)
			return
		}
		if isForbiddenErr(err) {
			resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to delete safe %q, got error: %s. If this is a 'managed' safe, and you wish to stop managing its lifecycle with Terraform, you can remove it from state using `terraform state rm <resource address>`.", id, serverErrorDetail(err)))
			return
		}
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to delete safe, got error: %s", serverErrorDetail(err)))
		return
	}

	tflog.Trace(ctx, "deleted safe resource")
}

func (r *SafeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	safeType, name, err := parseSafeID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("The safe import ID %q is invalid: %s.", sanitizeServerText(req.ID), err))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), formatSafeID(safeType, name))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("type"), safeType)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
}

// validateSafeFields checks the string attributes. Null and unknown values are skipped, so it is re-run at apply time for values that resolve then.
func validateSafeFields(data *SafeResourceModel, diags *diag.Diagnostics) {
	ValidateNonBlank(data.Name, diags, "Safe name")
	ValidateNonBlank(data.Type, diags, "Safe type")
	ValidateNonBlank(data.Description, diags, "Safe description")
	ValidateNonBlank(data.Environment, diags, "Safe environment")
	if !data.Type.IsNull() && !data.Type.IsUnknown() && strings.Contains(data.Type.ValueString(), "/") {
		diags.AddAttributeError(path.Root("type"), "Invalid safe type", fmt.Sprintf("The safe type %q must not contain '/'.", data.Type.ValueString()))
	}
	for key := range data.Annotations.Elements() {
		ValidateNonBlank(types.StringValue(key), diags, "Safe annotation key")
	}
}

// planForApply checks that the client is configured, reads the plan, re-runs the validation that ValidateConfig skips for
// values unknown at plan time, and converts annotations. It reports false (with a diagnostic added) when the apply must not proceed.
func (r *SafeResource) planForApply(ctx context.Context, plan tfsdk.Plan, diags *diag.Diagnostics) (SafeResourceModel, map[string]string, bool) {
	var data SafeResourceModel
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(diags)
		return data, nil, false
	}
	diags.Append(plan.Get(ctx, &data)...)
	if diags.HasError() {
		return data, nil, false
	}

	validateSafeFields(&data, diags)
	annotations := mapAsStringMap(ctx, data.Annotations, diags)
	return data, annotations, !diags.HasError()
}

// buildSafePayload builds the request body for both CreateSafe and ReplaceSafe from the full plan. ReplaceSafe is a full
// replacement: fields left empty here are omitted from the body, which clears them on the server.
func buildSafePayload(data *SafeResourceModel, annotations map[string]string) conjurapi.Safe {
	if annotations == nil {
		annotations = map[string]string{}
	}
	return conjurapi.Safe{
		Type:        data.Type.ValueString(),
		Name:        data.Name.ValueString(),
		Description: data.Description.ValueString(),
		Environment: data.Environment.ValueString(),
		Annotations: annotations,
	}
}

// parseSafeResponse copies a server response into data. data.Type and data.Name must already hold the requested values; the ID is built from them, and the type and name in the response are not read. data is left untouched when an error is returned.
func parseSafeResponse(ctx context.Context, safe *conjurapi.Safe, data *SafeResourceModel) error {
	if safe == nil {
		return fmt.Errorf("the response is empty")
	}
	var diags diag.Diagnostics
	annotations := stringMapAsMap(ctx, safe.Annotations, types.MapValueMust(types.StringType, map[string]attr.Value{}), &diags)
	if diags.HasError() {
		return fmt.Errorf("building annotations map value: %v", diags)
	}

	data.Id = types.StringValue(formatSafeID(data.Type.ValueString(), data.Name.ValueString()))
	data.Description = emptyStringAsNull(safe.Description)
	data.Environment = emptyStringAsNull(safe.Environment)
	data.Annotations = annotations
	if safe.Replicated != nil {
		data.Replicated = types.BoolValue(*safe.Replicated)
	}
	return nil
}

// emptyStringAsNull maps "" to a null string.
func emptyStringAsNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}
