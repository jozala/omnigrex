package definition

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/jozala/omnigrex/internal/role"
)

// The registries hold every Stage kind, trigger kind, outcome kind, and
// action kind that the merged slices implement (plan section 6.5). Each kind
// registers itself from a file of its own, named after the kind, so parallel
// slices add files instead of editing shared switches. The JSON Schema and
// the validator are both derived from these registries; a construct no
// registry holds is rejected, never ignored.
var (
	stageKinds   = map[string]stageKind{}
	triggerKinds = map[string]triggerKind{}
	outcomeKinds = map[string]outcomeKind{}
	actionKinds  = map[string]actionKind{}
)

// Registries lists the sorted kind names of each registry.
type Registries struct {
	StageKinds, Triggers, OutcomeKinds, Actions []string
}

// Registered returns the kinds of every registry, each sorted by name.
func Registered() Registries {
	return Registries{
		StageKinds:   sortedNames(stageKinds),
		Triggers:     sortedNames(triggerKinds),
		OutcomeKinds: sortedNames(outcomeKinds),
		Actions:      sortedNames(actionKinds),
	}
}

func sortedNames[T any](registry map[string]T) []string {
	if len(registry) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(registry))
}

// stageKind is one registered Stage kind.
type stageKind struct {
	name string
	// implicit marks the kind of a Stage without a kind member. At most one
	// kind is implicit.
	implicit bool
	// properties are the JSON Schemas of the kind's own Stage members, beside
	// kind, triggers, and outcomes, and required the members it needs.
	properties func() map[string]any
	required   []string
	// outcomes is the JSON Schema of the kind's outcomes member, or nil for
	// named outcomes that each map to a registered outcome kind, which a
	// Turn of the Stage declares (Q5).
	outcomes func() map[string]any
	// outcomesVerifyHead marks a kind whose outcomes always verify the
	// Change Proposal head they decided on, so the events their actions emit
	// provide the change_proposal input (Q17), whatever their outcome kind.
	outcomesVerifyHead bool
	// budgeted marks a kind whose activations an activation budget bounds,
	// with the members max_activations_per_attempt and on_limit_exhausted
	// (Q11). A Stage of an unbudgeted kind is activated only by events that
	// Stages of budgeted kinds emit, so their budgets bound its loop.
	budgeted bool
	// triggerInputs are the input sources that every trigger of a Stage of
	// the kind must provide, beside the Stage's own inputs (Q17).
	triggerInputs []string
	// configure reads the kind's own members of a structurally valid Stage
	// into stage.
	configure func(stage *Stage, members map[string]any) error
	// validate applies the kind's semantic rules to a decoded Stage.
	validate func(stage Stage) error
	// canonical returns the kind's own members of stage in canonical form.
	canonical func(stage Stage) map[string]any
}

// triggerKind is one registered trigger kind: an object with one member
// named after the kind and, for a human trigger, the optional modifiers
// actor and reactivates.
type triggerKind struct {
	name string
	// value is the JSON Schema of the member's value, a string.
	value func() map[string]any
	// human marks a kind that a human's action on GitHub fires (V5): it
	// takes the actor policy and the reactivates states, and it never
	// provides the event input, which only an emitted event is (Q17).
	human bool
	// providesChangeProposal marks a human kind whose occurrence carries
	// the Change Proposal revision it was made on, so it provides the
	// change_proposal input at that revision (Q17).
	providesChangeProposal bool
	// validate applies the kind's semantic rules to a structurally valid
	// value, or is nil.
	validate func(value string) error
	// key identifies the occurrences the trigger subscribes to, so that two
	// Stages never subscribe to the same one; nil keys by the value.
	key func(value string) string
}

// outcomeKind is one registered outcome kind: the Roles whose Turns may
// declare it (Q18) and its evidence contract (Q5).
type outcomeKind struct {
	name string
	// declarers are the Roles whose Turns may declare the kind.
	declarers []role.ID
	// verify checks the kind's evidence contract and returns the Change
	// Proposal head it verified, if the contract names one. clarification
	// is the clarification evidence that Declare already read once for the
	// declaration. A failed contract wraps ErrOutcomeEvidence; an evidence
	// read failure is returned as it is.
	verify func(ctx context.Context, evidence Evidence, clarification ClarificationEvidence) (head string, err error)
	// verifiesHead marks a kind whose contract always verifies a Change
	// Proposal head, so the events its outcome actions emit provide the
	// change_proposal input (Q17).
	verifiesHead bool
	// waits marks a kind whose declaration ends the Turn but keeps the
	// activation, which waits in its Stage (decision 0055). Its outcome
	// never ends the Attempt and runs no action.
	waits bool
	// handsOff marks a kind whose declaration ends its activation and moves
	// the Attempt to Human Handoff (Q12). Its outcome never ends the Attempt
	// and emits no event, since an Attempt in Human Handoff activates no
	// Stage.
	handsOff bool
}

// actionKind is one registered action kind: a one-member object whose
// member name is the kind, run as an ordered effect of an outcome or a hook
// (Q14).
type actionKind struct {
	name string
	// value is the JSON Schema of the member's value, a string.
	value func() map[string]any
	// ignorable marks a kind whose effect may fail, so that an action of
	// it may set ignore_failure (Q14). An action that cannot fail, such as
	// omnigrex_event, which commits with the change that emits it, may not.
	ignorable bool
}

func (kind outcomeKind) declarableBy(actor role.ID) bool {
	return slices.Contains(kind.declarers, actor)
}

func registerStageKind(kind stageKind) {
	if kind.implicit {
		for _, registered := range stageKinds {
			if registered.implicit {
				panic(fmt.Sprintf("definition: Stage kinds %s and %s are both implicit", registered.name, kind.name))
			}
		}
	}
	register(stageKinds, kind.name, kind)
}

func registerTriggerKind(kind triggerKind) { register(triggerKinds, kind.name, kind) }

func registerOutcomeKind(kind outcomeKind) { register(outcomeKinds, kind.name, kind) }

func registerActionKind(kind actionKind) { register(actionKinds, kind.name, kind) }

func register[T any](registry map[string]T, name string, kind T) {
	if !kindName.MatchString(name) {
		panic(fmt.Sprintf("definition: invalid kind name %q", name))
	}
	if _, duplicate := registry[name]; duplicate {
		panic(fmt.Sprintf("definition: kind %s is registered twice", name))
	}
	registry[name] = kind
}
