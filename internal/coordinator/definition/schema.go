package definition

import (
	"cmp"
	"encoding/json"
	"errors"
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
	sealed.Store(true)
	definitions := map[string]any{
		"triggers": map[string]any{
			"description": "The triggers that activate the Stage (Q4).",
			"type":        "array", "minItems": 1, "uniqueItems": true,
			"items": map[string]any{"$ref": "#/$defs/trigger"},
		},
		"trigger":  triggerSchema(),
		"outcomes": namedObjects("The named outcomes a Turn of the Stage may declare through complete_stage (Q5).", "#/$defs/outcome"),
		"outcome": ClosedObject(map[string]any{
			"kind": map[string]any{
				"description": "The built-in outcome kind with its Role authority and evidence contract.",
				"type":        "string", "enum": stringsAsAny(Registered().OutcomeKinds),
			},
			"ends_attempt": map[string]any{"description": "Whether the outcome moves the Attempt to COMPLETED (Q28).", "type": "boolean"},
			"description": map[string]any{
				"description": "When a Turn declares the outcome: the Turn's prompt lists it with the outcome (Q5, Q18).",
				"type":        "string", "minLength": 1, "maxLength": MaxOutcomeDescriptionLength,
			},
			"actions": ActionsSchema("The actions run in order after a declaration of the outcome is consumed (Q14)."),
		}, "kind"),
		"action": actionSchema(),
	}
	maps.Copy(definitions, inputDefinitions())
	// Without a registered indicator kind no indicator can be declared, so
	// the schema has no indicator members, rather than an empty oneOf.
	indicators := len(Registered().Indicators) != 0
	if indicators {
		definitions["indicator"] = indicatorSchema()
	}
	var alternatives []any
	for _, name := range Registered().StageKinds {
		kind := stageKinds[name]
		properties := kind.properties()
		properties["kind"] = map[string]any{"type": "string", "enum": []any{name}}
		properties["triggers"] = map[string]any{"$ref": "#/$defs/triggers"}
		properties["outcomes"] = map[string]any{"$ref": "#/$defs/outcomes"}
		if kind.outcomes != nil {
			properties["outcomes"] = kind.outcomes()
		}
		properties["on_start"] = ActionsSchema("The actions run in order when the Stage's activation starts (Q19).")
		if indicators {
			properties[memberStatus] = indicatorReference("The indicator shown while the Stage's activation is active, which no state uses (Q19, Q31).")
		}
		if kind.budgeted {
			properties["max_activations_per_attempt"] = map[string]any{
				"description": "How many activations of the Stage one Attempt may have pending, active, or ended with an agent-declared outcome (Q11); 1 without it.",
				"type":        "integer", "minimum": 1, "maximum": MaxActivationBudget,
			}
			properties["on_limit_exhausted"] = ActionsSchema("The actions run in order once when an activation of the Stage is refused because its budget is used up, before the Work Item moves to Human Handoff (Q11, Q19); an omnigrex_event among them instead starts its subscribing Stage, once per Attempt, without a Human Handoff (M7-Q39).")
		}
		required := append(slices.Clone(kind.required), "triggers", "outcomes")
		if !kind.implicit {
			required = append(required, "kind")
		}
		schema := ClosedObject(properties, required...)
		schema["description"] = fmt.Sprintf("A Stage of kind %s.", name)
		definitions["stage_"+name] = schema
		alternatives = append(alternatives, map[string]any{"$ref": "#/$defs/stage_" + name})
	}
	definitions["stage"] = map[string]any{"oneOf": alternatives}
	members := map[string]any{
		"version":       map[string]any{"description": "The Definition format version.", "type": "integer", "const": Version},
		"stages":        namedObjects("The Stages of the Workflow by name.", "#/$defs/stage"),
		"on_handoff":    ActionsSchema("The actions run in order once whenever an Attempt of the Workflow moves to Human Handoff, whatever its cause (Q12, Q19)."),
		"on_cancel":     ActionsSchema("The actions run in order once when an active Attempt of the Workflow is cancelled by closing the Work Item or its Issue, or by the merge of its Change Proposal (Q12, Q19, UI-Q30)."),
		memberStartedBy: startedBySchema(),
		memberCloseOnMerge: map[string]any{
			"description": "Whether Omnigrex closes the Work Item after its Change Proposal was merged, by a Stage or by a person (UI-Q30); true without it.",
			"type":        "boolean",
		},
	}
	if indicators {
		members[memberStates] = statesSchema()
	}
	root := ClosedObject(members, "version", "stages")
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["title"] = "Omnigrex Workflow Definition, version 1"
	root["description"] = fmt.Sprintf("One Workflow of %s/<name>%s; the file name is the Workflow name.", Directory, fileExtension)
	root["$defs"] = definitions
	return root
}

func namedObjects(description, reference string) map[string]any {
	return map[string]any{
		"description": description,
		"type":        "object", "minProperties": 1,
		"propertyNames":        map[string]any{"type": "string", "pattern": memberName.String(), "maxLength": maxMemberNameLength},
		"additionalProperties": map[string]any{"$ref": reference},
	}
}

// ClosedObject is the JSON Schema of an object with exactly the members
// properties declares, of which required are required.
func ClosedObject(properties map[string]any, required ...string) map[string]any {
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
	// The alternatives of a schema that also declares members are evaluated
	// after its members, so an unknown or invalid member is named rather
	// than the alternatives it fails, such as an unknown input source.
	keywords := slices.SortedFunc(maps.Keys(schema), func(left, right string) int {
		return cmp.Or(cmp.Compare(boolRank(left == "oneOf"), boolRank(right == "oneOf")), strings.Compare(left, right))
	})
	for _, keyword := range keywords {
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
			return violated(at, "unresolvable schema reference %s", reference)
		}
		return evaluate(root, target, value, at)
	case "type":
		if !hasType(value, schema["type"].(string)) {
			return violated(at, "must be of type %s", schema["type"])
		}
	case "const":
		if !sameJSON(schema["const"], value) {
			return violated(at, "must be %v", schema["const"])
		}
	case "enum":
		if !slices.ContainsFunc(schema["enum"].([]any), func(member any) bool { return sameJSON(member, value) }) {
			return violated(at, "%s must be one of %v", canonicalValue(value), schema["enum"])
		}
	case "oneOf":
		alternatives := schema["oneOf"].([]any)
		matched := 0
		var closest error
		closestAgreement, closestRecognized := 0, 0
		var types, matching []string
		for _, alternative := range alternatives {
			// The alternative is evaluated whole, so a keyword beside its
			// $ref applies too (draft 2020-12), and its resolved view, with
			// the same keywords, explains a failure.
			node := alternative.(map[string]any)
			resolved := resolve(root, node)
			err := evaluate(root, node, value, at)
			if err == nil {
				matched++
				if required, named := resolved["required"].([]any); named {
					for _, name := range required {
						matching = append(matching, name.(string))
					}
				}
				continue
			}
			if kind, typed := resolved["type"].(string); typed && !hasType(value, kind) && !slices.Contains(types, kind) {
				types = append(types, kind)
			}
			// The alternative that matched the deepest part of the value,
			// then the one that agrees with more of it, and then the one
			// that declares more of its members explains the failure best:
			// the github_checks alternative of a Stage with kind:
			// github_checks, the list alternative of a list, or the literal
			// alternative of an input with a literal member.
			agreement, recognized := agreement(resolved, value), recognized(resolved, value)
			if closest == nil || depth(err) > depth(closest) || depth(err) == depth(closest) &&
				(agreement > closestAgreement || agreement == closestAgreement && recognized > closestRecognized) {
				closest, closestAgreement, closestRecognized = err, agreement, recognized
			}
		}
		if matched == 0 && len(types) == len(alternatives) {
			return violated(at, "must be of type %s", strings.Join(types, " or "))
		}
		if matched == 0 && closest != nil {
			return closest
		}
		if matched != 1 && len(matching) != 0 {
			return violated(at, "matches %d alternatives, want exactly one: it has the members %s, of which it may have only one", matched, strings.Join(matching, ", "))
		}
		if matched != 1 {
			return violated(at, "matches %d alternatives, want exactly one", matched)
		}
	case "required":
		if object, ok := value.(map[string]any); ok {
			for _, name := range schema["required"].([]any) {
				if _, present := object[name.(string)]; !present {
					return violated(at, "missing required member %s", name)
				}
			}
		}
	case "propertyNames":
		if object, ok := value.(map[string]any); ok {
			for _, name := range slices.Sorted(maps.Keys(object)) {
				if err := evaluate(root, schema["propertyNames"].(map[string]any), name, at); err != nil {
					return violated(at, "invalid name %q: %w", name, err)
				}
			}
		}
	case "minProperties", "maxProperties":
		if object, ok := value.(map[string]any); ok {
			if limit := schema[keyword].(int); keyword == "minProperties" && len(object) < limit || keyword == "maxProperties" && len(object) > limit {
				return violated(at, "must have %s %d members", strings.TrimSuffix(keyword, "Properties"), limit)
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
				return violated(at, "must have %s %d items", strings.TrimSuffix(keyword, "Items"), limit)
			}
		}
	case "uniqueItems":
		if array, ok := value.([]any); ok && schema["uniqueItems"].(bool) {
			canonical := make([]string, len(array))
			for i, item := range array {
				canonical[i] = canonicalValue(item)
			}
			for i, item := range canonical {
				if slices.Contains(canonical[i+1:], item) {
					return violated(at, "duplicate item %v", array[i])
				}
			}
		}
	case "minLength", "maxLength":
		if text, ok := value.(string); ok {
			length := utf8.RuneCountInString(text)
			if limit := schema[keyword].(int); keyword == "minLength" && length < limit || keyword == "maxLength" && length > limit {
				return violated(at, "must be at %s %d characters", map[string]string{"minLength": "least", "maxLength": "most"}[keyword], limit)
			}
		}
	case "minimum", "maximum":
		if number, ok := value.(json.Number); ok {
			rational, valid := new(big.Rat).SetString(number.String())
			limit := big.NewRat(int64(schema[keyword].(int)), 1)
			if !valid || keyword == "minimum" && rational.Cmp(limit) < 0 || keyword == "maximum" && rational.Cmp(limit) > 0 {
				return violated(at, "must be at %s %d", map[string]string{"minimum": "least", "maximum": "most"}[keyword], schema[keyword])
			}
		}
	case "pattern":
		if text, ok := value.(string); ok && !regexp.MustCompile(schema["pattern"].(string)).MatchString(text) {
			return violated(at, "%q does not match %s", text, schema["pattern"])
		}
	default:
		return violated(at, "unsupported schema keyword %s", keyword)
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
				return violated(at, "unknown member %s", name)
			}
		case map[string]any:
			if err := evaluate(root, additional, object[name], member); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolve returns the schema that a local $ref names together with the
// keywords beside the $ref, or schema itself without one: the required
// members and properties beside the $ref join the named schema's, and any
// other keyword beside it replaces the named schema's.
func resolve(root, schema map[string]any) map[string]any {
	reference, ok := schema["$ref"].(string)
	if !ok {
		return schema
	}
	name, _ := strings.CutPrefix(reference, "#/$defs/")
	target, found := root["$defs"].(map[string]any)[name].(map[string]any)
	if !found {
		return schema
	}
	resolved := maps.Clone(target)
	for keyword, sibling := range schema {
		switch keyword {
		case "$ref":
		case "required":
			required, _ := resolved["required"].([]any)
			required = slices.Clone(required)
			for _, member := range sibling.([]any) {
				if !slices.Contains(required, member) {
					required = append(required, member)
				}
			}
			resolved["required"] = required
		case "properties":
			properties := map[string]any{}
			if named, declared := resolved["properties"].(map[string]any); declared {
				maps.Copy(properties, named)
			}
			maps.Copy(properties, sibling.(map[string]any))
			resolved["properties"] = properties
		default:
			resolved[keyword] = sibling
		}
	}
	return resolved
}

// agreement counts how much of value the alternative schema recognizes:
// its type, and each member of an object value that the schema declares
// with an enum or const that the member satisfies, such as a Stage's kind.
func agreement(schema map[string]any, value any) int {
	count := 0
	if kind, typed := schema["type"].(string); typed && hasType(value, kind) {
		count++
	}
	object, isObject := value.(map[string]any)
	properties, declared := schema["properties"].(map[string]any)
	if !isObject || !declared {
		return count
	}
	for name, member := range object {
		property, found := properties[name].(map[string]any)
		if !found {
			continue
		}
		if values, enumerated := property["enum"].([]any); enumerated && slices.ContainsFunc(values, func(allowed any) bool { return sameJSON(allowed, member) }) {
			count++
		}
		if constant, fixed := property["const"]; fixed && sameJSON(constant, member) {
			count++
		}
	}
	return count
}

// recognized counts the members of an object value that the alternative
// schema declares.
func recognized(schema map[string]any, value any) int {
	object, isObject := value.(map[string]any)
	properties, declared := schema["properties"].(map[string]any)
	if !isObject || !declared {
		return 0
	}
	count := 0
	for name := range object {
		if _, found := properties[name]; found {
			count++
		}
	}
	return count
}

// boolRank orders false before true.
func boolRank(value bool) int {
	if value {
		return 1
	}
	return 0
}

// violation is a schema violation at the member path at of the document.
type violation struct {
	at  string
	err error
}

func violated(at, format string, args ...any) error {
	return &violation{at: at, err: fmt.Errorf(format, args...)}
}

func (violation *violation) Error() string {
	return location(violation.at) + ": " + violation.err.Error()
}

func (violation *violation) Unwrap() error {
	return violation.err
}

// depth is how many members and items deep into the document the
// violation err is.
func depth(err error) int {
	var found *violation
	if !errors.As(err, &found) {
		return 0
	}
	return strings.Count(found.at, ".") + strings.Count(found.at, "[")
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
	// Names and kinds are most of what a Definition compares, and encoding
	// them took half of the time of restoring one.
	if text, ok := left.(string); ok {
		if other, ok := right.(string); ok {
			return text == other
		}
	}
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
