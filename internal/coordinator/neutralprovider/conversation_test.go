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
	return boundTo(t, &fakeProvider{})
}

func boundTo(t *testing.T, provider *fakeProvider) (*coordinator.Coordinator, repository.Repositories, string) {
	t.Helper()
	repositories := repositorymemory.New()
	core, err := compose(provider, repositories, &platform{})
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
// that Omnigrex posted for that Work Item never is, also when its event comes
// before Omnigrex recorded what it says (UI-Q7, Q44).
func TestWhatOmnigrexPostedForTheWorkItemIsNeverIngested(t *testing.T) {
	core, repositories, id := bound(t)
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
		{"an agent's message", integration.Comment{WorkItem: subject, Entry: message(5, posted, "Agent."), Origin: id}, false},
		{"the comment of the refusal", integration.Comment{WorkItem: subject, Entry: message(6, posted, "No."), Origin: id}, false},
		{"a comment for another Work Item", integration.Comment{WorkItem: subject, Entry: message(8, posted, "Linked."), Origin: "another"}, true},
	} {
		if _, ingested, err := core.Ingest(t.Context(), test.comment); err != nil || ingested != test.want {
			t.Errorf("Ingest() of %s = %t, %v, want %t", test.name, ingested, err, test.want)
		}
	}
	if err := core.Record(t.Context(), id, repository.Entry{Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson, Text: "No.", Operation: "refusal-1"}); err != nil {
		t.Fatal(err)
	}
	entries, err := repositories.Conversation.List(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, entry := range entries {
		texts = append(texts, entry.Text)
	}
	if want := []string{"Hello.", "On ours.", "Linked.", "No."}; !slices.Equal(texts, want) {
		t.Errorf("the conversation = %q, want %q", texts, want)
	}
}

// The edits of the title and description arrive in any order and more than
// once: the last one written stays current, by who wrote it, and an older one
// is a revision before it, once (UI-Q5).
func TestAnOlderEditNeverReplacesANewerOne(t *testing.T) {
	core, repositories, id := bound(t)
	edit := func(description string, second int) integration.IssueTexts {
		return integration.IssueTexts{Description: &description, Author: visitor, Updated: start.Add(time.Duration(second) * time.Second)}
	}
	first, last := edit("First.", 1), edit("Last.", 2)
	for _, texts := range []integration.IssueTexts{last, first, last, first} {
		if err := core.EditTexts(t.Context(), subject, texts); err != nil {
			t.Fatal(err)
		}
	}
	item, err := repositories.WorkItems.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var descriptions []string
	for _, texts := range item.Texts {
		descriptions = append(descriptions, texts.Author.Name+": "+texts.Description)
	}
	if want := []string{"tracker: Say hello.", "visitor: Last.", "visitor: First.", "visitor: Last."}; !slices.Equal(descriptions, want) {
		t.Errorf("revisions = %q, want %q", descriptions, want)
	}
	elsewhere := subject
	elsewhere.Issue.ID++
	if err := core.EditTexts(t.Context(), elsewhere, last); err != nil {
		t.Errorf("EditTexts() of a subject without a Work Item error = %v", err)
	}
}

// An edit that restores the current text, and that is delivered before the
// edit it undid, keeps that one from becoming current (UI-Q5). It says the same
// as the current text, so it is no revision itself; the one that it undid is.
func TestAnEditThatRestoresTheTextStaysCurrent(t *testing.T) {
	core, repositories, id := bound(t)
	carol := repository.Person{Kind: repository.PersonGitHubUser, Name: "carol", ExternalID: "6"}
	shout, hello := "Shout.", "Say hello."
	undone := integration.IssueTexts{Description: &shout, Author: visitor, Updated: start.Add(time.Second)}
	restored := integration.IssueTexts{Description: &hello, Author: carol, Updated: start.Add(2 * time.Second)}
	for _, texts := range []integration.IssueTexts{restored, undone, restored} {
		if err := core.EditTexts(t.Context(), subject, texts); err != nil {
			t.Fatal(err)
		}
	}
	item, err := repositories.WorkItems.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Texts) != 3 || item.Texts[1].Description != shout || item.Texts[1].Author != visitor || item.Texts[2].Description != hello || item.Texts[2].Author != item.Texts[0].Author {
		t.Errorf("revisions = %+v, want the opener's, the undone one, and the opener's again", item.Texts)
	}
}

// A comment on a Change Proposal is of the Work Item that is associated with
// it, whatever the Change Proposal claims, and only without an association of
// the one it claims.
func TestACommentIsOfTheWorkItemWithTheChangeProposal(t *testing.T) {
	core, repositories, id := bound(t)
	associated := json.RawMessage(`{"number":7}`)
	on := func(id int64, claimed string) integration.Comment {
		return integration.Comment{
			WorkItem: integration.WorkItemReference{ID: claimed, Repository: home}, ChangeProposal: json.RawMessage(`"ours"`),
			Associated: associated, Entry: message(id, visitor, "On ours."),
		}
	}
	ingested := func(comment integration.Comment) bool {
		t.Helper()
		_, found, err := core.Ingest(t.Context(), comment)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	if ingested(on(1, "")) || !ingested(on(2, id)) {
		t.Error("before the association, want only the comment on the Change Proposal that claims the Work Item")
	}
	item, err := repositories.WorkItems.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	item.ChangeProposal = associated
	if _, err := repositories.WorkItems.Save(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	if !ingested(on(3, "")) || !ingested(on(4, "another")) {
		t.Error("after the association, want the comments whatever the Change Proposal claims")
	}
}

// A second closing is delivered only after the subject was reopened: the Work
// Item is reopened, and no entry says that who closed it did that (UI-Q7).
func TestALateClosingReopensInNobodysName(t *testing.T) {
	provider := &fakeProvider{}
	core, repositories, id := boundTo(t, provider)
	for _, delivery := range []string{"delivery-2", "delivery-3"} {
		provider.closed = delivery == "delivery-2"
		if err := core.Receive(t.Context(), integration.Trigger{Delivery: delivery, Kind: integration.TriggerLifecycle, Value: "closed", Actor: visitor, WorkItem: subject}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := repositories.Conversation.List(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Author != visitor || entries[0].Text != "Closed the Linked Issue." {
		t.Errorf("entries = %+v, want the visitor's closing alone", entries)
	}
	if item, err := repositories.WorkItems.Get(t.Context(), id); err != nil || item.Closed {
		t.Errorf("the Work Item is closed: %t, %v, want it reopened", item.Closed, err)
	}
}

// What Omnigrex wrote is recorded once, although the event of the edit names
// one of its Apps, and nobody else gets the same text by saying it again
// (UI-Q5).
func TestAnEditIsRecordedOncePerAuthor(t *testing.T) {
	core, repositories, id := bound(t)
	plan := "The plan."
	edit := func(author repository.Person) integration.IssueTexts {
		return integration.IssueTexts{Description: &plan, Author: author, Updated: start.Add(time.Minute)}
	}
	app := repository.Person{Kind: repository.PersonOmnigrex, Name: "fake-app", ExternalID: "9"}
	for _, step := range []struct {
		author repository.Person
		want   int
	}{{repository.OmnigrexPerson, 2}, {app, 2}, {visitor, 2}, {visitor, 2}} {
		if err := core.EditTexts(t.Context(), subject, edit(step.author)); err != nil {
			t.Fatal(err)
		}
		if item, err := repositories.WorkItems.Get(t.Context(), id); err != nil || len(item.Texts) != step.want {
			t.Errorf("revisions after the edit by %s = %d, %v, want %d", step.author.Name, len(item.Texts), err, step.want)
		}
	}
}
