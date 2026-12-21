package definition

import "regexp"

// EventWorkflowStarted is the built-in event that begins every Attempt
// (Q11).
const EventWorkflowStarted = "workflow.started"

// EventWorkItemClosed is the built-in event that Omnigrex sends to the
// Source Work Item whenever a Started Work Item's Issue closes, whatever
// its Attempt's state (M7-Q78).
const EventWorkItemClosed = "work_item.closed"

// ActionEvent emits an event that activates the Stage subscribed to it (Q4).
const ActionEvent = "omnigrex_event"

// The member of an omnigrex_event trigger that subscribes it to the events
// that the Work Items this Work Item started send to it (M7-Q67), and the
// member of an omnigrex_event action that sends its event to the Source
// Work Item instead of within its own Work Item (M7-Q16, Q24), with their
// one value each: to: source is the only cross-Work-Item target.
const (
	memberFrom  = "from"
	FromStarted = "started"
	memberTo    = "to"
	ToSource    = "source"
)

// builtinEvents are the events the coordinator itself emits within a Work
// Item.
var builtinEvents = map[string]bool{
	EventWorkflowStarted: true,
}

// builtinStartedEvents are the events the coordinator itself sends to a
// Source Work Item from its Started Work Items, which a from: started
// trigger subscribes to without any Workflow emitting them (M7-Q78).
var builtinStartedEvents = map[string]bool{
	EventWorkItemClosed: true,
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
//
// An action with to: source sends its event to the Source Work Item that
// started its Work Item instead (M7-Q16, Q24), and a trigger with from:
// started subscribes to the events that this Work Item's Started Work Items
// send so (M7-Q67): the two never meet an event within one Work Item.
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
		to:     "Where the event goes: source sends it to the Source Work Item that started this Work Item, where it activates the Stage whose from: started trigger names it (M7-Q16, Q24); without it, the event stays within this Work Item.",
	})
}
