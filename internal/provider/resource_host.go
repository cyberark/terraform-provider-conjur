package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/cyberark/conjur-api-go/conjurapi"
	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                   = &HostResource{}
	_ resource.ResourceWithConfigure      = &HostResource{}
	_ resource.ResourceWithValidateConfig = &HostResource{}
)

func NewHostResource() resource.Resource {
	return &HostResource{
		resourceBase[api.ClientV2]{
			conjurComponent(
				"conjur_host",
				CapabilityWorkloadAuthnDescriptors,
			),
		},
	}
}

// HostResource defines the resource implementation.
type HostResource struct {
	resourceBase[api.ClientV2]
}

// HostResourceModel describes the resource data model.
type HostResourceModel struct {
	Name             types.String `tfsdk:"name"`
	Branch           types.String `tfsdk:"branch"`
	Type             types.String `tfsdk:"type"`
	Owner            types.Object `tfsdk:"owner"`
	RestrictedTo     types.List   `tfsdk:"restricted_to"`
	AuthnDescriptors types.List   `tfsdk:"authn_descriptors"`
	Annotations      types.Map    `tfsdk:"annotations"`
}

type HostOwnerModel struct {
	Kind types.String `tfsdk:"kind"`
	ID   types.String `tfsdk:"id"`
}

type HostAuthnDescriptor struct {
	Type      types.String `tfsdk:"type"`
	ServiceID types.String `tfsdk:"service_id"`
	Data      types.Map    `tfsdk:"data"`
}

func (r *HostResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CyberArk Secrets Manager host resource",

		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the host",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"branch": schema.StringAttribute{
				MarkdownDescription: "The policy branch of the host",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "The host type",
				Optional:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"owner": schema.SingleNestedAttribute{
				MarkdownDescription: "Owner of the host. Deprecated: the API no longer accepts it, so it is ignored.",
				DeprecationMessage:  "The Secrets Manager API no longer accepts an owner for a host, so this attribute is ignored. Remove it from the configuration.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{
						MarkdownDescription: "Owner kind (user, group, etc.)",
						Optional:            true,
					},
					"id": schema.StringAttribute{
						MarkdownDescription: "Owner identifier",
						Optional:            true,
					},
				},
			},
			"restricted_to": schema.ListAttribute{
				MarkdownDescription: "List of CIDR blocks the host is restricted to. Deprecated: the API no longer accepts it, so it is ignored.",
				DeprecationMessage:  "The Secrets Manager API no longer accepts restricted_to for a host, so this attribute is ignored. Remove it from the configuration.",
				ElementType:         types.StringType,
				Optional:            true,
			},
			"authn_descriptors": schema.ListNestedAttribute{
				MarkdownDescription: "List of authentication descriptors for the host. A host without descriptors is valid, but it can't authenticate until one is added. Adding or removing descriptors, or changing a descriptor's `data`, is applied in place through the descriptor routes rather than replacing the host.",
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							MarkdownDescription: "Type of authentication",
							Required:            true,
						},
						"service_id": schema.StringAttribute{
							MarkdownDescription: "Service ID for the authentication type",
							Optional:            true,
						},
						"data": schema.MapAttribute{
							MarkdownDescription: "Map of keys to expected values for the authentication descriptor (e.g. JWT claim names to expected claim values, or other authenticator-specific data), sent to the API as-is. To specify multiple values for a single key (e.g. a JWT `aud` claim that must match more than one audience), use a JSON array string, e.g. `jsonencode([\"app1\", \"app2\"])`; any other value is sent to the API as a single scalar string.",
							ElementType:         types.StringType,
							Optional:            true,
						},
					},
				},
			},
			"annotations": schema.MapAttribute{
				MarkdownDescription: "Key-value annotations for the host. Keys must not be empty or contain a `.` or `..` path segment.",
				Optional:            true,
				ElementType:         types.StringType,
				Validators: []validator.Map{
					mapvalidator.KeysAre(stringvalidator.LengthAtLeast(1), noDotSegmentsValidator{}),
				},
			},
		},
	}
}

func (r *HostResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data HostResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ValidateNonBlank(data.Name, &resp.Diagnostics, "Host name")
	ValidateBranch(data.Branch, &resp.Diagnostics, "branch")

	// A host without authn descriptors is valid: it can't authenticate until one is added.
	// An unknown list (e.g. built by a dynamic expression) can't be checked yet.
	if data.AuthnDescriptors.IsUnknown() {
		return
	}
	descriptors := modelsFromList[HostAuthnDescriptor](ctx, data.AuthnDescriptors, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Validate each descriptor's type is set.
	for i, descriptor := range descriptors {
		if descriptor.Type.ValueString() == "" {
			resp.Diagnostics.AddError(
				"Invalid authn_descriptors",
				fmt.Sprintf("authn_descriptors[%d] is missing a type.", i),
			)
		}
	}
}

func (r *HostResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data HostResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	newHost := r.buildHostPayload(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	hostID := branchQualifiedID(data.Branch.ValueString(), data.Name.ValueString())
	_, err := r.client.CreateWorkload(*newHost)
	if err != nil {
		AddClientError(&resp.Diagnostics, "create", "host", hostID, err)
		return
	}

	// The workload body carries no descriptors: each one has its own route.
	models := modelsFromList[HostAuthnDescriptor](ctx, data.AuthnDescriptors, &resp.Diagnostics)
	descriptors := authnDescriptorsToAPI(ctx, data.AuthnDescriptors, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	for i, descriptor := range descriptors {
		// The API key an api_key descriptor returns is deliberately ignored.
		if _, err := r.client.AddAuthnDescriptor(hostID, descriptor); err != nil {
			AddClientError(&resp.Diagnostics, "add authn descriptor to", "host", hostID, err)
			// The host exists, so keep it in state with the descriptors that were added.
			resp.Diagnostics.Append(r.setStateWithDescriptors(ctx, &resp.State, data, models[:i])...)
			return
		}
	}

	tflog.Trace(ctx, "created host resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *HostResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data HostResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hostID := fullyQualifiedID(r.client, "host", branchQualifiedID(data.Branch.ValueString(), data.Name.ValueString()))
	exists, err := r.client.RoleExists(hostID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading Secrets Manager host",
			fmt.Sprintf("Unable to check if host %q exists: %s", hostID, err),
		)
		return
	}

	// Remove the host if it has been removed from Conjur (or is inaccessible to the provider)
	if !exists {
		AddNotFoundRemovedWarning(&resp.Diagnostics, "host", hostID)
		resp.State.RemoveResource(ctx)
		return
	}

	// Assume state is unchanged since there isn't full read support via the APIs
	tflog.Trace(ctx, "read host resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Update applies annotations and authn_descriptors changes in place, in this order:
// removed annotation keys are deleted one by one, a single PATCH carries the
// planned annotations when a key was added or changed, then descriptors are
// matched by (type, service_id): the ones no longer planned are deleted, new ones
// added, and ones whose data changed replaced. All other attributes require
// replacement, per the schema's plan modifiers. If a step fails, state holds what
// was applied up to then.
func (r *HostResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data, prior HostResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hostID := branchQualifiedID(data.Branch.ValueString(), data.Name.ValueString())
	priorAnnotations := mapAsStringMap(ctx, prior.Annotations, &resp.Diagnostics)
	plannedAnnotations := mapAsStringMap(ctx, data.Annotations, &resp.Diagnostics)
	planned := authnDescriptorsToAPI(ctx, data.AuthnDescriptors, &resp.Diagnostics)
	plannedModels := modelsFromList[HostAuthnDescriptor](ctx, data.AuthnDescriptors, &resp.Diagnostics)
	current := authnDescriptorsToAPI(ctx, prior.AuthnDescriptors, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// applied and appliedAnnotations track what the API holds as the steps succeed, so a failure leaves state accurate.
	applied := modelsFromList[HostAuthnDescriptor](ctx, prior.AuthnDescriptors, &resp.Diagnostics)
	appliedAnnotations := maps.Clone(priorAnnotations)

	fail := func() {
		partial := data
		annotations, diags := types.MapValueFrom(ctx, types.StringType, appliedAnnotations)
		resp.Diagnostics.Append(diags...)
		partial.Annotations = annotations
		resp.Diagnostics.Append(r.setStateWithDescriptors(ctx, &resp.State, partial, applied)...)
	}

	var alreadyAbsent []string
	for _, key := range annotationKeysToRemove(priorAnnotations, plannedAnnotations) {
		err := r.client.DeleteAnnotation(conjurapi.AnnotationKindWorkload, hostID, key)
		if err != nil && !isNotFoundErr(err) {
			resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to remove annotation %q from host %q: %s", key, hostID, serverErrorDetail(err)))
			fail()
			return
		}
		if err != nil {
			alreadyAbsent = append(alreadyAbsent, key)
		}
		delete(appliedAnnotations, key)
	}
	if len(alreadyAbsent) > 0 {
		resp.Diagnostics.AddWarning("Annotations Already Absent", fmt.Sprintf("The following annotations were already absent from host %q, so there was nothing to remove: %s. They may have been removed outside Terraform, or the host may no longer exist.", hostID, quotedList(alreadyAbsent)))
	}

	// PATCH merges annotations and can't express removals, hence the deletes above.
	if annotationsNeedPatch(priorAnnotations, plannedAnnotations) {
		if _, err := r.client.UpdateWorkload(hostID, conjurapi.WorkloadFields{Annotations: plannedAnnotations}); err != nil {
			AddClientError(&resp.Diagnostics, "update", "host", hostID, err)
			fail()
			return
		}
		appliedAnnotations = maps.Clone(plannedAnnotations)
	}

	currentByKey := map[string]conjurapi.AuthnDescriptor{}
	for _, d := range current {
		currentByKey[authnDescriptorKey(d)] = d
	}
	plannedKeys := map[string]bool{}
	for _, d := range planned {
		plannedKeys[authnDescriptorKey(d)] = true
	}

	descriptorFail := func(action string, err error) {
		AddClientError(&resp.Diagnostics, action, "host", hostID, err)
		fail()
	}

	var descriptorsAlreadyAbsent []string
	for _, d := range current {
		if plannedKeys[authnDescriptorKey(d)] {
			continue
		}
		if err := r.client.DeleteAuthnDescriptor(hostID, d); err != nil {
			if !isNotFoundErr(err) {
				descriptorFail("delete authn descriptor from", err)
				return
			}
			descriptorsAlreadyAbsent = append(descriptorsAlreadyAbsent, fmt.Sprintf("%s/%s", d.Type, d.ServiceID))
		}
		applied = slices.DeleteFunc(applied, func(m HostAuthnDescriptor) bool { return hostDescriptorKey(m) == authnDescriptorKey(d) })
	}

	if len(descriptorsAlreadyAbsent) > 0 {
		resp.Diagnostics.AddWarning("Authn Descriptors Already Absent", fmt.Sprintf("The following authn descriptors (type/service_id) were already absent from host %q, so there was nothing to delete: %s. They may have been removed outside Terraform.", hostID, quotedList(descriptorsAlreadyAbsent)))
	}

	for i, d := range planned {
		if _, exists := currentByKey[authnDescriptorKey(d)]; exists {
			continue
		}
		// The API key an api_key descriptor returns is deliberately ignored.
		if _, err := r.client.AddAuthnDescriptor(hostID, d); err != nil {
			descriptorFail("add authn descriptor to", err)
			return
		}
		applied = append(applied, plannedModels[i])
	}

	for i, d := range planned {
		old, exists := currentByKey[authnDescriptorKey(d)]
		if !exists || reflect.DeepEqual(old.Data, d.Data) {
			continue
		}
		if _, err := r.client.ReplaceAuthnDescriptor(hostID, d); err != nil {
			descriptorFail("replace authn descriptor of", err)
			return
		}
		for j := range applied {
			if hostDescriptorKey(applied[j]) == authnDescriptorKey(d) {
				applied[j] = plannedModels[i]
			}
		}
	}

	tflog.Trace(ctx, "updated host resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// setStateWithDescriptors saves the model with the given descriptors in place of the planned ones.
func (r *HostResource) setStateWithDescriptors(ctx context.Context, state *tfsdk.State, data HostResourceModel, descriptors []HostAuthnDescriptor) diag.Diagnostics {
	if len(descriptors) == 0 && data.AuthnDescriptors.IsNull() {
		return state.Set(ctx, &data)
	}
	list, diags := types.ListValueFrom(ctx, data.AuthnDescriptors.ElementType(ctx), descriptors)
	if diags.HasError() {
		return diags
	}
	data.AuthnDescriptors = list
	return state.Set(ctx, &data)
}

// authnDescriptorKey identifies a descriptor on a workload: the API addresses it by type and service ID.
func authnDescriptorKey(d conjurapi.AuthnDescriptor) string {
	return d.Type + "\x00" + d.ServiceID
}

func hostDescriptorKey(m HostAuthnDescriptor) string {
	return m.Type.ValueString() + "\x00" + m.ServiceID.ValueString()
}

func (r *HostResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		AddProviderClientNotConfiguredWarning(&resp.Diagnostics)
		return
	}
	var data HostResourceModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.client.DeleteWorkload(branchQualifiedID(data.Branch.ValueString(), data.Name.ValueString()))
	if err != nil {
		AddClientError(&resp.Diagnostics, "delete", "host", branchQualifiedID(data.Branch.ValueString(), data.Name.ValueString()), err)
		return
	}

	tflog.Trace(ctx, "deleted host resource")
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// buildHostPayload maps the resource model to the workload body. Authn descriptors
// are not part of it: they are added through their own routes after the workload
// exists. Conversion failures are reported through diagnostics; callers must check
// it before using the result.
func (r *HostResource) buildHostPayload(ctx context.Context, data *HostResourceModel, diagnostics *diag.Diagnostics) *conjurapi.Workload {
	host := conjurapi.Workload{
		Name:   data.Name.ValueString(),
		Branch: data.Branch.ValueString(),
	}

	if isSet(data.Type) {
		host.Type = data.Type.ValueString()
	}

	if anns := mapAsStringMap(ctx, data.Annotations, diagnostics); len(anns) > 0 {
		host.Annotations = anns
	}

	return &host
}

// authnDescriptorsToAPI maps the resource model's authn_descriptors to the API's
// AuthnDescriptor type, used by Create and Update to call the descriptor routes.
func authnDescriptorsToAPI(ctx context.Context, list types.List, diagnostics *diag.Diagnostics) []conjurapi.AuthnDescriptor {
	descriptors := modelsFromList[HostAuthnDescriptor](ctx, list, diagnostics)
	authnDescriptors := make([]conjurapi.AuthnDescriptor, len(descriptors))
	for i, v := range descriptors {
		descriptor := conjurapi.AuthnDescriptor{
			Type: v.Type.ValueString(),
		}

		if v.ServiceID.ValueString() != "" {
			descriptor.ServiceID = v.ServiceID.ValueString()
		}

		if dataMap := mapAsStringMap(ctx, v.Data, diagnostics); len(dataMap) > 0 {
			// The client's AuthnDescriptor.Data is map[string]any (structure
			// varies by authenticator type). A JSON array value is decoded
			// into a []string; otherwise it is sent as-is.
			descriptorData := make(map[string]any, len(dataMap))
			for k, val := range dataMap {
				descriptorData[k] = claimValueToAPI(val)
			}
			descriptor.Data = descriptorData
		}
		authnDescriptors[i] = descriptor
	}
	return authnDescriptors
}

// claimValueToAPI decodes a JSON array string into []string, or returns the raw string.
// Values starting with "[" are parsed as JSON;
// invalid JSON or non-[]string values are returned as-is.
func claimValueToAPI(raw string) any {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "[") {
		return raw
	}

	var values []string
	if err := json.Unmarshal([]byte(trimmed), &values); err != nil {
		return raw
	}
	return values
}
