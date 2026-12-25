package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The operations are what people do with a Work Item in Omnigrex itself, beside
// the Human Actions (human_actions.go). Each one takes effect before it returns,
// and the mirroring brings it to the Linked Issue later (UI-Q41). Of the
// operations in this file, only LinkIssue reads the Code Host; decision 0106
// tells what else does. The key of its Submission makes it act once, as that of
// a Human Action does (UI-Q12): a repeated one changes nothing and returns who
// acted first, whatever happened since. A refusal has its reason and changes
// nothing, and its key is still free.

const (
	// MaxTitle bounds a title that is written in Omnigrex, in characters, and
	// MaxDescription a description, in bytes, so that an Issue can hold both,
	// with what Omnigrex adds to its body.
	MaxTitle       = 256
	MaxDescription = 60000
)

// notAdmitted is the reason for which an operation was refused.
type notAdmitted string

func (reason notAdmitted) Error() string { return string(reason) }

func refusal(format string, arguments ...any) error {
	return notAdmitted(fmt.Sprintf(format, arguments...))
}

// ReplaceTexts replaces the title and the description of the Work Item with a
// revision by the submission's person (UI-Q5), which keeps the key. One that is nil
// stays as it is now, so an edit of the other one takes back nothing that changed
// meanwhile. Texts that the Work Item has already are accepted without a revision.
func (coordinator *Coordinator) ReplaceTexts(ctx context.Context, workItem string, title, description *string, submission Submission) (ActionResult, error) {
	submission, operation, err := submission.checked("edit")
	if err != nil {
		return ActionResult{}, err
	}
	if title == nil && description == nil {
		return ActionResult{}, fmt.Errorf("an edit has a title or a description: %w", repository.ErrInvalid)
	}
	result := ActionResult{}
	_, err = coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		result = ActionResult{Accepted: true, By: submission.By}
		if index := slices.IndexFunc(item.Texts, func(revision repository.TextRevision) bool { return revision.Operation == operation }); index >= 0 {
			result = repeatOf(item.Texts[index].Author, submission.By)
			return errUnchanged
		}
		latest := item.Texts[len(item.Texts)-1]
		edited := repository.TextRevision{Title: latest.Title, Description: latest.Description, Author: submission.By, At: coordinator.config.Now(), Operation: operation}
		// A text from the Code Host may be one that nobody could write here, and stays.
		if title != nil && strings.TrimSpace(*title) != latest.Title {
			edited.Title = strings.TrimSpace(*title)
			if err := coordinator.checkTitle(edited.Title); err != nil {
				return err
			}
		}
		if description != nil && *description != latest.Description {
			edited.Description = *description
			if err := checkDescription(edited.Description); err != nil {
				return err
			}
		}
		if edited.Title == latest.Title && edited.Description == latest.Description {
			return errUnchanged
		}
		item.Texts = append(item.Texts, edited)
		coordinator.requestIssueWrite(item)
		return nil
	})
	return resultOf(result, err)
}

// checkTitle refuses a title that no Work Item can have when a person writes it.
func (coordinator *Coordinator) checkTitle(title string) error {
	if title == "" || utf8.RuneCountInString(title) > MaxTitle || strings.ContainsAny(title, "\x00\r\n") {
		return refusal("a title has 1 to %d characters on one line.", MaxTitle)
	}
	if !coordinator.config.Provider.ShowsTitle(title) {
		return refusal("nothing of the title is left without Omnigrex's own marks and control characters.")
	}
	return nil
}

func checkDescription(description string) error {
	if len(description) > MaxDescription || strings.ContainsRune(description, 0) {
		return refusal("a description has at most %d bytes, without NUL characters.", MaxDescription)
	}
	return nil
}

// resultOf is result, unless the operation was refused or failed with err.
func resultOf(result ActionResult, err error) (ActionResult, error) {
	var reason notAdmitted
	if errors.As(err, &reason) {
		return ActionResult{Reason: string(reason)}, nil
	}
	if err != nil {
		return ActionResult{}, err
	}
	return result, nil
}

// operate applies the operation action to the Work Item once: apply changes it now
// and returns the text of the entry that tells of that, which names the
// submission's person and holds its key.
func (coordinator *Coordinator) operate(ctx context.Context, workItem, action string, submission Submission, apply func(item *repository.WorkItem, now time.Time) (string, error)) (ActionResult, error) {
	submission, operation, err := submission.checked(action)
	if err != nil {
		return ActionResult{}, err
	}
	result := ActionResult{}
	_, err = coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		// The Work Item is read before its conversation, as in move.
		text, now, err := "", coordinator.config.Now(), error(nil)
		first, repeated, failure := coordinator.acted(ctx, workItem, repository.EntryHumanAction, operation, submission.By)
		if failure == nil && !repeated {
			if text, err = apply(item, now); err != nil {
				// Looked up again: what an equal submission did since may be the
				// reason of this refusal.
				first, repeated, failure = coordinator.acted(ctx, workItem, repository.EntryHumanAction, operation, submission.By)
			}
		}
		switch {
		case failure != nil:
			return failure
		case repeated:
			result = first
			return errUnchanged
		case err != nil:
			return err
		}
		result = ActionResult{Accepted: true, By: submission.By}
		item.Entries = append(item.Entries, humanAction(submission.By, now, operation, text)...)
		return nil
	})
	return resultOf(result, err)
}

// Close closes the Work Item, which ends its Attempt as closing its Linked
// Issue does (close).
func (coordinator *Coordinator) Close(ctx context.Context, workItem string, submission Submission) (ActionResult, error) {
	return coordinator.operate(ctx, workItem, ActionClose, submission, func(item *repository.WorkItem, now time.Time) (string, error) {
		if reason := closeRefusal(*item); reason != "" {
			return "", notAdmitted(reason)
		}
		if _, err := coordinator.close(ctx, item, now, false, reasonCancelled); err != nil {
			return "", err
		}
		coordinator.requestStateWrite(item)
		return "Closed the Work Item.", nil
	})
}

// closeRefusal and reopenRefusal are why item cannot be closed and reopened, or
// "".
func closeRefusal(item repository.WorkItem) string {
	if item.Closed {
		return repository.WorkItemName(item.Number) + " is closed already."
	}
	return ""
}

func reopenRefusal(item repository.WorkItem) string {
	if !item.Closed {
		return repository.WorkItemName(item.Number) + " is not closed."
	}
	return ""
}

// Reopen reopens the closed Work Item, as reopening its Linked Issue does:
// nothing runs until somebody starts it again.
func (coordinator *Coordinator) Reopen(ctx context.Context, workItem string, submission Submission) (ActionResult, error) {
	return coordinator.operate(ctx, workItem, ActionReopen, submission, func(item *repository.WorkItem, _ time.Time) (string, error) {
		if reason := reopenRefusal(*item); reason != "" {
			return "", notAdmitted(reason)
		}
		reopen(item)
		coordinator.requestStateWrite(item)
		return "Reopened the Work Item.", nil
	})
}

// requestStateWrite requests that the Linked Issue, if any, gets the state of
// the Work Item, which was just closed or reopened. While GitHub
// collaboration is off, it only records whether the two differ now (UI-Q42).
func (coordinator *Coordinator) requestStateWrite(item *repository.WorkItem) {
	mirror := &item.Mirror
	if coordinator.config.CollaborationOff {
		mirror.LeftApart, mirror.StateWaits = item.Mirrored() && !mirror.LeftApart && !mirror.StateWaits, false
		return
	}
	mirror.LeftApart, mirror.StateWaits = false, item.Mirrored()
	coordinator.requestIssueWrite(item)
}

// CreateIssue asks for a new Issue for the Work Item, which has none (UI-Q15,
// Q16). The mirroring creates it and links it. Once that gave up, this asks
// again, and what the earlier tries may have created is found.
func (coordinator *Coordinator) CreateIssue(ctx context.Context, workItem string, submission Submission) (ActionResult, error) {
	return coordinator.operate(ctx, workItem, "create_issue", submission, func(item *repository.WorkItem, now time.Time) (string, error) {
		if err := coordinator.admitsLink(ctx, *item); err != nil {
			return "", err
		}
		if err := coordinator.admitsIssue(ctx, *item); err != nil {
			return "", err
		}
		if item.Mirror.Asked.IsZero() {
			item.Mirror.Asked = now
		}
		item.Mirror.Changes++
		return "Asked for a Linked Issue.", nil
	})
}

// admitsLink refuses to create or link an Issue for a reason of linkRefusal.
func (coordinator *Coordinator) admitsLink(ctx context.Context, item repository.WorkItem) error {
	lanes, err := coordinator.config.Repositories.Mirroring.Lanes(ctx, item.ID)
	if err != nil {
		return err
	}
	if reason := coordinator.linkRefusal(item, lanes); reason != "" {
		return notAdmitted(reason)
	}
	return nil
}

// admitsIssue refuses a new Issue for item in a repository that Omnigrex is not
// installed on. It asks the Code Host only when the stored list lacks the repository.
// While nobody can tell, the Issue is asked for, and the mirroring creates it later.
func (coordinator *Coordinator) admitsIssue(ctx context.Context, item repository.WorkItem) error {
	if unlisted, err := coordinator.unlisted(ctx, item.Repository); err != nil || !unlisted {
		return err
	}
	_, err := coordinator.readsForPerson(ctx, coordinator.referenceOf(item)).open()
	if refused := notAdmitted(""); errors.As(err, &refused) {
		return refused
	}
	return ctx.Err()
}

// linkRefusal is why Omnigrex can neither create an Issue for item, whose lanes are
// given, nor link one to it: it has one, one is being created, it is closed, or GitHub
// collaboration is off. It is "" without such a reason.
func (coordinator *Coordinator) linkRefusal(item repository.WorkItem, lanes []repository.MirrorJob) string {
	name := repository.WorkItemName(item.Number)
	switch {
	case coordinator.config.CollaborationOff:
		return "GitHub collaboration is turned off for this Omnigrex installation, so no Issue can be created or linked."
	case item.Issue.ID != 0:
		return fmt.Sprintf("%s is linked to %s already.", name, coordinator.config.Provider.NameSubject(item.Issue))
	case item.Closed:
		return name + " is closed; reopen it first."
	case creatingIssue(item, lanes):
		return "an Issue for " + name + " is being created already."
	}
	return ""
}

// LinkIssue links the Work Item, which has no Linked Issue, to the open Issue
// number of its repository, which belongs to no Work Item (UI-Q15, Q16). The
// comments that the Issue has become entries, and the mirroring then gives it
// the title and description of the Work Item. A comment made between reading
// the Issue and linking it is left out, and a closing then may be missed
// (UI-Q42). An Issue that cannot be linked is refused. Another failure to read it,
// such as an outage (integration.Unreachable) or a missing permission (NeedsAccess),
// is a failure.
func (coordinator *Coordinator) LinkIssue(ctx context.Context, workItem string, number int64, submission Submission) (ActionResult, error) {
	var issue repository.LinkedIssue
	result, err := coordinator.operate(ctx, workItem, "link_issue", submission, func(item *repository.WorkItem, _ time.Time) (string, error) {
		if err := coordinator.admitsLink(ctx, *item); err != nil {
			return "", err
		}
		if _, err := coordinator.readsForPerson(ctx, coordinator.referenceOf(*item)).open(); err != nil {
			return "", codeHostFailure{err}
		}
		existing, err := coordinator.config.Provider.ReadIssue(ctx, item.Repository, number)
		unlinkable := integration.Unlinkable("")
		if refused := errors.As(err, &unlinkable); err != nil && !refused {
			return "", codeHostFailure{err}
		}
		if unlinkable != "" {
			return "", refusal("%s.", unlinkable)
		}
		issue = existing.Issue
		item.Issue = issue
		item.Mirror.Title, item.Mirror.Description = repository.MirroredText{}, repository.MirroredText{}
		item.Mirror.StateWaits, item.Mirror.LeftApart = false, false
		// The Issue is a person's, who decides where it belongs.
		item.Mirror.NestWaits = false
		coordinator.requestIssueWrite(item)
		if len(item.Attempts) != 0 {
			requestProjection(item)
		}
		var others []integration.Comment
		for _, comment := range existing.Comments {
			if comment.Origin != item.ID {
				others = append(others, comment)
			}
		}
		item.Entries = backfilled(others)
		return fmt.Sprintf("Linked %s.", coordinator.config.Provider.NameSubject(issue)), nil
	})
	if errors.Is(err, repository.ErrExists) {
		return ActionResult{Reason: coordinator.config.Provider.NameSubject(issue) + " belongs to another Work Item."}, nil
	}
	return result, err
}
