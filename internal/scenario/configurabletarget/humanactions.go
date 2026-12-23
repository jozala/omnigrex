package configurabletarget

import "context"

// HumanAction is one action of a person on a Work Item, as the API of
// milestone M9 will pass it to the core (M8 slice S4; M8 plan section 2.4;
// decision 0108).
type HumanAction struct {
	Kind ActionKind
	// Name is the name of a declared action.
	Name string
	// Target is what an answer or an amendment is for: the short reference
	// of the question round, such as R1, or of the accepted input, such as
	// A1.
	Target string
	// Text is what the person wrote: the input of a declared action, the
	// note of a resume (UI-Q40), or the message, "" for none.
	Text string
	// By is the person who acts. The core checks no repository role of
	// theirs: that is its caller's decision (UI-Q12).
	By Person
	// Key is the idempotency key. The key of an action that moves the
	// Workflow is the AvailableAction.Key that the person saw, and a message
	// has a key of its own per submission.
	Key string
}

// ActionKind is the kind of a HumanAction: one that a Definition declares
// with omnigrex_action (UI-Q11), or one that every Work Item offers
// (UI-Q10). Only the kinds that a scenario of S4 needs have a constant.
type ActionKind string

const (
	ActionDeclared ActionKind = "declared"
	ActionResume   ActionKind = "resume"
	ActionComment  ActionKind = "comment"
	ActionAnswer   ActionKind = "answer"
	ActionAmend    ActionKind = "amend"
	ActionSteer    ActionKind = "steer"
)

// ActionResult is what became of a HumanAction.
type ActionResult struct {
	// Accepted reports that the core admitted the action. Reason is why it
	// did not, for the person to read, and "" for an accepted one.
	Accepted bool
	Reason   string
	// By is the person whose action was accepted: for a repeated key the one
	// who acted first, so that a duplicate shows who already acted (UI-Q12).
	By Person
}

// AvailableAction is one action of a Work Item as the query of the plan's
// section 2.4 returns it.
type AvailableAction struct {
	Kind ActionKind
	// Name is the name of a declared action, its button's label, and "" for
	// a built-in action.
	Name string
	// Description and Input are the declaration's: Input is none, optional,
	// or required, and optional when the Definition says nothing (UI-Q11).
	// Both are "" for a built-in action.
	Description, Input string
	// Admissible reports whether the core would admit the action now, and
	// Reason is why not, "" for an admissible one (UI-Q12). It is the Reason
	// of the ActionResult of the same action tried now.
	Admissible bool
	Reason     string
	// Key is the idempotency key of the action for everyone who sees the
	// Work Item as it is now: made from the Work Item, the action, and the
	// latest Attempt and activation.
	Key string
}

// HumanActions are the core's Human Action operations of one composed
// target, which the M8 S4 acceptance scenarios (m8_s4_test.go) call as the
// M9 API will. The scenarios need nothing else of them, and nothing here
// says how the core splits or names them.
type HumanActions struct {
	adapter *Adapter
}

// HumanActionsOf returns the Human Actions of the target that records its
// intake in observed, once the target is built.
func HumanActionsOf(observed *Intake) HumanActions {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	return HumanActions{adapter: observed.adapter}
}

// Available must return the actions of the Work Item workItem, such as W-1:
// every action that the Definition which its triggers are matched on now
// declares, and the built-in ones, by the same rules by which Act admits or
// refuses them. Until M8 S4 implements the query it returns none.
func (actions HumanActions) Available(ctx context.Context, workItem string) ([]AvailableAction, error) {
	return nil, nil
}

// Act must run action on the Work Item workItem through the core operation
// of its kind, the one that GitHub's events call too, and return what became
// of it. A repeated Key changes nothing and returns the first result, whoever
// repeats it and whatever happened since. A refused action changes nothing
// and has not acted, so its Key is still free. An error is a failure of
// Omnigrex, never a refusal. Until M8 S4 implements the operations, Act does
// nothing and accepts nothing.
func (actions HumanActions) Act(ctx context.Context, workItem string, action HumanAction) (ActionResult, error) {
	return ActionResult{}, nil
}
