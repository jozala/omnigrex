package definition

import (
	"encoding/json"
	"testing"
)

// A keyword beside a $ref applies with the schema the $ref names (draft
// 2020-12, which the published schema declares), also in an alternative of
// oneOf. The generated schema has no such keyword today, so this pins the
// validator to the draft before a generator change relies on it.
func TestEvaluateAppliesKeywordsBesideARefInOneOf(t *testing.T) {
	root := map[string]any{
		"$defs": map[string]any{
			"named": map[string]any{
				"type":       "object",
				"properties": map[string]any{"name": map[string]any{"type": "string"}},
			},
		},
	}
	schema := map[string]any{"oneOf": []any{
		map[string]any{"$ref": "#/$defs/named", "required": []any{"name"}},
		map[string]any{"type": "string"},
	}}
	for _, tc := range []struct {
		name  string
		value any
		valid bool
	}{
		{"an object with the member the sibling requires", map[string]any{"name": "x"}, true},
		{"an object without the member the sibling requires", map[string]any{}, false},
		{"the other alternative", "x", true},
		{"a value of neither alternative", json.Number("1"), false},
	} {
		if err := evaluate(root, schema, tc.value, "$"); (err == nil) != tc.valid {
			t.Errorf("%s: evaluate(%v) error = %v, want valid %t", tc.name, tc.value, err, tc.valid)
		}
	}
}
