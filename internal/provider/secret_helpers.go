package provider

import (
	"context"
	"fmt"

	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// secretIDAttribute is the schema of the computed "id" attribute, "<safe_name>/<name>".
func secretIDAttribute(noun string) schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("Provider-computed %s identifier, in the form `<safe_name>/<name>`.", noun),
		Computed:            true,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
		},
	}
}

// secretNameAttribute is the schema of the required "name" attribute, which forces a replacement when changed.
func secretNameAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The name of the secret. Changing it causes the existing secret to be deleted, and a new one to be created.",
		Required:            true,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.RequiresReplace(),
		},
	}
}

// secretSafeNameAttribute is the schema of the required "safe_name" attribute, which forces a replacement when changed.
func secretSafeNameAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The name of the safe where the secret is stored. Changing it causes the existing secret to be deleted, and a new one to be created.",
		Required:            true,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.RequiresReplace(),
		},
	}
}

// secretAnnotationsAttribute is the schema of the optional "annotations" attribute. Since the server always normalizes missing/empty annotations
// to an empty map, the same normalization is applied in the provider, defaulting to an empty map[string]attr.Value{}.
func secretAnnotationsAttribute() schema.Attribute {
	return schema.MapAttribute{
		MarkdownDescription: "Key-value annotations for the secret. Keys/values must not be empty or whitespace-only. Values cannot be null. " +
			"Server-set annotations are not reflected in the responses from Secrets Manager (authenticator configurations and other system-provided annotations).",
		Optional:    true,
		Computed:    true,
		ElementType: types.StringType,
		Default:     mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
	}
}

// secretCreatedAtAttribute is the schema of the computed "created_at" attribute.
func secretCreatedAtAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The creation timestamp of the secret. This is a read-only string value, populated from every server response.",
		Computed:            true,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
		},
	}
}

// AddSecretCreateError reports a failed create request with special handling/error messages for response decode and conflict errors.
func AddSecretCreateError(d *diag.Diagnostics, noun, id string, err error) {
	if isResponseDecodeErr(err) {
		AddCreatedButUnparsedError(d, noun, id, err)
		return
	}
	if isConflictErr(err) {
		d.AddError("Secret Already Exists", fmt.Sprintf("A %s %q already exists in Secrets Manager. "+
			"To manage it with Terraform, import it with `terraform import <resource address> %q`.", noun, id, id))
		return
	}
	d.AddError("Client Error", fmt.Sprintf("Unable to create %s, got error: %s", noun, serverErrorDetail(err)))
}

// AddSecretUpdateError reports a failed update request with special handling/error messages for response decode and missing secret errors.
func AddSecretUpdateError(d *diag.Diagnostics, noun, id string, err error) {
	if isResponseDecodeErr(err) {
		AddUpdatedButUnparsedError(d, noun, id, err)
		return
	}
	if isNotFoundErr(err) {
		d.AddError("Secret Not Found", fmt.Sprintf("The %s %q no longer exists in Secrets Manager, so it cannot be updated. "+
			"Run `terraform apply -refresh-only` to remove it from the state, then apply again if you wish to recreate it.", noun, id))
		return
	}
	d.AddError("Client Error", fmt.Sprintf("Unable to update %s, got error: %s", noun, serverErrorDetail(err)))
}

// handleSecretReadError reports a failed read request: a secret which no longer exists is removed from the state with a warning, any other error is a client error.
func handleSecretReadError(ctx context.Context, resp *resource.ReadResponse, noun, id string, err error) {
	if isNotFoundErr(err) {
		AddNotFoundRemovedWarning(&resp.Diagnostics, noun, id)
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to read %s, got error: %s", noun, serverErrorDetail(err)))
}

// deleteSecret deletes the secret identified by the safe_name and name of the state, from the safes of the given type. A secret which is already gone only produces a warning.
func deleteSecret(ctx context.Context, client api.ClientV2, req resource.DeleteRequest, resp *resource.DeleteResponse, safeType, noun string) {
	var safeName, name types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("safe_name"), &safeName)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &name)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := formatSecretID(safeName.ValueString(), name.ValueString())

	if err := client.DeleteSecret(safeType, safeName.ValueString(), name.ValueString()); err != nil {
		if isNotFoundErr(err) {
			AddAlreadyDeletedWarning(&resp.Diagnostics, noun, id)
			return
		}
		resp.Diagnostics.AddError("Client Error", fmt.Sprintf("Unable to delete %s, got error: %s", noun, serverErrorDetail(err)))
		return
	}
	tflog.Trace(ctx, fmt.Sprintf("deleted %s resource", noun))
}

// importSecretState sets the id, safe_name and name attributes from the import ID, "<safe_name>/<name>".
func importSecretState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, noun string) {
	safeName, name, err := parseSecretID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("The %s import ID %q is invalid: %s.", noun, req.ID, err))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("safe_name"), safeName)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
}

// secretAnnotationsFromResponse converts the annotations of a response to the value for the state. A response without annotations always becomes an empty map, never null, as the server does not distinguish them and the attribute defaults to an empty map.
func secretAnnotationsFromResponse(ctx context.Context, respAnnotations map[string]string) (types.Map, error) {
	var diags diag.Diagnostics
	annotations := stringMapAsMap(ctx, respAnnotations, types.MapValueMust(types.StringType, map[string]attr.Value{}), &diags)
	if diags.HasError() {
		return types.MapNull(types.StringType), fmt.Errorf("building annotations map value: %v", diags)
	}
	return annotations, nil
}
