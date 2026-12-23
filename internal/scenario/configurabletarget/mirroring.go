package configurabletarget

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Operations are the core operations of M8 slice S3 (M8 plan sections 2.3 and
// 2.4), called as the API of M9 will call them: by an Omnigrex user
// (PersonOmnigrexUser), whose Name is the display name and whose ExternalID is
// a login or an email address, on the Work Item of a reference, such as W-1.
//
// An operation takes effect in Omnigrex before it returns, whatever state
// GitHub is in, and mirroring does its part on the Linked Issue later (UI-Q41).
// It returns an error when it was refused, and has then changed nothing.
type Operations struct{ HumanActions }

// Operations are the core operations of the target built over observed.
func (observed *Intake) Operations() Operations { return Operations{HumanActionsOf(observed)} }

// stored is an Omnigrex user as the core records one.
func (person Person) stored() repository.Person {
	return repository.Person{Kind: repository.PersonOmnigrexUser, Name: person.Name, ExternalID: person.ExternalID}
}

// PostMessage adds the message text of person to the conversation, as the
// Human Action of a comment. Every call is a submission of its own.
func (operations Operations) PostMessage(ctx context.Context, person Person, reference, text string) error {
	return operations.once(ctx, reference, HumanAction{Kind: ActionComment, By: person, Text: text})
}

// EditTexts replaces the title and the description of the Work Item with a
// revision by person (UI-Q5).
func (operations Operations) EditTexts(ctx context.Context, person Person, reference, title, description string) error {
	id, err := operations.find(ctx, reference)
	if err != nil {
		return err
	}
	result, err := operations.adapter.coordinator.ReplaceTexts(ctx, id, title, description, coordinator.Submission{By: person.stored(), Key: uuid.NewString()})
	return refusedOr(err, result.Accepted, result.Reason)
}

// Close closes the Work Item, as closing its Linked Issue does, and Reopen
// reopens it, as reopening the Issue does. Each is a human action of person's.
func (operations Operations) Close(ctx context.Context, person Person, reference string) error {
	return operations.once(ctx, reference, HumanAction{Kind: ActionClose, By: person})
}

// Reopen reopens the Work Item: see Close.
func (operations Operations) Reopen(ctx context.Context, person Person, reference string) error {
	return operations.once(ctx, reference, HumanAction{Kind: ActionReopen, By: person})
}

// CreateIssue asks for a new Issue in the repository of the Work Item, which
// has no Linked Issue, and links it (UI-Q15, Q16).
func (operations Operations) CreateIssue(ctx context.Context, person Person, reference string) error {
	return operations.once(ctx, reference, HumanAction{Kind: ActionCreateIssue, By: person})
}

// LinkIssue links the Work Item, which has no Linked Issue, to the existing
// Issue number of its repository, which belongs to no Work Item (UI-Q15, Q16).
func (operations Operations) LinkIssue(ctx context.Context, person Person, reference string, number int) error {
	return operations.once(ctx, reference, HumanAction{Kind: ActionLinkIssue, By: person, Target: strconv.Itoa(number)})
}

// once submits action under a key of its own.
func (operations Operations) once(ctx context.Context, reference string, action HumanAction) error {
	action.Key = uuid.NewString()
	result, err := operations.Act(ctx, reference, action)
	return refusedOr(err, result.Accepted, result.Reason)
}

// refusedOr is err, or the reason of a submission that was not accepted.
func refusedOr(err error, accepted bool, reason string) error {
	if err == nil && !accepted {
		return errors.New(reason)
	}
	return err
}

// MirroringFailure is what the Work Item shows of a lasting failure of its
// mirroring, or "" when it shows none (UI-Q41).
func (operations Operations) MirroringFailure(ctx context.Context, reference string) (string, error) {
	id, err := operations.find(ctx, reference)
	if err != nil {
		return "", err
	}
	failures, err := operations.adapter.coordinator.MirroringFailures(ctx, id)
	if err != nil || len(failures) == 0 {
		return "", err
	}
	return failures[0].Failure, nil
}
