package definition

import "regexp"

// EventWorkflowStarted is the built-in event that begins every Attempt
// (Q11).
const EventWorkflowStarted = "workflow.started"

// ActionEvent emits an event that activates the Stage subscribed to it (Q4).
const ActionEvent = "omnigrex_event"

// builtinEvents are the events the coordinator itself emits.
var builtinEvents = map[string]bool{
	EventWorkflowStarted: true,
}

var eventName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

func eventSchema(description string) map[string]any {
	return map[string]any{"description": description, "type": "string", "pattern": eventName.String(), "maxLength": 128}
}

// omnigrex_event is both a trigger and an action (Q4): the trigger activates
// its Stage when the named event is emitted, and the action emits it.
// Stages are connected only through these; the engine has no successor
// graph. The Definition's validation flags a subscribed event that no
// action and no built-in emits. The event of an outcome's action carries
// the whole declaration, the outcome's summary and Stage output, to the
// prompt of the Stage it activates (M6-Q22), without the deployment's
// credentials unless the action sets redact: false (LL3).
func init() {
	registerTriggerKind(triggerKind{
		name: ActionEvent,
		value: func() map[string]any {
			return eventSchema("The event that activates the Stage, such as the built-in workflow.started.")
		},
	})
	registerActionKind(actionKind{
		name: ActionEvent,
		value: func() map[string]any {
			return eventSchema("The event to emit, which activates the Stage subscribed to it.")
		},
		redact: "Whether the event carries the outcome's summary and Stage output without the deployment's credentials, which it does unless false (LL3).",
	})
}
