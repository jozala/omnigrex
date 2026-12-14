package definition

import (
	"encoding/json"
	"strings"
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

// A value that matches several alternatives is explained by the members the
// alternatives require, also those required beside a $ref.
func TestEvaluateExplainsSeveralMatchesWithTheMembersRequiredBesideARef(t *testing.T) {
	object := func(member string) map[string]any {
		return map[string]any{"type": "object", "properties": map[string]any{member: map[string]any{"type": "string"}}}
	}
	root := map[string]any{"$defs": map[string]any{"named": object("name"), "tagged": object("tag")}}
	schema := map[string]any{"oneOf": []any{
		map[string]any{"$ref": "#/$defs/named", "required": []any{"name"}},
		map[string]any{"$ref": "#/$defs/tagged", "required": []any{"tag"}},
	}}
	err := evaluate(root, schema, map[string]any{"name": "x", "tag": "y"}, "")
	if err == nil || !strings.Contains(err.Error(), "it has the members name, tag, of which it may have only one") {
		t.Errorf("evaluate() error = %v, want the members name and tag named", err)
	}
}
