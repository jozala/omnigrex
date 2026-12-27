package definition

import (
	"encoding/json"
	"testing"
)

func TestSameJSONComparesValuesAsJSON(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		left, right any
		want        bool
	}{
		"equal strings":              {"agent", "agent", true},
		"different strings":          {"agent", "github_checks", false},
		"a string and a number":      {"1", json.Number("1"), false},
		"numbers compare by value":   {json.Number("1"), json.Number("1.0"), true},
		"a Go integer and a number":  {1, json.Number("1"), true},
		"a string and a boolean":     {"true", true, false},
		"objects in any order":       {map[string]any{"a": "x", "b": 1}, map[string]any{"b": json.Number("1"), "a": "x"}, true},
		"arrays with another string": {[]any{"a"}, []any{"b"}, false},
	} {
		if got := sameJSON(tc.left, tc.right); got != tc.want {
			t.Errorf("%s: got %t, want %t", name, got, tc.want)
		}
	}
}
