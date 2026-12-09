package definition

import (
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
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

// The members of a trigger object beside its kind.
const (
	memberActor       = "actor"
	memberReactivates = "reactivates"
)

// Trigger is one trigger of a Stage, in Definition order: its kind, its
// value (the event, label, command name, review state, or push target), its
// actor policy (write, maintain, or admin; "" for omnigrex_event), and
// whether it reactivates (Q12, Q16).
type Trigger struct {
	Kind        string
	Value       string
	Actor       string
	Reactivates bool
}

// stageTrigger is one decoded trigger of a Stage. modified marks a trigger
// written with a modifier, which only a human kind takes.
type stageTrigger struct {
	kind        string
	value       string
	actor       string
	reactivates bool
	modified    bool
}

// decodeTrigger reads one structurally valid trigger object: exactly one
// kind member and the optional modifiers. A human trigger without an actor
// policy has the default one.
func decodeTrigger(members map[string]any) stageTrigger {
	var trigger stageTrigger
	for name, member := range members {
		switch name {
		case memberActor:
			trigger.actor, trigger.modified = member.(string), true
		case memberReactivates:
			trigger.reactivates, trigger.modified = member.(bool), true
		default:
			trigger.kind, trigger.value = name, member.(string)
		}
	}
	if triggerKinds[trigger.kind].human && trigger.actor == "" {
		trigger.actor = defaultActor
	}
	return trigger
}

// encode returns the canonical trigger object, with every default of a
// human trigger made explicit (Q8).
func (trigger stageTrigger) encode() map[string]any {
	encoded := map[string]any{trigger.kind: trigger.value}
	if triggerKinds[trigger.kind].human {
		encoded[memberActor], encoded[memberReactivates] = trigger.actor, trigger.reactivates
	}
	return encoded
}

func (trigger stageTrigger) public() Trigger {
	return Trigger{Kind: trigger.kind, Value: trigger.value, Actor: trigger.actor, Reactivates: trigger.reactivates}
}

// occurrence identifies the occurrences the trigger subscribes to.
func (trigger stageTrigger) occurrence() string {
	value := trigger.value
	if key := triggerKinds[trigger.kind].key; key != nil {
		value = key(value)
	}
	return trigger.kind + ":" + value
}

// triggerSchema is a closed object with exactly one kind member, named
// after a registered trigger kind, and the modifiers of a human trigger.
func triggerSchema() map[string]any {
	properties := map[string]any{
		memberActor: map[string]any{
			"description": "The lowest repository role that may fire the human trigger (Q16); write without it.",
			"type":        "string", "enum": []any{ActorWrite, ActorMaintain, ActorAdmin},
		},
		memberReactivates: map[string]any{
			"description": "Whether the human trigger starts a new Attempt at its Stage while the Work Item is in Human Handoff or COMPLETED (Q12); false without it.",
			"type":        "boolean",
		},
	}
	var alternatives []any
	for _, name := range Registered().Triggers {
		properties[name] = triggerKinds[name].value()
		alternatives = append(alternatives, map[string]any{"required": []any{name}})
	}
	schema := closedObject(properties)
	schema["description"] = "One trigger: a single member named after its trigger kind and, for a human trigger, its modifiers."
	schema["oneOf"] = alternatives
	return schema
}

// validateTriggers applies the semantic rules of the triggers: only a human
// trigger takes a modifier, each kind's own rules hold, a trigger label is
// no label that Omnigrex owns and no Stage status label, and one occurrence
// activates at most one Stage, as one event does.
func (definition Definition) validateTriggers() error {
	statusLabels := definition.StatusLabels()
	subscribers := map[string]string{}
	for _, stageName := range definition.stageNames() {
		for _, trigger := range definition.stages[stageName].triggers {
			kind := triggerKinds[trigger.kind]
			if !kind.human && trigger.modified {
				return fmt.Errorf("Stage %s: the %s trigger %s takes no actor or reactivates", stageName, trigger.kind, trigger.value)
			}
			if !kind.human {
				continue
			}
			if kind.validate != nil {
				if err := kind.validate(trigger.value); err != nil {
					return fmt.Errorf("Stage %s: %w", stageName, err)
				}
			}
			if trigger.kind == TriggerLabel {
				if githubsettings.Builtin(trigger.value) {
					return fmt.Errorf("Stage %s: the trigger label %s is one that Omnigrex owns", stageName, trigger.value)
				}
				if slices.ContainsFunc(statusLabels, func(status string) bool { return githubsettings.SameLabel(status, trigger.value) }) {
					return fmt.Errorf("Stage %s: the trigger label %s is a status label, which Omnigrex projects", stageName, trigger.value)
				}
			}
			occurrence := trigger.occurrence()
			if other, taken := subscribers[occurrence]; taken {
				return fmt.Errorf("the Stages %s and %s both subscribe to the %s trigger %s; at most one Stage may", other, stageName, trigger.kind, trigger.value)
			}
			subscribers[occurrence] = stageName
		}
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

// Triggered returns the Stage that a human trigger occurrence of kind with
// value activates, if any, and the trigger that subscribes it. Labels match
// without regard to case, as GitHub compares them.
func (definition Definition) Triggered(kind, value string) (Stage, Trigger, bool) {
	wanted := stageTrigger{kind: kind, value: value}.occurrence()
	for _, name := range definition.stageNames() {
		stage := definition.stages[name]
		for _, trigger := range stage.triggers {
			if triggerKinds[trigger.kind].human && trigger.occurrence() == wanted {
				return stage.clone(), trigger.public(), true
			}
		}
	}
	return Stage{}, Trigger{}, false
}

// TriggerLabels returns the labels of the Definition's github_label
// triggers, sorted and without duplicates.
func (definition Definition) TriggerLabels() []string {
	var labels []string
	for _, stage := range definition.stages {
		labels = append(labels, stage.triggerLabels()...)
	}
	slices.Sort(labels)
	return slices.Compact(labels)
}

func (stage Stage) triggerLabels() []string {
	var labels []string
	for _, trigger := range stage.triggers {
		if trigger.kind == TriggerLabel {
			labels = append(labels, trigger.value)
		}
	}
	return labels
}
