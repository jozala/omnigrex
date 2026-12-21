package definition

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Action is one action of an outcome or a hook (Q14): its registered kind
// and its value, such as the label of github_label_add. IgnoreFailure
// records ignore_failure: the exhaustion of the action's effect is recorded
// and never moves the Work Item to Human Handoff; only an action of an
// ignorable kind sets it.
//
// IncludeAgentOutput and IncludeHandoffCause record what of the action
// context the action appends to its value, which only an action of a kind
// with the context form (ContextForm) does: the agent's output, and in
// on_handoff the Human Handoff's cause with its detail (Q14). Unredacted
// records redact: false: the agent text the action takes is passed as
// written instead of without the deployment's credentials (LL3). Only an
// action that appends agent text, or an omnigrex_event action, whose event
// carries the outcome's summary, takes redact. OnChangeProposal records
// on: change_proposal: the action acts on the Work Item's current Change
// Proposal instead of its Issue, which only an action of a kind that takes
// a target does (plan section 3.8). Options are the kind's own members of
// its context form (ContextForm.Members), such as the labels of a new
// Issue, as a canonical JSON object, or "" for none; only the kind's
// provider reads them. ToSource records to: source: the omnigrex_event
// action sends its event to the Source Work Item that started its Work Item
// instead of within its own Work Item (M7-Q16, Q24).
type Action struct {
	Kind, Value                                         string
	IgnoreFailure                                       bool
	IncludeAgentOutput, IncludeHandoffCause, Unredacted bool
	OnChangeProposal                                    bool
	Options                                             string
	ToSource                                            bool
	// redactStated records that the action states redact, which the
	// Definition's validation allows only where the action takes agent
	// text. It is no part of the action's canonical form, in which redact:
	// true is the default.
	redactStated bool
}

// The members of an action besides its kind: ignore_failure for an action
// of an ignorable kind (Q14), redact for an action that takes agent text
// (LL3), on for an action of a kind that takes a target (memberOn), and the
// members of the context form (ContextForm).
const (
	ignoreFailure      = "ignore_failure"
	memberRedact       = "redact"
	memberText         = "text"
	memberAgentOutput  = "include_agent_output"
	memberHandoffCause = "include_handoff_cause"
)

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
// registered action kind, the optional ignore_failure member for an
// ignorable kind (Q14), the optional redact member for a kind whose action
// carries its outcome's summary, such as omnigrex_event (LL3), and the
// optional on member for a kind that takes a target (plan section 3.8).
// The member of a kind with the context form is its value or the object of
// that form.
func actionSchema() map[string]any {
	var alternatives []any
	for _, name := range Registered().Actions {
		kind := actionKinds[name]
		value := kind.value()
		if kind.context != nil {
			value = contextFormSchema(*kind.context, value)
		}
		properties := map[string]any{name: value}
		if kind.ignorable {
			properties[ignoreFailure] = map[string]any{
				"description": "Whether the exhaustion of the action's retries is only recorded, without moving the Work Item to Human Handoff (Q14).",
				"type":        "boolean",
			}
		}
		if kind.redact != "" {
			properties[memberRedact] = map[string]any{"description": kind.redact, "type": "boolean"}
		}
		if kind.target != "" {
			properties[memberOn] = targetSchema(kind.target)
		}
		if kind.to != "" {
			properties[memberTo] = map[string]any{"description": kind.to, "type": "string", "enum": []any{ToSource}}
		}
		alternative := ClosedObject(properties, name)
		alternative["description"] = fmt.Sprintf("A %s action.", name)
		alternatives = append(alternatives, alternative)
	}
	return map[string]any{
		"description": "One action: a single member named after its action kind, with ignore_failure where the kind's effect may fail, redact where the action carries the agent's text, and to where its event may go to the Source Work Item.",
		"oneOf":       alternatives,
	}
}

// contextFormSchema is the member of an action kind with the context form:
// its value, or an object of that value as its text with what of the action
// context the action appends (Q14, LL3), and the kind's own members. The
// text is required unless the form makes it optional.
func contextFormSchema(form ContextForm, value map[string]any) map[string]any {
	properties := map[string]any{
		memberText: value,
		memberAgentOutput: map[string]any{
			"description": "Whether the comment appends the agent's output: the declared outcome's Stage output as Markdown when it has one, and otherwise its summary, or in on_handoff those of the blocked outcome that caused the Human Handoff (Q14, M6-Q20).",
			"type":        "boolean",
		},
		memberHandoffCause: map[string]any{
			"description": "Whether the comment appends, in on_handoff, the explanation of the Human Handoff's cause with its detail.",
			"type":        "boolean",
		},
		memberRedact: map[string]any{
			"description": "Whether the appended agent text leaves out the deployment's credentials, which it does unless false (LL3).",
			"type":        "boolean",
		},
	}
	for name, member := range form.Members {
		properties[name] = member()
	}
	var required []string
	if !form.TextOptional {
		required = append(required, memberText)
	}
	object := ClosedObject(properties, required...)
	if form.TextOptional {
		object["minProperties"] = 1
	}
	object["description"] = form.Object
	return map[string]any{"description": form.Description, "oneOf": []any{value, object}}
}

// decodeActions reads a structurally valid list of actions.
func decodeActions(value any) []Action {
	var actions []Action
	for _, item := range value.([]any) {
		members := item.(map[string]any)
		var action Action
		action.IgnoreFailure, _ = members[ignoreFailure].(bool)
		action.OnChangeProposal = members[memberOn] == TargetChangeProposal
		action.ToSource = members[memberTo] == ToSource
		action.decodeRedact(members)
		for kind, member := range members {
			if kind == ignoreFailure || kind == memberRedact || kind == memberOn || kind == memberTo {
				continue
			}
			action.Kind = kind
			switch member := member.(type) {
			case string:
				action.Value = member
			case map[string]any:
				// The text of a kind whose context form makes it optional
				// may be left out.
				action.Value, _ = member[memberText].(string)
				action.IncludeAgentOutput, _ = member[memberAgentOutput].(bool)
				action.IncludeHandoffCause, _ = member[memberHandoffCause].(bool)
				action.decodeRedact(member)
				action.Options = encodeOptions(actionKinds[kind].context, member)
			}
		}
		actions = append(actions, action)
	}
	return actions
}

// encodeOptions returns the members of an action's object form that are
// the kind's own (ContextForm.Members) as a canonical JSON object, with its
// members sorted by name, or "" when it has none.
func encodeOptions(form *ContextForm, object map[string]any) string {
	options := map[string]any{}
	for name, value := range object {
		if _, own := form.Members[name]; own {
			options[name] = value
		}
	}
	if len(options) == 0 {
		return ""
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		panic(fmt.Sprintf("definition: encode the options of an action: %v", err))
	}
	return string(encoded)
}

// decodeRedact reads the redact member of members, if it is stated.
func (action *Action) decodeRedact(members map[string]any) {
	if redact, stated := members[memberRedact].(bool); stated {
		action.redactStated, action.Unredacted = true, !redact
	}
}

// encodeActions returns the canonical form of a list of actions: every
// option only when it differs from its default, so ignore_failure: false,
// include_agent_output: false, and redact: true are the same action as one
// without the member, and the context form without an option or a member of
// the kind's own is the value alone; the target of a kind that takes one
// always, so on: issue and no member are the same action; and to: source
// only when it is set, so the actions of earlier snapshots keep their form.
func encodeActions(actions []Action) []any {
	encoded := make([]any, 0, len(actions))
	for _, action := range actions {
		kind := actionKinds[action.Kind]
		var value any = action.Value
		if kind.context != nil && (action.IncludeAgentOutput || action.IncludeHandoffCause || action.Unredacted || action.Options != "") {
			object := map[string]any{}
			if action.Options != "" {
				decoder := json.NewDecoder(strings.NewReader(action.Options))
				decoder.UseNumber()
				if err := decoder.Decode(&object); err != nil {
					panic(fmt.Sprintf("definition: decode the options of a %s action: %v", action.Kind, err))
				}
			}
			if action.Value != "" {
				object[memberText] = action.Value
			}
			if action.IncludeAgentOutput {
				object[memberAgentOutput] = true
			}
			if action.IncludeHandoffCause {
				object[memberHandoffCause] = true
			}
			if action.Unredacted {
				object[memberRedact] = false
			}
			value = object
		}
		members := map[string]any{action.Kind: value}
		if action.IgnoreFailure {
			members[ignoreFailure] = true
		}
		if kind.redact != "" && action.Unredacted {
			members[memberRedact] = false
		}
		if kind.target != "" {
			members[memberOn] = target(action.OnChangeProposal)
		}
		if action.ToSource {
			members[memberTo] = ToSource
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

// emittedEvents returns the events that the omnigrex_event actions of a
// list emit within their Work Item, without to: source.
func emittedEvents(actions []Action) []string { return actionEvents(actions, false) }

// sentEvents returns the events that the omnigrex_event actions of a list
// send to the Source Work Item, with to: source (M7-Q24).
func sentEvents(actions []Action) []string { return actionEvents(actions, true) }

// actionEvents returns the events of the omnigrex_event actions of a list
// that send theirs to the Source Work Item, or that do not.
func actionEvents(actions []Action, toSource bool) []string {
	var events []string
	for _, action := range actions {
		if action.Kind == ActionEvent && action.ToSource == toSource && !slices.Contains(events, action.Value) {
			events = append(events, action.Value)
		}
	}
	return events
}

// actionPlace is where a list of actions runs, by what its action context
// holds there (Q14): name names it in what validation reports, outcome
// marks an agent Stage's outcome actions, whose context holds the declared
// outcome's summary, and handoff the Workflow's on_handoff hook, whose
// context holds the Human Handoff's cause and detail and the summary of the
// blocked declaration that caused it. sends marks a place whose
// omnigrex_event actions may send their events to the Source Work Item:
// every outcome's actions, on_handoff, and on_cancel (M7-Q24, Q37, Q39,
// Q63), but no Stage's on_start or on_limit_exhausted hook.
type actionPlace struct {
	name                    string
	outcome, handoff, sends bool
}

// validate checks that every action of a list appends and redacts only
// what its place's action context holds (Q14, LL3): include_agent_output
// in an agent Stage's outcome actions and in on_handoff,
// include_handoff_cause only in on_handoff, redact on an action of the
// context form only beside one of them, and redact on an action that
// carries its outcome's summary, omnigrex_event, only in an agent Stage's
// outcome actions. An action of the context form without its text must
// append something, and only a place that sends to the Source Work Item
// holds an action with to: source.
func (place actionPlace) validate(actions []Action) error {
	for _, action := range actions {
		kind := actionKinds[action.Kind]
		switch {
		case action.IncludeAgentOutput && !place.outcome && !place.handoff:
			return fmt.Errorf("%s: the %s action sets %s, but an agent's output exists only in an agent Stage's outcome actions and in on_handoff", place.name, action.Kind, memberAgentOutput)
		case action.IncludeHandoffCause && !place.handoff:
			return fmt.Errorf("%s: the %s action sets %s, but a Human Handoff's cause exists only in on_handoff", place.name, action.Kind, memberHandoffCause)
		case kind.context != nil && action.Value == "" && !action.IncludeAgentOutput && !action.IncludeHandoffCause:
			return fmt.Errorf("%s: the %s action writes nothing; set its %s, %s, or %s", place.name, action.Kind, memberText, memberAgentOutput, memberHandoffCause)
		case action.redactStated && kind.context != nil && !action.IncludeAgentOutput && !action.IncludeHandoffCause:
			return fmt.Errorf("%s: the %s action sets %s but appends no agent text to redact; %s applies beside %s or %s", place.name, action.Kind, memberRedact, memberRedact, memberAgentOutput, memberHandoffCause)
		case action.redactStated && kind.redact != "" && !place.outcome:
			return fmt.Errorf("%s: the %s action sets %s, but only the event of an agent Stage's outcome carries an agent's summary", place.name, action.Kind, memberRedact)
		case action.ToSource && !place.sends:
			return fmt.Errorf("%s: the %s action %s sets %s: %s, but only an outcome's actions, on_handoff, and on_cancel send an event to the Source Work Item", place.name, action.Kind, action.Value, memberTo, ToSource)
		}
	}
	return nil
}
