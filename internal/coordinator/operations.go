package coordinator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The operations are what people do with a Work Item in Omnigrex itself. Each
// one takes effect before it returns, whatever state the Code Host is in, and
// the mirroring brings it to the Linked Issue later (UI-Q41); only LinkIssue
// needs the Code Host. The entry that an operation records has the operation
// key, which names one submission. A refusal is ErrRefused with its reason and
// changes nothing.

// ErrRefused is an operation that the state of its Work Item or its input does
// not admit.
var ErrRefused = errors.New("refused")

const (
	// MaxTitle bounds a title that is written in Omnigrex, in characters, and
	// MaxDescription a description, in bytes, so that an Issue can hold both,
	// with what Omnigrex adds to its body.
	MaxTitle       = 256
	MaxDescription = 60000
)

func refusal(format string, arguments ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, arguments...)...)
}

// PostMessage adds the message text of person to the conversation.
func (coordinator *Coordinator) PostMessage(ctx context.Context, workItem string, person repository.Person, operation, text string) error {
	if strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
		return refusal("a message needs a text, without NUL characters")
	}
	return coordinator.Record(ctx, workItem, repository.Entry{Kind: repository.EntryMessage, Author: person, Text: text, Operation: operation})
}

// ReplaceTexts replaces the title and the description of the Work Item with a
// revision by person (UI-Q5), unless they are the same already.
func (coordinator *Coordinator) ReplaceTexts(ctx context.Context, workItem string, person repository.Person, title, description string) error {
	title = strings.TrimSpace(title)
	switch {
	case title == "" || utf8.RuneCountInString(title) > MaxTitle || strings.ContainsAny(title, "\x00\r\n"):
		return refusal("a title has 1 to %d characters on one line", MaxTitle)
	case !coordinator.config.Provider.ShowsTitle(title):
		return refusal("nothing of the title is left without Omnigrex's own marks and control characters")
	}
	_, err := coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		latest := item.Texts[len(item.Texts)-1]
		if latest.Title == title && latest.Description == description {
			return errUnchanged
		}
		// A description from the Code Host may be longer, and a new title keeps it.
		if latest.Description != description && (len(description) > MaxDescription || strings.ContainsRune(description, 0)) {
			return refusal("a description has at most %d bytes, without NUL characters", MaxDescription)
		}
		item.Texts = append(item.Texts, repository.TextRevision{Title: title, Description: description, Author: person, At: coordinator.config.Now()})
		requestIssueWrite(item)
		return nil
	})
	return err
}

// Close closes the Work Item, which ends its Attempt as closing its Linked
// Issue does (close).
func (coordinator *Coordinator) Close(ctx context.Context, workItem string, person repository.Person, operation string) error {
	_, err := coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		if item.Closed {
			return refusal("%s is closed already", repository.WorkItemName(item.Number))
		}
		if _, err := coordinator.close(ctx, item, false); err != nil {
			return err
		}
		item.Entries = coordinator.humanAction(person, operation, "Closed the Work Item.")
		requestIssueWrite(item)
		return nil
	})
	return err
}

// Reopen reopens the closed Work Item, as reopening its Linked Issue does:
// nothing runs until somebody starts it again.
func (coordinator *Coordinator) Reopen(ctx context.Context, workItem string, person repository.Person, operation string) error {
	_, err := coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		if !item.Closed {
			return refusal("%s is not closed", repository.WorkItemName(item.Number))
		}
		reopen(item)
		item.Entries = coordinator.humanAction(person, operation, "Reopened the Work Item.")
		requestIssueWrite(item)
		return nil
	})
	return err
}

// CreateIssue asks for a new Issue for the Work Item, which has none (UI-Q15,
// Q16). The mirroring creates it and links it. Once that gave up, this asks
// again, and what the earlier tries may have created is found.
func (coordinator *Coordinator) CreateIssue(ctx context.Context, workItem string, person repository.Person, operation string) error {
	_, err := coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		if err := coordinator.admitsLink(ctx, *item); err != nil {
			return err
		}
		if item.Mirror.Asked.IsZero() {
			item.Mirror.Asked = coordinator.config.Now()
		}
		item.Mirror.Changes++
		item.Entries = coordinator.humanAction(person, operation, "Asked for a Linked Issue.")
		return nil
	})
	return err
}

// admitsLink refuses to link an Issue to a Work Item that has one, or for
// which one is being created.
func (coordinator *Coordinator) admitsLink(ctx context.Context, item repository.WorkItem) error {
	name := repository.WorkItemName(item.Number)
	if item.Issue.ID != 0 {
		return refusal("%s is linked to %s already", name, coordinator.config.Provider.NameSubject(item.Issue))
	}
	if item.Closed {
		return refusal("%s is closed; reopen it first", name)
	}
	lanes, err := coordinator.config.Repositories.Mirroring.Lanes(ctx, item.ID)
	if err != nil {
		return err
	}
	for _, lane := range lanes {
		if lane.Lane == repository.MirrorIssue && lane.Handled < item.Mirror.Changes {
			return refusal("an Issue for %s is being created already", name)
		}
	}
	return nil
}

// LinkIssue links the Work Item, which has no Linked Issue, to the open Issue
// number of its repository, which belongs to no Work Item (UI-Q15, Q16). The
// comments that the Issue has become entries, and the mirroring then gives it
// the title and description of the Work Item. A comment made between reading
// the Issue and linking it is left out (UI-Q42).
func (coordinator *Coordinator) LinkIssue(ctx context.Context, workItem string, person repository.Person, operation string, number int64) error {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	if err := coordinator.admitsLink(ctx, item); err != nil {
		return err
	}
	existing, err := coordinator.config.Provider.ReadIssue(ctx, item.Repository, number)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	_, err = coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		if err := coordinator.admitsLink(ctx, *item); err != nil {
			return err
		}
		item.Issue = existing.Issue
		item.Mirror.Title, item.Mirror.Description, item.Mirror.Closed = repository.MirroredText{}, repository.MirroredText{}, false
		requestIssueWrite(item)
		if len(item.Attempts) != 0 {
			requestProjection(item)
		}
		var others []integration.Comment
		for _, comment := range existing.Comments {
			if comment.Origin != item.ID {
				others = append(others, comment)
			}
		}
		item.Entries = append(backfilled(others), coordinator.humanAction(person, operation, fmt.Sprintf("Linked %s.", coordinator.config.Provider.NameSubject(existing.Issue)))...)
		return nil
	})
	if errors.Is(err, repository.ErrExists) {
		return refusal("%s belongs to another Work Item", coordinator.config.Provider.NameSubject(existing.Issue))
	}
	return err
}
