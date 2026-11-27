package provider

import (
	"fmt"
	"strings"

	"github.com/cyberark/terraform-provider-conjur/internal/conjur/api"
)

// fullyQualifiedID returns "<account>:<kind>:<identifier>" for use with api.ClientV2 methods
// that parse IDs by splitting on colons.
// The account must always be explicit: a colon inside identifier (e.g. a SPIFFE ID's
// "spiffe://") would otherwise be misread as the account/kind delimiter by conjur-api-go's
// unopinionatedParseID, which treats the first two colons as delimiters.
func fullyQualifiedID(client api.ClientV2, kind, identifier string) string {
	return client.GetConfig().Account + ":" + kind + ":" + identifier
}

// branchQualifiedID returns "<branch>/<name>", the identifier form used by the Conjur APIs.
func branchQualifiedID(branch, name string) string {
	return branch + "/" + name
}

// formatSafeID builds the resource id and import id, "<type>/<name>".
func formatSafeID(safeType, name string) string {
	return safeType + "/" + name
}

// parseSafeID splits an import id on the first '/'. A type never contains '/'; the name may.
// Only the shape is checked here; the server validates everything else.
func parseSafeID(id string) (string, string, error) {
	safeType, name, found := strings.Cut(id, "/")
	if !found || safeType == "" || name == "" {
		return "", "", fmt.Errorf(`expected "<type>/<name>", e.g. "managed/my-safe"`)
	}
	return safeType, name, nil
}

// formatSecretID builds the resource id and import id of a secret that lives in a safe, "<safe_name>/<name>".
func formatSecretID(safeName, name string) string {
	return safeName + "/" + name
}

// parseSecretID splits the import id of a secret that lives in a safe on the last '/'. A secret name never contains '/'; the safe name may.
// Only the shape is checked here; the server validates everything else.
func parseSecretID(id string) (string, string, error) {
	i := strings.LastIndex(id, "/")
	if i <= 0 || i == len(id)-1 {
		return "", "", fmt.Errorf(`expected "<safe_name>/<name>", e.g. "my-safe/my-secret"`)
	}
	return id[:i], id[i+1:], nil
}

// joinPath returns "<parent>/<leaf>" with surrounding slashes trimmed from both parts, or just leaf when parent is empty.
func joinPath(parent, leaf string) string {
	parent = strings.Trim(parent, "/")
	leaf = strings.Trim(leaf, "/")
	if parent == "" {
		return leaf
	}
	return parent + "/" + leaf
}

// splitParentAndName trims surrounding slashes from id and splits it on the last '/' into parent and name; with no '/' the parent is empty.
func splitParentAndName(id string) (string, string) {
	id = strings.Trim(id, "/")
	idx := strings.LastIndex(id, "/")
	if idx < 0 {
		return "", id
	}
	return id[:idx], id[idx+1:]
}

// joinResourceID returns "<branch>/<name>" with slashes trimmed from branch, or just name when branch is empty.
func joinResourceID(branch, name string) string {
	branch = strings.Trim(branch, "/")
	if branch == "" {
		return name
	}
	return branch + "/" + name
}

// splitKindQualifiedID splits "<kind>/<branch>/<name>" on every '/' into kind, branch and name; branch is empty when there are only two segments. Segments are not trimmed.
func splitKindQualifiedID(fullID string) (kind, branch, name string, err error) {
	segments := strings.Split(fullID, "/")
	if len(segments) < 2 {
		// At minimum, we expect kind + name
		return "", "", "", fmt.Errorf("invalid Secrets Manager ID: %s. Expected at least kind/name", fullID)
	}

	kind = segments[0]
	name = segments[len(segments)-1]
	if len(segments) > 2 {
		branch = strings.Join(segments[1:len(segments)-1], "/")
	} else {
		branch = ""
	}
	return kind, branch, name, nil
}

// groupMemberIDSeparator separates the parts of a membership id, "<group_id>:<member_kind>:<member_id>".
const groupMemberIDSeparator = ":"

// splitGroupMemberID splits a membership id into group id, member kind and member id; all three must be non-empty.
func splitGroupMemberID(id string) (string, string, string, error) {
	parts := strings.Split(id, groupMemberIDSeparator)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", fmt.Errorf("expected 'group_id:member_kind:member_id'")
	}
	return parts[0], parts[1], parts[2], nil
}

// splitServerGroupID splits "<trust_domain_name>/<server_group_name>".
func splitServerGroupID(id string) (trustDomainName, serverGroupName string, err error) {
	parts, err := splitSWAID(id, 2, "trust_domain_name/server_group_name")
	if err != nil {
		return "", "", err
	}
	return parts[0], parts[1], nil
}
