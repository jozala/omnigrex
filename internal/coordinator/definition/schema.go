package definition

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Schema generates the published JSON Schema (draft 2020-12) of Definition
// format version 1 from the registries (Q7, plan section 6.5). Parse
// validates every document against this same schema before its semantic
// rules, so the two cannot drift.
func Schema() ([]byte, error) {
	encoded, err := json.MarshalIndent(generatedSchema(), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the Workflow Definition schema: %w", err)
	}
	return append(encoded, '\n'), nil
}

// generatedSchema is the schema of the registered kinds. Kinds register
// during package initialization, so it is built once, on first use.
var generatedSchema = sync.OnceValue(buildSchema)

func buildSchema() map[string]any {
	definitions := map[string]any{
		"triggers": map[string]any{
			"description": "The triggers that activate the Stage (Q4).",
			"type":        "array", "minItems": 1, "uniqueItems": true,
			"items": map[string]any{"$ref": "#/$defs/trigger"},
		},
		"trigger":  triggerSchema(),
		"outcomes": namedObjects("The named outcomes a Turn of the Stage may declare through complete_stage (Q5).", "#/$defs/outcome"),
		"outcome": closedObject(map[string]any{
			"kind": map[string]any{
				"description": "The built-in outcome kind with its Role authority and evidence contract.",
				"type":        "string", "enum": stringsAsAny(Registered().OutcomeKinds),
			},
			"ends_attempt": map[string]any{"description": "Whether the outcome moves the Attempt to COMPLETED (Q28).", "type": "boolean"},
			"actions":      actionsSchema("The actions run in order after a declaration of the outcome is consumed (Q14)."),
		}, "kind"),
		"action": actionSchema(),
	}
	var alternatives []any
	for _, name := range Registered().StageKinds {
		kind := stageKinds[name]
		properties := kind.properties()
		properties["kind"] = map[string]any{"type": "string", "enum": []any{name}}
		properties["triggers"] = map[string]any{"$ref": "#/$defs/triggers"}
		properties["outcomes"] = map[string]any{"$ref": "#/$defs/outcomes"}
		properties["on_start"] = actionsSchema("The actions run in order when the Stage's activation starts (Q19).")
		properties["status_label"] = labelSchema("The label that shows the Stage on the Issue while its activation is active (Q19).")
		properties["max_activations_per_attempt"] = map[string]any{
			"description": "How many activations of the Stage one Attempt may have pending, active, or ended with an agent-declared outcome (Q11); 1 without it.",
			"type":        "integer", "minimum": 1, "maximum": MaxActivationBudget,
		}
		properties["on_limit_exhausted"] = actionsSchema("The actions run in order once when an activation of the Stage is refused because its budget is used up, before the Work Item moves to Human Handoff (Q11, Q19).")
		required := append(slices.Clone(kind.required), "triggers", "outcomes")
		if !kind.implicit {
			required = append(required, "kind")
		}
		schema := closedObject(properties, required...)
		schema["description"] = fmt.Sprintf("A Stage of kind %s.", name)
		definitions["stage_"+name] = schema
		alternatives = append(alternatives, map[string]any{"$ref": "#/$defs/stage_" + name})
	}
	definitions["stage"] = map[string]any{"oneOf": alternatives}
	root := closedObject(map[string]any{
		"version":    map[string]any{"description": "The Definition format version.", "type": "integer", "const": Version},
		"stages":     namedObjects("The Stages of the Workflow by name.", "#/$defs/stage"),
		"on_handoff": actionsSchema("The actions run in order once whenever an Attempt of the Workflow moves to Human Handoff, whatever its cause (Q12, Q19)."),
		"on_cancel":  actionsSchema("The actions run in order once when the closure of the Work Item's Issue cancels an active Attempt of the Workflow (Q12, Q19)."),
	}, "version", "stages")
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["title"] = "Omnigrex Workflow Definition, version 1"
	root["description"] = fmt.Sprintf("One Workflow of %s/<name>%s; the file name is the Workflow name.", Directory, fileExtension)
	root["$defs"] = definitions
	return root
}

// triggerSchema is an object with exactly one member, named after a
// registered trigger kind.
func triggerSchema() map[string]any {
	properties := map[string]any{}
	for _, name := range Registered().Triggers {
		properties[name] = triggerKinds[name].value()
	}
	schema := closedObject(properties)
	schema["description"] = "One trigger: a single member named after its trigger kind."
	schema["minProperties"] = 1
	schema["maxProperties"] = 1
	return schema
}

func namedObjects(description, reference string) map[string]any {
	return map[string]any{
		"description": description,
		"type":        "object", "minProperties": 1,
		"propertyNames":        map[string]any{"type": "string", "pattern": memberName.String(), "maxLength": maxMemberNameLength},
		"additionalProperties": map[string]any{"$ref": reference},
	}
}

func closedObject(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) != 0 {
		sort.Strings(required)
		schema["required"] = stringsAsAny(required)
	}
	return schema
}

func stringsAsAny(values []string) []any {
	result := make([]any, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

// evaluate validates value, JSON data as decodeYAML returns it, against
// schema, a node of root. It implements exactly the keywords buildSchema
// uses and fails on any other, so the validator never skips part of the
// schema.
func evaluate(root, schema map[string]any, value any, at string) error {
	for _, keyword := range slices.Sorted(maps.Keys(schema)) {
		if err := evaluateKeyword(root, schema, keyword, value, at); err != nil {
			return err
		}
	}
	return nil
}

func evaluateKeyword(root, schema map[string]any, keyword string, value any, at string) error {
	switch keyword {
	case "$schema", "$defs", "title", "description", "properties", "additionalProperties":
		// Annotations, or evaluated together with properties below.
		if keyword == "properties" || keyword == "additionalProperties" {
			if _, evaluated := schema["properties"]; keyword == "additionalProperties" && evaluated {
				return nil
			}
			return evaluateMembers(root, schema, value, at)
		}
		return nil
	case "$ref":
		reference := schema["$ref"].(string)
		name, local := strings.CutPrefix(reference, "#/$defs/")
		target, found := root["$defs"].(map[string]any)[name].(map[string]any)
		if !local || !found {
			return fmt.Errorf("%s: unresolvable schema reference %s", location(at), reference)
		}
		return evaluate(root, target, value, at)
	case "type":
		if !hasType(value, schema["type"].(string)) {
			return fmt.Errorf("%s: must be of type %s", location(at), schema["type"])
		}
	case "const":
		if !sameJSON(schema["const"], value) {
			return fmt.Errorf("%s: must be %v", location(at), schema["const"])
		}
	case "enum":
		if !slices.ContainsFunc(schema["enum"].([]any), func(member any) bool { return sameJSON(member, value) }) {
			return fmt.Errorf("%s: must be one of %v", location(at), schema["enum"])
		}
	case "oneOf":
		matched := 0
		var first error
		for _, alternative := range schema["oneOf"].([]any) {
			err := evaluate(root, alternative.(map[string]any), value, at)
			if err == nil {
				matched++
			} else if first == nil {
				first = err
			}
		}
		if matched == 0 && first != nil {
			return first
		}
		if matched != 1 {
			return fmt.Errorf("%s: matches %d alternatives, want exactly one", location(at), matched)
		}
	case "required":
		if object, ok := value.(map[string]any); ok {
			for _, name := range schema["required"].([]any) {
				if _, present := object[name.(string)]; !present {
					return fmt.Errorf("%s: missing required member %s", location(at), name)
				}
			}
		}
	case "propertyNames":
		if object, ok := value.(map[string]any); ok {
			for _, name := range slices.Sorted(maps.Keys(object)) {
				if err := evaluate(root, schema["propertyNames"].(map[string]any), name, at); err != nil {
					return fmt.Errorf("%s: invalid name %q: %w", location(at), name, err)
				}
			}
		}
	case "minProperties", "maxProperties":
		if object, ok := value.(map[string]any); ok {
			if limit := schema[keyword].(int); keyword == "minProperties" && len(object) < limit || keyword == "maxProperties" && len(object) > limit {
				return fmt.Errorf("%s: must have %s %d members", location(at), strings.TrimSuffix(keyword, "Properties"), limit)
			}
		}
	case "items":
		if array, ok := value.([]any); ok {
			for index, item := range array {
				if err := evaluate(root, schema["items"].(map[string]any), item, fmt.Sprintf("%s[%d]", at, index)); err != nil {
					return err
				}
			}
		}
	case "minItems", "maxItems":
		if array, ok := value.([]any); ok {
			if limit := schema[keyword].(int); keyword == "minItems" && len(array) < limit || keyword == "maxItems" && len(array) > limit {
				return fmt.Errorf("%s: must have %s %d items", location(at), strings.TrimSuffix(keyword, "Items"), limit)
			}
		}
	case "uniqueItems":
		if array, ok := value.([]any); ok && schema["uniqueItems"].(bool) {
			for i := range array {
				for j := i + 1; j < len(array); j++ {
					if sameJSON(array[i], array[j]) {
						return fmt.Errorf("%s: duplicate item %v", location(at), array[i])
					}
				}
			}
		}
	case "minLength", "maxLength":
		if text, ok := value.(string); ok {
			length := utf8.RuneCountInString(text)
			if limit := schema[keyword].(int); keyword == "minLength" && length < limit || keyword == "maxLength" && length > limit {
				return fmt.Errorf("%s: must be at %s %d characters", location(at), map[string]string{"minLength": "least", "maxLength": "most"}[keyword], limit)
			}
		}
	case "minimum", "maximum":
		if number, ok := value.(json.Number); ok {
			rational, valid := new(big.Rat).SetString(number.String())
			limit := big.NewRat(int64(schema[keyword].(int)), 1)
			if !valid || keyword == "minimum" && rational.Cmp(limit) < 0 || keyword == "maximum" && rational.Cmp(limit) > 0 {
				return fmt.Errorf("%s: must be at %s %d", location(at), map[string]string{"minimum": "least", "maximum": "most"}[keyword], schema[keyword])
			}
		}
	case "pattern":
		if text, ok := value.(string); ok && !regexp.MustCompile(schema["pattern"].(string)).MatchString(text) {
			return fmt.Errorf("%s: %q does not match %s", location(at), text, schema["pattern"])
		}
	default:
		return fmt.Errorf("%s: unsupported schema keyword %s", location(at), keyword)
	}
	return nil
}

// evaluateMembers applies properties and additionalProperties to an object.
func evaluateMembers(root, schema map[string]any, value any, at string) error {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(object)) {
		member := at + "." + name
		if declared, found := properties[name]; found {
			if err := evaluate(root, declared.(map[string]any), object[name], member); err != nil {
				return err
			}
			continue
		}
		switch additional := schema["additionalProperties"].(type) {
		case bool:
			if !additional {
				return fmt.Errorf("%s: unknown member %s", location(at), name)
			}
		case map[string]any:
			if err := evaluate(root, additional, object[name], member); err != nil {
				return err
			}
		}
	}
	return nil
}

func location(at string) string {
	if at == "" {
		return "the document"
	}
	return strings.TrimPrefix(at, ".")
}

func hasType(value any, kind string) bool {
	switch kind {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		rational, valid := new(big.Rat).SetString(number.String())
		return valid && rational.IsInt()
	}
	return false
}

// sameJSON reports whether two JSON values are equal as JSON data, numbers
// compared by value.
func sameJSON(left, right any) bool {
	return canonicalValue(left) == canonicalValue(right)
}

func canonicalValue(value any) string {
	var decoded any
	encoded, err := json.Marshal(value)
	if err != nil || json.Unmarshal(encoded, &decoded) != nil {
		return fmt.Sprintf("%T:%v", value, value)
	}
	normalized, _ := json.Marshal(decoded)
	return string(normalized)
}
