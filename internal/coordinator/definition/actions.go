package definition

import (
	"fmt"
	"slices"
)

// Action is one action of an outcome or a hook (Q14): its registered kind
// and its value, such as the label of github_label_add. IgnoreFailure
// records ignore_failure: the exhaustion of the action's effect is recorded
// and never moves the Work Item to Human Handoff; only an action of an
// ignorable kind sets it.
type Action struct {
	Kind, Value   string
	IgnoreFailure bool
}

// ignoreFailure is the optional member of an action of an ignorable kind
// (Q14).
const ignoreFailure = "ignore_failure"

// MaxLabelLength is GitHub's limit of a label name, in characters.
const MaxLabelLength = 50

// ActionsSchema is the JSON Schema of a non-empty list of actions, run in
// order, with description.
func ActionsSchema(description string) map[string]any {
	return map[string]any{
		"description": description,
		"type":        "array", "minItems": 1,
		"items": map[string]any{"$ref": "#/$defs/action"},
	}
}

// actionSchema is an object with exactly one member named after a
// registered action kind and, for an ignorable kind, the optional
// ignore_failure member (Q14).
func actionSchema() map[string]any {
	var alternatives []any
	for _, name := range Registered().Actions {
		kind := actionKinds[name]
		properties := map[string]any{name: kind.value()}
		if kind.ignorable {
			properties[ignoreFailure] = map[string]any{
				"description": "Whether the exhaustion of the action's retries is only recorded, without moving the Work Item to Human Handoff (Q14).",
				"type":        "boolean",
			}
		}
		alternative := ClosedObject(properties, name)
		alternative["description"] = fmt.Sprintf("A %s action.", name)
		alternatives = append(alternatives, alternative)
	}
	return map[string]any{
		"description": "One action: a single member named after its action kind, with ignore_failure where the kind's effect may fail.",
		"oneOf":       alternatives,
	}
}

// decodeActions reads a structurally valid list of actions.
func decodeActions(value any) []Action {
	var actions []Action
	for _, item := range value.([]any) {
		members := item.(map[string]any)
		ignored, _ := members[ignoreFailure].(bool)
		for kind, member := range members {
			if kind != ignoreFailure {
				actions = append(actions, Action{Kind: kind, Value: member.(string), IgnoreFailure: ignored})
			}
		}
	}
	return actions
}

// encodeActions returns the canonical form of a list of actions:
// ignore_failure only when it is set, so ignore_failure: false is the same
// action as one without the member.
func encodeActions(actions []Action) []any {
	encoded := make([]any, 0, len(actions))
	for _, action := range actions {
		members := map[string]any{action.Kind: action.Value}
		if action.IgnoreFailure {
			members[ignoreFailure] = true
		}
		encoded = append(encoded, members)
	}
	return encoded
}

// LabelSchema is the JSON Schema of a label name, such as the Stage status
// label, with description.
func LabelSchema(description string) map[string]any {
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
