package coordinator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

var errStore = errors.New("the store lost the connection")

// failingConversation fails the calls that are set to fail.
type failingConversation struct {
	repository.Conversation
	withComment, record bool
}

func (conversation *failingConversation) WithComment(ctx context.Context, comment int64) (string, error) {
	if conversation.withComment {
		return "", errStore
	}
	return conversation.Conversation.WithComment(ctx, comment)
}

func (conversation *failingConversation) Record(ctx context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	if conversation.record {
		return repository.Entry{}, errStore
	}
	return conversation.Conversation.Record(ctx, workItem, entry)
}

// failingSave fails to save a Work Item.
type failingSave struct{ repository.WorkItems }

func (failingSave) Save(context.Context, repository.WorkItem) (repository.WorkItem, error) {
	return repository.WorkItem{}, errStore
}

// publishingProvider wrote texts into the description of its subject.
type publishingProvider struct {
	integration.Provider
	texts repository.TextRevision
}

func (provider publishingProvider) Act(context.Context, integration.ActionRequest) (integration.Published, error) {
	return integration.Published{Texts: &provider.texts}, nil
}

// noComments are the reads of a subject without comments.
type noComments struct{ integration.Reads }

func (noComments) Comments(context.Context) ([]integration.Comment, error) { return nil, nil }

// conversing is a Coordinator whose one Work Item has a conversation of
// entries.
func conversing(t *testing.T, entries ...repository.Entry) (*Coordinator, *failingConversation, integration.WorkItemReference) {
	t.Helper()
	repositories := repositorymemory.New()
	conversation := &failingConversation{Conversation: repositories.Conversation}
	repositories.Conversation = conversation
	reference := integration.WorkItemReference{
		ID: "work-item-1", Repository: repository.CodeRepository{ID: 3, Owner: "fake", Name: "home"}, Issue: repository.LinkedIssue{ID: 70, Number: 7},
	}
	item := newWorkItem(reference, repository.TextRevision{Title: "Greet", Description: "Hello", Author: conversationAuthor, At: conversationStart}, "x")
	item.Entries = entries
	if _, err := repositories.WorkItems.Create(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	return &Coordinator{config: Config{Repositories: repositories, Now: func() time.Time { return conversationStart }}}, conversation, reference
}

var (
	conversationStart  = time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	conversationAuthor = repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "1"}
)

func writtenComment(id int64, text string) repository.Entry {
	return repository.Entry{
		Kind: repository.EntryMessage, Author: conversationAuthor, At: conversationStart, Text: text, CommentID: id, URL: "https://fake/comment", Updated: conversationStart,
	}
}

// Catching up after the binding deletes a comment that the binding read and
// that is gone, and nothing else that the read of the Issue does not return: a
// comment on the Change Proposal, which came while the binding was still
// unsettled, stays, and so does what no comment gave (UI-Q6).
func TestCatchingUpDeletesOnlyWhatTheBindingRead(t *testing.T) {
	gone, onProposal := writtenComment(1, "The password is hunter2."), writtenComment(2, "On the Change Proposal.")
	gone.Backfilled, onProposal.ChangeProposal = true, 8
	started := repository.Entry{Kind: repository.EntryHumanAction, Author: conversationAuthor, At: conversationStart, Text: "Started it.", Operation: "delivery-1"}
	coordinator, conversation, reference := conversing(t, gone, onProposal, started)

	conversation.record = true
	if err := coordinator.catchUp(t.Context(), noComments{}, reference, false, repository.TextRevision{}); !errors.Is(err, errStore) {
		t.Errorf("catchUp() with a failing store = %v, want its error, so that it is tried again", err)
	}
	conversation.record = false
	if err := coordinator.catchUp(t.Context(), noComments{}, reference, false, repository.TextRevision{}); err != nil {
		t.Fatal(err)
	}
	entries, err := conversation.List(t.Context(), reference.ID)
	if err != nil || len(entries) != 3 {
		t.Fatalf("List() = %+v, %v, want the 3 entries", entries, err)
	}
	for index, want := range []struct {
		text    string
		deleted bool
	}{{"", true}, {onProposal.Text, false}, {started.Text, false}} {
		if entries[index].Text != want.text || entries[index].Deleted != want.deleted {
			t.Errorf("entry %d = %+v, want the text %q, deleted %t", index, entries[index], want.text, want.deleted)
		}
	}
}

// A store that fails to tell who holds a comment fails the delivery, which is
// tried again, instead of taking the comment for a new one (UI-Q6).
func TestIngestReportsAFailedLookupOfTheHolder(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	conversation.withComment = true
	if _, ingested, err := coordinator.Ingest(t.Context(), integration.Comment{WorkItem: reference, Entry: writtenComment(1, "Hello.")}); !errors.Is(err, errStore) || ingested {
		t.Errorf("Ingest() = %t, %v, want the store's error", ingested, err)
	}
}

// An action whose published description is not stored fails, and its next try
// stores it (UI-Q5).
func TestAnActionReportsAnUnstoredDescription(t *testing.T) {
	coordinator, _, reference := conversing(t)
	coordinator.config.Provider = publishingProvider{texts: repository.TextRevision{Title: "Greet", Description: "Plan", Author: repository.OmnigrexPerson}}
	stored := coordinator.config.Repositories.WorkItems
	coordinator.config.Repositories.WorkItems = failingSave{stored}
	request := integration.ActionRequest{WorkItem: reference, Key: "effect-1"}
	if err := coordinator.perform(t.Context(), request); !errors.Is(err, errStore) {
		t.Errorf("perform() = %v, want the store's error", err)
	}
	coordinator.config.Repositories.WorkItems = stored
	if err := coordinator.perform(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if item, err := stored.Get(t.Context(), reference.ID); err != nil || len(item.Texts) != 2 || item.Texts[1].Description != "Plan" {
		t.Errorf("revisions = %+v, %v, want the published one last", item.Texts, err)
	}
}
