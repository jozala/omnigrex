package neutralprovider_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

var (
	subject = integration.WorkItemReference{Repository: home, Issue: thread}
	start   = time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	visitor = repository.Person{Kind: repository.PersonGitHubUser, Name: "visitor", ExternalID: "5"}
)

// Claims accepts the one Change Proposal of the fake Work Items.
func (provider *fakeProvider) Claims(_ integration.WorkItemReference, _, changeProposal json.RawMessage) bool {
	return string(changeProposal) == `"ours"`
}

// bound composes the core with a Work Item that is bound to the subject.
func bound(t *testing.T) (*coordinator.Coordinator, repository.Repositories, string) {
	t.Helper()
	repositories := repositorymemory.New()
	core, err := compose(&fakeProvider{}, repositories, &platform{})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Receive(t.Context(), integration.Trigger{
		Delivery: "delivery-1", Kind: integration.TriggerBinding, Value: "x", Permission: level("write"), WorkItem: subject,
	}); err != nil {
		t.Fatal(err)
	}
	id, err := repositories.WorkItems.Linked(t.Context(), thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	return core, repositories, id
}

func message(id int64, author repository.Person, text string) repository.Entry {
	return repository.Entry{Kind: repository.EntryMessage, Author: author, At: start, Text: text, CommentID: id, URL: "https://fake/comment", Updated: start}
}

// A comment is ingested once, into the Work Item it concerns, and a comment
// that Omnigrex posted for an entry the conversation holds is not ingested
// (UI-Q7, Q44).
func TestOnlyWhatTheConversationDoesNotHoldIsIngested(t *testing.T) {
	core, repositories, id := bound(t)
	if err := core.Record(t.Context(), id, repository.Entry{Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson, Text: "No.", Operation: "refusal-1"}); err != nil {
		t.Fatal(err)
	}
	elsewhere := subject
	elsewhere.Issue.ID++
	posted := repository.Person{Kind: repository.PersonOmnigrex, Name: "fake-app"}
	for _, test := range []struct {
		name    string
		comment integration.Comment
		want    bool
	}{
		{"a human's comment", integration.Comment{WorkItem: subject, Entry: message(1, visitor, "Hello.")}, true},
		{"its redelivery", integration.Comment{WorkItem: subject, Entry: message(1, visitor, "Hello.")}, true},
		{"a comment on a subject without a Work Item", integration.Comment{WorkItem: elsewhere, Entry: message(2, visitor, "Elsewhere.")}, false},
		{"a comment on the Change Proposal", integration.Comment{WorkItem: integration.WorkItemReference{ID: id}, ChangeProposal: json.RawMessage(`"ours"`), Entry: message(3, visitor, "On ours.")}, true},
		{"a comment on another Change Proposal", integration.Comment{WorkItem: integration.WorkItemReference{ID: id}, ChangeProposal: json.RawMessage(`"theirs"`), Entry: message(4, visitor, "On theirs.")}, false},
		{"an agent's message", integration.Comment{WorkItem: subject, Entry: message(5, posted, "Agent."), Origin: integration.Origin{WorkItem: id, Operation: "call-1", Agent: true}}, false},
		{"the comment of the refusal", integration.Comment{WorkItem: subject, Entry: message(6, posted, "No."), Origin: integration.Origin{WorkItem: id, Operation: "refusal-1"}}, false},
		{"a Workflow's comment", integration.Comment{WorkItem: subject, Entry: message(7, posted, "Stage."), Origin: integration.Origin{WorkItem: id, Operation: "action-1"}}, true},
		{"a comment for another Work Item", integration.Comment{WorkItem: subject, Entry: message(8, posted, "Linked."), Origin: integration.Origin{WorkItem: "another", Operation: "refusal-1"}}, true},
	} {
		if _, ingested, err := core.Ingest(t.Context(), test.comment); err != nil || ingested != test.want {
			t.Errorf("Ingest() of %s = %t, %v, want %t", test.name, ingested, err, test.want)
		}
	}
	entries, err := repositories.Conversation.List(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, entry := range entries {
		texts = append(texts, entry.Text)
	}
	if want := []string{"No.", "Hello.", "On ours.", "Stage.", "Linked."}; !slices.Equal(texts, want) {
		t.Errorf("the conversation = %q, want %q", texts, want)
	}
}

// The edits of the title and description arrive in any order and more than
// once: the last one written stays current, by who wrote it (UI-Q5).
func TestAnOlderEditNeverReplacesANewerOne(t *testing.T) {
	core, repositories, id := bound(t)
	edit := func(description string, second int) repository.TextRevision {
		at := start.Add(time.Duration(second) * time.Second)
		return repository.TextRevision{Title: "Greet", Description: description, Author: visitor, At: at, Updated: at}
	}
	first, last := edit("First.", 1), edit("Last.", 2)
	for _, texts := range []repository.TextRevision{last, first, last, first} {
		if err := core.EditTexts(t.Context(), subject, texts); err != nil {
			t.Fatal(err)
		}
	}
	item, err := repositories.WorkItems.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Texts) != 2 || item.Texts[1].Description != "Last." || item.Texts[1].Author != visitor {
		t.Errorf("revisions = %+v, want the opener's and the visitor's last", item.Texts)
	}
	elsewhere := subject
	elsewhere.Issue.ID++
	if err := core.EditTexts(t.Context(), elsewhere, last); err != nil {
		t.Errorf("EditTexts() of a subject without a Work Item error = %v", err)
	}
}
