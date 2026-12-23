package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Ingest implements integration.Core: it records a comment in the
// conversation of the Work Item it concerns (UI-Q6), unless Omnigrex posted it
// for that Work Item. A comment that a conversation holds stays in it, so an
// edit or a deletion reaches it whatever became of its Change Proposal. The
// Work Item of any other comment on a Change Proposal is the one that is
// associated with it, or, while none is, the one that the Change Proposal
// claims and may belong to (integration.Provider.Claims).
func (coordinator *Coordinator) Ingest(ctx context.Context, comment integration.Comment) (repository.Entry, bool, error) {
	holder, err := coordinator.config.Repositories.Conversation.WithComment(ctx, comment.Entry.CommentID)
	if err == nil {
		comment.WorkItem, comment.ChangeProposal = integration.WorkItemReference{ID: holder, Repository: comment.WorkItem.Repository}, nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return repository.Entry{}, false, err
	}
	if len(comment.ChangeProposal) != 0 {
		associated, err := coordinator.config.Repositories.WorkItems.WithChangeProposal(ctx, comment.WorkItem.Repository.ID, comment.Associated)
		if err == nil {
			comment.WorkItem.ID = associated
		} else if !errors.Is(err, repository.ErrNotFound) {
			return repository.Entry{}, false, err
		}
	}
	reference, item, found, err := coordinator.find(ctx, comment.WorkItem)
	if err != nil || !found || comment.Origin == item.ID {
		return repository.Entry{}, false, err
	}
	if len(comment.ChangeProposal) != 0 && !coordinator.config.Provider.Claims(reference, item.ChangeProposal, comment.ChangeProposal) {
		return repository.Entry{}, false, nil
	}
	entry, err := coordinator.config.Repositories.Conversation.Record(ctx, item.ID, comment.Entry)
	return entry, err == nil, err
}

// backfilled are the entries of the comments that a new Work Item's
// conversation starts with (UI-Q16).
func backfilled(comments []integration.Comment) []repository.Entry {
	entries := make([]repository.Entry, 0, len(comments))
	for _, comment := range comments {
		comment.Entry.Backfilled = true
		entries = append(entries, comment.Entry)
	}
	return entries
}

// Record implements integration.Core.
func (coordinator *Coordinator) Record(ctx context.Context, workItem string, entry repository.Entry) error {
	if entry.At.IsZero() {
		entry.At = coordinator.config.Now()
	}
	if _, err := coordinator.config.Repositories.Conversation.Record(ctx, workItem, entry); err != nil {
		return fmt.Errorf("record in the conversation of Work Item %s: %w", workItem, err)
	}
	return nil
}

// EditTexts implements integration.Core: it appends the title and
// description of an edit as a revision (UI-Q5). The last write wins: an edit
// that is older than the latest revision appends nothing. A newer edit that
// leaves both texts as they are recorded undid one that was not delivered
// yet, so it appends them again with its time, which that one is older than.
func (coordinator *Coordinator) EditTexts(ctx context.Context, workItem integration.WorkItemReference, texts repository.TextRevision) error {
	reference, _, found, err := coordinator.find(ctx, workItem)
	if err != nil || !found {
		return err
	}
	return coordinator.appendTexts(ctx, reference.ID, texts)
}

func (coordinator *Coordinator) appendTexts(ctx context.Context, id string, texts repository.TextRevision) error {
	if texts.At.IsZero() {
		texts.At = coordinator.config.Now()
	}
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", id, err)
		}
		latest := item.Texts[len(item.Texts)-1]
		if !texts.Updated.IsZero() && texts.Updated.Before(latest.Updated) || restates(latest, texts) {
			return nil
		}
		item.Texts = append(item.Texts, texts)
		if _, err = coordinator.config.Repositories.WorkItems.Save(ctx, item); !errors.Is(err, repository.ErrStale) {
			if err != nil {
				return fmt.Errorf("store the title and description of Work Item %s: %w", id, err)
			}
			return nil
		}
	}
	return fmt.Errorf("store the title and description of Work Item %s: %w", id, repository.ErrStale)
}

// restates reports whether texts say nothing that latest does not: the same
// title and description, as of the same time, by the same author or an unknown
// one. All of Omnigrex's Apps are one author.
func restates(latest, texts repository.TextRevision) bool {
	sameAuthor := texts.Author == latest.Author || texts.Author == unknownPerson || texts.Author.Kind == repository.PersonOmnigrex && latest.Author.Kind == repository.PersonOmnigrex
	return texts.Title == latest.Title && texts.Description == latest.Description &&
		!texts.Updated.After(latest.Updated) && (sameAuthor || !texts.Updated.Equal(latest.Updated))
}

// perform runs an action through the provider and records what it published,
// so that the next Turn reads it. The record is under the action's key, so a
// try after a failure between the two records it once.
func (coordinator *Coordinator) perform(ctx context.Context, request integration.ActionRequest) error {
	published, err := coordinator.config.Provider.Act(ctx, request)
	if err != nil {
		return err
	}
	if published.Texts != nil {
		if err := coordinator.appendTexts(ctx, request.WorkItem.ID, *published.Texts); err != nil {
			return err
		}
	}
	return coordinator.recordPosted(ctx, request.WorkItem.ID, request.Key, published.Message, published.ChangeProposal)
}

// recordPosted records text, which Omnigrex posted in a comment under key, as
// a message of its own, or nothing for "".
func (coordinator *Coordinator) recordPosted(ctx context.Context, workItem, key, text string, changeProposal int64) error {
	if text == "" {
		return nil
	}
	return coordinator.Record(ctx, workItem, repository.Entry{
		Kind: repository.EntryMessage, Author: repository.OmnigrexPerson, Text: text, Operation: key, ChangeProposal: changeProposal,
	})
}

// humanAction is the entry of what actor did in the delivery, or none for a
// cause that is no human.
func (coordinator *Coordinator) humanAction(actor repository.Person, delivery, text string) []repository.Entry {
	if actor == (repository.Person{}) {
		return nil
	}
	return []repository.Entry{{Kind: repository.EntryHumanAction, Author: actor, At: coordinator.config.Now(), Text: text, Operation: delivery}}
}

// startAction is the entry of the human event that starts stage, or none for
// a review or a push, which are no entries of a conversation. The comment of
// a command becomes the entry of its action.
func (coordinator *Coordinator) startAction(ctx context.Context, event humanEvent, workItem, stage string) ([]repository.Entry, error) {
	switch {
	case event.kind == triggerBinding:
		return coordinator.humanAction(event.actor, event.delivery, startedText(event.value)), nil
	case event.kind == triggerResume:
		return coordinator.humanAction(event.actor, event.delivery, fmt.Sprintf("Resumed the work at the Stage %s.", stage)), nil
	case definition.TriggerProvidesChangeProposal(event.kind):
		return nil, nil
	case event.comment == 0:
		return coordinator.humanAction(event.actor, event.delivery, fmt.Sprintf("Asked for the Stage %s with the %s %s.", stage, definition.TriggerNoun(event.kind), event.value)), nil
	}
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, workItem)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(entries, func(entry repository.Entry) bool { return entry.CommentID == event.comment })
	if index < 0 {
		return nil, nil
	}
	entry := entries[index]
	entry.Kind, entry.Operation = repository.EntryHumanAction, event.delivery
	return []repository.Entry{entry}, nil
}

func startedText(workflow string) string { return fmt.Sprintf("Started the Workflow %s.", workflow) }

// recordRefusal records the report of a refusal, under its key, in the
// conversation of the Work Item it concerns, if that exists.
func (coordinator *Coordinator) recordRefusal(ctx context.Context, refusal integration.Refusal, report string) error {
	err := coordinator.Record(ctx, refusal.WorkItem.ID, repository.Entry{
		Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson, At: coordinator.config.Now(), Text: report, Operation: refusal.Key,
	})
	if errors.Is(err, repository.ErrNotFound) {
		return nil
	}
	return err
}
