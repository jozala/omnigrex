package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

const (
	blockOpens  = "<!-- omnigrex:v1 workflow=work-item-1 operation=added -->"
	blockCloses = "<!-- omnigrex:v1 workflow=work-item-1 operation=added:end -->"
	mirrorUI    = "https://ui.example"
)

// linkedGitHub holds the Linked Issue #3 and the repository's newest Issues,
// newest first, counts those of them that were read, and records every write.
type linkedGitHub struct {
	*participantsGitHub
	newest  []githubapi.Issue
	visited int
	updates []githubapi.IssueUpdate
	created []githubapi.CreateIssueRequest
	posted  []githubapi.CommentRequest
	err     error
	// between, if set, is what somebody edits before an update is applied.
	between func(issue *githubapi.Issue)
}

// withGitHub is the provider reading and writing through github.
func (provider *Integration) withGitHub(github GitHub) *Integration {
	config := provider.config
	config.GitHub = github
	return &Integration{config: config}
}

func (fake *linkedGitHub) VisitNewestIssues(_ context.Context, _, _, _ string, visit func(githubapi.Issue) bool) error {
	for _, issue := range fake.newest {
		fake.visited++
		if !visit(issue) {
			return nil
		}
	}
	return nil
}

func (fake *linkedGitHub) UpdateIssue(_ context.Context, _, _, _ string, number int, update githubapi.IssueUpdate) (githubapi.Issue, error) {
	fake.updates = append(fake.updates, update)
	if fake.err != nil {
		return githubapi.Issue{}, fake.err
	}
	issue := fake.issues[number]
	if fake.between != nil {
		fake.between(&issue)
	}
	if update.Title != nil {
		issue.Title = *update.Title
	}
	if update.Body != nil {
		issue.Body = *update.Body
	}
	if update.State != nil {
		issue.State = *update.State
	}
	issue.UpdatedAt = issue.UpdatedAt.Add(time.Minute)
	fake.issues[number] = issue
	return issue, nil
}

func (fake *linkedGitHub) CreateIssue(_ context.Context, _, _, _ string, request githubapi.CreateIssueRequest) (githubapi.Issue, error) {
	fake.created = append(fake.created, request)
	number := 3 + len(fake.created)
	issue := githubapi.Issue{ID: int64(10 * number), Number: number, State: "open", Title: request.Title, Body: githubapi.JoinBodyParts(request.Body, request.Marker), User: developer, UpdatedAt: commentTime, CreatedAt: commentTime}
	fake.newest = append([]githubapi.Issue{issue}, fake.newest...)
	return issue, nil
}

func (fake *linkedGitHub) CreateIssueComment(_ context.Context, _, _, _ string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	if fake.err != nil {
		return githubapi.IssueComment{}, fake.err
	}
	fake.posted = append(fake.posted, request)
	comment := githubapi.IssueComment{Body: githubapi.JoinBodyParts(request.Body, request.Marker), User: developer}
	fake.comments[number] = append(fake.comments[number], comment)
	return comment, nil
}

// linkedIssue is a provider with the open Linked Issue #3 of body, and with an
// address of the UI unless address is "".
func linkedIssue(body, address string) (*Integration, *linkedGitHub) {
	fake := &linkedGitHub{participantsGitHub: &participantsGitHub{
		issues:   map[int]githubapi.Issue{3: {ID: 30, Number: 3, State: "open", Title: "Greet", Body: body, User: human("alice"), UpdatedAt: commentTime}},
		comments: map[int][]githubapi.IssueComment{},
	}}
	provider := participantsProvider(fake.participantsGitHub).withGitHub(fake)
	provider.config.UIAddress = address
	provider.config.Apps = func(context.Context) ([]string, error) { return []string{"developer[bot]", "reviewer[bot]"}, nil }
	return provider, fake
}

func linkedWorkItem() integration.WorkItemReference {
	return integration.WorkItemReference{ID: "work-item-1", Number: 1, Repository: Repository{ID: 1, Owner: "acme", Name: "app"}, Issue: Issue{ID: 30, Number: 3}}
}

// textsOf are texts without a secret.
func textsOf(texts ...string) []integration.IssueText {
	var plain []integration.IssueText
	for _, text := range texts {
		plain = append(plain, integration.IssueText{Text: text, Public: text})
	}
	return plain
}

// writeOf is a write of the last of titles and of descriptions.
func writeOf(titles, descriptions []integration.IssueText) integration.IssueWrite {
	return integration.IssueWrite{WorkItem: linkedWorkItem(), Titles: titles, Descriptions: descriptions}
}

// post posts entry and returns the text of the comment that GitHub got.
func post(t *testing.T, address string, entry integration.MirroredEntry) string {
	t.Helper()
	provider, fake := linkedIssue("Hello", address)
	entry.Key, entry.WorkItem = "entry-5", linkedWorkItem()
	if err := provider.PostEntry(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	if len(fake.posted) != 1 || fake.posted[0].Marker != "<!-- omnigrex:v1 workflow=work-item-1 operation=entry-5 -->" {
		t.Fatalf("comments = %+v, want one with the entry's marker", fake.posted)
	}
	return fake.posted[0].Body
}

// Answers to single questions are mirrored by the numbers and the labels that
// the comment with the round shows. A label stands in a code span, as there, a
// person's text appears as it was written, and what a text leaves open reaches
// into no other answer.
func TestAnswersToSingleQuestionsAreMirrored(t *testing.T) {
	entry := said("Ann", "Question \"q1\": as agents read it.")
	entry.Kind = repository.EntryAnswer
	entry.Round = collaboration.Round{Reference: "R7", Questions: []collaboration.Question{
		{ID: "q1", Body: "Which one?", Options: []collaboration.Option{{ID: "a", Label: "First"}, {ID: "b", Label: "@octocat's `b`"}}},
		{ID: "q2", Body: "Why?"}, {ID: "q3", Body: "When?"}, {ID: "q4", Body: "How?", Options: []collaboration.Option{{ID: "a", Label: "Fast"}}},
	}}
	const start = "**Ann** in Omnigrex:\n\nAnswers to R7:\n\n"
	for name, test := range map[string]struct {
		answers []collaboration.QuestionAnswer
		want    string
	}{
		"in the order of the round": {
			[]collaboration.QuestionAnswer{{QuestionID: "q4", Option: "a", Text: "Really."}, {QuestionID: "q1", Option: "b"}, {QuestionID: "q3", Text: " *Soon*.\n\n- or later "}},
			"**Question 1:** `` @octocat's `b` ``\n\n**Question 3:**\n\n*Soon*.\n\n- or later\n\n**Question 4:** `Fast`\n\nReally.\n\n**Left open:** question 2",
		},
		"an open code block and a marker": {
			[]collaboration.QuestionAnswer{{QuestionID: "q1", Text: "```\ncode"}, {QuestionID: "q2", Text: "Because." + operationMarker}, {QuestionID: "q3", Option: "", Text: "Now."}, {QuestionID: "q4", Option: "a"}},
			"**Question 1:**\n\n```\ncode\n```\n\n**Question 2:**\n\nBecause.\n\n**Question 3:**\n\nNow.\n\n**Question 4:** `Fast`",
		},
	} {
		entry.Answers = test.answers
		if body := post(t, "", entry); body != start+test.want {
			t.Errorf("%s: comment = %s\nwant %s", name, body, start+test.want)
		}
	}
}

func said(name, text string) integration.MirroredEntry {
	return integration.MirroredEntry{Kind: repository.EntryMessage, Author: repository.Person{Kind: repository.PersonOmnigrexUser, Name: name, ExternalID: "ann@corp.example"}, Text: text}
}

// A person's text appears as it was written, and nothing in the text or in the
// name reads as Omnigrex's marker, forms Markdown around the name, or mentions
// anybody through the name (UI-Q17, Q43).
func TestAPersonsEntryIsMirroredAsWritten(t *testing.T) {
	for name, test := range map[string]struct {
		address, person, text, want string
	}{
		"plain":               {"", "Ann", "Hello **all**, @alice.\n\n- one", "**Ann** in Omnigrex:\n\nHello **all**, @alice.\n\n- one"},
		"with an address":     {mirrorUI + "/", "Ann", "Hello.", "**Ann** in Omnigrex:\n\nHello.\n\n[W-1 in Omnigrex](" + mirrorUI + "/work-items/W-1)"},
		"a marker in a text":  {"", "Ann", "Look: " + operationMarker + " there", "**Ann** in Omnigrex:\n\nLook:  there"},
		"a marker in code":    {"", "Ann", "```\n" + operationMarker + "\n```", "**Ann** in Omnigrex:\n\n```\n\n```"},
		"an unclosed fence":   {mirrorUI, "Ann", "```\ncode", "**Ann** in Omnigrex:\n\n```\ncode\n```\n\n[W-1 in Omnigrex](" + mirrorUI + "/work-items/W-1)"},
		"a name of two lines": {"", "Ann\n\nNowak\x07", "Hello.", "**Ann Nowak** in Omnigrex:\n\nHello."},
	} {
		if got := post(t, test.address, said(test.person, test.text)); got != test.want {
			t.Errorf("%s: comment = %q, want %q", name, got, test.want)
		}
	}
	for _, person := range []string{"@alice", "**@alice**", "x** @acme/team", "<!-- omnigrex:v1 workflow=work-item-1 operation=x -->", "[a](https://b)"} {
		body := post(t, "", said(person, "Hello."))
		name, _, _ := strings.Cut(body, " in Omnigrex:")
		inner := strings.TrimSuffix(strings.TrimPrefix(name, "**"), "**")
		if strings.Contains(strings.ReplaceAll(inner, `\*`, ""), "*") || strings.Contains(body, "<!--") || strings.Contains(body, "@alice") || strings.Contains(body, "@acme") || strings.Contains(body, "[a](") {
			t.Errorf("name %q: comment = %q, want the name as plain text", person, body)
		}
		if inspection := githubapi.InspectMarkers(body); inspection.Untrusted || len(inspection.Markers) != 0 {
			t.Errorf("name %q: comment = %q, want no marker", person, body)
		}
	}
}

// A text over GitHub's limit is cut, and the link stays.
func TestALongEntryKeepsItsLink(t *testing.T) {
	body := post(t, mirrorUI, said("Ann", strings.Repeat("ż", githubapi.MaxPostedBodyLength)))
	if !strings.HasPrefix(body, "**Ann** in Omnigrex:\n\nżżż") || !strings.HasSuffix(body, "]("+mirrorUI+"/work-items/W-1)") || !strings.Contains(body, "truncated") {
		t.Errorf("comment = %.60q ... %q, want the start of the text, a note, and the link", body, body[len(body)-120:])
	}
	if !strings.Contains(strings.ToValidUTF8(body, "?"), "ż") || strings.Contains(strings.ToValidUTF8(body, "?"), "?") {
		t.Error("the cut broke a character")
	}
}

// A code block that is open where a long text is cut ends there, so the note, the
// link, and the signature are no part of it, and the comment still fits.
func TestALongCodeBlockEndsBeforeWhatFollowsIt(t *testing.T) {
	code := "````go\n" + strings.Repeat("x := 1 // ż\n", githubapi.MaxPostedBodyLength/10)
	agent := integration.MirroredEntry{Kind: repository.EntryMessage, Author: repository.Person{Kind: repository.PersonAgent, Name: "developer"}, RoleDisplayName: "Developer", Text: code}
	for name, body := range map[string]string{"a person's": post(t, mirrorUI, said("Ann", code)), "an agent's": post(t, mirrorUI, agent)} {
		_, after, closed := strings.Cut(strings.TrimPrefix(body[strings.Index(body, "````go"):], "````go"), "\n````\n")
		if !closed || !strings.Contains(after, "truncated") || strings.Contains(after, "x := 1") {
			t.Errorf("%s comment ends %q, want its code block closed before the note", name, body[len(body)-200:])
		}
		if marker, err := longestMarker("work-item-1"); err != nil || len(githubapi.JoinBodyParts(body, marker)) > githubapi.MaxPostedBodyLength {
			t.Errorf("%s comment has %d bytes, want it to fit with its marker", name, len(body))
		}
	}
	agent.Text = "```\nopen"
	if got, want := post(t, "", agent), "```\nopen\n```\n\n_By Omnigrex: `developer` [Developer]_"; got != want {
		t.Errorf("comment = %q, want %q", got, want)
	}
}

// A person's Review is one comment on the Pull Request that it judged, or on
// the Issue without one, with the verdict, the commit, the text, and each inline
// comment after its file and lines. A code block that one text leaves open takes
// in nothing of the next one (UI-Q26, Q43).
func TestAReviewIsACommentOnWhatItJudged(t *testing.T) {
	const link = "[W-1 in Omnigrex](" + mirrorUI + "/work-items/W-1)"
	right, left := repository.ReviewSideRight, repository.ReviewSideLeft
	for name, test := range map[string]struct {
		text        string
		review      repository.Review
		pullRequest int64
		want        string
	}{
		"changes requested": {"Look:\n```\ncode", repository.Review{Verdict: definition.ReviewChangesRequested, Commit: "c1", Comments: []repository.InlineComment{
			{Path: "docs/a_b.md", StartLine: 3, Line: 5, Side: right, Text: "```\nHello"},
			{Path: "b`\n.go", StartLine: 4, Line: 4, Side: left, Text: "Look: " + operationMarker + " there"},
			{Path: "c.go", Side: right, Text: "Needed?"},
			{Path: "e" + operationMarker + ".go", StartLine: 1, Line: 1, Side: right, Text: "And this?"},
			{Path: "d.go", StartSide: left, StartLine: 633, Line: 630, Side: right, Text: "Why?\n\n- this"},
		}}, 8, "**Ann** in Omnigrex requested changes at commit c1:\n\nLook:\n```\ncode\n```\n\n" +
			"`docs/a_b.md` lines 3-5:\n\n```\nHello\n```\n\n" +
			"``b` .go`` line 4 before the change:\n\nLook:  there\n\n" +
			"`c.go`:\n\nNeeded?\n\n" +
			"`e.go` line 1:\n\nAnd this?\n\n" +
			"`d.go` from line 633 before the change to line 630 after the change:\n\nWhy?\n\n- this\n\n" + link},
		"an approval without a text": {"", repository.Review{Verdict: definition.ReviewApproved, Commit: "c1"}, 8, "**Ann** in Omnigrex approved at commit c1.\n\n" + link},
		"without a Pull Request":     {"Go on.", repository.Review{Verdict: definition.ReviewCommented}, 0, "**Ann** in Omnigrex commented:\n\nGo on.\n\n" + link},
	} {
		t.Run(name, func(t *testing.T) {
			provider, fake := linkedIssue("Hello", mirrorUI)
			entry := said("Ann", test.text)
			entry.Key, entry.WorkItem, entry.Kind, entry.Review, entry.ChangeProposal = "entry-5", linkedWorkItem(), repository.EntryReview, test.review, test.pullRequest
			for range 2 {
				if err := provider.PostEntry(t.Context(), entry); err != nil {
					t.Fatal(err)
				}
			}
			number := cmp.Or(int(test.pullRequest), 3)
			if len(fake.posted) != 1 || len(fake.comments[number]) != 1 {
				t.Fatalf("comments = %+v, want one, on #%d", fake.comments, number)
			}
			if got := fake.posted[0].Body; got != test.want {
				t.Errorf("comment = %q\nwant %q", got, test.want)
			}
		})
	}
}

// What an agent says, and the questions that it asks, are signed by it, and the
// questions tell how to answer (UI-Q33).
func TestAnAgentsEntryIsSigned(t *testing.T) {
	agent := repository.Person{Kind: repository.PersonAgent, Name: "developer"}
	message := integration.MirroredEntry{Kind: repository.EntryMessage, Author: agent, RoleDisplayName: "Developer", Text: "Done."}
	if got, want := post(t, mirrorUI, message), "Done.\n\n_By Omnigrex: `developer` [Developer]_"; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
	questions := integration.MirroredEntry{Kind: repository.EntryQuestions, Author: agent, RoleDisplayName: "Developer", Round: collaboration.Round{Reference: "R2", Questions: []collaboration.Question{{Body: "Which language?"}}}}
	got := post(t, mirrorUI, questions)
	if !strings.HasPrefix(got, "## Questions · R2\n\n1. Which language?") || !strings.Contains(got, "`/omnigrex answer R2`") || !strings.HasSuffix(got, "_By Omnigrex: `developer` [Developer]_") {
		t.Errorf("questions = %q, want the question, how to answer it, and the signature", got)
	}
}

// The notice of a Human Handoff tells the cause with its detail, what the agent
// reported, and how to resume. An output that does not fit gives way to its
// summary (UI-Q33).
func TestTheHandoffNoticeTellsWhatHappened(t *testing.T) {
	handoff := integration.MirroredEntry{Kind: repository.EntryHandoff, Author: repository.OmnigrexPerson, Handoff: integration.ActionContext{
		HandoffCause: repository.HandoffBlocked, RedactedHandoffDetail: "Stage development declared blocked: The licence is unclear.",
		RedactedAgentOutput: "The licence is unclear.", RedactedOutput: "# Report\n\nTwo licences apply.",
	}}
	body := post(t, mirrorUI, handoff)
	for _, want := range []string{handoffText, "The licence is unclear.", "Two licences apply.", "`omnigrex:run`"} {
		if !strings.Contains(body, want) {
			t.Errorf("notice = %q, want %q", body, want)
		}
	}
	if strings.Contains(body, outputLeftOut) {
		t.Errorf("notice = %q, want no word of an output that is left out", body)
	}
	handoff.Handoff.RedactedOutput = strings.Repeat("x", githubapi.MaxPostedBodyLength)
	if body := post(t, mirrorUI, handoff); !strings.Contains(body, "The licence is unclear.") || strings.Contains(body, "xxx") || !strings.Contains(body, outputLeftOut) {
		t.Errorf("notice = %.300q, want the summary instead of the output, and a note", body)
	}
}

// A comment whose response was lost is found by its marker, and only a comment
// of Omnigrex's own counts (UI-Q41).
func TestAnEntryIsPostedOnce(t *testing.T) {
	provider, fake := linkedIssue("Hello", "")
	entry := said("Ann", "Hello.")
	entry.Key, entry.WorkItem = "entry-5", linkedWorkItem()
	fake.comments[3] = []githubapi.IssueComment{{Body: "Mine. <!-- omnigrex:v1 workflow=work-item-1 operation=entry-5 -->", User: human("mallory")}}
	for range 2 {
		if err := provider.PostEntry(t.Context(), entry); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.posted) != 1 {
		t.Errorf("comments = %+v, want one", fake.posted)
	}
}

// An Issue that was transferred, whose comments GitHub answers with those of
// another one, gets no comment, and no retry can cure that.
func TestNoEntryIsPostedOnATransferredIssue(t *testing.T) {
	provider, fake := linkedIssue("Hello", "")
	fake.err = fmt.Errorf("%w: comment 7", githubapi.ErrOtherResource)
	entry := said("Ann", "Hello.")
	entry.Key, entry.WorkItem = "entry-5", linkedWorkItem()
	if err := provider.PostEntry(t.Context(), entry); !errors.Is(err, integration.ErrPermanent) {
		t.Errorf("PostEntry() = %v, want a permanent failure", err)
	}
}

// Only what no retry can cure is permanent.
func TestWhichFailuresOfMirroringArePermanent(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusUnprocessableEntity: true, http.StatusNotFound: true, http.StatusGone: true, http.StatusForbidden: true,
		http.StatusBadGateway: false, http.StatusInternalServerError: false,
	} {
		provider, fake := linkedIssue("Hello", "")
		fake.err = &githubapi.APIError{StatusCode: status, Message: "no"}
		if status == http.StatusForbidden {
			fake.err = &githubapi.PermissionError{APIError: &githubapi.APIError{StatusCode: status, Message: "no"}}
		}
		entry := said("Ann", "Hello.")
		entry.Key, entry.WorkItem = "entry-5", linkedWorkItem()
		_, written := provider.WriteIssue(t.Context(), writeOf(textsOf("Greet"), textsOf("Hello", "Hello all")))
		for what, err := range map[string]error{"PostEntry": provider.PostEntry(t.Context(), entry), "WriteIssue": written} {
			if err == nil || errors.Is(err, integration.ErrPermanent) != want {
				t.Errorf("%s after status %d = %v, want it permanent: %t", what, status, err, want)
			}
		}
	}
}

// A write changes what differs in one request and keeps what Omnigrex added to
// the body and its other markers. A try after one that GitHub applied writes
// nothing (UI-Q5).
func TestAWriteKeepsWhatOmnigrexAdded(t *testing.T) {
	const added = blockOpens + "\n\nStarted from #1.\n\n" + blockCloses
	provider, fake := linkedIssue("Hello\n\n"+added+"\n\n"+operationMarker, "")
	closed := true
	write := writeOf(textsOf("Greet", "Greet all"), textsOf("Hello", "Hello all "+operationMarker))
	write.Closed = &closed
	for range 2 {
		written, err := provider.WriteIssue(t.Context(), write)
		if err != nil || written.Title.Known != 2 || written.Description.Known != 2 || !written.Closed || !written.Title.Updated.Equal(commentTime.Add(time.Minute)) {
			t.Fatalf("WriteIssue() = %+v, %v, want it closed and updated by the write", written, err)
		}
	}
	if len(fake.updates) != 1 {
		t.Fatalf("updates = %+v, want one", fake.updates)
	}
	if issue := fake.issues[3]; issue.Title != "Greet all" || issue.Body != "Hello all\n\n"+added+"\n\n"+operationMarker || issue.State != "closed" {
		t.Errorf("Issue = %+v, want the new texts before what Omnigrex added", issue)
	}
	open := false
	write.Closed = &open
	if _, err := provider.WriteIssue(t.Context(), write); err != nil {
		t.Fatal(err)
	}
	if last := fake.updates[len(fake.updates)-1]; len(fake.updates) != 2 || last.Title != nil || last.Body != nil || *last.State != "open" {
		t.Errorf("last update = %+v, want the state alone", last)
	}
}

// An edit that Omnigrex has not heard of is not overwritten but told, and does
// not hold back the other text. So is one that GitHub applied after the write
// read the Issue (UI-Q5).
func TestAWriteTellsOfAnUnknownEdit(t *testing.T) {
	known := func(number int) integration.ShownText { return integration.ShownText{Known: number} }
	for name, test := range map[string]struct {
		body    string
		between func(issue *githubapi.Issue)
		title   string
		want    []integration.ShownText
		// title and body tell what the write changes.
		changesTitle, changesBody bool
	}{
		"of the description":           {body: "Hello in Polish", title: "Greet", want: []integration.ShownText{known(2), {Text: "Hello in Polish"}}, changesTitle: true},
		"of the title":                 {body: "Hello", title: "Welcome", want: []integration.ShownText{{Text: "Welcome"}, known(2)}, changesBody: true},
		"of both":                      {body: "Hello in Polish", title: "Welcome", want: []integration.ShownText{{Text: "Welcome"}, {Text: "Hello in Polish"}}},
		"of the description meanwhile": {body: "Hello all", title: "Greet", between: func(issue *githubapi.Issue) { issue.Body = "Hello in Polish" }, want: []integration.ShownText{known(2), {Text: "Hello in Polish"}}, changesTitle: true},
		"of the title meanwhile":       {body: "Hello", title: "Greet all", between: func(issue *githubapi.Issue) { issue.Title = "Welcome" }, want: []integration.ShownText{{Text: "Welcome"}, known(2)}, changesBody: true},
	} {
		provider, fake := linkedIssue(test.body+"\n\n"+operationMarker, "")
		issue := fake.issues[3]
		issue.Title, fake.between = test.title, test.between
		fake.issues[3] = issue
		written, err := provider.WriteIssue(t.Context(), writeOf(textsOf("Greet", "Greet all"), textsOf("Hello", "Hello all")))
		if err != nil {
			t.Fatal(err)
		}
		for index, got := range []integration.ShownText{written.Title, written.Description} {
			if want := test.want[index]; got.Known != want.Known || got.Text != want.Text {
				t.Errorf("%s: the Issue shows %+v, want %+v", name, got, want)
			}
		}
		title, body := false, false
		for _, update := range fake.updates {
			title, body = title || update.Title != nil, body || update.Body != nil
		}
		if title != test.changesTitle || body != test.changesBody || len(fake.updates) > 1 {
			t.Errorf("%s: updates = %+v, want one of what nobody else edited", name, fake.updates)
		}
	}
}

// Ann changed the description and changed it back before the write, so the Issue
// shows the last text already, and nothing is written.
func TestATextThatCameBackIsNotWritten(t *testing.T) {
	provider, fake := linkedIssue("Hello", "")
	written, err := provider.WriteIssue(t.Context(), writeOf(textsOf("Greet"), textsOf("Hello", "Hello all", "Hello")))
	if err != nil || written.Description.Known != 3 || len(fake.updates) != 0 {
		t.Errorf("WriteIssue() = %+v, %v with the updates %+v, want the third description without one", written, err, fake.updates)
	}
}

// What an Issue shows is known in the form that somebody wrote and in the one
// without secrets, and only the latter is written (UI-Q43). The time of a text
// that the write left alone is the one from before it.
func TestAWriteReplacesASecretAndTellsTheTimeOfWhatItLeft(t *testing.T) {
	secret := integration.IssueText{Text: "Use the-secret", Public: "Use [REDACTED]"}
	next := integration.IssueText{Text: "Use the-secret now", Public: "Use [REDACTED] now"}
	left := integration.ShownText{Known: 1, Updated: commentTime}
	replaced := integration.ShownText{Known: 2, Updated: commentTime.Add(time.Minute)}
	for name, test := range map[string]struct {
		title, body                string
		titles, descriptions       []integration.IssueText
		wantTitle, wantBody        string
		shownTitle, shownDescribed integration.ShownText
	}{
		"in the description": {"Greet", secret.Text, textsOf("Greet"), []integration.IssueText{secret, next}, "Greet", next.Public, left, replaced},
		"in the title":       {secret.Text, "Hello", []integration.IssueText{secret, next}, textsOf("Hello"), next.Public, "Hello", replaced, left},
	} {
		provider, fake := linkedIssue(test.body, "")
		issue := fake.issues[3]
		issue.Title = test.title
		fake.issues[3] = issue
		written, err := provider.WriteIssue(t.Context(), writeOf(test.titles, test.descriptions))
		if want := (integration.WrittenIssue{Issue: linkedWorkItem().Issue, Title: test.shownTitle, Description: test.shownDescribed}); err != nil || written != want {
			t.Errorf("%s: WriteIssue() = %+v, %v, want %+v", name, written, err, want)
		}
		if issue := fake.issues[3]; issue.Title != test.wantTitle || issue.Body != test.wantBody || len(fake.updates) != 1 {
			t.Errorf("%s: the Issue is %q with %q after %d updates, want %q with %q after one", name, issue.Title, issue.Body, len(fake.updates), test.wantTitle, test.wantBody)
		}
	}
}

// A new Issue holds no secret, and one that an earlier try created with texts
// that were replaced since is told to hold those.
func TestACreationHoldsNoSecretAndTellsAnEarlierOne(t *testing.T) {
	provider, fake := linkedIssue("", "")
	workItem := linkedWorkItem()
	workItem.Issue = Issue{}
	creation := integration.IssueCreation{
		WorkItem: workItem, Titles: []integration.IssueText{{Text: "Greet the-secret", Public: "Greet [REDACTED]"}},
		Descriptions: []integration.IssueText{{Text: "Use the-secret", Public: "Use [REDACTED]"}}, Asked: commentTime,
	}
	for _, later := range []string{"", "Welcome", "Good morning"} {
		if later != "" {
			creation.Titles, creation.Descriptions = append(creation.Titles, textsOf(later)...), append(creation.Descriptions, textsOf(later)...)
		}
		written, err := provider.CreateIssue(t.Context(), creation)
		if err != nil || written.Title.Known != 1 || written.Description.Known != 1 {
			t.Errorf("CreateIssue() after %q = %+v, %v, want the first texts told", later, written, err)
		}
	}
	if len(fake.created) != 1 || fake.created[0].Title != "Greet [REDACTED]" || fake.created[0].Body != "Use [REDACTED]" {
		t.Errorf("creations = %+v, want one without the secret", fake.created)
	}
}

// Linking an existing Issue keeps its body as a quote in a collapsed section
// once, also when the response is lost, and later writes keep the section
// (UI-Q16).
func TestATakeoverKeepsTheOriginalBody(t *testing.T) {
	provider, fake := linkedIssue("Old one.\n\n</details> <!-- omnigrex:v1 workflow=other operation=added -->", "")
	write := writeOf(textsOf("Greet all"), textsOf("Hello"))
	write.Takeover = true
	want := "Hello\n\n" + blockOpens + "\n\n<details>\n<summary>Original description of this Issue</summary>\n\n> Old one.\n>\n> &lt;/details>\n\n</details>\n\n" + blockCloses
	for range 2 {
		if written, err := provider.WriteIssue(t.Context(), write); err != nil || written.Title.Known != 1 || written.Description.Known != 1 {
			t.Fatalf("WriteIssue() = %+v, %v", written, err)
		}
	}
	if len(fake.updates) != 1 || !strings.HasPrefix(fake.issues[3].Body, want) {
		t.Fatalf("updates = %d and body = %q, want one and %q", len(fake.updates), fake.issues[3].Body, want)
	}
	if got := description(fake.issues[3].Body); got != "Hello" {
		t.Errorf("description = %q, want no part of the section", got)
	}
	write.Takeover, write.Descriptions = false, textsOf("Hello", "Hello again")
	if _, err := provider.WriteIssue(t.Context(), write); err != nil {
		t.Fatal(err)
	}
	if body := fake.issues[3].Body; !strings.HasPrefix(body, "Hello again\n\n"+blockOpens) || !strings.Contains(body, "> Old one.") {
		t.Errorf("body after an edit = %q, want the section kept", body)
	}

	// An Issue without a body has nothing to keep, and is taken over once too.
	provider, fake = linkedIssue("", "")
	write.Takeover, write.Descriptions = true, textsOf("")
	for range 2 {
		if _, err := provider.WriteIssue(t.Context(), write); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.updates) != 1 || strings.Contains(fake.issues[3].Body, "<details>") {
		t.Errorf("updates = %d and body = %q, want one and no section", len(fake.updates), fake.issues[3].Body)
	}
}

// A quoted original that leaves no room is cut, now and after a later edit,
// and a description that alone is too long is refused for good.
func TestABodyFitsGitHubsLimit(t *testing.T) {
	provider, fake := linkedIssue(strings.Repeat("ż", 30000), "")
	write := writeOf(textsOf("Greet"), textsOf(strings.Repeat("a", 10000)))
	write.Takeover = true
	if _, err := provider.WriteIssue(t.Context(), write); err != nil {
		t.Fatal(err)
	}
	for _, length := range []int{10000, 60000, 64000} {
		write.Takeover, write.Descriptions = false, append(write.Descriptions, textsOf(strings.Repeat("a", length))...)
		if _, err := provider.WriteIssue(t.Context(), write); err != nil {
			t.Fatal(err)
		}
		body := fake.issues[3].Body
		if len(body) > githubapi.MaxPostedBodyLength || !strings.Contains(body, "Omnigrex cut this text") || strings.Count(body, "Omnigrex cut this text") != 1 ||
			!strings.HasSuffix(body, "</details>\n\n"+blockCloses) || strings.ToValidUTF8(body, "") != body || description(body) != strings.Repeat("a", length) {
			t.Errorf("a description of %d bytes: body of %d bytes ends %q, want the original cut once inside its section", length, len(body), body[len(body)-150:])
		}
	}
	write.Descriptions = append(write.Descriptions, textsOf(strings.Repeat("a", githubapi.MaxPostedBodyLength))...)
	if _, err := provider.WriteIssue(t.Context(), write); !errors.Is(err, integration.ErrPermanent) {
		t.Errorf("WriteIssue() of a description over the limit = %v, want it refused for good", err)
	}
}

// A created Issue holds the description and, with an address, the link. An
// earlier try's Issue is found and what people changed there is told (UI-Q16).
func TestAnIssueIsCreatedForItsWorkItemOnce(t *testing.T) {
	workItem := linkedWorkItem()
	workItem.Issue = Issue{}
	creation := integration.IssueCreation{WorkItem: workItem, Titles: textsOf("Greet"), Descriptions: textsOf("Hello"), Asked: commentTime}
	for address, want := range map[string]string{
		"":       "Hello",
		mirrorUI: "Hello\n\n" + blockOpens + "\n\n[W-1 in Omnigrex](" + mirrorUI + "/work-items/W-1)\n\n" + blockCloses,
	} {
		provider, fake := linkedIssue("", address)
		first, err := provider.CreateIssue(t.Context(), creation)
		if err != nil || first.Issue != (Issue{ID: 40, Number: 4}) || first.Title.Known != 1 || first.Description.Known != 1 || first.Closed {
			t.Fatalf("CreateIssue() = %+v, %v, want the new Issue #4", first, err)
		}
		again, err := provider.CreateIssue(t.Context(), creation)
		if err != nil || again != first {
			t.Errorf("CreateIssue() again = %+v, %v, want the earlier Issue", again, err)
		}
		if len(fake.created) != 1 || fake.created[0].Body != want || fake.created[0].Title != "Greet" {
			t.Errorf("creations = %+v, want one of the body %q", fake.created, want)
		}
		fake.newest[0].Body = strings.Replace(fake.newest[0].Body, "Hello", "Hello in Polish", 1)
		fake.newest[0].State = "closed"
		if edited, err := provider.CreateIssue(t.Context(), creation); err != nil || edited.Title.Known != 1 || edited.Description.Text != "Hello in Polish" || !edited.Closed {
			t.Errorf("CreateIssue() after an edit = %+v, %v, want the edit told and the Issue closed", edited, err)
		}
	}
}

// Two Work Items that each ask for an Issue get one each, also when the response
// to each creation was lost and the next try looks for it.
func TestEachWorkItemGetsItsOwnIssue(t *testing.T) {
	provider, fake := linkedIssue("", "")
	issues := map[string]Issue{}
	for try := range 2 {
		for _, id := range []string{"work-item-1", "work-item-2"} {
			workItem := linkedWorkItem()
			workItem.ID, workItem.Issue = id, Issue{}
			written, err := provider.CreateIssue(t.Context(), integration.IssueCreation{WorkItem: workItem, Titles: textsOf("Greet"), Descriptions: textsOf("Hello"), Asked: commentTime})
			if err != nil {
				t.Fatal(err)
			}
			if try != 0 && written.Issue != issues[id] {
				t.Errorf("the second try for %s found %+v, want %+v", id, written.Issue, issues[id])
			}
			issues[id] = written.Issue
		}
	}
	if len(fake.created) != 2 || issues["work-item-1"] == issues["work-item-2"] {
		t.Errorf("Issues = %+v after %d creations, want one for each Work Item", issues, len(fake.created))
	}
}

// A title of which nothing would be written is told before it is one.
func TestWhichTitlesAnIssueCanShow(t *testing.T) {
	provider, _ := linkedIssue("", "")
	for title, want := range map[string]bool{"Greet": true, "Greet " + operationMarker: true, operationMarker: false, "\x07\x1b": false} {
		if got := provider.ShowsTitle(title); got != want {
			t.Errorf("ShowsTitle(%q) = %t, want %t", title, got, want)
		}
	}
}

// Only an open Issue that can be read is linked (UI-Q15).
func TestWhichIssuesCanBeLinked(t *testing.T) {
	workItem := linkedWorkItem()
	for name, test := range map[string]struct {
		change func(issue *githubapi.Issue)
		fail   error
		number int64
		reason string
	}{
		"an open Issue":       {number: 3},
		"a deleted Issue":     {fail: &githubapi.APIError{StatusCode: http.StatusGone}, number: 3, reason: "Issue #3 does not exist in acme/app"},
		"a transferred Issue": {fail: fmt.Errorf("%w: public", githubapi.ErrOtherResource), number: 3, reason: "Issue #3 is not in acme/app any more"},
		"a closed Issue":      {change: func(issue *githubapi.Issue) { issue.State = "closed" }, number: 3, reason: "Issue #3 is closed"},
		"no number":           {number: 0, reason: "positive number"},
	} {
		provider, fake := linkedIssue("Hello", "")
		if test.change != nil {
			issue := fake.issues[3]
			test.change(&issue)
			fake.issues[3] = issue
		}
		fake.failIssue = test.fail
		fake.comments[3] = []githubapi.IssueComment{commentBy(human("bob"), "An old comment.")}
		existing, err := provider.ReadIssue(t.Context(), workItem.Repository, test.number)
		if test.reason != "" {
			if unlinkable := integration.Unlinkable(""); !errors.As(err, &unlinkable) || !strings.Contains(err.Error(), test.reason) {
				t.Errorf("%s: ReadIssue() = %v, want a refusal because %q", name, err, test.reason)
			}
			continue
		}
		if err != nil || existing.Issue != workItem.Issue ||
			!slices.EqualFunc(existing.Comments, []string{"An old comment."}, func(comment integration.Comment, text string) bool { return comment.Entry.Text == text }) {
			t.Errorf("%s: ReadIssue() = %+v, %v, want the Issue with its comment", name, existing, err)
		}
	}
}

// The lookup of an earlier try's Issue reads only the Issues created since the
// Issue was asked for, less the clock skew, and takes no Issue that a person
// marked.
func TestTheLookupOfACreatedIssueReadsOnlyTheIssuesSinceItWasAskedFor(t *testing.T) {
	workItem := linkedWorkItem()
	workItem.Issue = Issue{}
	creation := integration.IssueCreation{WorkItem: workItem, Titles: textsOf("Greet"), Descriptions: textsOf("Hello"), Asked: commentTime}
	const marker = "<!-- omnigrex:v1 workflow=work-item-1 operation=issue -->"
	recent := []githubapi.Issue{
		{ID: 2020, Number: 202, User: human("bob"), Title: "Greet", Body: "Hello\n\n" + marker, CreatedAt: commentTime.Add(5 * time.Minute)},
		{ID: 2010, Number: 201, User: developer, Title: "Greet", Body: "Hello\n\n" + marker, CreatedAt: commentTime.Add(-30 * time.Minute)},
	}
	var older []githubapi.Issue
	for number := 200; number > 50; number-- {
		older = append(older, githubapi.Issue{Number: number, User: human("alice"), Body: "An older Issue.", CreatedAt: commentTime.Add(-24 * time.Hour)})
	}
	for name, test := range map[string]struct {
		newest             []githubapi.Issue
		visited, creations int
	}{
		"an earlier try created one": {append(recent, older...), 2, 0},
		"no earlier try created one": {older, 1, 1},
	} {
		provider, fake := linkedIssue("", "")
		fake.newest = test.newest
		if _, err := provider.CreateIssue(t.Context(), creation); err != nil {
			t.Fatal(err)
		}
		if fake.visited != test.visited || len(fake.created) != test.creations {
			t.Errorf("%s: %d Issues read and %d created, want %d and %d", name, fake.visited, len(fake.created), test.visited, test.creations)
		}
	}
}

// agentText is a description that an agent wrote.
func agentText(text string) integration.IssueText {
	return integration.IssueText{Text: text, Public: text, Agent: true}
}

// What an agent wrote mentions only the people of the Issue that it is shown on
// or comes from, and nothing in it reads as a command or a marker. The
// Issue then shows that text, and nobody's edit (decision 0093).
func TestADescriptionThatAnAgentWroteMentionsOnlyTheIssuesPeople(t *testing.T) {
	const text = "Ask @alice and @mallory.\n\n/omnigrex cancel\n\n<!-- omnigrex:v1 workflow=x operation=y -->"
	wanted := func(t *testing.T, body string, shown integration.ShownText, known int) {
		t.Helper()
		if !strings.Contains(body, "Ask @alice and @"+zeroWidthSpace+"mallory.") || strings.Contains(body, "\n/omnigrex cancel") || strings.Contains(body, "workflow=x") {
			t.Errorf("body = %q, want only @alice mentioned, no command, and no marker of the agent's", body)
		}
		if shown.Known != known {
			t.Errorf("shown description = %+v, want text %d", shown, known)
		}
	}
	workItem := linkedWorkItem()

	provider, fake := linkedIssue("Hello", "")
	written, err := provider.WriteIssue(t.Context(), writeOf(textsOf("Greet"), append(textsOf("Hello"), agentText(text))))
	if err != nil {
		t.Fatal(err)
	}
	wanted(t, fake.issues[3].Body, written.Description, 2)

	provider, fake = linkedIssue("Hello", "")
	source := workItem.Issue
	workItem.Issue = Issue{}
	creation := integration.IssueCreation{
		WorkItem: workItem, Titles: textsOf("Greet"), Descriptions: []integration.IssueText{agentText(text)}, Asked: commentTime,
		Parent: source, Labels: []string{"slice"}, Started: true,
		DependsOn: []integration.WorkItemReference{{Number: 7, Issue: Issue{ID: 90, Number: 9}}, {Number: 8}},
	}
	written, err = provider.CreateIssue(t.Context(), creation)
	if err != nil {
		t.Fatal(err)
	}
	wanted(t, fake.created[0].Body, written.Description, 1)
	if want := blockOpens + "\n\nStarted from #3.\nDepends on #9.\nDepends on W-8.\n\n" + blockCloses; !strings.HasSuffix(fake.created[0].Body, want) || !slices.Equal(fake.created[0].Labels, creation.Labels) {
		t.Errorf("creation = %+v, want the labels and the end %q", fake.created[0], want)
	}

	// The source's Issue is gone, so there is nobody to mention.
	provider, fake = linkedIssue("Hello", "")
	delete(fake.issues, 3)
	creation.Started, creation.DependsOn = false, nil
	if _, err := provider.CreateIssue(t.Context(), creation); err != nil {
		t.Fatal(err)
	}
	if body := fake.created[0].Body; strings.Contains(body, "@alice") || !strings.Contains(body, "\n\nPlanned in #3.\n\n") {
		t.Errorf("body = %q, want nobody mentioned and the Issue it was planned in", body)
	}
}

// A description that an Issue shows is Omnigrex's own as it was rendered,
// whichever mentions that kept live, and as it is where a person wrote the same.
// Saving it on GitHub, with other line ends, changes nothing. What a person adds
// does, also a comment that a rendering would leave out (UI-Q5).
func TestADescriptionIsRecognizedAsItIsRendered(t *testing.T) {
	const text = "Ask @alice and @mallory.\n\n/omnigrex cancel\n\n<!-- later -->Then wait."
	provider := &Integration{}
	known := agentText(text)
	rendered := publicDescription(known, mentionable{"alice": true})
	secret := integration.IssueText{Text: "The key is s3cret.", Public: "The key is [REDACTED].", Agent: true}
	for name, test := range map[string]struct {
		text  integration.IssueText
		shown string
		want  bool
	}{
		"rendered":                      {known, rendered, true},
		"with every mention broken":     {known, markdown(text, nil), true},
		"saved":                         {known, strings.ReplaceAll(rendered, "\n", "\r\n") + "\r\n", true},
		"as it is":                      {known, text, true},
		"without the secret":            {secret, "The key is [REDACTED].", true},
		"with the secret":               {secret, "The key is s3cret.", true},
		"with a person's comment":       {known, rendered + "\n<!-- mine -->", false},
		"with other words":              {known, rendered + " Soon.", false},
		"with a zero-width space added": {agentText("Use `\"abcd\"`."), "Use `\"ab" + zeroWidthSpace + "cd\"`.", false},
		"with a zero-width space gone":  {agentText("Use `\"ab" + zeroWidthSpace + "cd\"`."), "Use `\"abcd\"`.", false},
		"a reference to an at sign":     {agentText("Ask &commat;alice."), "Ask &commat;" + zeroWidthSpace + "alice.", true},
		"rendered without the secret":   {integration.IssueText{Text: "Ask @alice for s3cret.", Public: "Ask @alice for [REDACTED].", Agent: true}, "Ask @" + zeroWidthSpace + "alice for [REDACTED].", true},
		"a person's":                    {integration.IssueText{Text: text, Public: text}, strings.ReplaceAll(text, "\n", "\r\n") + "\r\n", true},
		"a person's, as if an agent's":  {integration.IssueText{Text: text, Public: text}, rendered, false},
		"one that renders to nothing":   {agentText("<!-- later -->"), "", true},
		"a summary, quoted":             {agentText("> Ask " + provider.Quotable("@alice") + "."), "> Ask @" + zeroWidthSpace + "alice.", true},
	} {
		if got := provider.IsDescription(test.text, test.shown); got != test.want {
			t.Errorf("%s: IsDescription(%q) = %t, want %t", name, test.shown, got, test.want)
		}
	}
}

// A summary in a description mentions nobody, also none of the people of the
// Issue, whom an output may mention (decision 0093).
func TestADescriptionOfASummaryMentionsNobody(t *testing.T) {
	request := integration.ActionRequest{IncludeAgentOutput: true, Context: integration.ActionContext{RedactedAgentOutput: "Ask @alice."}}
	live := mentionable{"alice": true}
	if got, want := publicDescription(agentText(request.Description(&Integration{})), live), "The agent reported:\n\n> Ask @"+zeroWidthSpace+"alice."; got != want {
		t.Errorf("description of a summary = %q, want %q", got, want)
	}
	request.Context.RedactedOutput = "Ask @alice."
	if got := publicDescription(agentText(request.Description(&Integration{})), live); got != "Ask @alice." {
		t.Errorf("description of an output = %q, want its mention kept", got)
	}
}

// Nothing in a quote changes what follows it, and no mention in it comes back
// once the description is rendered, whatever a comment, a marker, or a control
// character stands between (decision 0093).
func TestAQuoteInADescriptionIsSafeByItself(t *testing.T) {
	const output = "# Plan\n\nAsk @alice.\n\n```\n<!-- kept -->\n```"
	live := mentionable{"alice": true}
	for _, words := range []string{
		"Ask &comm<!-- gap -->at;alice.", "Ask &com<!-- omnigrex -->mat;alice.", "Ask &#6<!-- x -->4;alice.", "Ask &comm<\x01!-- gap -->at;alice.", "Ask &comm\x01at;alice.",
		"The file has an open <!-- in it", "```\nAn open <!-- in a fence of @alice", "One <!-- comment\nof two --> lines", "An open <<!-- omnigrex -->!-- after a marker", `An escaped \<!--`,
	} {
		for name, request := range map[string]integration.ActionRequest{
			"a summary": {IncludeAgentOutput: true, Context: integration.ActionContext{RedactedAgentOutput: words}},
			"a detail with an output": {IncludeHandoffCause: true, IncludeAgentOutput: true, Context: integration.ActionContext{
				HandoffCause: repository.HandoffBlocked, RedactedHandoffDetail: words, RedactedAgentOutput: "Blocked.", RedactedOutput: output,
			}},
		} {
			description := request.Description(&Integration{})
			body := publicDescription(agentText(description), live)
			quote := body
			if name != "a summary" {
				var found bool
				if quote, found = strings.CutSuffix(body, "\n\n"+output); !found || !strings.HasSuffix(description, "\n\n"+output) {
					t.Errorf("%s: %q becomes %q on the Issue, want it to end with the whole output", name, description, body)
				}
			}
			if strings.Contains(html.UnescapeString(quote), "@alice") {
				t.Errorf("%s: %q becomes %q on the Issue, want nobody mentioned in the quote", name, words, quote)
			}
			if !(&Integration{}).IsDescription(agentText(description), body) {
				t.Errorf("%s: the Issue shows %q, want it recognized as %q", name, body, description)
			}
		}
	}
}

// No HTML of a quote opens, whatever it would be, so none that is left open can
// swallow what follows the quote. A < that begins none stays as it is.
func TestNoHTMLOpensInAQuoteOfADescription(t *testing.T) {
	broken := func(text string) string { return strings.ReplaceAll(text, "<|", "<"+zeroWidthSpace) }
	for words, want := range map[string]string{
		`An open <div class="open`:    `An open <|div class="open`,
		"An open <DETAILS>":           "An open <|DETAILS>",
		"A closing </details":         "A closing <|/details",
		"A comment <!-- of":           "A comment <|!-- of",
		"A declaration <!DOCTYPE":     "A declaration <|!DOCTYPE",
		"Raw text <![CDATA[ of":       "Raw text <|![CDATA[ of",
		"An instruction <?php of":     "An instruction <|?php of",
		"Two <<a of":                  "Two <<|a of",
		"a < b, a <= b, <3, and c <<": "a < b, a <= b, <3, and c <<",
	} {
		request := integration.ActionRequest{IncludeAgentOutput: true, Context: integration.ActionContext{RedactedAgentOutput: words}}
		if got, want := request.Description(&Integration{}), "The agent reported:\n\n> "+broken(want); got != want {
			t.Errorf("description of %q = %q, want %q", words, got, want)
		}
	}
}

// An output of which nothing shows gives way to the summary, as in a comment
// (M6-Q20).
func TestADescriptionOfAnOutputThatShowsNothingIsTheSummary(t *testing.T) {
	request := integration.ActionRequest{IncludeAgentOutput: true, Context: integration.ActionContext{RedactedAgentOutput: "Planned it.", RedactedOutput: "<!-- nothing -->"}}
	if got, want := request.Description(&Integration{}), "The agent reported:\n\n> Planned it."; got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
}

// A Stage output that becomes a description leaves the room that what Omnigrex
// adds to the body may take, so an output that fills the body alone is refused.
func TestAnOutputAsADescriptionLeavesRoomForWhatOmnigrexAdds(t *testing.T) {
	for _, kind := range []string{definition.ActionWorkItemCreate, definition.ActionWorkItemDescriptionUpdate} {
		for length, fits := range map[int]bool{githubapi.MaxPostedBodyLength - maxAdded - 1000: true, githubapi.MaxPostedBodyLength - maxAdded: false} {
			request := outputComment(t, strings.Repeat("x", length), 0)
			request.Kind, request.Value = kind, ""
			var tooLarge definition.OutputTooLargeError
			if err := (&Integration{}).FitOutput([]integration.ActionRequest{request}); (err == nil) != fits || !fits && (!errors.As(err, &tooLarge) || tooLarge.Action != kind) {
				t.Errorf("FitOutput() of %s with an output of %d bytes = %v, want it to fit: %t", kind, length, err, fits)
			}
		}
	}
}
