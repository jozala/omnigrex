package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Ingest implements integration.Core: it records a comment in the
// conversation of the Work Item it concerns (UI-Q6), unless Omnigrex posted it
// for that Work Item. A comment that a conversation holds stays in it, so an
// edit or a deletion reaches it whatever became of its Change Proposal.
//
// It opens the Work Item's collaboration first, so that a command in the
// comment finds the Work Item also before its first Turn.
func (coordinator *Coordinator) Ingest(ctx context.Context, comment integration.Comment) (repository.Entry, bool, error) {
	holder, err := coordinator.config.Repositories.Conversation.WithComment(ctx, comment.Entry.CommentID)
	if err == nil {
		comment.WorkItem, comment.ChangeProposal = integration.WorkItemReference{ID: holder, Repository: comment.WorkItem.Repository}, nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return repository.Entry{}, false, err
	}
	item, claims, found, err := coordinator.concernedBy(ctx, comment)
	if err != nil || !found || !claims {
		return repository.Entry{}, false, err
	}
	if err := coordinator.openCollaboration(ctx, item); err != nil {
		return repository.Entry{}, false, err
	}
	entry, err := coordinator.config.Repositories.Conversation.Record(ctx, item.ID, comment.Entry)
	return entry, err == nil, err
}

// concernedBy finds the Work Item that a comment or a Review concerns, unless
// Omnigrex posted it for that Work Item. The Work Item of one on a Change
// Proposal is the one that is associated with it, or, while none is, the one
// that the Change Proposal claims; claims reports whether the Change Proposal
// may belong to it (integration.Provider.Claims).
func (coordinator *Coordinator) concernedBy(ctx context.Context, comment integration.Comment) (item repository.WorkItem, claims, found bool, err error) {
	if len(comment.ChangeProposal) != 0 {
		if comment.WorkItem, err = coordinator.associatedWith(ctx, comment.WorkItem, comment.Associated); err != nil {
			return repository.WorkItem{}, false, false, err
		}
	}
	reference, item, found, err := coordinator.find(ctx, comment.WorkItem)
	if err != nil || !found || comment.Origin == item.ID {
		return repository.WorkItem{}, false, false, err
	}
	claims = len(comment.ChangeProposal) == 0 || coordinator.config.Provider.Claims(reference, item.ChangeProposal, comment.ChangeProposal)
	return item, claims, true, nil
}

// IngestReview implements integration.Core. A Review is recorded once, by its
// submission; an edit changes the text of the recorded one, whatever became of
// its Change Proposal since.
func (coordinator *Coordinator) IngestReview(ctx context.Context, review integration.Comment, read func(context.Context, *repository.Entry) error) error {
	item, claims, found, err := coordinator.concernedBy(ctx, review)
	if err != nil || !found {
		return err
	}
	recorded, err := coordinator.recordedReview(ctx, item.ID, review.Entry.Operation)
	if err != nil {
		return err
	}
	entry := review.Entry
	if entry.Edited && recorded == nil || !entry.Edited && (recorded != nil || !claims) {
		return nil
	}
	if recorded != nil {
		entry.Review = recorded.Review
	}
	if err := read(ctx, &entry); err != nil {
		return err
	}
	return coordinator.Record(ctx, item.ID, entry)
}

// recordedReview is the entry of the Review that operation recorded in the
// conversation of workItem, or nil.
func (coordinator *Coordinator) recordedReview(ctx context.Context, workItem, operation string) (*repository.Entry, error) {
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, workItem)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Kind == repository.EntryReview && entry.Operation == operation {
			return &entry, nil
		}
	}
	return nil, nil
}

// associatedWith names the Work Item whose association with a Change Proposal
// of its repository has the members associated, or the Work Item as claimed
// while no Work Item has one.
func (coordinator *Coordinator) associatedWith(ctx context.Context, claimed integration.WorkItemReference, associated json.RawMessage) (integration.WorkItemReference, error) {
	id, err := coordinator.config.Repositories.WorkItems.WithChangeProposal(ctx, claimed.Repository.ID, associated)
	if errors.Is(err, repository.ErrNotFound) {
		return claimed, nil
	}
	claimed.ID = id
	return claimed, err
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

// withText stands between the action and the text that a person gave it, in the
// entry of an action that ran in Omnigrex.
const withText = " with the text:\n"

// hasText reports whether entry has a text that its author wrote, and not only
// tells what a human did: the comment of a command does, and in Omnigrex an
// action that was given one.
func hasText(entry repository.Entry) bool {
	return entry.Kind != repository.EntryHumanAction || entry.CommentID != 0 || strings.Contains(entry.Text, withText)
}

// startAction is the entry of the human event that starts stage, or none for
// a push, which is no entry of a conversation, and for a review on the Code
// Host, which is recorded already. The comment of a command becomes the entry
// of its action, and the entry of an action that a person ran in Omnigrex,
// which may wait in the queue, holds the text it was given, also when the
// action takes none. The note of a resume is a message of its own, which the
// resumed agent reads as any other (UI-Q40).
func (coordinator *Coordinator) startAction(ctx context.Context, event humanEvent, workItem, stage string) ([]repository.Entry, error) {
	switch {
	case event.kind == triggerBinding:
		return coordinator.humanAction(event.actor, event.delivery, startedText(event.value)), nil
	case event.kind == triggerResume:
		entries := coordinator.humanAction(event.actor, event.delivery, fmt.Sprintf("Resumed the work at the Stage %s.", stage))
		if event.text != "" {
			entries = append(entries, repository.Entry{Kind: repository.EntryMessage, Author: event.actor, At: coordinator.config.Now(), Text: event.text, Operation: event.delivery})
		}
		return entries, nil
	case event.review != nil:
		return []repository.Entry{*event.review}, nil
	case definition.TriggerProvidesChangeProposal(event.kind):
		return nil, nil
	case event.kind == definition.TriggerAction && event.comment == 0:
		text := fmt.Sprintf("Asked for the action %s.", event.value)
		if event.text != "" {
			text = "Asked for the action " + event.value + withText + event.text
		}
		return coordinator.humanAction(event.actor, event.delivery, text), nil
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
