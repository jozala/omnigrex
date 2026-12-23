package github

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// conversationCore records what the intake hands to the core.
type conversationCore struct {
	integration.Core
	comments []integration.Comment
	recorded []repository.Entry
	edits    []repository.TextRevision
	// answer is the stored entry that Ingest reports, or nil for a comment
	// that concerns no Work Item.
	answer *repository.Entry
}

func (core *conversationCore) Ingest(_ context.Context, comment integration.Comment) (repository.Entry, bool, error) {
	core.comments = append(core.comments, comment)
	if core.answer == nil {
		return repository.Entry{}, false, nil
	}
	return *core.answer, true, nil
}

func (core *conversationCore) Record(_ context.Context, _ string, entry repository.Entry) error {
	core.recorded = append(core.recorded, entry)
	return nil
}

func (core *conversationCore) EditTexts(_ context.Context, _ integration.WorkItemReference, texts repository.TextRevision) error {
	core.edits = append(core.edits, texts)
	return nil
}

const (
	agentMarker     = "<!-- omnigrex:v1 workflow=work-item-1 assignment=participant-1 operation=call-1 -->"
	operationMarker = "<!-- omnigrex:v1 workflow=work-item-1 operation=action-1 -->"
)

var (
	commentTime = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	home        = webhook.Repository{ID: 1, Owner: "acme", Name: "app"}
	developer   = githubapi.User{ID: 90, Login: "developer[bot]", Type: "Bot"}
	stranger    = githubapi.User{ID: 91, Login: "stranger[bot]", Type: "Bot"}
)

// conversationIntake is the intake of a deployment with the developer's and
// the reviewer's Apps.
func conversationIntake(core integration.Core) *Intake {
	provider := participantsProvider(&participantsGitHub{})
	provider.config.Apps = func(context.Context) ([]string, error) { return []string{"developer[bot]", "reviewer[bot]"}, nil }
	return provider.Intake(core)
}

func commentBy(user githubapi.User, body string) githubapi.IssueComment {
	return githubapi.IssueComment{ID: 7, HTMLURL: "https://github.com/acme/app/issues/3#issuecomment-7", Body: body, User: user, CreatedAt: commentTime, UpdatedAt: commentTime}
}

// An issue_comment event becomes the entry of its comment: an App's comment
// without its marker, which tells the entry it belongs to, and a deleted
// comment without its text.
func TestACommentIsIngestedAsItsEntry(t *testing.T) {
	for name, test := range map[string]struct {
		action  string
		comment githubapi.IssueComment
		author  repository.PersonKind
		text    string
		origin  integration.Origin
	}{
		"a human's, whose marker is only text": {"created", commentBy(human("alice"), "Look: "+operationMarker), repository.PersonGitHubUser, "Look: " + operationMarker, integration.Origin{}},
		"another App's":                        {"created", commentBy(stranger, "Built.\n\n"+agentMarker), repository.PersonBot, "Built.\n\n" + agentMarker, integration.Origin{}},
		"an agent's": {"created", commentBy(developer, "Done.\n\n"+agentMarker), repository.PersonOmnigrex, "Done.",
			integration.Origin{WorkItem: "work-item-1", Operation: "call-1", Agent: true}},
		"a Workflow action's": {"edited", commentBy(developer, "Stage.\n\n"+operationMarker), repository.PersonOmnigrex, "Stage.",
			integration.Origin{WorkItem: "work-item-1", Operation: "action-1"}},
		"a deleted one": {"deleted", commentBy(human("alice"), "Withdrawn."), repository.PersonGitHubUser, "", integration.Origin{}},
	} {
		t.Run(name, func(t *testing.T) {
			core := &conversationCore{}
			intake := conversationIntake(core)
			acts, err := intake.IngestComment(t.Context(), webhook.CommentEvent{Repository: home, Action: test.action, Issue: githubapi.Issue{ID: 30, Number: 3}, Comment: test.comment})
			if err != nil || !acts || len(core.comments) != 1 {
				t.Fatalf("IngestComment() = %t, %v, with %d comments, want one that may act", acts, err, len(core.comments))
			}
			got := core.comments[0]
			if got.Entry.Author.Kind != test.author || got.Entry.Text != test.text || got.Origin != test.origin ||
				got.Entry.Edited != (test.action == "edited") || got.Entry.Deleted != (test.action == "deleted") || got.WorkItem.Issue != (Issue{ID: 30, Number: 3}) {
				t.Errorf("ingested %+v, want %q by a %s with origin %+v", got, test.text, test.author, test.origin)
			}
		})
	}
}

// Only a comment on a Pull Request that an agent opened with the Developer
// App concerns a Work Item: anyone can write a marker into the body of a
// Pull Request.
func TestOnlyCommentsOnAnAgentsPullRequestAreIngested(t *testing.T) {
	for name, test := range map[string]struct {
		opener githubapi.User
		body   string
		want   bool
	}{
		"an agent's":                    {developer, "Adds it.\n\n" + agentMarker, true},
		"Omnigrex's without an agent":   {developer, "Adds it.\n\n" + operationMarker, false},
		"Omnigrex's without a marker":   {developer, "Adds it.", false},
		"a human's with a copied one":   {human("mallory"), agentMarker, false},
		"another App's with a copy":     {stranger, agentMarker, false},
		"an agent's with a second copy": {developer, agentMarker + "\n" + operationMarker, false},
	} {
		t.Run(name, func(t *testing.T) {
			core := &conversationCore{}
			intake := conversationIntake(core)
			if acts, err := intake.IngestComment(t.Context(), webhook.CommentEvent{
				Repository: home, Action: "created", Issue: githubapi.Issue{ID: 70, Number: 9, Body: test.body, User: test.opener}, OnPullRequest: true, Comment: commentBy(human("alice"), "Rename it."),
			}); err != nil || !acts {
				t.Fatalf("IngestComment() = %t, %v, want true", acts, err)
			}
			if got := len(core.comments) == 1; got != test.want {
				t.Fatalf("ingested %+v, want it ingested: %t", core.comments, test.want)
			}
			if test.want && (core.comments[0].WorkItem.ID != "work-item-1" || core.comments[0].Entry.ChangeProposal != 9 || len(core.comments[0].ChangeProposal) == 0) {
				t.Errorf("ingested %+v, want an entry of Work Item work-item-1 on Change Proposal #9", core.comments[0])
			}
		})
	}
}

// A command in a comment from before its Work Item, or deleted since, never
// acts (UI-Q16).
func TestABackfilledOrDeletedCommandNeverActs(t *testing.T) {
	for name, test := range map[string]struct {
		answer *repository.Entry
		want   bool
	}{
		"no Work Item": {nil, true},
		"a new one":    {&repository.Entry{}, true},
		"backfilled":   {&repository.Entry{Backfilled: true}, false},
		"deleted":      {&repository.Entry{Deleted: true}, false},
	} {
		intake := conversationIntake(&conversationCore{answer: test.answer})
		if acts, err := intake.IngestComment(t.Context(), webhook.CommentEvent{Repository: home, Action: "created", Issue: githubapi.Issue{ID: 30, Number: 3}, Comment: commentBy(human("alice"), "/omnigrex steer\nGo.")}); err != nil || acts != test.want {
			t.Errorf("%s: IngestComment() = %t, %v, want %t", name, acts, err, test.want)
		}
	}
}

// An edit is by who edited the Issue, not by who opened it, and leaves out
// what Omnigrex adds: the marker always, and the lines that link the Source
// only on an Issue that Omnigrex opened (UI-Q5).
func TestAnEditIsByItsEditorWithoutOmnigrexsAdditions(t *testing.T) {
	const task = "Started from #7.\nDepends on #8.\n\nWrite it.\n\n" + operationMarker
	for name, test := range map[string]struct {
		opener githubapi.User
		want   string
	}{
		"on Omnigrex's Issue": {developer, "Write it."},
		"on a human's Issue":  {human("alice"), "Started from #7.\nDepends on #8.\n\nWrite it."},
	} {
		core := &conversationCore{}
		intake := conversationIntake(core)
		if err := intake.IngestEdit(t.Context(), webhook.IssueEdit{Repository: home, Issue: githubapi.Issue{ID: 30, Number: 3, Title: "Greet", Body: task, User: test.opener, UpdatedAt: commentTime}, Editor: human("bob")}); err != nil {
			t.Fatal(err)
		}
		if len(core.edits) != 1 || core.edits[0].Author.Name != "bob" || core.edits[0].Description != test.want || !core.edits[0].Updated.Equal(commentTime) {
			t.Errorf("%s: edits = %+v, want %q by bob", name, core.edits, test.want)
		}
	}
}

// An accepted input makes its comment the entry of the input, whose text the
// record of the input keeps, and a rejected one is a refusal with the text
// of its receipt.
func TestAnInputIsRecordedAsWhatItWasAcceptedAs(t *testing.T) {
	core := &conversationCore{}
	intake := conversationIntake(core)
	comment := commentBy(human("alice"), "/omnigrex answer R1\nYes.")
	accepted := collaboration.Receipt{ID: "receipt-1", ResponseID: "input-1", Feedback: "Queued."}
	rejected := collaboration.Receipt{ID: "receipt-2", Feedback: "No round R9."}
	for _, receipt := range []collaboration.Receipt{accepted, rejected} {
		if err := intake.RecordInput(t.Context(), "work-item-1", comment, "answer", receipt); err != nil {
			t.Fatal(err)
		}
	}
	kinds := []repository.EntryKind{core.recorded[0].Kind, core.recorded[1].Kind}
	if !slices.Equal(kinds, []repository.EntryKind{repository.EntryAnswer, repository.EntryRefusal}) {
		t.Fatalf("recorded kinds = %q, want the answer and the refusal", kinds)
	}
	if answer := core.recorded[0]; answer.Input != "input-1" || answer.CommentID != 7 || answer.Text != "" || answer.Author.Name != "alice" || answer.Operation != webhook.ReceiptOperation(accepted) {
		t.Errorf("answer = %+v, want alice's comment as the input input-1", answer)
	}
	if refusal := core.recorded[1]; refusal.Text != "No round R9." || refusal.Author != repository.OmnigrexPerson || refusal.Operation != webhook.ReceiptOperation(rejected) {
		t.Errorf("refusal = %+v, want the feedback by Omnigrex", refusal)
	}
}
