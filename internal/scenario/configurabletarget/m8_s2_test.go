package configurabletarget_test

// M8 slice S2 "Stored conversation" (M8 plan sections 2.2, 2.3, and 4.1;
// design record UI-Q5, Q6, Q7, Q8, Q16, Q44, Q46; decisions 0094 and 0107).
// The scenarios run on every target (memory, and postgres in the integration
// tier). They are written from the plan and the record before the
// implementation, and assert prompts and tool results semantically: what
// they hold, never their exact wording or shape.
//
// Expected behaviour of the targets:
//
//   - Omnigrex stores one append-only conversation per Work Item. Intake of
//     an Issue ingests the comments that already exist (UI-Q16), and each
//     later comment on the Issue or on the Change Proposal's Pull Request
//     becomes an entry too, once. An entry keeps the ID and the link of its
//     comment (UI-Q44). A command among the comments that intake ingests
//     does nothing.
//   - An edited or deleted comment updates its entry in its place, which is
//     marked edited or deleted, and agents see the current text (UI-Q6). No
//     entry is ever removed (UI-Q46).
//   - An edit of the Issue's title or description is a revision by whoever
//     edited it, and the next Turn is told that the description changed
//     since the last one (UI-Q5).
//   - A Stage output or plan revision is an entry that references its Stage
//     activation, so its text exists once (UI-Q7).
//   - Prompts take the work_item input and the resume context from the
//     conversation, never from GitHub, with every entry attributed with its
//     author and kind (UI-Q8, decision 0094). get_work_item,
//     list_conversation, and post_message replace the three Issue tools.
//
// Posting entries to the Linked Issue (UI-Q33) belongs to S3, so no
// scenario checks whether a posted message reaches GitHub.
//
// What Omnigrex stores is read through configurabletarget.Conversation,
// configurabletarget.NativeWorkItems, and the Stage activations of the
// repositories.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The neutral tools of UI-Q8.
const (
	getWorkItem      = "get_work_item"
	listConversation = "list_conversation"
	postMessage      = "post_message"
)

// conversationTarget returns the factory of a target, recording its webhook
// intake in observed, and its repositories once it is built.
type conversationTarget func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories)

// conversationTargets are the targets of the M8 S2 scenarios: memory, and
// postgres in the integration tier (m8_s2_integration_test.go).
var conversationTargets = map[string]conversationTarget{
	"memory": func(_ *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
		repositories := repositorymemory.New()
		return configurabletarget.MemoryObserved(repositories, observed), func() repository.Repositories { return repositories }
	},
}

// conversationScenario runs play as the scenario name on every target, each
// on a new Run of files.
func conversationScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *conversationRun)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		names := slices.Sorted(maps.Keys(conversationTargets))
		if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
			t.Fatalf("M8 S2 targets = %q, want every target", names)
		}
		for _, target := range names {
			t.Run(target, func(t *testing.T) { play(t, newConversationRun(t, conversationTargets[target], files)) })
		}
	})
}

// conversationRun is a nativeRun whose stored conversation can be read.
type conversationRun struct {
	*nativeRun
	repositories func() repository.Repositories
}

func newConversationRun(t *testing.T, target conversationTarget, files map[string]string) *conversationRun {
	t.Helper()
	run := &conversationRun{}
	run.nativeRun = newNativeRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, nativeReader) {
		factory, repositories := target(t, observed)
		run.repositories = repositories
		return factory, func(ctx context.Context) ([]configurabletarget.NativeWorkItem, error) {
			return configurabletarget.NativeWorkItems(ctx, repositories())
		}
	}, files)
	return run
}

// must stops the test for a scenario step that failed.
func (run *conversationRun) must(err error) {
	run.t.Helper()
	if err != nil {
		run.t.Fatal(err)
	}
}

// issueCommentList matches the path of the comments of an Issue or Pull
// Request.
var issueCommentList = regexp.MustCompile(`/issues/\d+/comments$`)

// again starts the next Turn through the label of a Stage and runs to
// quiescence. It returns the comment lists that Omnigrex read from GitHub
// meanwhile, and stops the test unless exactly one Turn started.
func (run *conversationRun) again(number int, label string) []string {
	run.t.Helper()
	turns, requests := len(run.AgentTurns()), len(run.GitHub().Requests())
	run.AddLabel(run.bob, number, label)
	run.Step()
	if started := len(run.AgentTurns()) - turns; started != 1 {
		run.t.Fatalf("the label %s on #%d started %d Turns, want one", label, number, started)
	}
	var lists []string
	for _, request := range run.GitHub().Requests()[requests:] {
		if request.Method == http.MethodGet && issueCommentList.MatchString(request.Path) {
			lists = append(lists, request.Path)
		}
	}
	return lists
}

// wantFromConversation checks that a Turn read no comments from GitHub:
// lists are the comment lists that again returned.
func wantFromConversation(t *testing.T, lists []string) {
	t.Helper()
	if len(lists) != 0 {
		t.Errorf("the Turn read the comments %q from GitHub, want its prompt built from the stored conversation (UI-Q8)", lists)
	}
}

// commentsOn are the comments on the Issue or Pull Request number, as GitHub
// reports them.
func (run *conversationRun) commentsOn(number int) []githubapi.IssueComment {
	run.t.Helper()
	client, token := developerClient(run.t, run.Run)
	comments, err := client.ListIssueComments(run.t.Context(), token, scenario.Owner, scenario.Repository, number)
	run.must(err)
	return comments
}

// commented comments on the Issue or Pull Request number as user and
// returns the comment.
func (run *conversationRun) commented(user fakegithub.User, number int, body string) githubapi.IssueComment {
	run.t.Helper()
	run.Comment(user, number, body)
	comments := run.commentsOn(number)
	return comments[len(comments)-1]
}

// conversation is the stored conversation of W-1. It checks that the
// positions of its entries ascend.
func (run *conversationRun) conversation() []configurabletarget.ConversationEntry {
	run.t.Helper()
	entries, err := configurabletarget.Conversation(run.t.Context(), run.repositories(), "W-1")
	if err != nil {
		run.t.Fatalf("read the stored conversation: %v", err)
	}
	for index := range entries[min(1, len(entries)):] {
		if entries[index].Position >= entries[index+1].Position {
			run.t.Errorf("entry %+v precedes %+v, want ascending positions", entries[index], entries[index+1])
		}
	}
	return entries
}

// The marks of a wantedComment.
const (
	unchanged = iota
	edited
	deleted
)

// wantedComment is a GitHub comment that the conversation holds: the
// comment as GitHub last reported it, its author's kind, and its mark.
type wantedComment struct {
	githubapi.IssueComment
	author configurabletarget.PersonKind
	mark   int
}

// wantCommentEntries checks that the entries that came from GitHub are
// exactly want, in that order, each once: a message of its comment's author,
// with the ID and the link of the comment, its current text, and its mark.
// The text of a deleted entry is not checked, because the record does not
// say whether the store keeps it.
func (run *conversationRun) wantCommentEntries(want ...wantedComment) {
	run.t.Helper()
	var stored []configurabletarget.ConversationEntry
	for _, entry := range run.conversation() {
		if entry.CommentID != 0 {
			stored = append(stored, entry)
		}
	}
	if len(stored) != len(want) {
		run.t.Errorf("the stored conversation holds %d entries of GitHub comments, want one for each of the %d comments (UI-Q16): %+v", len(stored), len(want), stored)
		return
	}
	for index, comment := range want {
		entry := stored[index]
		if entry.CommentID != comment.ID || entry.URL != comment.HTMLURL {
			run.t.Errorf("entry %d is of comment %d at %q, want %d at %q (UI-Q44)", index, entry.CommentID, entry.URL, comment.ID, comment.HTMLURL)
		}
		if author := (configurabletarget.Person{Kind: comment.author, Name: comment.User.Login, ExternalID: fmt.Sprint(comment.User.ID)}); entry.Author != author {
			run.t.Errorf("author of entry %d = %+v, want %+v", index, entry.Author, author)
		}
		if comment.author == configurabletarget.PersonGitHubUser && entry.Kind != configurabletarget.EntryHumanMessage {
			run.t.Errorf("kind of entry %d = %q, want %q (UI-Q7)", index, entry.Kind, configurabletarget.EntryHumanMessage)
		}
		if comment.mark != deleted && entry.Text != comment.Body {
			run.t.Errorf("text of entry %d = %q, want the comment's current %q (UI-Q6)", index, entry.Text, comment.Body)
		}
		if entry.Edited != (comment.mark == edited) && comment.mark != deleted || entry.Deleted != (comment.mark == deleted) {
			run.t.Errorf("entry %d is marked edited: %t, deleted: %t, want edited: %t, deleted: %t (UI-Q6)",
				index, entry.Edited, entry.Deleted, comment.mark == edited, comment.mark == deleted)
		}
	}
}

// succeeded returns the text of the call of tool numbered at, or "" after
// reporting that profile made no such call that succeeded.
func (run *conversationRun) succeeded(profile, tool string, at int) string {
	run.t.Helper()
	calls := toolResults(run.Run, profile, tool)
	if len(calls) <= at {
		run.t.Errorf("%s called %s %d times, want at least %d", profile, tool, len(calls), at+1)
		return ""
	}
	if calls[at].Status != scriptedagent.Succeeded {
		run.t.Errorf("%s = %s %q, want a result (UI-Q8)", tool, calls[at].Status, calls[at].Text)
		return ""
	}
	return calls[at].Text
}

// wantToolShows checks that the result of tool, unless it is "", holds every
// one of texts, in that order, and none of absent.
func wantToolShows(t *testing.T, tool, result string, texts, absent []string) {
	t.Helper()
	if result == "" {
		return
	}
	wantInOrder(t, "the result of "+tool, result, texts...)
	for _, text := range absent {
		if strings.Contains(result, text) {
			t.Errorf("%s shows %q, want only what is current: %s", tool, text, result)
		}
	}
}

// withInput is a Workflow file whose Stages take input.
func withInput(input string) map[string]string {
	return workflowFile(strings.ReplaceAll(conversationWorkflow, "{input}", input))
}

// takesInput reports whether a Workflow Definition may name the input source
// input, and why not.
func takesInput(input string) error {
	_, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(withInput(input)[".omnigrex/workflows/x.yaml"]))
	return err
}

// conversationFiles is conversationWorkflow with the input work_item. While
// the Definition language does not know that source, its Stages take the
// former issue, so that a scenario fails for its own behaviour instead of a
// Workflow that never starts; TestIntakeIngestsExistingComments alone
// requires the new name.
func conversationFiles() map[string]string {
	if takesInput("work_item") != nil {
		return withInput("issue")
	}
	return withInput("work_item")
}

// The labels and the outcome of the conversation Workflows.
const (
	againLabel = "work:again"
	outcomeRun = "looked"
)

// conversationWorkflow looks at the Work Item when it is bound, and again
// for every againLabel, in the same Agent Session. The Attempt is idle in
// between. The command polish would start a Stage of its own.
const conversationWorkflow = `version: 1
stages:
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [{input}]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      looked:
        kind: done
  look_again:
    profile: developer
    instructions: Look at the Work Item once more.
    inputs: [{input}]
    max_activations_per_attempt: 5
    triggers:
      - github_label: work:again
    outcomes:
      looked:
        kind: done
  polish:
    profile: developer
    instructions: Polish the Work Item.
    inputs: [{input}]
    triggers:
      - omnigrex_action: polish
        description: Polish the Work Item.
    outcomes:
      looked:
        kind: done
`

// look scripts one Developer Turn that makes the calls and finishes.
func (run *conversationRun) look(calls ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Developer, append(calls, scriptedagent.Finish(outcomeRun, "Looked at the Work Item."))...)
}

// intake-ingests-existing-comments (UI-Q16, Q7, Q8, Q44; decision 0094):
// an Issue has comments by two humans and another App's bot when it is
// bound, and gets one more before Omnigrex learns of the binding, so intake
// finds it and its own webhook reports it again. Each is one entry, in the
// order they were written, with its author, its time, and the link to the
// original. The first Turn's work_item input holds them all, attributed
// with author and kind, and so does list_conversation; get_work_item shows
// the Work Item. A message that the agent posts, and repeats after it lost
// the answer, becomes one entry by an agent that list_conversation shows
// from then on. The Issue tools and the input source issue are gone.
func TestIntakeIngestsExistingComments(t *testing.T) {
	t.Parallel()
	const (
		title       = "Add a greeting"
		description = "Greet new contributors in one line."
		byAlice     = "Please greet them in Polish."
		byBob       = "One line is enough.\nKeep it short."
		byBot       = "ci-helper: the build passed on main."
		meanwhile   = "The file belongs in the root directory."
		message     = "I will write greeting.txt in the root directory."
	)
	conversationScenario(t, "intake-ingests-existing-comments", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 2, title, description)
		run.Comment(run.alice, number, byAlice)
		run.Comment(run.bob, number, byBob)
		run.BotComment(scenario.ThirdPartyApp, number, byBot)
		run.Step()
		run.AdvanceClock(3 * time.Hour)

		run.look(
			scriptedagent.Read(getWorkItem, nil), scriptedagent.Read(listConversation, nil),
			scriptedagent.Invoke(postMessage, map[string]any{"body": message}), scriptedagent.Retry(),
			scriptedagent.Read(listConversation, nil),
			scriptedagent.Read("get_issue", nil), scriptedagent.Read("list_issue_comments", nil),
		)
		run.must(run.GitHub().AddLabel(run.bob, number, bindingLabelX))
		run.Comment(run.alice, number, meanwhile)
		run.Step()
		settle(run.Run)

		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer")
		wantAttributedAs(t, "alice's comment", prompt, byAlice, baseline.Maintainer, kindHuman)
		wantAttributedAs(t, "bob's comment", prompt, byBob, "bob", kindHuman)
		wantAttributedAs(t, "the bot's comment", prompt, byBot, thirdPartyBot, kindBot)
		wantAttributedAs(t, "alice's comment after the label", prompt, meanwhile, baseline.Maintainer, kindHuman)
		wantInOrder(t, "the comments", prompt, reported(byAlice), reported(byBob), reported(byBot), reported(meanwhile))

		comments := run.commentsOn(number)
		var human, bot = configurabletarget.PersonGitHubUser, configurabletarget.PersonBot
		run.wantCommentEntries(wantedComment{comments[0], human, unchanged}, wantedComment{comments[1], human, unchanged},
			wantedComment{comments[2], bot, unchanged}, wantedComment{comments[3], human, unchanged})
		var posted []configurabletarget.ConversationEntry
		for _, entry := range run.conversation() {
			if entry.Text == message {
				posted = append(posted, entry)
			}
			// A minute of slack covers a database clock that differs from
			// this host's; the binding came three hours later.
			index := slices.IndexFunc(comments, func(comment githubapi.IssueComment) bool { return comment.ID == entry.CommentID })
			if index >= 0 && entry.At.Sub(comments[index].CreatedAt).Abs() > time.Minute {
				t.Errorf("time of the entry %q = %s, want when it was written on GitHub, %s", entry.Text, entry.At, comments[index].CreatedAt)
			}
		}
		if len(posted) != 1 || posted[0].Kind != configurabletarget.EntryAgentMessage || posted[0].Author.Kind != configurabletarget.PersonAgent {
			t.Errorf("entries of the posted message = %+v, want one agent message by an agent (UI-Q7, Q8)", posted)
		}

		shown := run.succeeded(baseline.Developer, getWorkItem, 0)
		for _, text := range []string{"W-1", title, description} {
			wantToolShows(t, getWorkItem, shown, []string{text}, nil)
		}
		existing := []string{byAlice, "One line is enough.", byBot, meanwhile}
		first := run.succeeded(baseline.Developer, listConversation, 0)
		wantToolShows(t, listConversation, first, existing, []string{message})
		for _, author := range []string{baseline.Maintainer, "bob", thirdPartyBot} {
			wantToolShows(t, listConversation, first, []string{author}, nil)
		}
		run.succeeded(baseline.Developer, postMessage, 0)
		run.succeeded(baseline.Developer, postMessage, 1)
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 1), append(existing, message), nil)
		for _, former := range []string{"get_issue", "list_issue_comments"} {
			if calls := toolResults(run.Run, baseline.Developer, former); len(calls) != 1 || calls[0].Status == scriptedagent.Succeeded {
				t.Errorf("calls of %s = %+v, want it refused: agents never read an Issue directly (UI-Q8)", former, calls)
			}
		}
		if err := takesInput("work_item"); err != nil {
			t.Errorf("a Stage cannot take the input work_item (UI-Q8): %v", err)
		}
		if takesInput("issue") == nil {
			t.Error("a Stage can still take the input issue, want work_item in its place (UI-Q8)")
		}
	})
}

// edited-comment-reaches-next-turn (UI-Q6, Q8): alice corrects her comment
// between two Turns. The next Turn sees the current text in the comment's
// former place, in its prompt and through list_conversation, and the former
// text nowhere. The entry is marked edited, and no entry is added.
func TestEditedCommentReachesNextTurn(t *testing.T) {
	t.Parallel()
	const (
		former  = "Greet them in German."
		current = "Greet them in Polish, not in the other language."
		later   = "One line is enough."
	)
	conversationScenario(t, "edited-comment-reaches-next-turn", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		corrected := run.commented(run.alice, number, former)
		run.commented(run.bob, number, later)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		run.must(run.GitHub().EditComment(run.alice, corrected.ID, current))
		run.Step()
		run.look(scriptedagent.Read(listConversation, nil))
		lists := run.again(number, againLabel)
		settle(run.Run)

		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 1, "Developer")
		wantAttributedAs(t, "alice's edited comment", prompt, current, baseline.Maintainer, kindHuman)
		wantInOrder(t, "the comments", prompt, reported(current), reported(later))
		wantAbsent(t, "the text before the edit", prompt, former)
		wantFromConversation(t, lists)
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 0), []string{current, later}, []string{former})
		comments := run.commentsOn(number)
		run.wantCommentEntries(wantedComment{comments[0], configurabletarget.PersonGitHubUser, edited},
			wantedComment{comments[1], configurabletarget.PersonGitHubUser, unchanged})
	})
}

// deleted-comment-leaves-the-prompt (UI-Q6, Q8, Q46): bob deletes his
// comment between two Turns. The next Turn does not see it, neither in its
// prompt nor through list_conversation, and still sees the comments around
// it. Its entry stays in the conversation, marked deleted.
func TestDeletedCommentLeavesThePrompt(t *testing.T) {
	t.Parallel()
	const (
		before    = "Greet them in Polish."
		withdrawn = "Add a joke about the weather."
		after     = "One line is enough."
	)
	conversationScenario(t, "deleted-comment-leaves-the-prompt", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		first := run.commented(run.alice, number, before)
		removed := run.commented(run.bob, number, withdrawn)
		last := run.commented(run.alice, number, after)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		wantReported(t, "the first Turn", onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer"), withdrawn)

		run.must(run.GitHub().DeleteComment(run.bob, removed.ID))
		run.Step()
		run.look(scriptedagent.Read(listConversation, nil))
		lists := run.again(number, againLabel)
		settle(run.Run)

		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 1, "Developer")
		wantAbsent(t, "the deleted comment", prompt, withdrawn)
		wantInOrder(t, "the comments around it", prompt, reported(before), reported(after))
		wantFromConversation(t, lists)
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 0), []string{before, after}, []string{withdrawn})
		human := configurabletarget.PersonGitHubUser
		run.wantCommentEntries(wantedComment{first, human, unchanged}, wantedComment{removed, human, deleted}, wantedComment{last, human, unchanged})
	})
}

// changeNotice matches a line that says that the description changed.
var changeNotice = regexp.MustCompile(`(?i)\bdescription\b.*\b(?:changed|edited|updated)\b|\b(?:changed|edited|updated)\b.*\bdescription\b`)

// turn-learns-description-changed (UI-Q5): bob edits the description of
// alice's Issue twice, and its title, between two Turns. The next Turn sees
// the current title and description, in its prompt and through
// get_work_item, and is told that the description changed since the last
// Turn. The first Turn, and a third one after no further edit, are not told
// so. Every edit is a revision by bob after alice's first one.
func TestTurnLearnsDescriptionChanged(t *testing.T) {
	t.Parallel()
	const (
		title      = "Add a greeting"
		renamed    = "Add a Polish greeting"
		original   = "Greet new contributors."
		inBetween  = "Greet new contributors in German."
		lastWrites = "Greet new contributors in Polish, in one line."
	)
	conversationScenario(t, "turn-learns-description-changed", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 1, title, original)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		run.EditIssueBody(run.bob, number, inBetween)
		run.must(run.GitHub().EditIssueTitle(run.bob, number, renamed))
		run.EditIssueBody(run.bob, number, lastWrites)
		run.Step()
		run.look(scriptedagent.Read(getWorkItem, nil))
		run.again(number, againLabel)
		settle(run.Run)
		run.look()
		run.again(number, againLabel)
		settle(run.Run)

		prompts := profilePrompts(run.Run, baseline.Developer)
		if len(prompts) != 3 {
			t.Fatalf("Developer Turns = %d, want 3", len(prompts))
		}
		wantReported(t, "the Turn after the edits", prompts[1], renamed, lastWrites)
		wantAbsent(t, "the Turn after the edits", prompts[1], reported(original), reported(inBetween))
		// A line that the other Turns have too tells the agent nothing about
		// a change since its last Turn.
		others := strings.Split(prompts[0]+"\n"+prompts[2], "\n")
		if !slices.ContainsFunc(strings.Split(prompts[1], "\n"), func(line string) bool {
			return changeNotice.MatchString(line) && !slices.Contains(others, line)
		}) {
			t.Errorf("no line of the Turn after the edits alone says that the description changed since the last Turn (UI-Q5):\n%s", prompts[1])
		}
		shown := run.succeeded(baseline.Developer, getWorkItem, 0)
		wantToolShows(t, getWorkItem, shown, []string{renamed}, []string{original, inBetween})
		wantToolShows(t, getWorkItem, shown, []string{lastWrites}, nil)

		items := run.storedWorkItems()
		if len(items) != 1 {
			t.Fatalf("stored Work Items = %+v, want one", items)
		}
		wantRevisions(t, "title", items[0].Titles, "alice: "+title, "bob: "+renamed)
		wantRevisions(t, "description", items[0].Descriptions, "alice: "+original, "bob: "+inBetween, "bob: "+lastWrites)
	})
}

// wantRevisions checks that the revisions of what are want, each as
// "<author>: <text>", the oldest first. A revision that repeats the text
// before it is one of the other text, which Omnigrex may store with it
// (configurabletarget.NativeWorkItem).
func wantRevisions(t *testing.T, what string, revisions []configurabletarget.Revision, want ...string) {
	t.Helper()
	var got []string
	for index, revision := range revisions {
		if index == 0 || revision.Text != revisions[index-1].Text {
			got = append(got, revision.Author.Name+": "+revision.Text)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("revisions of the %s = %q, want %q (UI-Q5)", what, got, want)
	}
}

// resumableWorkflow is a Developer Stage without inputs that may stop for a
// human, so only the resume context shows a resumed Turn what people wrote.
const resumableWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
    inputs: []
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
`

// pull-request-comment-reaches-resumed-turn (UI-Q7, Q8; M8 plan section 2.2;
// decision 0094): after a Human Handoff bob comments on the Change
// Proposal's Pull Request and corrects the comment, alice withdraws hers,
// and she answers on the Issue. The comments on both are entries of the one
// conversation. The resumed Turn's resume context comes from it: bob's
// current text and alice's answer, in the order they were written, each
// attributed with author and kind, and nothing of what was withdrawn.
func TestPullRequestCommentReachesResumedTurn(t *testing.T) {
	t.Parallel()
	const (
		former    = "Rename the file to hello.txt."
		current   = "Rename the file to welcome.txt."
		withdrawn = "Drop the file."
		byBot     = "ci-helper: the build passed on the Pull Request."
		onIssue   = "The wording is fine as it is."
	)
	conversationScenario(t, "pull-request-comment-reaches-resumed-turn", workflowFile(resumableWorkflow), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
			scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		pulls := run.GitHub().Projection().PullRequests
		if len(pulls) != 1 {
			t.Fatalf("Pull Requests = %+v, want the one Change Proposal", pulls)
		}
		pull := pulls[0].Number

		run.AdvanceClock(time.Minute)
		renaming := run.commented(run.bob, pull, former)
		dropping := run.commented(run.alice, pull, withdrawn)
		run.BotComment(scenario.ThirdPartyApp, pull, byBot)
		run.AdvanceClock(time.Minute)
		answer := run.commented(run.alice, number, onIssue)
		run.Step()
		run.must(run.GitHub().EditComment(run.bob, renaming.ID, current))
		run.must(run.GitHub().DeleteComment(run.alice, dropping.ID))
		run.Step()
		onPull := run.commentsOn(pull)
		run.Script(baseline.Developer, scriptedagent.Read(listConversation, nil),
			scriptedagent.PublishChanges("Rename the file"), scriptedagent.Finish(baseline.OutcomePublished, "Renamed the file."))
		lists := run.again(number, legacyStartLabel)
		settle(run.Run)

		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 1, "Developer")
		wantAttributedAs(t, "bob's comment on the Pull Request", prompt, current, "bob", kindHuman)
		wantAttributedAs(t, "alice's comment on the Issue", prompt, onIssue, baseline.Maintainer, kindHuman)
		wantInOrder(t, "the comments", prompt, reported(current), reported(onIssue))
		wantAbsent(t, "what is no longer said", prompt, former, withdrawn)
		wantFromConversation(t, lists)
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 0),
			[]string{current, byBot, onIssue}, []string{former, withdrawn})
		human := configurabletarget.PersonGitHubUser
		run.wantCommentEntries(wantedComment{onPull[0], human, edited}, wantedComment{dropping, human, deleted},
			wantedComment{onPull[1], configurabletarget.PersonBot, unchanged}, wantedComment{answer, human, unchanged})
	})
}

// replanningWorkflow plans when the Work Item is bound, and again for every
// againLabel.
const replanningWorkflow = `version: 1
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: []
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_label: work:again
    outcomes:
      planned:
        kind: plan_published
`

// plan-entry-references-its-output (UI-Q7; M8 plan section 2.2): the Planner
// writes a plan, and then a second one. Each is one entry, in that order,
// that holds no text of its own and references the Stage activation whose
// output is the plan. No entry copies a plan or its summary, so each text
// exists once. The second Turn finds the first plan through
// list_conversation, as P1 or as its text.
func TestPlanEntryReferencesItsOutput(t *testing.T) {
	t.Parallel()
	plans := []string{"# Plan one\n\nWrite the greeting.\n", "# Plan two\n\nWrite the greeting in Polish.\n"}
	summaries := []string{"Planned the greeting.", "Planned it in Polish."}
	files := workflowFile(replanningWorkflow)
	files[".omnigrex/team/planner.md"] = plannerProfile
	conversationScenario(t, "plan-entry-references-its-output", files, func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(planner, scriptedagent.FinishWithOutput("planned", summaries[0], plans[0]))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.Script(planner, scriptedagent.Read(listConversation, nil), scriptedagent.FinishWithOutput("planned", summaries[1], plans[1]))
		run.again(number, againLabel)
		settle(run.Run)

		id, err := run.repositories().WorkItems.Numbered(t.Context(), 1)
		run.must(err)
		item, err := run.repositories().WorkItems.Get(t.Context(), id)
		run.must(err)
		activations := map[string]repository.Activation{}
		for _, attempt := range item.Attempts {
			for _, activation := range attempt.Activations {
				activations[activation.ID] = activation
			}
		}

		var outputs []configurabletarget.ConversationEntry
		for _, entry := range run.conversation() {
			for _, text := range slices.Concat(plans, summaries) {
				if strings.Contains(entry.Text, strings.TrimSpace(text)) {
					t.Errorf("the entry %+v copies %q, want it to reference the Stage activation (UI-Q7)", entry, text)
				}
			}
			if entry.Kind == configurabletarget.EntryStageOutput {
				outputs = append(outputs, entry)
			}
		}
		if len(outputs) != len(plans) {
			t.Errorf("Stage output entries = %+v, want one for each of the %d plan revisions (UI-Q7)", outputs, len(plans))
		} else {
			for index, entry := range outputs {
				activation, found := activations[entry.Activation]
				if !found || activation.OutcomeOutput != plans[index] || activation.PlanRevision != index+1 {
					t.Errorf("the entry of P%d references the activation %q with the output %q as revision %d, want the one whose output is %q",
						index+1, entry.Activation, activation.OutcomeOutput, activation.PlanRevision, plans[index])
				}
			}
		}
		if shown := run.succeeded(planner, listConversation, 0); shown != "" && !strings.Contains(shown, "Write the greeting.") && !regexp.MustCompile(`\bP1\b`).MatchString(shown) {
			t.Errorf("list_conversation shows neither P1 nor its text: %s", shown)
		}
	})
}

// backfilled-command-does-nothing (UI-Q16; M8 plan section 2.3): the
// comments of an Issue hold commands from before it was bound: the
// Workflow's polish, a steering message, and an answer. Intake ingests each
// as a message, and none acts: no Stage starts, no human input waits for an
// agent, and Omnigrex answers none on the Issue. The same polish command
// written after the binding does start its Stage.
func TestBackfilledCommandDoesNothing(t *testing.T) {
	t.Parallel()
	commands := []string{"/omnigrex polish\nMake it shine.", "/omnigrex steer\nUse Polish.", "/omnigrex answer R1\nIn Polish."}
	conversationScenario(t, "backfilled-command-does-nothing", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		for _, command := range commands {
			run.Comment(run.alice, number, command)
		}
		run.Step()
		before := omnigrexCommentsOn(t, run.Run, number)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"look"}) {
			t.Errorf("admitted Stages = %q, want only look: a backfilled command does nothing (UI-Q16)", stages)
		}
		if answers := omnigrexCommentsOn(t, run.Run, number); !slices.Equal(answers, before) {
			t.Errorf("Omnigrex commented %q since the binding, want no answer to a backfilled command", answers[len(before):])
		}
		prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer")
		if delivered := regexp.MustCompile(`(?m)^- Human input .*$`).FindString(prompt); delivered != "" {
			t.Errorf("the prompt delivers %q, want no input from a backfilled command", delivered)
		}
		var want []wantedComment
		for index, comment := range run.commentsOn(number) {
			if index < len(commands) {
				wantAttributedAs(t, "a backfilled command", prompt, comment.Body, baseline.Maintainer, kindHuman)
				want = append(want, wantedComment{comment, configurabletarget.PersonGitHubUser, unchanged})
			}
		}
		run.wantCommentEntries(want...)

		run.look()
		run.Comment(run.alice, number, commands[0])
		run.Step()
		settle(run.Run)
		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"look", "polish"}) {
			t.Errorf("admitted Stages = %q, want polish started by the command written after the binding", stages)
		}
	})
}
