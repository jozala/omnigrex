package definition

import (
	"fmt"
	"regexp"
)

// EventWorkflowStarted is the built-in event that begins every Attempt
// (Q11).
const EventWorkflowStarted = "workflow.started"

// builtinEvents are the events the coordinator itself emits.
var builtinEvents = map[string]bool{
	EventWorkflowStarted: true,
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
			return stageTrigger{kind: "omnigrex_event", event: value.(string)}
		},
		encode: func(trigger stageTrigger) any { return trigger.event },
		validate: func(trigger stageTrigger) error {
			if !builtinEvents[trigger.event] {
				return fmt.Errorf("no Stage or built-in emits the event %s", trigger.event)
			}
			return nil
		},
	})
}
