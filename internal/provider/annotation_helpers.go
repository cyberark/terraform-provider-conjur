package provider

import (
	"fmt"
	"slices"
	"strings"
)

// annotationKeysToRemove returns the keys in state that plan no longer has,
// sorted so the per-key deletes run in a deterministic order.
func annotationKeysToRemove(state, plan map[string]string) []string {
	var keys []string
	for k := range state {
		if _, ok := plan[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// quotedList renders keys as a comma-separated list of quoted strings, e.g. "a", "b".
func quotedList(keys []string) string {
	quoted := make([]string, len(keys))
	for i, k := range keys {
		quoted[i] = fmt.Sprintf("%q", k)
	}
	return strings.Join(quoted, ", ")
}

// annotationsNeedPatch reports whether plan adds a key to state or changes an
// existing key's value. Removals alone don't need a PATCH: it can't express them.
func annotationsNeedPatch(state, plan map[string]string) bool {
	for k, v := range plan {
		if old, ok := state[k]; !ok || old != v {
			return true
		}
	}
	return false
}
