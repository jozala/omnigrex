package definition

import "slices"

// Action is one action of an outcome or a hook (Q14): its registered kind
// and its value, such as the label of github_label_add.
type Action struct{ Kind, Value string }

// MaxLabelLength is GitHub's limit of a label name, in characters.
const MaxLabelLength = 50

// actionsSchema is a non-empty list of actions, run in order.
func actionsSchema(description string) map[string]any {
	return map[string]any{
		"description": description,
		"type":        "array", "minItems": 1,
		"items": map[string]any{"$ref": "#/$defs/action"},
	}
}

// actionSchema is an object with exactly one member, named after a
// registered action kind.
func actionSchema() map[string]any {
	properties := map[string]any{}
	for _, name := range Registered().Actions {
		properties[name] = actionKinds[name].value()
	}
	schema := closedObject(properties)
	schema["description"] = "One action: a single member named after its action kind."
	schema["minProperties"] = 1
	schema["maxProperties"] = 1
	return schema
}

// decodeActions reads a structurally valid list of actions.
func decodeActions(value any) []Action {
	var actions []Action
	for _, item := range value.([]any) {
		for kind, member := range item.(map[string]any) {
			actions = append(actions, Action{Kind: kind, Value: member.(string)})
		}
	}
	return actions
}

// encodeActions returns the canonical form of a list of actions.
func encodeActions(actions []Action) []any {
	encoded := make([]any, 0, len(actions))
	for _, action := range actions {
		encoded = append(encoded, map[string]any{action.Kind: action.Value})
	}
	return encoded
}

// labelSchema is the schema of a GitHub label name.
func labelSchema(description string) map[string]any {
	return map[string]any{"description": description, "type": "string", "minLength": 1, "maxLength": MaxLabelLength}
}

// emittedEvents returns the events of the omnigrex_event actions of a list.
func emittedEvents(actions []Action) []string {
	var events []string
	for _, action := range actions {
		if action.Kind == ActionEvent && !slices.Contains(events, action.Value) {
			events = append(events, action.Value)
		}
	}
	return events
}
