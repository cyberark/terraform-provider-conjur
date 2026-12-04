package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAnnotationKeysToRemove(t *testing.T) {
	tests := []struct {
		name  string
		state map[string]string
		plan  map[string]string
		want  []string
	}{
		{name: "both nil", state: nil, plan: nil, want: nil},
		{name: "nil state", state: nil, plan: map[string]string{"a": "1"}, want: nil},
		{name: "empty state", state: map[string]string{}, plan: map[string]string{"a": "1"}, want: nil},
		{name: "nil plan removes all, sorted", state: map[string]string{"c": "3", "a": "1", "b": "2"}, plan: nil, want: []string{"a", "b", "c"}},
		{name: "empty plan removes all", state: map[string]string{"a": "1"}, plan: map[string]string{}, want: []string{"a"}},
		{name: "no overlap", state: map[string]string{"z": "1", "y": "2"}, plan: map[string]string{"a": "1"}, want: []string{"y", "z"}},
		{name: "full overlap, values changed", state: map[string]string{"a": "1", "b": "2"}, plan: map[string]string{"a": "10", "b": "20"}, want: nil},
		{name: "partial overlap", state: map[string]string{"a": "1", "b": "2", "c": "3"}, plan: map[string]string{"b": "2"}, want: []string{"a", "c"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, annotationKeysToRemove(tt.state, tt.plan))
		})
	}
}

func TestAnnotationsNeedPatch(t *testing.T) {
	tests := []struct {
		name  string
		state map[string]string
		plan  map[string]string
		want  bool
	}{
		{name: "both nil", state: nil, plan: nil, want: false},
		{name: "nil to empty", state: nil, plan: map[string]string{}, want: false},
		{name: "empty to nil", state: map[string]string{}, plan: nil, want: false},
		{name: "unchanged", state: map[string]string{"a": "1"}, plan: map[string]string{"a": "1"}, want: false},
		{name: "removal only", state: map[string]string{"a": "1", "b": "2"}, plan: map[string]string{"a": "1"}, want: false},
		{name: "all removed", state: map[string]string{"a": "1"}, plan: nil, want: false},
		{name: "key added to nil state", state: nil, plan: map[string]string{"a": "1"}, want: true},
		{name: "key added", state: map[string]string{"a": "1"}, plan: map[string]string{"a": "1", "b": "2"}, want: true},
		{name: "value changed", state: map[string]string{"a": "1"}, plan: map[string]string{"a": "2"}, want: true},
		{name: "value changed to empty string", state: map[string]string{"a": "1"}, plan: map[string]string{"a": ""}, want: true},
		{name: "no overlap", state: map[string]string{"a": "1"}, plan: map[string]string{"b": "1"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, annotationsNeedPatch(tt.state, tt.plan))
		})
	}
}
