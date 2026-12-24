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
	item := newWorkItem(reference, repository.TextRevision{Title: "Greet", Description: "Hello", Author: conversationAuthor, At: conversationStart})
	item.ID, item.Entries = reference.ID, entries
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

// A store that fails to tell who holds a comment fails the delivery, which is
// tried again, instead of taking the comment for a new one (UI-Q6).
func TestIngestReportsAFailedLookupOfTheHolder(t *testing.T) {
	coordinator, conversation, reference := conversing(t)
	conversation.withComment = true
	if _, ingested, err := coordinator.Ingest(t.Context(), integration.Comment{WorkItem: reference, Entry: writtenComment(1, "Hello.")}); !errors.Is(err, errStore) || ingested {
		t.Errorf("Ingest() = %t, %v, want the store's error", ingested, err)
	}
}
