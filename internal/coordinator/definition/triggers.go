package definition

import (
	"fmt"
	"maps"
)

// The actor policies of a human trigger (Q16): the lowest repository role
// that may fire it. No policy admits read or triage.
const (
	ActorWrite    = "write"
	ActorMaintain = "maintain"
	ActorAdmin    = "admin"
)

// defaultActor is the policy of a human trigger without one.
const defaultActor = ActorWrite

// The members of a trigger object beside its kind: the modifiers of a
// human trigger, and on, the target of a trigger or an action of a kind
// that takes one (TriggerKind.Target, ActionKind.Target).
const (
	memberActor       = "actor"
	memberReactivates = "reactivates"
	memberOn          = "on"
)

// The targets of a trigger's or an action's on member (Q16, plan section
// 3.8): the Work Item's Issue, which a trigger or an action without the
// member names, or the Work Item's current Change Proposal.
const (
	TargetIssue          = "issue"
	TargetChangeProposal = "change_proposal"
)

// targetSchema is the JSON Schema of an on member with description.
func targetSchema(description string) map[string]any {
	return map[string]any{"description": description, "type": "string", "enum": []any{TargetIssue, TargetChangeProposal}}
}

// target is the on member of a trigger or an action of a kind that takes
// one.
func target(onChangeProposal bool) string {
	if onChangeProposal {
		return TargetChangeProposal
	}
	return TargetIssue
}

// The finished Attempt states that a human trigger's reactivates may name
// (Q12, decision E4 of F2a).
const (
	ReactivationCompleted    = "completed"
	ReactivationHumanHandoff = "human_handoff"
)

// Reactivation is the set of finished Attempt states from which a human
// trigger starts a new Attempt at its Stage (Q12): reactivates: true is
// both, a list names some, and false or no member names none. A push during
// Human Handoff that should only track the head (decision 0022) belongs to a
// trigger whose Reactivation is Completed alone.
type Reactivation struct {
	Completed    bool
	HumanHandoff bool
}

// Any reports whether the trigger reactivates from some finished state.
func (reactivation Reactivation) Any() bool {
	return reactivation.Completed || reactivation.HumanHandoff
}

// decodeReactivation reads a structurally valid reactivates member: a
// boolean, or a non-empty list of unique states.
func decodeReactivation(member any) Reactivation {
	if all, ok := member.(bool); ok {
		return Reactivation{Completed: all, HumanHandoff: all}
	}
	var reactivation Reactivation
	for _, state := range member.([]any) {
		switch state {
		case ReactivationCompleted:
			reactivation.Completed = true
		case ReactivationHumanHandoff:
			reactivation.HumanHandoff = true
		}
	}
	return reactivation
}

// encode returns the canonical reactivates member (Q8): a boolean when it
// names both states or none, and otherwise the list of its one state, so
// reactivates: true and a list of both states are one Definition.
func (reactivation Reactivation) encode() any {
	switch {
	case reactivation.Completed == reactivation.HumanHandoff:
		return reactivation.Completed
	case reactivation.Completed:
		return []any{ReactivationCompleted}
	default:
		return []any{ReactivationHumanHandoff}
	}
}

// Trigger is one trigger of a Stage, in Definition order: its kind, its
// value (the event, label, action name, review verdict, or push target), its
// actor policy (write, maintain, or admin; "" for omnigrex_event and
// omnigrex_action), the
// finished Attempt states it reactivates from (Q12, Q16), whether it
// fires on the Work Item's current Change Proposal instead of its Issue
// (on: change_proposal), which only a kind that takes a target may, and
// whether an omnigrex_event trigger subscribes to the event that the Work
// Item's Started Work Items send to it (from: started, M7-Q67) instead of
// one of its own Work Item. An omnigrex_action trigger has the Description of
// its action and the Input that the action takes, such as
// ActionInputOptional.
type Trigger struct {
	Kind             string
	Value            string
	Actor            string
	Reactivates      Reactivation
	OnChangeProposal bool
	FromStarted      bool
	Description      string
	Input            string
}

// stageTrigger is one decoded trigger of a Stage. modified marks a trigger
// written with a modifier, which only a human kind takes, targeted one
// written with on, which only a kind that takes a target does, and
// fromStarted one written with from: started, which only an omnigrex_event
// trigger takes (M7-Q67). description and input are the members of an
// omnigrex_action trigger.
type stageTrigger struct {
	kind             string
	value            string
	actor            string
	reactivates      Reactivation
	onChangeProposal bool
	modified         bool
	targeted         bool
	fromStarted      bool
	description      string
	input            string
}

// decodeTrigger reads one structurally valid trigger object: exactly one
// kind member and the optional modifiers. A human trigger without an actor
// policy has the default one, unless it is an action, which has none, and an
// action that does not say whether it takes an input may get one.
func decodeTrigger(members map[string]any) stageTrigger {
	var trigger stageTrigger
	for name, member := range members {
		switch name {
		case memberActor:
			trigger.actor, trigger.modified = member.(string), true
		case memberReactivates:
			trigger.reactivates, trigger.modified = decodeReactivation(member), true
		case memberOn:
			trigger.onChangeProposal, trigger.targeted = member == TargetChangeProposal, true
		case memberFrom:
			trigger.fromStarted = member == FromStarted
		case memberDescription:
			trigger.description = member.(string)
		case memberInput:
			trigger.input = member.(string)
		default:
			trigger.kind, trigger.value = name, member.(string)
		}
	}
	switch {
	case trigger.kind == TriggerAction:
		trigger.description = oneLine(trigger.description)
		if trigger.input == "" {
			trigger.input = ActionInputOptional
		}
	case triggerKinds[trigger.kind].human && trigger.actor == "":
		trigger.actor = defaultActor
	}
	return trigger
}

// encode returns the canonical trigger object, with every default of a
// human trigger made explicit (Q8), the target of a kind that takes one, so
// that on: issue and no member are one Definition, and from: started only
// when it is set, so the triggers of earlier snapshots keep their form.
func (trigger stageTrigger) encode() map[string]any {
	encoded := map[string]any{trigger.kind: trigger.value}
	kind := triggerKinds[trigger.kind]
	if kind.human {
		encoded[memberReactivates] = trigger.reactivates.encode()
	}
	if trigger.actor != "" {
		encoded[memberActor] = trigger.actor
	}
	if trigger.kind == TriggerAction {
		encoded[memberDescription], encoded[memberInput] = trigger.description, trigger.input
	}
	if kind.target != "" {
		encoded[memberOn] = target(trigger.onChangeProposal)
	}
	if trigger.fromStarted {
		encoded[memberFrom] = FromStarted
	}
	return encoded
}

func (trigger stageTrigger) public() Trigger {
	return Trigger{
		Kind: trigger.kind, Value: trigger.value, Actor: trigger.actor, Reactivates: trigger.reactivates, OnChangeProposal: trigger.onChangeProposal,
		FromStarted: trigger.fromStarted, Description: trigger.description, Input: trigger.input,
	}
}

// ownEvent reports whether the trigger subscribes to an event of its own
// Work Item: an omnigrex_event trigger without from: started.
func (trigger stageTrigger) ownEvent() bool {
	return trigger.kind == ActionEvent && !trigger.fromStarted
}

// startedEvent reports whether the trigger subscribes to an event that the
// Work Item's Started Work Items send to it (from: started, M7-Q67).
func (trigger stageTrigger) startedEvent() bool {
	return trigger.kind == ActionEvent && trigger.fromStarted
}

// occurrence identifies the occurrences the trigger subscribes to, on its
// target: the same label on the Issue and on the Change Proposal are two
// occurrences.
func (trigger stageTrigger) occurrence() string {
	value := trigger.value
	if key := triggerKinds[trigger.kind].key; key != nil {
		value = key(value)
	}
	return trigger.kind + ":" + target(trigger.onChangeProposal) + ":" + value
}

// triggerSchema is a closed object with exactly one kind member, named
// after a registered trigger kind, the modifiers of a human trigger, the
// target of a kind that takes one, and the members of an action. Which kind
// takes which of them is a semantic rule (validateTriggers), as the members
// are shared.
func triggerSchema() map[string]any {
	properties := map[string]any{
		memberActor: map[string]any{
			"description": "The lowest repository role with which a person may fire the human trigger on GitHub (Q16); write without it. A Review that a person gives in Omnigrex needs no role: everybody whom its authentication proxy lets in can give one.",
			"type":        "string", "enum": []any{ActorWrite, ActorMaintain, ActorAdmin},
		},
		memberReactivates: map[string]any{
			"description": "The finished Attempt states from which the human trigger starts a new Attempt at its Stage (Q12): true for both, a list of some, false without it.",
			"oneOf": []any{
				map[string]any{"description": "Whether the trigger reactivates from both completed and human_handoff.", "type": "boolean"},
				map[string]any{
					"description": "The states the trigger reactivates from.",
					"type":        "array", "minItems": 1, "uniqueItems": true,
					"items": map[string]any{"type": "string", "enum": []any{ReactivationCompleted, ReactivationHumanHandoff}},
				},
			},
		},
		memberFrom: map[string]any{
			"description": "Where the omnigrex_event trigger's event comes from (M7-Q67): started subscribes to the event that a Work Item this Work Item started sends with to: source; without it, the event of this Work Item.",
			"type":        "string", "enum": []any{FromStarted},
		},
	}
	maps.Copy(properties, actionMembers())
	var alternatives []any
	for _, name := range Registered().Triggers {
		kind := triggerKinds[name]
		properties[name] = kind.value()
		alternatives = append(alternatives, map[string]any{"required": []any{name}})
		if kind.target == "" {
			continue
		}
		// The member is shared by every kind that takes it, so each
		// describes it alike.
		if shared, described := properties[memberOn].(map[string]any); described && shared["description"] != kind.target {
			panic(fmt.Sprintf("definition: trigger kind %s describes the shared member %s unlike another kind", name, memberOn))
		}
		properties[memberOn] = targetSchema(kind.target)
	}
	schema := ClosedObject(properties)
	schema["description"] = "One trigger: a single member named after its trigger kind and, for a human trigger, its modifiers, for an omnigrex_event trigger, from, or for an omnigrex_action trigger, description and input."
	schema["oneOf"] = alternatives
	return schema
}

// validateTriggers applies the semantic rules of the triggers: only a human
// trigger takes a modifier, only a kind that takes a target takes on, each
// kind's own rules hold, and one occurrence, on its target, activates at
// most one Stage, as one event does. Only an omnigrex_event trigger takes
// from: started, never of workflow.started, and only on a Stage of a
// budgeted kind, whose budget bounds the events of the Started Work Items
// (M7-Q67); at most one Stage subscribes so to an event, apart from the
// Stage that subscribes to the same event of its own Work Item.
func (definition Definition) validateTriggers() error {
	subscribers := map[string]string{}
	for _, stageName := range definition.StageNames() {
		stage := definition.stages[stageName]
		for _, trigger := range stage.triggers {
			kind := triggerKinds[trigger.kind]
			if err := trigger.validateAction(); err != nil {
				return fmt.Errorf("Stage %s: %w", stageName, err)
			}
			if kind.target == "" && trigger.targeted {
				return fmt.Errorf("Stage %s: the %s trigger %s takes no member %s; only a trigger that may fire on the Change Proposal does", stageName, trigger.kind, trigger.value, memberOn)
			}
			if !kind.human && trigger.modified {
				return fmt.Errorf("Stage %s: the %s trigger %s takes no actor or reactivates", stageName, trigger.kind, trigger.value)
			}
			if trigger.fromStarted {
				if err := validateStartedTrigger(stage, trigger); err != nil {
					return fmt.Errorf("Stage %s: %w", stageName, err)
				}
				occurrence := memberFrom + ":" + trigger.value
				if other, taken := subscribers[occurrence]; taken {
					return fmt.Errorf("the Stages %s and %s both subscribe to the event %s from Started Work Items; at most one Stage may", other, stageName, trigger.value)
				}
				subscribers[occurrence] = stageName
			}
			if !kind.human {
				continue
			}
			if kind.validate != nil {
				if err := kind.validate(trigger.value); err != nil {
					return fmt.Errorf("Stage %s: %w", stageName, err)
				}
			}
			occurrence := trigger.occurrence()
			other, taken := subscribers[occurrence]
			if taken && trigger.kind == TriggerAction {
				return fmt.Errorf("the Stages %s and %s both declare the action %s; at most one Stage may", other, stageName, trigger.value)
			}
			if taken {
				return fmt.Errorf("the Stages %s and %s both subscribe to the %s trigger %s on the %s; at most one Stage may",
					other, stageName, trigger.kind, trigger.value, targetNoun(trigger.onChangeProposal))
			}
			subscribers[occurrence] = stageName
		}
	}
	return nil
}

// validateStartedTrigger checks a trigger of stage written with from:
// started (M7-Q67): an omnigrex_event trigger of an event that a Started
// Work Item may send, which workflow.started never is, on a Stage whose
// activation budget bounds how often the events of its Started Work Items
// activate it.
func validateStartedTrigger(stage Stage, trigger stageTrigger) error {
	switch {
	case trigger.kind != ActionEvent:
		return fmt.Errorf("the %s trigger %s takes no member %s; only an %s trigger subscribes to the events of Started Work Items", trigger.kind, trigger.value, memberFrom, ActionEvent)
	case builtinEvents[trigger.value]:
		return fmt.Errorf("the trigger %s sets %s: %s, but Omnigrex emits %s only within a Work Item, never to its source", trigger.value, memberFrom, FromStarted, trigger.value)
	case !stageKinds[stage.kind].budgeted:
		return fmt.Errorf("the trigger %s sets %s: %s, but a %s Stage has no activation budget to bound the events of Started Work Items; only a Stage of a budgeted kind may subscribe to them", trigger.value, memberFrom, FromStarted, stage.kind)
	}
	return nil
}

// Triggers returns the Stage's triggers in Definition order.
func (stage Stage) Triggers() []Trigger {
	triggers := make([]Trigger, 0, len(stage.triggers))
	for _, trigger := range stage.triggers {
		triggers = append(triggers, trigger.public())
	}
	return triggers
}

// targetNoun names a target in what validation reports.
func targetNoun(onChangeProposal bool) string {
	if onChangeProposal {
		return "Change Proposal"
	}
	return "Issue"
}

// Triggered returns the Stage that a human trigger occurrence of kind with
// value activates, if any, and the trigger that subscribes it: an
// occurrence on the Work Item's Change Proposal, onChangeProposal, only a
// trigger with on: change_proposal, and any other one only a trigger on the
// Issue; an action runs wherever it was asked for. Values match by their kind's key, such as the case-insensitive key
// of a label.
func (definition Definition) Triggered(kind, value string, onChangeProposal bool) (Stage, Trigger, bool) {
	wanted := stageTrigger{kind: kind, value: value, onChangeProposal: onChangeProposal && kind != TriggerAction}.occurrence()
	for _, name := range definition.StageNames() {
		stage := definition.stages[name]
		for _, trigger := range stage.triggers {
			if triggerKinds[trigger.kind].human && trigger.occurrence() == wanted {
				return stage.clone(), trigger.public(), true
			}
		}
	}
	return Stage{}, Trigger{}, false
}
