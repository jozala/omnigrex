package configurabletarget

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// HumanAction is one action of a person on a Work Item, as the API of
// milestone M9 will pass it to the core (M8 slice S4; M8 plan section 2.4;
// decision 0108).
type HumanAction struct {
	Kind ActionKind
	// Name is the name of a declared action, or the Workflow to start.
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

// The operations of slice S3 (Operations), which Act runs too. The Issue to link
// is the HumanAction.Target, and so is the new title of an edit, whose Text is
// the new description.
const (
	ActionEdit        ActionKind = "edit"
	ActionClose       ActionKind = "close"
	ActionReopen      ActionKind = "reopen"
	ActionCreateIssue ActionKind = "create issue"
	ActionLinkIssue   ActionKind = "link issue"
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
	// Name is the name of a declared action, its button's label, the Workflow
	// that a start starts, and "" for any other built-in action.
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

// Available returns the actions of the Work Item workItem, such as W-1: every
// action that the Definition which its triggers are matched on now declares,
// and the built-in ones, by the same rules by which Act admits or refuses
// them.
func (actions HumanActions) Available(ctx context.Context, workItem string) ([]AvailableAction, error) {
	id, err := actions.find(ctx, workItem)
	if err != nil {
		return nil, err
	}
	available, err := actions.adapter.Coordinator().AvailableActions(ctx, id)
	if err != nil {
		return nil, err
	}
	shown := make([]AvailableAction, 0, len(available.Actions))
	for _, action := range available.Actions {
		kind, name := ActionKind(action.Name), ""
		switch {
		case action.Declared:
			kind, name = ActionDeclared, action.Name
		case kind == ActionStart:
			name = action.Workflow
		}
		shown = append(shown, AvailableAction{
			Kind: kind, Name: name, Description: action.Description, Input: action.Input,
			Admissible: action.Admissible, Reason: action.Reason, Key: action.Key,
		})
	}
	return shown, nil
}

// Act runs action on the Work Item workItem through the core operation of its
// kind, the one that GitHub's events call too, and returns what became of it.
// A repeated Key changes nothing and returns the first result, whoever repeats
// it and whatever happened since. A refused action changes nothing and has not
// acted, so its Key is still free. An error is a failure of Omnigrex, never a
// refusal.
func (actions HumanActions) Act(ctx context.Context, workItem string, action HumanAction) (ActionResult, error) {
	id, err := actions.find(ctx, workItem)
	if err != nil {
		return ActionResult{}, err
	}
	submission := submissionOf(action.By, action.Key, action.Text)
	core := actions.adapter.Coordinator()
	var result coordinator.ActionResult
	switch action.Kind {
	case ActionDeclared:
		result, err = core.RunAction(ctx, id, action.Name, submission)
	case ActionResume:
		result, err = core.ResumeWork(ctx, id, submission)
	case ActionComment:
		result, err = core.Comment(ctx, id, submission)
	case ActionStart:
		result, err = actions.startWorkflow(ctx, id, action.Name, submission)
	case ActionEdit:
		result, err = core.ReplaceTexts(ctx, id, &action.Target, &action.Text, submission)
	case ActionClose:
		result, err = core.Close(ctx, id, submission)
	case ActionReopen:
		result, err = core.Reopen(ctx, id, submission)
	case ActionCreateIssue:
		result, err = core.CreateIssue(ctx, id, submission)
	case ActionLinkIssue:
		number, invalid := strconv.ParseInt(action.Target, 10, 64)
		if invalid != nil {
			return ActionResult{}, invalid
		}
		result, err = core.LinkIssue(ctx, id, number, submission)
	default:
		result, err = core.GiveInput(ctx, id, string(action.Kind), action.Target, submission)
	}
	return ActionResult{
		Accepted: result.Accepted, Reason: result.Reason,
		By: Person{Kind: personKinds[result.By.Kind], Name: result.By.Name, ExternalID: result.By.ExternalID},
	}, err
}

// submissionOf is the submission of text by the person by under key.
func submissionOf(by Person, key, text string) coordinator.Submission {
	submission := coordinator.Submission{By: repository.Person{Name: by.Name, ExternalID: by.ExternalID}, Key: key, Text: text}
	for stored, kind := range personKinds {
		if kind == by.Kind {
			submission.By.Kind = stored
		}
	}
	return submission
}

// find returns the ID of the Work Item with the reference workItem.
func (actions HumanActions) find(ctx context.Context, workItem string) (string, error) {
	number, err := strconv.ParseInt(strings.TrimPrefix(workItem, "W-"), 10, 64)
	if err != nil {
		return "", fmt.Errorf("the Work Item reference %q: %w", workItem, err)
	}
	return actions.adapter.workItems.Numbered(ctx, number)
}
