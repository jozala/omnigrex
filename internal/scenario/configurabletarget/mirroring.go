package configurabletarget

import (
	"context"
	"fmt"
	"strconv"
	"strings"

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
type Operations struct {
	core         *coordinator.Coordinator
	repositories repository.Repositories
}

// compose keeps the core and the repositories that a target was composed with,
// for Operations.
func (observed *Intake) compose(core *coordinator.Coordinator, repositories repository.Repositories) {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	observed.operations = Operations{core: core, repositories: repositories}
}

// Operations are the core operations of the target built over observed.
func (observed *Intake) Operations() Operations {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	return observed.operations
}

// workItem is the ID of the Work Item of reference, such as W-1.
func (operations Operations) workItem(ctx context.Context, reference string) (string, error) {
	number, err := strconv.ParseInt(strings.TrimPrefix(reference, "W-"), 10, 64)
	if err != nil {
		return "", fmt.Errorf("the reference %s names no Work Item: %w", reference, err)
	}
	return operations.repositories.WorkItems.Numbered(ctx, number)
}

// stored is an Omnigrex user as the core records one.
func (person Person) stored() repository.Person {
	return repository.Person{Kind: repository.PersonOmnigrexUser, Name: person.Name, ExternalID: person.ExternalID}
}

// PostMessage adds the message text of person to the conversation. Every call
// is a submission of its own.
func (operations Operations) PostMessage(ctx context.Context, person Person, reference, text string) error {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return err
	}
	return operations.core.PostMessage(ctx, id, person.stored(), uuid.NewString(), text)
}

// EditTexts replaces the title and the description of the Work Item with a
// revision by person (UI-Q5).
func (operations Operations) EditTexts(ctx context.Context, person Person, reference, title, description string) error {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return err
	}
	return operations.core.ReplaceTexts(ctx, id, person.stored(), title, description)
}

// Close closes the Work Item, as closing its Linked Issue does, and Reopen
// reopens it, as reopening the Issue does. Each is a human action of person's.
func (operations Operations) Close(ctx context.Context, person Person, reference string) error {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return err
	}
	return operations.core.Close(ctx, id, person.stored(), uuid.NewString())
}

// Reopen reopens the Work Item: see Close.
func (operations Operations) Reopen(ctx context.Context, person Person, reference string) error {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return err
	}
	return operations.core.Reopen(ctx, id, person.stored(), uuid.NewString())
}

// CreateIssue asks for a new Issue in the repository of the Work Item, which
// has no Linked Issue, and links it (UI-Q15, Q16).
func (operations Operations) CreateIssue(ctx context.Context, person Person, reference string) error {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return err
	}
	return operations.core.CreateIssue(ctx, id, person.stored(), uuid.NewString())
}

// LinkIssue links the Work Item, which has no Linked Issue, to the existing
// Issue number of its repository, which belongs to no Work Item (UI-Q15, Q16).
func (operations Operations) LinkIssue(ctx context.Context, person Person, reference string, number int) error {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return err
	}
	return operations.core.LinkIssue(ctx, id, person.stored(), uuid.NewString(), int64(number))
}

// MirroringFailure is what the Work Item shows of a lasting failure of its
// mirroring, or "" when it shows none (UI-Q41).
func (operations Operations) MirroringFailure(ctx context.Context, reference string) (string, error) {
	id, err := operations.workItem(ctx, reference)
	if err != nil {
		return "", err
	}
	failures, err := operations.core.MirroringFailures(ctx, id)
	if err != nil || len(failures) == 0 {
		return "", err
	}
	return failures[0].Failure, nil
}
