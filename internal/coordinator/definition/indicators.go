package definition

import "fmt"

// The states that a Definition's states member maps to indicators (Q31).
const (
	// StateCompleted is the state of an Attempt that is COMPLETED (Q28).
	StateCompleted = "completed"
	// StateHumanHandoff is the state of an Attempt in Human Handoff (Q12).
	StateHumanHandoff = "human_handoff"
	// StateWaitingForInput is the state of an ACTIVE Attempt whose active
	// activation waits for a human answer (decision 0069).
	StateWaitingForInput = "waiting_for_input"
	// StateIdle is the state of an ACTIVE Attempt with no activation
	// active or queued, such as after an outcome that neither emits an
	// event nor ends the Attempt (M6-Q17, decision 0095). It presents an
	// ACTIVE Attempt and is no Attempt state of its own.
	StateIdle = "idle"
)

// States returns the states that a Definition's states member may map to
// indicators, in their declaration order (Q31, decision 0095).
func States() []string {
	return []string{StateCompleted, StateHumanHandoff, StateWaitingForInput, StateIdle}
}

// The Definition and Stage members that declare indicators (Q31).
const (
	memberStates = "states"
	memberStatus = "status"
)

// Indicator is a provider indicator that presents a state (Q31): its
// registered kind and its value, such as the label of github_label. The
// provider of the Work Item presents it level-based, from the Attempt's own
// Definition snapshot (plan section 3.11).
type Indicator struct{ Kind, Value string }

// IndicatorKind is an indicator kind that a provider registers
// (RegisterIndicatorKind): a one-member object whose member name is the
// kind and whose string value Value describes as a JSON Schema, as an action
// is (Q29, Q31).
type IndicatorKind struct {
	Name  string
	Value func() map[string]any
}

// indicatorKind is one registered indicator kind.
type indicatorKind struct {
	name string
	// value is the JSON Schema of the member's value, a string.
	value func() map[string]any
}

// RegisterIndicatorKind registers a provider's indicator kind.
func RegisterIndicatorKind(kind IndicatorKind) {
	register(indicatorKinds, kind.Name, indicatorKind{name: kind.Name, value: kind.Value})
}

// indicatorSchema is an object with exactly one member named after a
// registered indicator kind (Q31).
func indicatorSchema() map[string]any {
	alternatives := []any{}
	for _, name := range Registered().Indicators {
		alternative := ClosedObject(map[string]any{name: indicatorKinds[name].value()}, name)
		alternative["description"] = fmt.Sprintf("A %s indicator.", name)
		alternatives = append(alternatives, alternative)
	}
	return map[string]any{
		"description": "One indicator: a single member named after its indicator kind (Q31).",
		"oneOf":       alternatives,
	}
}

// indicatorReference is the JSON Schema of a member that declares one
// indicator, with description.
func indicatorReference(description string) map[string]any {
	return map[string]any{"description": description, "$ref": "#/$defs/indicator"}
}

// statesSchema is the JSON Schema of the Definition's states member: every
// state is optional, and a state without an indicator shows nothing (Q32).
func statesSchema() map[string]any {
	schema := ClosedObject(map[string]any{
		StateCompleted:       indicatorReference("The indicator shown while the latest Attempt is COMPLETED (Q28, Q31)."),
		StateHumanHandoff:    indicatorReference("The indicator shown while the latest Attempt is in Human Handoff (Q12, Q31)."),
		StateWaitingForInput: indicatorReference("The indicator shown while an active activation waits for a human answer (Q13, Q31)."),
		StateIdle:            indicatorReference("The indicator shown while the latest Attempt is ACTIVE and no activation is active or queued (M6-Q17)."),
	})
	schema["description"] = "The indicators that present the Workflow's states; a state without one shows nothing (Q31, Q32)."
	return schema
}

// decodeIndicator reads a structurally valid indicator.
func decodeIndicator(value any) Indicator {
	for kind, member := range value.(map[string]any) {
		return Indicator{Kind: kind, Value: member.(string)}
	}
	return Indicator{}
}

// decodeStates reads a structurally valid states member.
func decodeStates(value any) map[string]Indicator {
	states := map[string]Indicator{}
	for state, indicator := range value.(map[string]any) {
		states[state] = decodeIndicator(indicator)
	}
	return states
}

// encode returns the canonical form of the indicator.
func (indicator Indicator) encode() map[string]any {
	return map[string]any{indicator.Kind: indicator.Value}
}

// declared reports whether the indicator is one, rather than none.
func (indicator Indicator) declared() bool { return indicator.Kind != "" }

// StateIndicator returns the indicator the Definition declares for a state,
// one of States. A state without one shows nothing (Q32).
func (definition Definition) StateIndicator(state string) (Indicator, bool) {
	indicator, declared := definition.states[state]
	return indicator, declared
}

// Status returns the indicator shown while the Stage's activation is
// active, if the Stage declares one (Q19, Q31).
func (stage Stage) Status() (Indicator, bool) { return stage.status, stage.status.declared() }
