package provider

import (
	"context"
	"fmt"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                   = &ManagedSecretResource{}
	_ resource.ResourceWithImportState    = &ManagedSecretResource{}
	_ resource.ResourceWithConfigure      = &ManagedSecretResource{}
	_ resource.ResourceWithValidateConfig = &ManagedSecretResource{}
	_ resource.ResourceWithModifyPlan     = &ManagedSecretResource{}
)

func NewManagedSecretResource() resource.Resource {
	return &ManagedSecretResource{
		resourceBase[api.ClientV2]{
			conjurComponent(
				"conjur_managed_secret",
				CapabilitySafesV2,
			),
		},
	}
}

type ManagedSecretResource struct {
	resourceBase[api.ClientV2]
}

type ManagedSecretResourceModel struct {
	Id             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	SafeName       types.String `tfsdk:"safe_name"`
	MimeType       types.String `tfsdk:"mime_type"`
	ValueWO        types.String `tfsdk:"value_wo"`
	ValueWOVersion types.Int32  `tfsdk:"value_wo_version"`
	Annotations    types.Map    `tfsdk:"annotations"`
	Version        types.Int32  `tfsdk:"version"`
	CreatedAt      types.String `tfsdk:"created_at"`
	LastUpdated    types.String `tfsdk:"last_updated"`
	Replicated     types.Bool   `tfsdk:"replicated"`
}

func (m ManagedSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CyberArk Secrets Manager secret which lives in a safe of type `managed`. Available on Secrets Manager, SaaS only. The provider does not enforce any restrictions related to the replication factor of the safe and the secrets inside it.",
		Attributes: map[string]schema.Attribute{
			"id":        secretIDAttribute("managed secret"),
			"name":      secretNameAttribute(),
			"safe_name": secretSafeNameAttribute(),
			"mime_type": schema.StringAttribute{
				MarkdownDescription: "The MIME type of the secret's value. Removing it from the configuration clears it on the secret.",
				Optional:            true,
			},
			"value_wo": schema.StringAttribute{
				MarkdownDescription: "Write-only secret value. To update the value on the server, provide a value and increment value_wo_version. Since this is a WriteOnly value, it won't be stored in state/plans.",
				Optional:            true,
				WriteOnly:           true,
			},
			"value_wo_version": schema.Int32Attribute{
				MarkdownDescription: "The version of the secret value. Update together with `value_wo` to trigger an update of the secret value on the server. Note: this version is not the same as the one that Secrets Manager recognizes. The server-side version is reflected in the `version` attribute. Changing `value_wo` without changing this has no effect.",
				Optional:            true,
			},
			"annotations": secretAnnotationsAttribute(),
			"version": schema.Int32Attribute{
				MarkdownDescription: "The version of the secret in Secrets Manager. This is a read-only value, populated from every server response. The version of a secret is incremented only when its value is updated.",
				Computed:            true,
			},
			"created_at": secretCreatedAtAttribute(),
			"last_updated": schema.StringAttribute{
				MarkdownDescription: "The last update timestamp of the secret. This is a read-only value, populated from every server response.",
				Computed:            true,
			},
			"replicated": schema.BoolAttribute{
				MarkdownDescription: "The `replicated` flag reflects whether the secret lives in a replicated or a non-replicated safe. This is a read-only value, populated from every server response.",
				Computed:            true,
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (m ManagedSecretResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data ManagedSecretResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateManagedSecretFields(&data, &resp.Diagnostics)
}

func (m ManagedSecretResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !isCreatePlan(req) && !isUpdatePlan(req) {
		return
	}
	var value types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("value_wo"), &value)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if isCreatePlan(req) {
		if value.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("value_wo"), "Missing secret value", "value_wo is required when creating a managed secret.")
		}
		return
	}
	var planVersion, stateVersion types.Int32
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("value_wo_version"), &planVersion)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("value_wo_version"), &stateVersion)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// a removed or still unknown version does not update the value, and an unchanged version never does
	if value.IsNull() && !planVersion.IsNull() && !planVersion.IsUnknown() && !planVersion.Equal(stateVersion) {
		resp.Diagnostics.AddAttributeError(path.Root("value_wo"), "Missing secret value", "value_wo is required when value_wo_version is changed, as the secret value is updated only when both are provided.")
	}
}

func (m ManagedSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if m.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data ManagedSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	// value_wo is write-only, so it is only present in the config, never in the plan
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("value_wo"), &data.ValueWO)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if data.ValueWO.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("value_wo"), "Missing secret value", "The secret value is missing from the configuration, which should have been rejected during planning. This is a bug in the provider; please report it.")
		return
	}

	validateManagedSecretFields(&data, &resp.Diagnostics)
	annotations := mapAsStringMap(ctx, data.Annotations, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	safeName, name := data.SafeName.ValueString(), data.Name.ValueString()
	id := formatSecretID(safeName, name)

	createPayload := conjurapi.ManagedSecretCreate{
		Name:        name,
		Value:       data.ValueWO.ValueString(),
		MimeType:    data.MimeType.ValueString(),
		Annotations: annotations,
	}
	created, err := m.client.CreateManagedSecret(safeName, createPayload)
	if err != nil {
		AddSecretCreateError(&resp.Diagnostics, "managed secret", id, err)
		return
	}

	if err := parseManagedSecretResponse(ctx, created, &data); err != nil {
		AddCreatedButUnparsedError(&resp.Diagnostics, "managed secret", id, err)
		return
	}
	// write-only values must never be persisted to the state
	data.ValueWO = types.StringNull()
	tflog.Trace(ctx, "created managed secret resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (m ManagedSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if m.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data ManagedSecretResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := formatSecretID(data.SafeName.ValueString(), data.Name.ValueString())

	secret, err := m.client.GetManagedSecretMetadata(data.SafeName.ValueString(), data.Name.ValueString())
	if err != nil {
		handleSecretReadError(ctx, resp, "managed secret", id, err)
		return
	}

	if err := parseManagedSecretResponse(ctx, secret, &data); err != nil {
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to parse read managed secret response, got error: %s", sanitizeServerText(err.Error())))
		return
	}
	tflog.Trace(ctx, "read managed secret resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (m ManagedSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if m.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var plan, state ManagedSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	// value_wo is write-only, so it is only present in the config, never in the plan
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("value_wo"), &plan.ValueWO)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateManagedSecretFields(&plan, &resp.Diagnostics)
	annotations := mapAsStringMap(ctx, plan.Annotations, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	safeName, name := plan.SafeName.ValueString(), plan.Name.ValueString()
	id := formatSecretID(safeName, name)

	metadataChanged, valueChanged := detectManagedSecretChanges(&plan, &state)
	if !metadataChanged && !valueChanged {
		// nothing to send to the server: keep the computed values from the state, as they are unknown in the plan
		plan.Id, plan.Version, plan.CreatedAt, plan.LastUpdated, plan.Replicated =
			state.Id, state.Version, state.CreatedAt, state.LastUpdated, state.Replicated
		plan.ValueWO = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}

	updated, err := m.client.ReplaceManagedSecret(safeName, name, buildManagedSecretUpdate(&plan, annotations, valueChanged))
	if err != nil {
		AddSecretUpdateError(&resp.Diagnostics, "managed secret", id, err)
		return
	}

	if err := parseManagedSecretResponse(ctx, updated, &plan); err != nil {
		AddUpdatedButUnparsedError(&resp.Diagnostics, "managed secret", id, err)
		return
	}
	// write-only values must never be persisted to the state
	plan.ValueWO = types.StringNull()
	tflog.Trace(ctx, "updated managed secret resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (m ManagedSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if m.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	deleteSecret(ctx, m.client, req, resp, "managed", "managed secret")
}

func (m ManagedSecretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSecretState(ctx, req, resp, "managed secret")
}

func validateManagedSecretFields(data *ManagedSecretResourceModel, diags *diag.Diagnostics) {
	ValidateNonBlank(data.Name, diags, "Secret name")
	ValidateNonBlank(data.SafeName, diags, "Safe name")
	ValidateNonBlank(data.MimeType, diags, "MIME type")
	ValidateNonBlank(data.ValueWO, diags, "Secret value")
	ValidateMapElementsNonBlank(data.Annotations, diags, "Secret annotations")
}

// detectManagedSecretChanges reports which parts of the secret have changed: the metadata (MIME type and annotations)
// when it differs from the state, and the value when the config has value_wo and value_wo_version differs from the state.
// plan.ValueWO must hold the value from the config, since write-only values are not part of the plan.
func detectManagedSecretChanges(plan, state *ManagedSecretResourceModel) (metadataChanged, valueChanged bool) {
	metadataChanged = !plan.MimeType.Equal(state.MimeType) || !plan.Annotations.Equal(state.Annotations)
	valueChanged = !plan.ValueWO.IsNull() && !plan.ValueWOVersion.Equal(state.ValueWOVersion)
	return metadataChanged, valueChanged
}

// buildManagedSecretUpdate builds the request body for ReplaceManagedSecret from the full plan.
// ReplaceManagedSecret is a full replacement: MIME type and annotations left empty here are omitted from the body, which clears them on the server.
// The value is only sent when includeValue is set, otherwise the server keeps the existing one.
func buildManagedSecretUpdate(data *ManagedSecretResourceModel, annotations map[string]string, includeValue bool) conjurapi.ManagedSecretUpdate {
	update := conjurapi.ManagedSecretUpdate{MimeType: data.MimeType.ValueString(), Annotations: annotations}
	if includeValue {
		update.Value = data.ValueWO.ValueString()
	}
	return update
}

// parseManagedSecretResponse copies a server response into data. data.SafeName and data.Name must already hold the requested values.
// The ID is built from them, and the name and safe in the response are not read. data is left untouched when an error is returned.
func parseManagedSecretResponse(ctx context.Context, secret *conjurapi.ManagedSecret, data *ManagedSecretResourceModel) error {
	if secret == nil {
		return fmt.Errorf("the response is empty")
	}
	safeName, name := data.SafeName.ValueString(), data.Name.ValueString()

	annotations, err := secretAnnotationsFromResponse(ctx, secret.Annotations)
	if err != nil {
		return err
	}

	replicated := secret.Replicated
	if replicated == nil && secret.Safe != nil {
		replicated = &secret.Safe.Replicated
	}
	if replicated != nil {
		data.Replicated = types.BoolValue(*replicated)
	} else if data.Replicated.IsUnknown() {
		data.Replicated = types.BoolNull()
	}

	data.Id = types.StringValue(formatSecretID(safeName, name))
	data.MimeType = emptyStringAsNull(secret.MimeType)
	data.Annotations = annotations
	data.Version = types.Int32Value(int32(secret.Version))
	data.CreatedAt = emptyStringAsNull(secret.CreatedAt)
	data.LastUpdated = emptyStringAsNull(secret.LastUpdated)
	return nil
}
