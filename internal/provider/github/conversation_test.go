package github

import (
	"context"
	"errors"
	"fmt"
	"reflect"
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
	edits    []integration.IssueTexts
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

func (core *conversationCore) EditTexts(_ context.Context, _ integration.WorkItemReference, texts integration.IssueTexts) error {
	core.edits = append(core.edits, texts)
	return nil
}

func (core *conversationCore) IngestReview(ctx context.Context, review integration.Comment, read func(context.Context, *repository.Entry) error) error {
	core.comments = append(core.comments, review)
	return read(ctx, &core.comments[len(core.comments)-1].Entry)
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
		origin  string
	}{
		"a human's, whose marker is only text": {"created", commentBy(human("alice"), "Look: "+operationMarker), repository.PersonGitHubUser, "Look: " + operationMarker, ""},
		"another App's":                        {"created", commentBy(stranger, "Built.\n\n"+agentMarker), repository.PersonBot, "Built.\n\n" + agentMarker, ""},
		"an agent's": {"created", commentBy(developer, "Done.\n\n"+agentMarker), repository.PersonOmnigrex, "Done.",
			"work-item-1"},
		"a Workflow action's": {"edited", commentBy(developer, "Stage.\n\n"+operationMarker), repository.PersonOmnigrex, "Stage.",
			"work-item-1"},
		"a deleted one": {"deleted", commentBy(human("alice"), "Withdrawn."), repository.PersonGitHubUser, "", ""},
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
				t.Errorf("ingested %+v, want %q by a %s of the Work Item %q", got, test.text, test.author, test.origin)
			}
		})
	}
}

// Only a Pull Request that an agent opened with the Developer App claims its
// Work Item by its marker: anyone can write a marker into the body of a Pull
// Request. The core finds any other one by the association of its Work Item.
func TestOnlyAnAgentsPullRequestClaimsItsWorkItem(t *testing.T) {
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
			if len(core.comments) != 1 {
				t.Fatalf("comments = %+v, want one", core.comments)
			}
			got := core.comments[0]
			if claims := got.WorkItem.ID == "work-item-1"; claims != test.want || !claims && got.WorkItem.ID != "" {
				t.Errorf("the comment names the Work Item %q, want work-item-1: %t", got.WorkItem.ID, test.want)
			}
			if got.WorkItem.Repository != Repository(home) || got.Entry.ChangeProposal != 9 || len(got.ChangeProposal) == 0 || string(got.Associated) != `{"integration":"github","number":9}` {
				t.Errorf("comment = %+v, want it on the Change Proposal #9 of the repository", got)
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
// what Omnigrex adds: its markers and its block, also one whose end somebody
// deleted, but no text of a person that only looks like it (UI-Q5). An edit by
// Omnigrex tells nothing: the Work Item has it already.
func TestAnEditIsByItsEditorWithoutOmnigrexsAdditions(t *testing.T) {
	const (
		start = "<!-- omnigrex:v1 workflow=work-item-1 operation=added -->"
		end   = "<!-- omnigrex:v1 workflow=work-item-1 operation=added:end -->"
		links = "Started from #7.\nDepends on #8."
	)
	bob, before := human("bob"), "Before."
	for name, test := range map[string]struct {
		body   string
		editor githubapi.User
		want   []string
	}{
		"with the block":              {"Write it.\n\n" + start + "\n\n" + links + "\n\n" + end + "\n\n" + operationMarker, bob, []string{"Write it."}},
		"with text after the block":   {"Write it.\n\n" + start + "\n\n" + links + "\n\n" + end + "\n\nAnd test it.", bob, []string{"Write it.\n\nAnd test it."}},
		"with a block without an end": {"Write it.\n\n" + start + "\n\n" + links, bob, []string{"Write it."}},
		"with the same words":         {links + "\n\nWrite it.\n\n" + operationMarker, bob, []string{links + "\n\nWrite it."}},
		"by Omnigrex, which mirrored": {"Write it.\n\n" + start + "\n\n" + links + "\n\n" + end, developer, nil},
	} {
		core := &conversationCore{}
		intake := conversationIntake(core)
		if err := intake.IngestEdit(t.Context(), webhook.IssueEdit{
			Repository: home, Issue: githubapi.Issue{ID: 30, Number: 3, Title: "Greet", Body: test.body, User: developer, UpdatedAt: commentTime}, Editor: test.editor, BodyBefore: &before,
		}); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, edit := range core.edits {
			got = append(got, *edit.Description)
			if (test.editor.Login == bob.Login) != (edit.Author.Name == "bob") || edit.Title != nil || !edit.Updated.Equal(commentTime) {
				t.Errorf("%s: edit = %+v, want it by %s", name, edit, test.editor.Login)
			}
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: descriptions = %q, want %q", name, got, test.want)
		}
	}
}

// An edit tells only what it changed, although its event has the whole Issue: a
// title that Omnigrex did not hear of yet has an event of its own (UI-Q5).
func TestAnEditTellsOnlyWhatItChanged(t *testing.T) {
	before := "Before."
	for name, test := range map[string]struct {
		title             bool
		before            *string
		wantTitle, wantIt bool
	}{"the title": {true, nil, true, false}, "the description": {false, &before, false, true}, "both": {true, &before, true, true}, "neither": {}} {
		core := &conversationCore{}
		if err := conversationIntake(core).IngestEdit(t.Context(), webhook.IssueEdit{
			Repository: home, Issue: githubapi.Issue{ID: 30, Number: 3, Title: "Greet", Body: "Hello", UpdatedAt: commentTime}, Editor: human("bob"), TitleEdited: test.title, BodyBefore: test.before,
		}); err != nil {
			t.Fatal(err)
		}
		if edit := core.edits[0]; (edit.Title != nil) != test.wantTitle || (edit.Description != nil) != test.wantIt {
			t.Errorf("an edit of %s = %+v, want that alone", name, edit)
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

// A comment is of the time it was written, and its text and that of an Issue
// have no NUL character, which no store takes.
func TestACommentKeepsItsTimeAndNoNUL(t *testing.T) {
	core := &conversationCore{}
	comment := commentBy(human("alice"), "Say\x00 hello.")
	comment.UpdatedAt = commentTime.Add(time.Hour)
	unchanged := commentBy(human("alice"), "Hello.")
	unchanged.UpdatedAt = time.Time{}
	for _, comment := range []githubapi.IssueComment{comment, unchanged} {
		if _, err := conversationIntake(core).IngestComment(t.Context(), webhook.CommentEvent{Repository: home, Action: "edited", Issue: githubapi.Issue{ID: 30, Number: 3}, Comment: comment}); err != nil {
			t.Fatal(err)
		}
	}
	if entry := core.comments[0].Entry; entry.Text != "Say hello." || !entry.At.Equal(commentTime) || !entry.Updated.Equal(comment.UpdatedAt) {
		t.Errorf("entry = %+v, want the text without its NUL, written at %s", entry, commentTime)
	}
	if entry := core.comments[1].Entry; !entry.Updated.Equal(commentTime) {
		t.Errorf("entry = %+v, want it last changed when it was written", entry)
	}
	if err := conversationIntake(core).IngestEdit(t.Context(), webhook.IssueEdit{Repository: home, Issue: githubapi.Issue{ID: 30, Number: 3, Title: "Gr\x00eet", Body: "Say\x00 hello.", User: human("alice"), UpdatedAt: commentTime}, Editor: human("bob"), TitleEdited: true, BodyBefore: new(string)}); err != nil {
		t.Fatal(err)
	}
	if edit := core.edits[0]; *edit.Title != "Greet" || *edit.Description != "Say hello." {
		t.Errorf("edit = %+v, want its texts without their NUL", edit)
	}
}

// reviewedGitHub serves one review with its inline comments.
type reviewedGitHub struct {
	participantsGitHub
	review githubapi.Review
	inline []githubapi.ReviewComment
	fail   error
}

func (fake *reviewedGitHub) GetPullRequestReview(_ context.Context, credential, owner, repository string, number int, id int64) (githubapi.Review, error) {
	fake.reads = append(fake.reads, fmt.Sprintf("%s: review %d of %s/%s#%d", credential, id, owner, repository, number))
	return fake.review, nil
}

func (fake *reviewedGitHub) ListPullRequestReviewComments(_ context.Context, credential, owner, repository string, number int, id int64) ([]githubapi.ReviewComment, error) {
	fake.reads = append(fake.reads, fmt.Sprintf("%s: comments of review %d of %s/%s#%d", credential, id, owner, repository, number))
	return fake.inline, fake.fail
}

// A submitted review becomes a Review with the verdict and the commit of the
// event, which GitHub no longer tells once it is dismissed or the branch moved,
// with its text as it is now, and with its inline comments on the lines of the
// commit that it judged (UI-Q6, Q25, Q53). An edit reads the text alone.
func TestASubmittedReviewIsIngestedAsItWasJudged(t *testing.T) {
	one, three, five, nine := 1, 3, 5, 9
	pull := githubapi.Issue{ID: 70, Number: 9, Body: agentMarker, User: developer}
	event := githubapi.Review{
		ID: 81, State: "changes_requested", Body: "Too formal.", CommitID: "c1", User: human("alice"), HTMLURL: "https://github.com/acme/app/pull/9#pullrequestreview-81", SubmittedAt: commentTime,
	}
	now := event
	now.State, now.CommitID = "DISMISSED", "c2"
	inline := []githubapi.ReviewComment{
		{Path: "moved.go", Side: "RIGHT", SubjectType: "line", Line: &nine, OriginalLine: &five, OriginalStartLine: &three, StartSide: "RIGHT", Body: "Range."},
		{Path: "outdated.go", Side: "LEFT", OriginalLine: &five, Body: "Line."},
		{Path: "replaced.go", Side: "RIGHT", StartSide: "LEFT", Line: &three, OriginalLine: &three, StartLine: &nine, OriginalStartLine: &nine, Body: "Replaced."},
		{Path: "file.go", Side: "RIGHT", Line: &one, OriginalLine: &one, SubjectType: "file", Body: "File."},
	}
	const readReview, readInline = "token: review 81 of acme/app#9", "token: comments of review 81 of acme/app#9"
	recorded := &repository.Review{Verdict: "changes_requested", Commit: "c1", Comments: []repository.InlineComment{
		{Path: "moved.go", StartLine: 3, Line: 5, Side: "RIGHT", Text: "Range."},
		{Path: "outdated.go", StartLine: 5, Line: 5, Side: "LEFT", Text: "Line."},
		{Path: "replaced.go", StartSide: "LEFT", StartLine: 9, Line: 3, Side: "RIGHT", Text: "Replaced."},
		{Path: "file.go", Side: "RIGHT", Text: "File."},
	}}
	for name, test := range map[string]struct {
		action, text string
		edited       bool
		review       *repository.Review
		reads        []string
	}{
		"submitted":            {"submitted", "Too formal.", false, recorded, []string{readReview, readInline}},
		"submitted and edited": {"submitted", "Fine.", true, recorded, []string{readReview, readInline}},
		"edited":               {"edited", "Fine.", true, nil, []string{readReview}},
	} {
		t.Run(name, func(t *testing.T) {
			core, fake := &conversationCore{}, &reviewedGitHub{review: now, inline: inline}
			fake.review.Body = test.text
			intake := conversationIntake(core)
			intake.provider.config.GitHub = fake
			if err := intake.IngestReview(t.Context(), webhook.ReviewEvent{Repository: home, Action: test.action, PullRequest: pull, Review: event}); err != nil {
				t.Fatal(err)
			}
			want := integration.Comment{
				WorkItem:       integration.WorkItemReference{ID: "work-item-1", Repository: Repository(home)},
				ChangeProposal: core.comments[0].ChangeProposal, Associated: core.comments[0].Associated,
				Entry: repository.Entry{
					Kind: repository.EntryReview, Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: core.comments[0].Entry.Author.ExternalID},
					At: commentTime, Text: test.text, Operation: "github-review-81", URL: event.HTMLURL, ChangeProposal: 9, Edited: test.edited, Review: test.review,
				},
			}
			if len(core.comments) != 1 || !reflect.DeepEqual(core.comments[0], want) || string(want.Associated) != `{"integration":"github","number":9}` {
				t.Errorf("ingested %+v, want %+v", core.comments, want)
			}
			if !slices.Equal(fake.reads, test.reads) {
				t.Errorf("reads = %q, want %q", fake.reads, test.reads)
			}
		})
	}

	core, fake := &conversationCore{}, &reviewedGitHub{review: now, fail: errors.New("GitHub is down")}
	intake := conversationIntake(core)
	intake.provider.config.GitHub = fake
	if err := intake.IngestReview(t.Context(), webhook.ReviewEvent{Repository: home, Action: "submitted", PullRequest: pull, Review: event}); !errors.Is(err, fake.fail) {
		t.Errorf("IngestReview() = %v, want the failure of the read, so that the delivery is tried again", err)
	}
}

// Whatever GitHub returns of the inline comments can be recorded: one on lines
// that no record can hold is recorded on the whole file, one without a side on
// the changed file, and one without a text says nothing.
func TestEveryIngestedInlineCommentCanBeRecorded(t *testing.T) {
	zero, three, five := 0, 3, 5
	core, fake := &conversationCore{}, &reviewedGitHub{inline: []githubapi.ReviewComment{
		{Path: "backwards.go", Side: "RIGHT", OriginalLine: &three, OriginalStartLine: &five, StartSide: "RIGHT", Body: "Backwards."},
		{Path: "zero.go", Side: "LEFT", OriginalLine: &zero, Body: "Zero."},
		{Path: "sideless.go", OriginalLine: &three, Body: "Sideless."},
		{Path: "blank.go", Side: "RIGHT", OriginalLine: &three, Body: " \x00\n"},
	}}
	intake := conversationIntake(core)
	intake.provider.config.GitHub = fake
	if err := intake.IngestReview(t.Context(), webhook.ReviewEvent{
		Repository: home, Action: "submitted", PullRequest: githubapi.Issue{ID: 70, Number: 9, Body: agentMarker, User: developer},
		Review: githubapi.Review{ID: 81, State: "commented", CommitID: "c1", User: human("alice"), HTMLURL: "https://github.com/acme/app/pull/9#pullrequestreview-81", SubmittedAt: commentTime},
	}); err != nil {
		t.Fatal(err)
	}
	want := []repository.InlineComment{
		{Path: "backwards.go", Side: "RIGHT", Text: "Backwards."},
		{Path: "zero.go", Side: "LEFT", Text: "Zero."},
		{Path: "sideless.go", StartLine: 3, Line: 3, Side: "RIGHT", Text: "Sideless."},
	}
	if len(core.comments) != 1 || !reflect.DeepEqual(core.comments[0].Entry.Review.Comments, want) {
		t.Fatalf("ingested %+v, want the inline comments %+v", core.comments, want)
	}
	if err := repository.ValidateEntry(core.comments[0].Entry); err != nil {
		t.Errorf("the entry cannot be recorded: %v", err)
	}
}

// A review of the Reviewer App tells by its marker which Work Item it was
// submitted for, and one that the App submitted without a marker, by hand, does
// not. Neither shows the marker as its text.
func TestAReviewOfOmnigrexTellsItsWorkItem(t *testing.T) {
	reviewer := githubapi.User{ID: 92, Login: "reviewer[bot]", Type: "Bot"}
	for body, origin := range map[string]string{"Good.\n\n" + agentMarker: "work-item-1", "Good.": ""} {
		core, fake := &conversationCore{}, &reviewedGitHub{review: githubapi.Review{Body: body}}
		intake := conversationIntake(core)
		intake.provider.config.GitHub = fake
		if err := intake.IngestReview(t.Context(), webhook.ReviewEvent{Repository: home, Action: "submitted", PullRequest: githubapi.Issue{Number: 9}, Review: githubapi.Review{ID: 81, State: "approved", Body: body, User: reviewer}}); err != nil {
			t.Fatal(err)
		}
		if got := core.comments[0]; got.Origin != origin || got.Entry.Text != "Good." || got.Entry.Edited || got.Entry.Author.Kind != repository.PersonOmnigrex {
			t.Errorf("ingested %+v of %q, want Omnigrex's text, of the Work Item %q", got, body, origin)
		}
	}
}

// While the collaboration on GitHub is off, nothing on an Issue reaches the
// core but its closing and its reopening, which the core only records, and no
// command in a comment on it acts. Comments and commands on a Pull Request are
// passed on, for the core to record or ignore (UI-Q42, Q52).
func TestAnIssueTellsNothingWhileTheCollaborationIsOff(t *testing.T) {
	core := &conversationCore{}
	intake := conversationIntake(core)
	intake.provider.config.CollaborationOff = true
	issue, before := githubapi.Issue{ID: 30, Number: 3, Title: "Greet", Body: "Hello"}, "Before."
	for _, action := range []string{"created", "edited", "deleted"} {
		if acts, err := intake.IngestComment(t.Context(), webhook.CommentEvent{Repository: home, Action: action, Issue: issue, Comment: commentBy(human("alice"), "/omnigrex steer\nGo.")}); err != nil || acts {
			t.Errorf("IngestComment() of a comment that was %s = %t, %v, want one that never acts", action, acts, err)
		}
	}
	if err := intake.IngestEdit(t.Context(), webhook.IssueEdit{Repository: home, Issue: issue, Editor: human("bob"), TitleEdited: true, BodyBefore: &before}); err != nil {
		t.Fatal(err)
	}
	// The core of these answers no question about an event either.
	alice := &webhook.Actor{ID: 5, Login: "alice", Type: "User"}
	for name, event := range map[string]webhook.NormalizedEvent{
		"a binding label":    {EventName: "issues", Action: "labeled", Label: "omnigrex:workflow:x", WorkflowBinding: &webhook.WorkflowBinding{Workflow: "x"}},
		"another label":      {EventName: "issues", Action: "labeled", Label: "work:polish"},
		"a label taken away": {EventName: "issues", Action: "unlabeled", Label: "omnigrex:idle"},
		"a command":          {EventName: "issue_comment", Action: "created", Command: &webhook.Command{Name: "polish", Comment: 7}},
	} {
		event.Sender, event.Repository, event.Issue = alice, home, &webhook.Issue{ID: 30, Number: 3}
		if _, found, err := intake.trigger(t.Context(), event); err != nil || found {
			t.Errorf("trigger() of %s = %t, %v, want none", name, found, err)
		}
	}
	if len(core.comments) != 0 || len(core.edits) != 0 {
		t.Errorf("the core heard of the comments %+v and the edits %+v, want of none", core.comments, core.edits)
	}
	for _, action := range []string{"closed", "reopened"} {
		event := webhook.NormalizedEvent{EventName: "issues", Action: action, Sender: alice, Repository: home, Issue: &webhook.Issue{ID: 30, Number: 3}}
		if trigger, found, err := intake.trigger(t.Context(), event); err != nil || !found || trigger.Kind != integration.TriggerLifecycle || trigger.Value != action {
			t.Errorf("trigger() of an Issue that was %s = %+v, %t, %v, want its lifecycle", action, trigger, found, err)
		}
	}
	onPull := webhook.CommentEvent{Repository: home, Action: "created", Issue: githubapi.Issue{ID: 70, Number: 9, User: human("bob")}, OnPullRequest: true, Comment: commentBy(human("alice"), "Rename it.")}
	if acts, err := intake.IngestComment(t.Context(), onPull); err != nil || !acts || len(core.comments) != 1 {
		t.Errorf("IngestComment() on a Pull Request = %t, %v, with %d comments, want one that the core decides", acts, err, len(core.comments))
	}
}
