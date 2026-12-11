package coreonly_test

// V12 fix round 1 (correctness nit 5): without a provider no indicator kind
// is registered, and the core's JSON Schema stays a valid JSON Schema
// (draft 2020-12): no applicator array such as an indicator's oneOf is
// empty, which the specification forbids, and every local $ref resolves.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestTheCoreSchemaIsValidWithoutAnIndicatorKind(t *testing.T) {
	if kinds := definition.Registered().Indicators; len(kinds) != 0 {
		t.Fatalf("Registered().Indicators without a provider = %q, want none", kinds)
	}
	encoded, err := definition.Schema()
	if err != nil {
		t.Fatalf("Schema() error = %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(encoded, &schema); err != nil {
		t.Fatalf("Schema() is not JSON: %v", err)
	}
	defs, _ := schema["$defs"].(map[string]any)
	for _, problem := range schemaProblems(schema, defs, "$") {
		t.Error(problem)
	}
}

// nonEmptyArrays are the keywords whose value must be a non-empty array.
var nonEmptyArrays = []string{"oneOf", "anyOf", "allOf", "prefixItems", "enum"}

// schemaProblems returns where schema breaks the rules above.
func schemaProblems(schema any, defs map[string]any, at string) []string {
	var problems []string
	switch value := schema.(type) {
	case map[string]any:
		for key, member := range value {
			if slices.Contains(nonEmptyArrays, key) {
				if items, ok := member.([]any); !ok || len(items) == 0 {
					problems = append(problems, fmt.Sprintf("%s.%s = %v, want a non-empty array", at, key, member))
				}
			}
			if key == "$ref" {
				reference, _ := member.(string)
				name, local := strings.CutPrefix(reference, "#/$defs/")
				if _, resolved := defs[name]; !local || !resolved {
					problems = append(problems, fmt.Sprintf("%s.$ref = %q, want a $defs member", at, reference))
				}
			}
			problems = append(problems, schemaProblems(member, defs, at+"."+key)...)
		}
	case []any:
		for index, item := range value {
			problems = append(problems, schemaProblems(item, defs, fmt.Sprintf("%s[%d]", at, index))...)
		}
	}
	return problems
}
