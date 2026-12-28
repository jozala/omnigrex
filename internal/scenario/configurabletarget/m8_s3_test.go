package configurabletarget_test

// M8 slice S3 "Mirroring" (M8 plan sections 2.3 and 4.1; design record UI-Q5,
// Q15, Q16, Q17, Q33, Q41, Q42, Q43; decision 0106). The scenarios run on
// every target (memory, and postgres in the integration tier, through the
// targets of the M8 S2 scenarios). They are written from the plan and the
// record before the implementation.
//
// Expected behaviour of the targets:
//
//   - What people do in Omnigrex, what agents say, question rounds, and Human
//     Handoff notices appear on the Linked Issue once each, in conversation
//     order, posted by the Developer App. Outcome summaries, Stage outputs,
//     and plans appear there only through a github_comment action (UI-Q33).
//     What came from the Issue is not posted again, and what Omnigrex posted
//     is never ingested.
//   - A person's entry reads "**<display name>** in Omnigrex:" with the text
//     and, when the UI has an address, a link to the Work Item (UI-Q17, Q43).
//     Nothing on GitHub shows the person's login or email address.
//   - The title and description of the Work Item and of the Issue follow each
//     other, and the last write wins (UI-Q5). What Omnigrex adds to a body
//     follows the description and is no part of it.
//   - Closing or reopening either side does the same to the other.
//   - Mirroring runs beside the Workflow. It is retried, and a lasting failure
//     shows on the Work Item and stops nothing (UI-Q41).
//   - A Work Item without a Linked Issue gets a new or an existing one
//     (UI-Q15, Q16).
//
// People act in Omnigrex through configurabletarget.Operations.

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

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// uiAddress is the address of the Omnigrex UI where a scenario sets one.
const uiAddress = "https://omnigrex.internal.test/ui"

// The people who use Omnigrex itself. Their external IDs must not reach
// GitHub (UI-Q43).
var (
	ann  = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Ann Nowak", ExternalID: "a.nowak@corp.example"}
	carl = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Carl Berg", ExternalID: "cberg77"}
)

// mirrorRun is a conversationRun whose people also act in Omnigrex.
type mirrorRun struct {
	*conversationRun
	core     configurabletarget.Operations
	observed *configurabletarget.Intake
}

// mirrorScenario runs play as the scenario name on every target, each on a new
// Run of files whose deployment has the address of the UI, "" for none.
func mirrorScenario(t *testing.T, name string, files map[string]string, address string, play func(t *testing.T, run *mirrorRun)) {
	t.Helper()
	deployedScenario(t, name, files, scenario.Deployment{UIAddress: address}, play)
}

// deployedScenario is mirrorScenario with the whole configuration of the
// deployment.
func deployedScenario(t *testing.T, name string, files map[string]string, deployment scenario.Deployment, play func(t *testing.T, run *mirrorRun)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		names := slices.Sorted(maps.Keys(conversationTargets))
		if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
			t.Fatalf("M8 S3 targets = %q, want every target", names)
		}
		for _, target := range names {
			t.Run(target, func(t *testing.T) {
				play(t, newDeployedRun(t, conversationTargets[target], files, deployment))
			})
		}
	})
}

// newMirrorRun is newConversationRun with the address of the UI.
func newMirrorRun(t *testing.T, target conversationTarget, files map[string]string, address string) *mirrorRun {
	t.Helper()
	return newDeployedRun(t, target, files, scenario.Deployment{UIAddress: address})
}

// newDeployedRun is newMirrorRun with the whole configuration of the deployment.
func newDeployedRun(t *testing.T, target conversationTarget, files map[string]string, deployment scenario.Deployment) *mirrorRun {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, repositories := target(t, intake)
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile, ".omnigrex/team/reviewer.md": reviewerProfile, ".omnigrex/team/planner.md": plannerProfile,
	}
	maps.Copy(all, files)
	run := scenario.New(t, scenario.Config{Target: factory, Files: all, Deployment: deployment})
	return &mirrorRun{core: intake.Operations(), observed: intake, conversationRun: &conversationRun{repositories: repositories, nativeRun: &nativeRun{
		Run: run, t: t, files: all,
		alice: run.User(baseline.Maintainer, fakegithub.Write), bob: run.User("bob", fakegithub.Write),
		stored: func(ctx context.Context) ([]configurabletarget.NativeWorkItem, error) {
			return configurabletarget.NativeWorkItems(ctx, repositories())
		},
	}}}
}

// clock is the time that the target stamps what happens now with.
func (run *mirrorRun) clock() time.Time {
	if run.ShiftsStoredTimes() {
		return time.Now()
	}
	return run.Now()
}

// issue is the Issue number as GitHub reports it.
func (run *mirrorRun) issue(number int) githubapi.Issue {
	run.t.Helper()
	client, token := developerClient(run.t, run.Run)
	issue, err := client.GetIssue(run.t.Context(), token, scenario.Owner, scenario.Repository, number)
	run.must(err)
	return issue
}

// item is the Work Item number of Omnigrex's, as it is stored.
func (run *mirrorRun) item(number int64) repository.WorkItem {
	run.t.Helper()
	id, err := run.repositories().WorkItems.Numbered(run.t.Context(), number)
	run.must(err)
	item, err := run.repositories().WorkItems.Get(run.t.Context(), id)
	run.must(err)
	return item
}

// attemptState is the state of the latest Attempt of W-1.
func (run *mirrorRun) attemptState() repository.AttemptState {
	run.t.Helper()
	attempts := run.item(1).Attempts
	if len(attempts) == 0 {
		run.t.Fatal("W-1 has no Attempt")
	}
	return attempts[len(attempts)-1].State
}

// htmlComment is a comment that GitHub does not show, such as a marker.
var htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// visible is what GitHub shows of body.
func visible(body string) string { return strings.TrimSpace(htmlComment.ReplaceAllString(body, "")) }

// mirrored are the visible texts of the comments that Omnigrex posted on the
// Issue number, in their order. It checks that the Developer App posted each,
// and that nothing on the Issue shows who Ann and Carl are beyond their names.
func (run *mirrorRun) mirrored(number int) []string {
	run.t.Helper()
	issue := run.issue(number)
	public := []string{issue.Title, issue.Body}
	var texts []string
	for _, comment := range run.commentsOn(number) {
		public = append(public, comment.Body)
		if !omnigrexApp.MatchString(comment.User.Login) {
			continue
		}
		if comment.User.Login != developerBot {
			run.t.Errorf("%s posted %q, want the Developer App to (UI-Q17)", comment.User.Login, comment.Body)
		}
		texts = append(texts, visible(comment.Body))
	}
	for _, text := range public {
		for _, person := range []configurabletarget.Person{ann, carl} {
			if strings.Contains(text, person.ExternalID) {
				run.t.Errorf("GitHub shows %q of %s, want only the display name (UI-Q43): %s", person.ExternalID, person.Name, text)
			}
		}
	}
	return texts
}

// wantComments checks that comments are exactly one per want, in that order:
// each check returns what is wrong with its comment, or "".
func wantComments(t *testing.T, comments []string, want ...func(comment string) string) {
	t.Helper()
	if len(comments) != len(want) {
		t.Errorf("Omnigrex posted %d comments on the Issue, want %d (UI-Q33):\n%q", len(comments), len(want), comments)
		return
	}
	for index, check := range want {
		if wrong := check(comments[index]); wrong != "" {
			t.Errorf("comment %d of Omnigrex's %s:\n%s", index+1, wrong, comments[index])
		}
	}
}

// holds checks a comment that shows every one of texts.
func holds(texts ...string) func(comment string) string {
	return func(comment string) string {
		for _, text := range texts {
			if !strings.Contains(comment, text) {
				return fmt.Sprintf("does not show %q", text)
			}
		}
		return ""
	}
}

// linksToWorkItem reports whether text links to the Work Item reference in the UI.
func linksToWorkItem(text, reference string) bool {
	return regexp.MustCompile(`(?i)` + regexp.QuoteMeta(uiAddress) + `/\S*\b` + reference + `\b`).MatchString(text)
}

// saidBy checks the whole text of a comment that mirrors what person said:
// "**<name>** in Omnigrex:", the text, and, only when the UI has the address,
// a link to W-1 (UI-Q17, Q43).
func saidBy(person configurabletarget.Person, text, address string) func(comment string) string {
	return func(comment string) string {
		rest, attributed := strings.CutPrefix(comment, "**"+person.Name+"** in Omnigrex:")
		if !attributed {
			return fmt.Sprintf("does not start with **%s** in Omnigrex: (UI-Q17)", person.Name)
		}
		rest, whole := strings.CutPrefix(strings.TrimSpace(rest), text)
		rest = strings.TrimSpace(rest)
		switch {
		case !whole:
			return fmt.Sprintf("does not go on with %q", text)
		case address == "" && rest != "":
			return fmt.Sprintf("ends with %q, want nothing after the text without an address of the UI (UI-Q43)", rest)
		case address != "" && !linksToWorkItem(rest, "W-1"):
			return fmt.Sprintf("ends with %q, want a link to W-1 under %s (UI-Q17)", rest, address)
		}
		return ""
	}
}

// didBy checks a comment that mirrors an action of person's, whose text the
// record does not word: it holds word.
func didBy(person configurabletarget.Person, word string) func(comment string) string {
	return func(comment string) string {
		action, attributed := strings.CutPrefix(comment, "**"+person.Name+"** in Omnigrex:")
		if !attributed || !strings.Contains(strings.ToLower(action), word) {
			return fmt.Sprintf("is not of **%s** in Omnigrex: with the word %q", person.Name, word)
		}
		return ""
	}
}

// wantEntry checks that the conversation of W-1 holds text once, as kind by
// author, and that it did not come from a comment.
func (run *mirrorRun) wantEntry(text string, kind configurabletarget.EntryKind, author configurabletarget.Person) {
	run.t.Helper()
	var found []configurabletarget.ConversationEntry
	for _, entry := range run.conversation() {
		if strings.Contains(entry.Text, text) {
			found = append(found, entry)
		}
	}
	if len(found) != 1 || found[0].Text != text || found[0].Kind != kind || found[0].Author != author || found[0].CommentID != 0 {
		run.t.Errorf("entries of %q = %+v, want one %s by %+v that is of no comment", text, found, kind, author)
	}
}

// actions are the human actions in the conversation of W-1, each as "<name>:
// <text>".
func (run *mirrorRun) actions() []string {
	run.t.Helper()
	var actions []string
	for _, entry := range run.conversation() {
		if entry.Kind == "human action" {
			actions = append(actions, entry.Author.Name+": "+entry.Text)
		}
	}
	return actions
}

// setStates are the states that the Developer App set the Issue number to.
func (run *mirrorRun) setStates(number int) []string {
	var states []string
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Actor == developerBot && mutation.Method == http.MethodPatch && mutation.Path == issuePathOf(number) && mutation.Details["state"] != "" {
			states = append(states, mutation.Details["state"])
		}
	}
	return states
}

func issuePathOf(number int) string { return fmt.Sprintf("%s/%d", issuesPath, number) }

var agentPerson = configurabletarget.Person{Kind: configurabletarget.PersonAgent, Name: baseline.Developer}

// entry-appears-on-linked-issue-once (UI-Q17, Q33, Q43; M8 plan section 2.3):
// the agent posts a message, which it sends again as if the response was lost,
// and asks a question. Ann and Carl write in Omnigrex, and bob on GitHub, and
// GitHub loses the response to Ann's comment. The Issue shows each entry of
// Omnigrex's once, in the order of the conversation, Ann's and Carl's under
// their names and with a link to the Work Item if the UI has an address. The
// conversation holds each once too: no comment that Omnigrex posted became an
// entry, and nothing of bob's was posted again.
func TestEntryAppearsOnLinkedIssueOnce(t *testing.T) {
	t.Parallel()
	const (
		before    = "Please keep it short."
		byAgent   = "I will write greeting.txt."
		byAnn     = "Use *Polish*.\n\n- one line\n- no emoji"
		meanwhile = "The file belongs in the root directory."
		byCarl    = "Mention the licence."
	)
	for name, address := range map[string]string{"with the address of the UI": uiAddress, "without an address": ""} {
		mirrorScenario(t, "entry-appears-on-linked-issue-once "+name, workflowFile(kindsWorkflow), address, func(t *testing.T, run *mirrorRun) {
			number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
			first := run.commented(run.bob, number, before)
			run.Script(baseline.Developer,
				scriptedagent.Invoke(postMessage, map[string]any{"body": byAgent}), scriptedagent.Retry(),
				scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language."))
			run.bind(run.GitHub(), number, bindingLabelX)
			settle(run.Run)

			lost := run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Body: ann.Name, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
			})
			run.must(run.core.PostMessage(t.Context(), ann, "W-1", byAnn))
			second := run.commented(run.bob, number, meanwhile)
			run.must(run.core.PostMessage(t.Context(), carl, "W-1", byCarl))
			run.Step()
			settle(run.Run)

			wantComments(t, run.mirrored(number), holds(byAgent), holds(baseline.Question), saidBy(ann, byAnn, address), saidBy(carl, byCarl, address))
			if lost() != 1 {
				t.Errorf("GitHub lost the response to %d comments of Ann's, want one", lost())
			}
			for _, comment := range run.mirrored(number) {
				if address == "" && strings.Contains(comment, "://") {
					t.Errorf("a comment links somewhere without an address of the UI (UI-Q43): %s", comment)
				}
			}
			run.wantEntry(byAgent, configurabletarget.EntryAgentMessage, agentPerson)
			run.wantEntry(byAnn, configurabletarget.EntryHumanMessage, ann)
			run.wantEntry(byCarl, configurabletarget.EntryHumanMessage, carl)
			human := configurabletarget.PersonGitHubUser
			run.wantCommentEntries(wantedComment{first, human, unchanged}, wantedComment{second, human, unchanged})
		})
	}
}

// quietWorkflow plans without telling GitHub, publishes a plan in a comment,
// or stops for a human without an on_handoff.
const quietWorkflow = `version: 1
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_label: work:again
    outcomes:
      planned:
        kind: plan_published
      shared:
        kind: plan_published
        actions:
          - github_comment: {text: ` + plannedText + `, include_agent_output: true}
      blocked:
        kind: blocked
`

// outcome-summary-stays-off-the-issue (UI-Q33): the Planner writes a plan,
// Ann comments on it in Omnigrex, the Planner writes another, which a
// github_comment publishes, and then stops for a human. The Issue shows Ann's
// message, the published plan, and the notice of the Human Handoff with its
// reason, but neither the first plan nor the summary of either. The
// conversation holds them all. The notice leaves out the deployment's secret
// that the agent wrote (decision 0080), as every text that Omnigrex publishes.
func TestOutcomeSummaryStaysOffTheIssue(t *testing.T) {
	t.Parallel()
	const (
		byAnn  = "Say it in Polish."
		reason = "The licence needs a decision."
	)
	summaries := []string{"Drafted the greeting.", "Reworked the greeting."}
	plans := []string{"Write the English greeting.", "Write the Polish greeting."}
	mirrorScenario(t, "outcome-summary-stays-off-the-issue", workflowFile(quietWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(planner, scriptedagent.FinishWithOutput("planned", summaries[0], plans[0]))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", byAnn))
		run.Step()
		settle(run.Run)
		run.Script(planner, scriptedagent.FinishWithOutput("shared", summaries[1], plans[1]))
		run.again(number, againLabel)
		settle(run.Run)
		run.Script(planner, scriptedagent.Finish("blocked", reason+" The key is "+scenario.ProviderAPIKey+"."))
		run.again(number, againLabel)
		settle(run.Run)

		if state := run.attemptState(); state != repository.AttemptHumanHandoff {
			t.Fatalf("the Attempt is %s, want it in Human Handoff", state)
		}
		comments := run.mirrored(number)
		wantComments(t, comments, saidBy(ann, byAnn, ""), holds(plannedText, plans[1]), holds(reason))
		for _, text := range []string{summaries[0], summaries[1], plans[0], scenario.ProviderAPIKey} {
			if shown := strings.Join(comments, "\n"); strings.Contains(shown, text) {
				t.Errorf("the Issue shows %q, want it only in Omnigrex (UI-Q33):\n%s", text, shown)
			}
		}
		kinds := map[configurabletarget.EntryKind]int{}
		for _, entry := range run.conversation() {
			kinds[entry.Kind]++
		}
		if kinds["outcome summary"] != 3 || kinds[configurabletarget.EntryStageOutput] != 2 || kinds["Human Handoff notice"] != 1 {
			t.Errorf("kinds of the conversation = %v, want 3 outcome summaries, 2 Stage outputs, and one Human Handoff notice: Omnigrex shows everything (UI-Q33)", kinds)
		}
	})
}

// wantTexts checks the title and the whole visible body of the Issue number.
func (run *mirrorRun) wantTexts(number int, title, body string) {
	run.t.Helper()
	issue := run.issue(number)
	if issue.Title != title || visible(issue.Body) != body {
		run.t.Errorf("the Issue #%d is %q with the body\n%s\nwant %q with\n%s\n(UI-Q5)", number, issue.Title, issue.Body, title, body)
	}
}

// wantTextRevisions checks the revisions of the titles and the descriptions of
// the Work Item stored at index, as wantRevisions does, and that people wrote
// them all.
func (run *mirrorRun) wantTextRevisions(index int, titles, descriptions []string) {
	run.t.Helper()
	items := run.storedWorkItems()
	if len(items) <= index {
		run.t.Fatalf("stored Work Items = %+v, want at least %d", items, index+1)
	}
	for _, revision := range items[index].Descriptions {
		if revision.Author.Kind == configurabletarget.PersonOmnigrex {
			run.t.Errorf("the revision %+v is Omnigrex's, want none for what it wrote to the Issue", revision)
		}
	}
	wantRevisions(run.t, "title", items[index].Titles, titles...)
	wantRevisions(run.t, "description", items[index].Descriptions, descriptions...)
}

// description-edit-syncs-both-ways (UI-Q5; M8 plan section 2.3): Ann edits the
// title and description in Omnigrex, and the Issue takes both. The next Turn
// sees them and is told of the change. Bob then edits both on GitHub, which
// Omnigrex stores as his. Ann restores the first
// texts, and as the last write they win. Each edit is one revision by whoever
// made it, none is Omnigrex's own, and none is a comment on the Issue.
func TestDescriptionEditSyncsBothWays(t *testing.T) {
	t.Parallel()
	const (
		title, description       = "Add a greeting", "Greet new contributors."
		titleByAnn, textByAnn    = "Add a Polish greeting", "Greet them in Polish.\n\n- [ ] one line"
		titleByBob, textByBob    = "Add a short greeting", "Greet them in one line."
		alicesTitle, alicesText  = "alice: " + title, "alice: " + description
		annsTitle, annsText      = "Ann Nowak: " + titleByAnn, "Ann Nowak: " + textByAnn
		bobsTitle, bobsText      = "bob: " + titleByBob, "bob: " + textByBob
		restoredTitle, restoring = "Ann Nowak: " + title, "Ann Nowak: " + description
	)
	mirrorScenario(t, "description-edit-syncs-both-ways", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, title, description)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		run.must(run.core.EditTexts(t.Context(), ann, "W-1", titleByAnn, textByAnn))
		run.wantTextRevisions(0, []string{alicesTitle, annsTitle}, []string{alicesText, annsText})
		run.Step()
		settle(run.Run)
		run.wantTexts(number, titleByAnn, textByAnn)
		run.look()
		run.again(number, againLabel)
		prompts := profilePrompts(run.Run, baseline.Developer)
		wantReported(t, "the Turn after Ann's edit", prompts[1], titleByAnn, textByAnn)
		if changeNotice.MatchString(prompts[0]) || !changeNotice.MatchString(prompts[1]) {
			t.Errorf("only the Turn after Ann's edit is to be told that the description changed (UI-Q5):\n%s", prompts[1])
		}

		run.AdvanceClock(time.Minute)
		body := strings.Replace(run.issue(number).Body, textByAnn, textByBob, 1)
		if !strings.Contains(body, textByBob) {
			body = textByBob
		}
		run.must(run.GitHub().EditIssueTitle(run.bob, number, titleByBob))
		run.EditIssueBody(run.bob, number, body)
		run.Step()
		settle(run.Run)
		run.wantTexts(number, titleByBob, textByBob)

		run.AdvanceClock(time.Minute)
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", title, description))
		run.Step()
		settle(run.Run)
		run.wantTexts(number, title, description)
		run.wantTextRevisions(0, []string{alicesTitle, annsTitle, bobsTitle, restoredTitle}, []string{alicesText, annsText, bobsText, restoring})
		wantComments(t, run.mirrored(number))
	})
}

// A later edit on GitHub wins over one in Omnigrex that was not written there
// yet (UI-Q5; M8 plan section 2.3: the texts are written as current text): Ann
// edits the description while GitHub refuses updates of the Issue, and bob
// edits it on GitHub a minute later. When GitHub is back, the Issue and the
// Work Item have bob's text, and Ann's is a revision.
func TestALaterEditOnGitHubWinsOverAPendingOne(t *testing.T) {
	t.Parallel()
	const title, description, byAnn, byBob = "Add a greeting", "Greet new contributors.", "Greet them in Polish.", "Greet them in one line."
	mirrorScenario(t, "last-write-wins-over-a-pending-one", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, title, description)
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", title, byAnn))
		run.Step()
		run.AdvanceClock(time.Minute)
		run.EditIssueBody(run.bob, number, byBob)
		run.Step()
		end()
		settle(run.Run)

		run.wantTexts(number, title, byBob)
		run.wantTextRevisions(0, []string{"alice: " + title}, []string{"alice: " + description, "Ann Nowak: " + byAnn, "bob: " + byBob})
	})
}

// What Omnigrex adds to a body sits at its end and is no description (M8 plan
// section 2.3): the Issue of a Started Work Item links its Source Work Item's.
// Ann replaces the description of W-2 in Omnigrex, and bob changes it on
// GitHub. The link stays after the description, and neither revision has it.
func TestAnEditKeepsTheLinkToTheSource(t *testing.T) {
	t.Parallel()
	const byAnn, byBob = "Write the greeting in Polish.", "Write it in one line."
	mirrorScenario(t, "source-link-stays-at-the-end", s2Files(), "", func(t *testing.T, run *mirrorRun) {
		source := run.openIssueAfter(run.GitHub(), 0, "Deliver the greeting", "Deliver it in slices.")
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run.Run, run.alice, source)
		started := source + 1
		if item := run.item(2); item.Issue.Number != int64(started) || !startedFrom.MatchString(run.issue(started).Body) {
			t.Fatalf("W-2 is linked to #%d with the body %q, want #%d with its link to #1", item.Issue.Number, run.issue(started).Body, started)
		}

		wantLinked := func(description string) {
			t.Helper()
			rest, found := strings.CutPrefix(visible(run.issue(started).Body), description)
			if !found || !startedFrom.MatchString(rest) {
				t.Errorf("the body of #%d is %q, want %q and then the link to its Source", started, run.issue(started).Body, description)
			}
		}
		run.must(run.core.EditTexts(t.Context(), ann, "W-2", sliceTitle, byAnn))
		run.Step()
		settle(run.Run)
		wantLinked(byAnn)
		run.AdvanceClock(time.Minute)
		run.EditIssueBody(run.bob, started, strings.Replace(run.issue(started).Body, byAnn, byBob, 1))
		run.Step()
		settle(run.Run)
		wantLinked(byBob)
		descriptions := run.storedWorkItems()[1].Descriptions
		if len(descriptions) != 3 || descriptions[1].Text != byAnn || descriptions[1].Author.Name != ann.Name || descriptions[2].Text != byBob || descriptions[2].Author.Name != "bob" {
			t.Errorf("descriptions of W-2 = %+v, want Omnigrex's, %q by Ann, and %q by bob", descriptions, byAnn, byBob)
		}
	})
}

// closing-either-side-closes-both (M8 plan section 2.3; UI-Q17, Q33): Ann
// closes the Work Item in Omnigrex, which ends its Attempt at once and closes
// the Issue, and Carl reopens it, which reopens the Issue and starts nothing.
// Alice closes the Issue on GitHub, which closes the Work Item, and bob
// reopens it. Each is one human action by who did it. The Issue shows a
// comment for Ann's and Carl's, and Omnigrex repeats nothing that GitHub did.
func TestClosingEitherSideClosesBoth(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "closing-either-side-closes-both", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		if state := run.attemptState(); state != repository.AttemptActive {
			t.Fatalf("the Attempt is %s, want it idle", state)
		}
		wantState := func(after string, closed, dormant bool, issue string) {
			t.Helper()
			if item := run.item(1); item.Closed != closed || item.Dormant != dormant {
				t.Errorf("after %s W-1 is closed: %t, dormant: %t, want %t and %t", after, item.Closed, item.Dormant, closed, dormant)
			}
			if state := run.issue(number).State; state != issue {
				t.Errorf("after %s the Issue is %s, want it %s", after, state, issue)
			}
		}

		run.must(run.core.Close(t.Context(), ann, "W-1"))
		if !run.item(1).Closed {
			t.Error("W-1 is open when Ann's closing returned, want it closed in Omnigrex first (UI-Q41)")
		}
		run.Step()
		settle(run.Run)
		wantState("Ann's closing", true, false, "closed")
		if state := run.attemptState(); state != repository.AttemptCancelled {
			t.Errorf("the Attempt is %s after Ann's closing, want it CANCELLED", state)
		}
		run.must(run.core.Reopen(t.Context(), carl, "W-1"))
		run.Step()
		settle(run.Run)
		wantState("Carl's reopening", false, true, "open")
		if states := run.setStates(number); !slices.Equal(states, []string{"closed", "open"}) {
			t.Errorf("Omnigrex set the Issue to %q, want it closed and reopened once", states)
		}
		if state := run.issue(number).State; state == "open" {
			run.CloseIssue(run.alice, number)
		}
		run.Step()
		settle(run.Run)
		wantState("alice's closing", true, false, "closed")
		run.ReopenIssue(run.bob, number)
		run.Step()
		settle(run.Run)
		wantState("bob's reopening", false, true, "open")

		if states := run.setStates(number); len(states) != 2 {
			t.Errorf("Omnigrex set the Issue to %q, want nothing more after what alice and bob did there", states)
		}
		wantComments(t, run.mirrored(number), didBy(ann, "closed"), didBy(carl, "reopened"))
		actions := run.actions()
		want := []string{`^bob: Started`, `(?i)^Ann Nowak: .*closed`, `(?i)^Carl Berg: .*reopened`, `(?i)^alice: .*closed`, `(?i)^bob: .*reopened`}
		if !slices.EqualFunc(actions, want, func(action, pattern string) bool { return regexp.MustCompile(pattern).MatchString(action) }) {
			t.Errorf("human actions = %q, want one for each of %q", actions, want)
		}
		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"look"}) {
			t.Errorf("admitted Stages = %q, want nothing started by a reopening", stages)
		}
	})
}

// steadyWorkflow looks at the Work Item and then opens the Change Proposal,
// and looks again for every againLabel. Its Attempt stays idle in between.
const steadyWorkflow = `version: 1
stages:
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      looked:
        kind: done
        actions:
          - omnigrex_event: look.done
  build:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: look.done
    outcomes:
      published:
        kind: change_proposal_published
  look_again:
    profile: developer
    instructions: Look at the Work Item once more.
    inputs: [work_item]
    triggers:
      - github_label: work:again
    outcomes:
      looked:
        kind: done
`

// The texts of an outage.
const (
	outageByAnn   = "Say it in Polish."
	outageByAgent = "I start with the README."
	outageTitle   = "Add a Polish greeting"
	outageText    = "Greet them in Polish."
)

// bindInOutage adds the binding label to the Issue number as bob and runs to
// quiescence. A worker that fails is reported, and what it left undone is then
// for the scenario to find.
func (run *mirrorRun) bindInOutage(number int) {
	run.t.Helper()
	run.AddLabel(run.bob, number, bindingLabelX)
	if err := run.StepOthers(run.t.Context()); err != nil {
		run.t.Errorf("a worker of Omnigrex's failed during the outage, want it to go on (UI-Q41): %v", err)
	}
	if len(run.AgentTurns()) == 0 {
		run.t.Fatal("the binding label started no Turn")
	}
}

// duringOutage binds the Issue it opens while GitHub refuses every comment on
// it and every update of it. In the first Turn Ann writes in Omnigrex and
// edits the texts, and the agent posts a message. It checks that all of it
// succeeded and that the Workflow went on to its Change Proposal, whose Turn
// read what was said. It returns the Issue and what ends the outage.
func duringOutage(t *testing.T, run *mirrorRun) (number int, end func()) {
	t.Helper()
	number = run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
	end = run.GitHub().InjectOutage(
		fakegithub.Fault{Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Status: http.StatusServiceUnavailable},
		fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(number), Status: http.StatusServiceUnavailable})
	run.Script(baseline.Developer,
		scriptedagent.Hook(func(ctx context.Context) error {
			if err := run.core.PostMessage(ctx, ann, "W-1", outageByAnn); err != nil {
				return err
			}
			return run.core.EditTexts(ctx, ann, "W-1", outageTitle, outageText)
		}),
		scriptedagent.Invoke(postMessage, map[string]any{"body": outageByAgent}),
		scriptedagent.Finish("looked", "Looked at the Work Item."))
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
		scriptedagent.Finish("published", "Published it."))
	run.bindInOutage(number)

	run.succeeded(baseline.Developer, postMessage, 0)
	if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"look", "build"}) || run.attemptState() != repository.AttemptActive {
		t.Errorf("admitted Stages = %q in an Attempt that is %s, want look and build in one that is idle: an outage stops no work (UI-Q41)", stages, run.attemptState())
	}
	if pulls := run.GitHub().Projection().PullRequests; len(pulls) != 1 {
		t.Errorf("Pull Requests = %+v, want the Change Proposal", pulls)
	}
	if prompts := profilePrompts(run.Run, baseline.Developer); len(prompts) > 1 {
		wantAttributedAs(t, "Ann's message", prompts[1], outageByAnn, ann.Name, kindHuman)
		wantReported(t, "the Turn after the messages", prompts[1], outageByAgent, outageTitle, outageText)
	}
	run.wantEntry(outageByAnn, configurabletarget.EntryHumanMessage, ann)
	run.wantEntry(outageByAgent, configurabletarget.EntryAgentMessage, agentPerson)
	if comments := run.mirrored(number); len(comments) != 0 {
		t.Fatalf("comments during the outage = %q, want none", comments)
	}
	return number, end
}

// mirroringFailure is what W-1 shows of a lasting failure of its mirroring.
func (run *mirrorRun) mirroringFailure() string {
	run.t.Helper()
	failure, err := run.core.MirroringFailure(run.t.Context(), "W-1")
	run.must(err)
	return failure
}

// github-outage-does-not-stop-work (UI-Q41): GitHub refuses comments on the
// Issue and updates of it while people and an agent work (duringOutage).
//
// When it is back soon, also after Ann closed the Work Item, the Issue gets
// everything once, in the order of the conversation, and no failure shows.
//
// When it stays away, the retries end, the failure shows on the Work Item, and
// the Workflow still runs its next Stage without a Human Handoff.
func TestGitHubOutageDoesNotStopWork(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "github-outage-does-not-stop-work back soon", workflowFile(steadyWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number, end := duringOutage(t, run)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		if !run.item(1).Closed || run.issue(number).State != "open" {
			t.Errorf("W-1 is closed: %t while the Issue is %s, want Ann's closing to succeed in Omnigrex alone", run.item(1).Closed, run.issue(number).State)
		}
		end()
		settle(run.Run)
		settle(run.Run)

		wantComments(t, run.mirrored(number), saidBy(ann, outageByAnn, ""), holds(outageByAgent), didBy(ann, "closed"))
		run.wantTexts(number, outageTitle, outageText)
		if state := run.issue(number).State; state != "closed" || !run.item(1).Closed {
			t.Errorf("the Issue is %s and W-1 closed: %t, want both closed", state, run.item(1).Closed)
		}
		if failure := run.mirroringFailure(); failure != "" {
			t.Errorf("W-1 shows the failure %q, want none after an outage that ended", failure)
		}
	})
	mirrorScenario(t, "github-outage-does-not-stop-work lasting", workflowFile(steadyWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number, _ := duringOutage(t, run)
		// Three days are longer than any limit of retries that is of use to a
		// person.
		days := func(count int) {
			for hour := 0; hour < 24*count; hour++ {
				run.AdvanceClock(time.Hour)
				run.Step()
			}
		}
		days(3)
		if run.mirroringFailure() == "" {
			t.Error("W-1 shows no failure after three days without GitHub, want the lasting failure of its mirroring (UI-Q41)")
		}
		tries := run.refusedWrites(number)
		if tries < 2 {
			t.Errorf("Omnigrex wrote to the Issue %d times, want it to try again before it gives up", tries)
		}
		days(1)
		if later := run.refusedWrites(number); later != tries {
			t.Errorf("Omnigrex tried %d times more on the fourth day, want the retries to have a limit", later-tries)
		}
		run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked once more."))
		run.again(number, againLabel)
		if state := run.attemptState(); state != repository.AttemptActive {
			t.Errorf("the Attempt is %s after the lasting failure, want it to go on (UI-Q41)", state)
		}
	})
}

// github-outage-does-not-stop-work (UI-Q33, Q41): an agent asks a question
// while GitHub refuses comments. Its Stage waits for the answer, and the Issue
// shows the question once when GitHub is back.
func TestGitHubOutageDoesNotStopAQuestion(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "github-outage-does-not-stop-work asking", workflowFile(kindsWorkflow), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPost, Path: issuePathOf(number) + "/comments", Status: http.StatusServiceUnavailable})
		run.Script(baseline.Developer, scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked for the language."))
		run.bindInOutage(number)

		run.succeeded(baseline.Developer, "request_clarification", 0)
		if item := run.item(1); len(item.Waits) != 1 || run.attemptState() != repository.AttemptActive {
			t.Errorf("W-1 has %d waits in an Attempt that is %s, want it to wait for the answer (UI-Q41)", len(item.Waits), run.attemptState())
		}
		end()
		settle(run.Run)
		settle(run.Run)
		wantComments(t, run.mirrored(number), holds(baseline.Question))
	})
}

// refusedWrites are how often an App tried to comment on the Issue number or
// to update it.
func (run *mirrorRun) refusedWrites(number int) int {
	tries := 0
	for _, request := range run.GitHub().Requests() {
		if request.Method == http.MethodPost && request.Path == issuePathOf(number)+"/comments" || request.Method == http.MethodPatch && request.Path == issuePathOf(number) {
			tries++
		}
	}
	return tries
}

// The Work Item without a Linked Issue, and what was said on it before.
const (
	unlinkedTitle       = "Add a greeting"
	unlinkedDescription = "Greet new contributors.\n\n- [ ] in Polish"
	earlierByAnn        = "I would like it short."
	earlierByAgent      = "One line will do."
)

// storeUnlinked stores a Work Item of Ann's that has no Linked Issue, with two
// entries in its conversation. No operation creates one for a person yet, so it
// goes through the repository. It has no Attempt, as one that nobody started.
func (run *mirrorRun) storeUnlinked() {
	run.t.Helper()
	author, at := repository.Person{Kind: repository.PersonOmnigrexUser, Name: ann.Name, ExternalID: ann.ExternalID}, run.clock()
	_, err := run.repositories().WorkItems.Create(run.t.Context(), repository.WorkItem{
		ID:         uuid.NewString(),
		Repository: repository.CodeRepository{ID: 9123, Owner: scenario.Owner, Name: scenario.Repository},
		Texts:      []repository.TextRevision{{Title: unlinkedTitle, Description: unlinkedDescription, Author: author, At: at}},
		Entries: []repository.Entry{
			{Kind: repository.EntryMessage, Author: author, At: at, Text: earlierByAnn, Operation: "earlier-1"},
			{Kind: repository.EntryMessage, Author: repository.Person{Kind: repository.PersonAgent, Name: baseline.Developer}, At: at, Text: earlierByAgent, Operation: "earlier-2"},
		},
	})
	run.must(err)
	run.AdvanceClock(time.Minute)
}

// wantNewEntriesBothWays checks that what Ann writes in Omnigrex from now on
// is on the Issue number, that what bob writes there is in the conversation,
// each once, and that nothing said before the link was posted on the Issue. It
// returns bob's comment.
func (run *mirrorRun) wantNewEntriesBothWays(number int, address string) githubapi.IssueComment {
	run.t.Helper()
	const inOmnigrex, onGitHub = "Let us go on here.", "I follow on GitHub."
	run.must(run.core.PostMessage(run.t.Context(), ann, "W-1", inOmnigrex))
	comment := run.commented(run.bob, number, onGitHub)
	run.Step()
	settle(run.Run)
	said := 0
	for _, text := range run.mirrored(number) {
		if strings.Contains(text, inOmnigrex) {
			said++
			if wrong := saidBy(ann, inOmnigrex, address)(text); wrong != "" {
				run.t.Errorf("Ann's comment %s:\n%s", wrong, text)
			}
		}
		for _, earlier := range []string{earlierByAnn, earlierByAgent} {
			if strings.Contains(text, earlier) {
				run.t.Errorf("the Issue shows %q, which was said before it was linked (UI-Q16): %s", earlier, text)
			}
		}
	}
	if said != 1 {
		run.t.Errorf("the Issue shows Ann's new message %d times, want once", said)
	}
	if count := countEntries(run.conversation(), onGitHub); count != 1 {
		run.t.Errorf("entries of bob's new comment = %d, want one", count)
	}
	return comment
}

// collapsed matches the body of an Issue that ends with a collapsed section.
var collapsed = regexp.MustCompile(`(?s)^(.*)<details>(.*)</details>$`)

// link-existing-issue-keeps-its-body (UI-Q15, Q16): an Issue has a body, a
// comment, and a comment with a command. Ann links her Work Item to it. The
// Issue takes the Work Item's title and description, and keeps its former body
// quoted in a collapsed section at the bottom. Its comments become entries,
// and the command does nothing. Edits on either side then concern the
// description alone, and new entries go both ways.
func TestLinkExistingIssueKeepsItsBody(t *testing.T) {
	t.Parallel()
	const (
		byBob, byAnn = "Greet them in one line.", "Greet them in two lines."
		comment      = "I would like this too."
		command      = "/omnigrex polish\nMake it shine."
	)
	original := []string{"We never greet anyone.", "## Why", "It is *friendly*."}
	mirrorScenario(t, "link-existing-issue-keeps-its-body", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		number := run.openIssueAfter(run.GitHub(), 1, "Greeting?", strings.Join(original, "\n\n"))
		first := run.commented(run.bob, number, comment)
		second := run.commented(run.alice, number, command)
		run.Step()
		run.storeUnlinked()

		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.Step()
		settle(run.Run)
		if linked := run.storedWorkItems()[0].LinkedIssue; linked != number {
			t.Fatalf("the Linked Issue of W-1 is #%d, want #%d (UI-Q15)", linked, number)
		}
		wantBody := func(description string) {
			t.Helper()
			issue := run.issue(number)
			parts := collapsed.FindStringSubmatch(visible(issue.Body))
			if issue.Title != unlinkedTitle || parts == nil || strings.TrimSpace(parts[1]) != description {
				t.Errorf("the Issue is %q with the body\n%s\nwant %q with %q and then one collapsed section (UI-Q16)", issue.Title, issue.Body, unlinkedTitle, description)
				return
			}
			for _, line := range original {
				if !regexp.MustCompile(`(?m)^> ?` + regexp.QuoteMeta(line) + `$`).MatchString(parts[2]) {
					t.Errorf("the collapsed section does not quote %q (UI-Q16):\n%s", line, parts[2])
				}
			}
		}
		wantBody(unlinkedDescription)
		third := run.wantNewEntriesBothWays(number, "")
		human := configurabletarget.PersonGitHubUser
		run.wantCommentEntries(wantedComment{first, human, unchanged}, wantedComment{second, human, unchanged}, wantedComment{third, human, unchanged})
		if stages := admittedStages(run.Run); len(stages) != 0 {
			t.Errorf("admitted Stages = %q, want none: a command from before the link does nothing", stages)
		}

		run.AdvanceClock(time.Minute)
		run.EditIssueBody(run.bob, number, strings.Replace(run.issue(number).Body, unlinkedDescription, byBob, 1))
		run.Step()
		settle(run.Run)
		wantBody(byBob)
		run.AdvanceClock(time.Minute)
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", unlinkedTitle, byAnn))
		run.Step()
		settle(run.Run)
		wantBody(byAnn)
		run.wantTextRevisions(0, []string{"Ann Nowak: " + unlinkedTitle},
			[]string{"Ann Nowak: " + unlinkedDescription, "bob: " + byBob, "Ann Nowak: " + byAnn})
	})
}

// create-issue-does-not-replay (UI-Q15, Q16, Q43): Ann has an Issue created
// for her Work Item, and GitHub loses the response. One Issue exists, by the
// Developer App, with the title, the description, and a link to the Work Item
// if the UI has an address. It is the Linked Issue, it makes no second Work
// Item, and the earlier conversation is not on it. New entries go both ways,
// and an edit of the body on GitHub leaves the link out of the description.
func TestCreateIssueDoesNotReplay(t *testing.T) {
	t.Parallel()
	const byBob = "Greet them in one line."
	for name, address := range map[string]string{"with the address of the UI": uiAddress, "without an address": ""} {
		mirrorScenario(t, "create-issue-does-not-replay "+name, conversationFiles(), address, func(t *testing.T, run *mirrorRun) {
			run.storeUnlinked()
			lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
			run.must(run.core.CreateIssue(t.Context(), ann, "W-1"))
			run.Step()
			settle(run.Run)

			if issues := run.GitHub().Projection().Issues; len(issues) != 1 || lost() != 1 {
				t.Fatalf("Issues = %+v after %d lost responses, want one Issue after one (UI-Q15)", issues, lost())
			}
			if items := run.storedWorkItems(); len(items) != 1 || items[0].LinkedIssue != 1 {
				t.Fatalf("stored Work Items = %+v, want W-1 alone, linked to #1", items)
			}
			wantBody := func(description string) {
				t.Helper()
				issue := run.issue(1)
				rest, found := strings.CutPrefix(visible(issue.Body), description)
				if issue.Title != unlinkedTitle || issue.User.Login != developerBot || !found {
					t.Errorf("the Issue is %q by %s with the body\n%s\nwant %q by the Developer App with %q (UI-Q16)", issue.Title, issue.User.Login, issue.Body, unlinkedTitle, description)
				}
				if rest = strings.TrimSpace(rest); address == "" && rest != "" || address != "" && !linksToWorkItem(rest, "W-1") {
					t.Errorf("the body goes on with %q after the description, want a link to W-1 exactly when the UI has an address, %q (UI-Q16, Q43)", rest, address)
				}
			}
			wantBody(unlinkedDescription)
			comment := run.wantNewEntriesBothWays(1, address)
			run.wantCommentEntries(wantedComment{comment, configurabletarget.PersonGitHubUser, unchanged})

			run.AdvanceClock(time.Minute)
			run.EditIssueBody(run.bob, 1, strings.Replace(run.issue(1).Body, unlinkedDescription, byBob, 1))
			run.Step()
			settle(run.Run)
			wantBody(byBob)
			run.wantTextRevisions(0, []string{"Ann Nowak: " + unlinkedTitle}, []string{"Ann Nowak: " + unlinkedDescription, "bob: " + byBob})
		})
	}
}

// A Work Item has at most one Linked Issue, and an Issue belongs to at most
// one Work Item (UI-Q15, Q27): W-1 has the Issue #1, and W-2 none. Ann can
// link W-2 neither to #1, nor W-1 to #2, nor create another Issue for W-1. The
// refusals change nothing on either side.
func TestLinkingRefusesWhatIsLinked(t *testing.T) {
	t.Parallel()
	mirrorScenario(t, "linking-refuses-what-is-linked", conversationFiles(), "", func(t *testing.T, run *mirrorRun) {
		taken := run.openIssueAfter(run.GitHub(), 0, "Say hello", "Say it to everyone.")
		free := run.openIssueAfter(run.GitHub(), 0, "Greeting?", "We never greet anyone.")
		run.look()
		run.bind(run.GitHub(), taken, bindingLabelX)
		settle(run.Run)
		run.storeUnlinked()

		for what, err := range map[string]error{
			"linking W-2 to the Issue of W-1": run.core.LinkIssue(t.Context(), ann, "W-2", taken),
			"linking W-1 to a second Issue":   run.core.LinkIssue(t.Context(), ann, "W-1", free),
			"creating a second Issue for W-1": run.core.CreateIssue(t.Context(), ann, "W-1"),
		} {
			if err == nil {
				t.Errorf("%s was accepted, want it refused (UI-Q15, Q27)", what)
			}
		}
		run.Step()
		settle(run.Run)
		run.wantTexts(taken, "Say hello", "Say it to everyone.")
		run.wantTexts(free, "Greeting?", "We never greet anyone.")
		if items := run.storedWorkItems(); len(items) != 2 || items[0].LinkedIssue != taken || items[1].LinkedIssue != 0 {
			t.Errorf("stored Work Items = %+v, want W-1 still linked to #%d and W-2 to none", items, taken)
		}
		if issues := run.GitHub().Projection().Issues; len(issues) != 2 {
			t.Errorf("Issues = %+v, want no third one", issues)
		}
	})
}
