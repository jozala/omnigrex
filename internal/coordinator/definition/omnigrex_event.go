package definition

import (
	"fmt"
	"regexp"
)

// EventWorkflowStarted is the built-in event that begins every Attempt
// (Q11).
const EventWorkflowStarted = "workflow.started"

// builtinEvent is an event the coordinator itself emits.
type builtinEvent struct {
	// changeProposal reports whether the event names a Change Proposal
	// revision that the change_proposal input can render.
	changeProposal bool
}

var builtinEvents = map[string]builtinEvent{
	EventWorkflowStarted: {},
}

var eventName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// The omnigrex_event trigger activates its Stage when the named event is
// emitted (Q4). Stages emit events only through omnigrex_event actions, which
// no merged slice implements yet, so the only event a V1 trigger can name is
// the built-in workflow.started: a trigger of an event that nothing emits is
// invalid.
func init() {
	registerTriggerKind(triggerKind{
		name: "omnigrex_event",
		value: func() map[string]any {
			return map[string]any{
				"description": "The event that activates the Stage, such as the built-in workflow.started.",
				"type":        "string", "pattern": eventName.String(), "maxLength": 128,
			}
		},
		decode: func(value any) stageTrigger {
			event := value.(string)
			return stageTrigger{kind: "omnigrex_event", event: event, changeProposal: builtinEvents[event].changeProposal}
		},
		encode: func(trigger stageTrigger) any { return trigger.event },
		validate: func(trigger stageTrigger) error {
			if _, builtin := builtinEvents[trigger.event]; !builtin {
				return fmt.Errorf("no Stage or built-in emits the event %s", trigger.event)
			}
			return nil
		},
	})
}
