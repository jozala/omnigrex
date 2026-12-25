package configurabletarget_test

// M9 slice U2 "Work Item page" (M9 plan sections 2.2, 2.4, and 4.1; design
// record UI-Q5, Q6, Q7, Q9, Q17, Q23, Q29, Q42, Q44; decisions 0107, 0109, and
// 0111). The scenarios run on every target (memory, and postgres in the
// integration tier) and read Omnigrex through the API alone, as those of U1 do.
// They are written from the plan and the record before the implementation.
// ui/browser/workItem.spec.ts covers what the page shows of it, and
// raw-html-is-not-rendered.
//
// The reading of the record that they take:
//
//   - The state changes of the timeline are the start and the end of each Stage
//     activation and of each Attempt. A Stage that only waited in the queue
//     changed nothing that a person sees, and that it waits for input is told by
//     its question round.
//   - Nothing is told twice: the notice of a Human Handoff is the end of its
//     Attempt, so no state change repeats it.
//   - The timeline is ordered by time. What happened at the same moment may come
//     in any order, but a start comes before what it started, and the end of a
//     Stage after what it declared and before the end of its Attempt.
//   - An outcome is one entry with its summary. A Stage output is one entry with
//     its text, and a plan revision one that names it, whose text only its own
//     operation returns.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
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

// workItemPage is the page of a Work Item as the API returns it.
type workItemPage struct {
	WorkItem      overviewRow     `json:"work_item"`
	Description   string          `json:"description"`
	Timeline      []timelineEntry `json:"timeline"`
	PlanRevisions []struct {
		Reference string    `json:"reference"`
		WrittenAt time.Time `json:"written_at"`
		Published bool      `json:"published"`
	} `json:"plan_revisions"`
}

// timelineEntry is an entry of the timeline as the API returns it. The JSON
// that it encodes to is for failure messages alone.
type timelineEntry struct {
	Kind         string           `json:"kind"`
	At           time.Time        `json:"at,omitzero"`
	Author       *timelineAuthor  `json:"author,omitempty"`
	Text         string           `json:"text,omitempty"`
	URL          string           `json:"url,omitempty"`
	Edited       bool             `json:"edited,omitempty"`
	Deleted      bool             `json:"deleted,omitempty"`
	Attempt      int              `json:"attempt,omitempty"`
	Stage        string           `json:"stage,omitempty"`
	Outcome      string           `json:"outcome,omitempty"`
	PlanRevision string           `json:"plan_revision,omitempty"`
	Cause        string           `json:"cause,omitempty"`
	Reference    string           `json:"reference,omitempty"`
	Target       string           `json:"target,omitempty"`
	Questions    []shownQuestion  `json:"questions,omitempty"`
	Answers      []questionAnswer `json:"answers,omitempty"`
	Review       *shownReview     `json:"review,omitempty"`
}

type timelineAuthor struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type shownQuestion struct {
	ID          string        `json:"id"`
	Text        string        `json:"text"`
	Options     []askedOption `json:"options,omitempty"`
	Recommended string        `json:"recommended,omitempty"`
}

type questionAnswer struct {
	Question string `json:"question"`
	Option   string `json:"option,omitempty"`
	Text     string `json:"text,omitempty"`
}

type shownReview struct {
	Verdict  string               `json:"verdict"`
	Commit   string               `json:"commit,omitempty"`
	Comments []shownInlineComment `json:"comments,omitempty"`
}

type shownInlineComment struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	Line      int    `json:"line,omitempty"`
	StartSide string `json:"start_side,omitempty"`
	Side      string `json:"side"`
	Text      string `json:"text"`
}

// The authors of the scenarios.
var (
	byAnn       = &timelineAuthor{Kind: "user", Name: ann.Name}
	byDeveloper = &timelineAuthor{Kind: "agent", Name: baseline.Developer}
	byReviewer  = &timelineAuthor{Kind: "agent", Name: baseline.Reviewer}
	byOmnigrex  = &timelineAuthor{Kind: "omnigrex", Name: "Omnigrex"}
)

// onTheCodeHost is a person by their login (UI-Q17).
func onTheCodeHost(login string) *timelineAuthor {
	return &timelineAuthor{Kind: "code_host_user", Name: login}
}

// matches reports whether got is the wanted entry, whatever its time. Omnigrex
// words the human actions, the refusals, the causes and details of a Human
// Handoff, and what it says of its own Stages, so got only holds the wanted
// text there. A question round may link to the comment that mirrors it.
func (want timelineEntry) matches(got timelineEntry) bool {
	worded := slices.Contains([]string{"human_action", "refusal", "human_handoff"}, want.Kind) || want.Kind == "outcome" && *want.Author == *byOmnigrex
	if worded && got.Text != "" && strings.Contains(got.Text, want.Text) {
		got.Text = want.Text
	}
	if want.Cause != "" && strings.Contains(strings.ToLower(got.Cause), want.Cause) {
		got.Cause = want.Cause
	}
	if want.Kind == "question_round" {
		got.URL = ""
	}
	got.At = time.Time{}
	return reflect.DeepEqual(got, want)
}

// moment is what happens at one step of a scenario, after the time passed.
type moment struct {
	passed  time.Duration
	entries []timelineEntry
}

// pageRun is a uiRun of which it is known what happened when.
type pageRun struct {
	*uiRun
	passed  time.Duration
	moments []moment
}

// redacted is what stands in place of a credential of the deployment.
const redacted = "[REDACTED]"

// step is the time between two moments, which is more than the slack of
// wantAge, so that no entry of one passes for one of another.
const step = 20 * time.Minute

// pageScenario runs play as the scenario name on every target.
func pageScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *pageRun)) {
	t.Helper()
	uiScenario(t, name, files, func(t *testing.T, run *uiRun) { play(t, &pageRun{uiRun: run}) })
}

// passes lets the time passed go by.
func (run *pageRun) passes(passed time.Duration) {
	run.t.Helper()
	run.AdvanceClock(passed)
	run.passed += passed
}

// happened records that the timeline must hold entries for what happened since
// the time last passed.
func (run *pageRun) happened(entries ...timelineEntry) {
	run.moments = append(run.moments, moment{run.passed, entries})
}

// create creates W-1 of Ann's, on which nobody started a Workflow.
func (run *pageRun) create() {
	run.t.Helper()
	code := repository.CodeRepository{ID: 9123, Owner: scenario.Owner, Name: scenario.Repository}
	reference, err := run.core.CreateWorkItem(run.t.Context(), ann, code, unlinkedTitle, unlinkedDescription, run.clock())
	if run.must(err); reference != "W-1" {
		run.t.Fatalf("the Work Item is %s, want W-1", reference)
	}
}

// acts runs the action name of kind on W-1 as Ann, with text, under the key that
// she sees, and runs Omnigrex to quiescence. It stops the test unless the action
// is accepted.
func (run *pageRun) acts(kind configurabletarget.ActionKind, name, text string) {
	run.t.Helper()
	action := configurabletarget.HumanAction{Kind: kind, Name: name, Text: text, By: ann, Key: uuid.NewString()}
	available, err := run.core.Available(run.t.Context(), "W-1")
	run.must(err)
	for _, offered := range available {
		if offered.Kind == kind && offered.Name == name && offered.Key != "" {
			action.Key = offered.Key
		}
	}
	result, err := run.core.Act(run.t.Context(), "W-1", action)
	if run.must(err); !result.Accepted {
		run.t.Fatalf("%s = %+v, want it accepted", describedAction(action), result)
	}
	run.Step()
}

// attemptsIn stops the test unless the Attempts of W-1 are in states, so that no
// failure of the page is one of the scenario itself.
func (run *pageRun) attemptsIn(states ...repository.AttemptState) {
	run.t.Helper()
	attempts := run.item(1).Attempts
	if !slices.EqualFunc(attempts, states, func(attempt repository.Attempt, state repository.AttemptState) bool { return attempt.State == state }) {
		run.t.Fatalf("W-1 has the Attempts %s, want them in %q", described(attempts), states)
	}
}

// page reads the page of W-1, and checks that it tells of the Work Item, of its
// Change Proposal, and of its last CI outcome what the overview tells, where the
// Work Item is listed in state. It reports whether the API served the page.
func (run *pageRun) page(state string) (workItemPage, bool) {
	run.t.Helper()
	var page workItemPage
	if !run.read(proxied, workItemsPath+"/W-1", annSigned, &page) {
		return page, false
	}
	listed, found := run.listed("?state=" + state)["W-1"]
	if !found || page.WorkItem != listed {
		run.t.Errorf("the page tells of %+v, want what the overview lists as %s: %+v (UI-Q23)", page.WorkItem, state, listed)
	}
	return page, true
}

// describedTimeline are entries as failure messages show them.
func describedTimeline(entries []timelineEntry) string {
	var lines []string
	for _, entry := range entries {
		line, _ := json.Marshal(entry)
		lines = append(lines, "  "+string(line))
	}
	return strings.Join(lines, "\n")
}

// wantTimeline checks that timeline holds exactly what happened, by time: the
// moments in their order, each entry at the time of its moment. The entries of
// one moment may come in any order in which nothing ends before it starts.
func (run *pageRun) wantTimeline(timeline []timelineEntry) {
	run.t.Helper()
	left := timeline
	for index, moment := range run.moments {
		if len(left) < len(moment.entries) {
			run.t.Errorf("the timeline holds no more than\n%s\nat the moment %d, want\n%s\nin (UI-Q7)\n%s",
				describedTimeline(left), index+1, describedTimeline(moment.entries), describedTimeline(timeline))
			return
		}
		here := left[:len(moment.entries)]
		left = left[len(moment.entries):]
		missing := slices.Clone(moment.entries)
		for _, got := range here {
			if at := slices.IndexFunc(missing, func(want timelineEntry) bool { return want.matches(got) }); at >= 0 {
				missing = slices.Delete(missing, at, at+1)
			}
			run.wantAge(fmt.Sprintf("the entry %s %s%s", got.Kind, got.Stage, got.Text), got.At, run.passed-moment.passed)
		}
		if len(missing) != 0 {
			run.t.Errorf("the moment %d of the timeline holds\n%s\nand lacks (UI-Q7)\n%s\nin\n%s",
				index+1, describedTimeline(here), describedTimeline(missing), describedTimeline(timeline))
			return
		}
		for _, wrong := range misplaced(here) {
			run.t.Errorf("the moment %d of the timeline tells %s:\n%s", index+1, wrong, describedTimeline(here))
		}
	}
	if len(left) != 0 {
		run.t.Errorf("the timeline goes on after what happened, with\n%s", describedTimeline(left))
	}
	if !slices.IsSortedFunc(timeline, func(left, right timelineEntry) int { return left.At.Compare(right.At) }) {
		run.t.Errorf("the timeline is not by time (UI-Q7):\n%s", describedTimeline(timeline))
	}
}

// misplaced are the entries, among those of one moment, that come before what
// must be told first: a Stage before its Attempt starts, or the end of a Stage
// before its start or before what it declared, or the end of an Attempt before
// that of its Stage.
func misplaced(entries []timelineEntry) []string {
	var wrong []string
	for index, entry := range entries {
		for _, later := range entries[index+1:] {
			switch {
			case entry.Kind == "stage_started" && later.Kind == "attempt_started",
				entry.Kind == "stage_ended" && slices.Contains([]string{"stage_started", "outcome", "stage_output"}, later.Kind) && entry.Stage == later.Stage,
				slices.Contains([]string{"attempt_completed", "attempt_cancelled", "human_handoff"}, entry.Kind) && later.Kind == "stage_ended":
				wrong = append(wrong, fmt.Sprintf("%s %s before %s %s", entry.Kind, entry.Stage, later.Kind, later.Stage))
			}
		}
	}
	return wrong
}

// wantNoSecret checks that the answer to a GET of path holds no credential of
// the deployment, as nothing does that Omnigrex shows of what agents write.
func (run *pageRun) wantNoSecret(path string) {
	run.t.Helper()
	if response := run.request(proxied, nil, http.MethodGet, path, annSigned); strings.Contains(response.Body.String(), scenario.ProviderAPIKey) {
		run.t.Errorf("GET %s returns the credential of the deployment that the agent wrote", path)
	}
}

// timelineWorkflow asks, publishes a Change Proposal, waits for its CI, and has
// it reviewed. The Reviewer approves it or stops for a human.
const timelineWorkflow = `version: 1
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      waiting:
        kind: needs_human_input
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 2h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        ends_attempt: false
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: ci.passed
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      stuck:
        kind: blocked
`

// timeline-merges-conversation-and-state (UI-Q6, Q7, Q9, Q17, Q23, Q25, Q44;
// decisions 0107 and 0109): the Developer says something, asks a round, and
// waits. Ann answers it in Omnigrex, question by question, and the Developer
// publishes the Change Proposal. Bob and alice comment on GitHub, where bob
// also reviews, corrects his comment, and alice withdraws hers. The CI passes,
// and the Reviewer requests changes and stops for a human. With a Linked Issue,
// bob tries to resume while the Workflow is broken, which is refused. Ann resumes
// with a note, and the Reviewer approves.
//
// The page holds the description and one timeline of all of that, each at its
// time: what was said, by whom, and where it can be read on GitHub, between the
// starts and ends of the Stages and Attempts. An entry shows what it says now. An
// outcome and an output are told from their record, once. What the page says of
// the Work Item is what the overview says. Without a Linked Issue it is the same,
// but for the link, the refusal, and the comments, which are on the Change
// Proposal then.
func TestTimelineMergesConversationAndState(t *testing.T) {
	t.Parallel()
	const (
		said     = "I will write *greeting.txt*."
		asked    = "Asked about the greeting."
		added    = "Added the greeting."
		notes    = "## Notes\n\nThe greeting has one line."
		former   = "Rename the file to hello.txt."
		current  = "Rename the file to welcome.txt."
		withdraw = "Drop the file."
		remarks  = "A few remarks."
		tooLong  = "The greeting is *too long*."
		inline   = "This is one sentence too many."
		reason   = "The licence needs a decision."
		note     = "CC0 it is."
	)
	for name, linked := range map[string]bool{"with a Linked Issue": true, "without a Linked Issue": false} {
		files := map[string]string{".omnigrex/workflows/delivery.yaml": timelineWorkflow}
		pageScenario(t, "timeline-merges-conversation-and-state "+name, files, func(t *testing.T, run *pageRun) {
			run.GitHub().ReportPatches()
			run.create()
			// Where people write on GitHub: the Linked Issue, or else the Change Proposal.
			where := 0
			if linked {
				where = run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
				run.must(run.core.LinkIssue(t.Context(), ann, "W-1", where))
				run.Step()
				run.happened(timelineEntry{Kind: "human_action", Author: byAnn, Text: fmt.Sprintf("Issue #%d", where)})
				run.passes(step)
			}

			run.Script(baseline.Developer, scriptedagent.Invoke(postMessage, map[string]any{"body": said}),
				askRound(t, greetingRound), scriptedagent.Finish("waiting", asked))
			run.acts(configurabletarget.ActionStart, "delivery", "")
			round := timelineEntry{Kind: "question_round", Author: byDeveloper, Reference: "R1"}
			for _, question := range greetingRound {
				round.Questions = append(round.Questions, shownQuestion{ID: question.ID, Text: question.Body, Options: question.Options, Recommended: question.Recommended})
			}
			run.happened(
				timelineEntry{Kind: "human_action", Author: byAnn, Text: "delivery"},
				timelineEntry{Kind: "attempt_started", Attempt: 1},
				timelineEntry{Kind: "stage_started", Stage: "develop"},
				timelineEntry{Kind: "message", Author: byDeveloper, Text: said},
				round,
				timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: "develop", Outcome: "waiting", Text: asked},
			)
			if waits := run.item(1).Waits; len(waits) != 1 || !waits[0].Open() {
				t.Fatalf("W-1 has the waits %+v, want the Developer's open question", waits)
			}
			if page, served := run.page("waiting_for_input"); served {
				run.wantTimeline(page.Timeline)
			}

			run.passes(step)
			run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."),
				scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.FinishWithOutput("published", added, notes))
			answered, err := configurabletarget.AnswerRound(t.Context(), run.observed, "W-1", configurabletarget.RoundAnswer{
				Round: "R1", By: ann, Key: "answer-1", Questions: []configurabletarget.QuestionAnswer{
					{Question: "q-language", Option: "pl"}, {Question: "q-tone", Option: "warm", Text: "But short."}, {Question: "q-file", Text: "hello.txt"},
				},
			})
			if run.must(err); !answered.Accepted {
				t.Fatalf("the answer = %+v, want it accepted", answered)
			}
			run.Step()
			run.happened(
				timelineEntry{Kind: "answer", Author: byAnn, Reference: "A1", Target: "R1", Answers: []questionAnswer{
					{Question: "q-language", Option: "pl"}, {Question: "q-tone", Option: "warm", Text: "But short."}, {Question: "q-file", Text: "hello.txt"},
				}},
				timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: "develop", Outcome: "published", Text: added},
				timelineEntry{Kind: "stage_output", Author: byDeveloper, Stage: "develop", Outcome: "published", Text: notes},
				timelineEntry{Kind: "stage_ended", Stage: "develop"},
				timelineEntry{Kind: "stage_started", Stage: "ci"},
			)
			pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
			if len(pulls) != 1 {
				t.Fatalf("Pull Requests = %q, want the one Change Proposal", describedPulls(pulls))
			}
			pull := pulls[0]
			if !linked {
				where = pull.Number
			}

			run.passes(step)
			renaming := run.commented(run.bob, where, former)
			dropping := run.commented(run.alice, where, withdraw)
			run.SubmitInlineReview(run.bob, pull.Number, "COMMENT", remarks, inlineOnGitHub...)
			run.Step()
			native, err := reviewsOf(t, run.Run, pull.Number)
			if run.must(err); len(native) != 1 {
				t.Fatalf("native reviews = %+v, want bob's", native)
			}
			run.happened(
				timelineEntry{Kind: "message", Author: onTheCodeHost("bob"), Text: current, URL: renaming.HTMLURL, Edited: true},
				timelineEntry{Kind: "message", Author: onTheCodeHost(run.alice.Login), URL: dropping.HTMLURL, Deleted: true},
				timelineEntry{Kind: "review", Author: onTheCodeHost("bob"), Text: remarks, URL: native[0].HTMLURL, Review: &shownReview{
					Verdict: "commented", Commit: pull.Head.SHA, Comments: []shownInlineComment{
						{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "after", Text: "Say this in one sentence."},
						{Path: "docs/former.md", StartLine: 41, Line: 41, Side: "before", Text: "Keep this line."},
					},
				}},
			)
			run.passes(step)
			run.must(run.GitHub().EditComment(run.bob, renaming.ID, current))
			run.must(run.GitHub().DeleteComment(run.alice, dropping.ID))
			run.Step()
			if page, served := run.page("running"); served {
				run.wantTimeline(page.Timeline)
			}

			run.Script(baseline.Reviewer,
				submit(githubapi.ReviewRequestChanges, tooLong, map[string]any{"path": fakegithub.PublicationFile, "line": 1, "side": "RIGHT", "body": inline}),
				scriptedagent.Finish("stuck", reason+" The key is "+scenario.ProviderAPIKey+"."))
			run.SetCheckRun(pull.Head.SHA, baseline.CheckName, "completed", "success")
			run.passes(baseline.CIPollInterval)
			run.Step()
			if calls := toolResults(run.Run, baseline.Reviewer, "submit_review"); len(calls) != 1 || calls[0].Status != scriptedagent.Succeeded {
				t.Fatalf("the Reviewer's submit_review = %+v, want one that succeeded", calls)
			}
			run.attemptsIn(repository.AttemptHumanHandoff)
			run.happened(
				timelineEntry{Kind: "outcome", Author: byOmnigrex, Stage: "ci", Outcome: "passed"},
				timelineEntry{Kind: "stage_ended", Stage: "ci"},
				timelineEntry{Kind: "stage_started", Stage: "review"},
				timelineEntry{Kind: "review", Author: byReviewer, Text: tooLong, Review: &shownReview{
					Verdict: "changes_requested", Commit: pull.Head.SHA,
					Comments: []shownInlineComment{{Path: fakegithub.PublicationFile, StartLine: 1, Line: 1, Side: "after", Text: inline}},
				}},
				timelineEntry{Kind: "outcome", Author: byReviewer, Stage: "review", Outcome: "stuck", Text: reason + " The key is " + redacted + "."},
				timelineEntry{Kind: "stage_ended", Stage: "review"},
				timelineEntry{Kind: "human_handoff", Author: byOmnigrex, Attempt: 1, Cause: "blocked", Text: reason},
			)
			run.wantNoSecret(workItemsPath + "/W-1")
			if page, served := run.page("human_handoff"); served {
				run.wantTimeline(page.Timeline)
				if number := fmt.Sprintf("#%d", pull.Number); page.WorkItem.ChangeProposal.URL != pull.HTMLURL || !strings.Contains(page.WorkItem.ChangeProposal.Name, number) || page.WorkItem.CIOutcome != "passed" {
					t.Errorf("the page tells of the Change Proposal %+v with the CI outcome %q, want the link %s, a name with %s, and passed (UI-Q23)",
						page.WorkItem.ChangeProposal, page.WorkItem.CIOutcome, pull.HTMLURL, number)
				}
			}

			if linked {
				run.passes(step)
				run.CommitDefaultBranch(run.alice, map[string]string{".omnigrex/workflows/delivery.yaml": "version: 2\n"})
				run.AddLabel(run.bob, where, legacyStartLabel)
				run.Step()
				run.happened(timelineEntry{Kind: "refusal", Author: byOmnigrex, Text: "delivery"})
				run.CommitDefaultBranch(run.alice, files)
				run.Step()
			}

			run.passes(step)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
			run.acts(configurabletarget.ActionResume, "", note)
			run.attemptsIn(repository.AttemptHumanHandoff, repository.AttemptCompleted)
			run.happened(
				timelineEntry{Kind: "human_action", Author: byAnn, Text: "review"},
				timelineEntry{Kind: "message", Author: byAnn, Text: note},
				timelineEntry{Kind: "attempt_started", Attempt: 2},
				timelineEntry{Kind: "stage_started", Stage: "review"},
				timelineEntry{Kind: "review", Author: byReviewer, Text: "The greeting is right.", Review: &shownReview{Verdict: "approved", Commit: pull.Head.SHA}},
				timelineEntry{Kind: "outcome", Author: byReviewer, Stage: "review", Outcome: "approved", Text: "The greeting is right."},
				timelineEntry{Kind: "stage_ended", Stage: "review"},
				timelineEntry{Kind: "attempt_completed", Attempt: 2},
			)
			run.passes(step)
			if page, served := run.page("completed"); served {
				run.wantTimeline(page.Timeline)
				if page.Description != unlinkedDescription || len(page.PlanRevisions) != 0 {
					t.Errorf("the page has the description %q and the plan revisions %+v, want %q and none", page.Description, page.PlanRevisions, unlinkedDescription)
				}
			}
		})
	}
}

// reviewsOf are the native reviews of the Pull Request number.
func reviewsOf(t *testing.T, run *scenario.Run, number int) ([]githubapi.Review, error) {
	t.Helper()
	client, token := developerClient(t, run)
	return client.ListPullRequestReviews(t.Context(), token, scenario.Owner, scenario.Repository, number)
}

// timeline-merges-conversation-and-state, of a Work Item from its creation to its
// closing (UI-Q5, Q7, Q29): before anybody starts a Workflow the page has the
// texts and nothing else, and it shows the texts as they were edited last, also
// without a description. Closing it while its Attempt is idle cancels the
// Attempt, which the timeline tells beside Ann's action.
func TestTimelineOfAClosedWorkItem(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/audit.yaml": strings.Replace(overviewAudit, "version: 1\n", "version: 1\n"+startedByHuman, 1)}
	pageScenario(t, "timeline-merges-conversation-and-state until it is closed", files, func(t *testing.T, run *pageRun) {
		texts := func(state, title, description string) {
			t.Helper()
			page, served := run.page(state)
			if !served {
				return
			}
			if page.WorkItem.Title != title || page.Description != description || page.WorkItem.State != state || len(page.PlanRevisions) != 0 {
				t.Errorf("the page of the Work Item is %+v, want %q, %q, in the state %s and without plans (UI-Q5, Q29)", page, title, description, state)
			}
			run.wantTimeline(page.Timeline)
		}
		run.create()
		texts("not_started", unlinkedTitle, unlinkedDescription)
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", unlinkedTitle, ""))
		texts("not_started", unlinkedTitle, "")
		run.must(run.core.EditTexts(t.Context(), carl, "W-1", "Look at the names", "All of *them*."))
		texts("not_started", "Look at the names", "All of *them*.")

		run.Script(baseline.Developer, scriptedagent.Finish("noted", "Looked at them."))
		run.acts(configurabletarget.ActionStart, "audit", "")
		run.happened(
			timelineEntry{Kind: "human_action", Author: byAnn, Text: "audit"},
			timelineEntry{Kind: "attempt_started", Attempt: 1},
			timelineEntry{Kind: "stage_started", Stage: "look"},
			timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: "look", Outcome: "noted", Text: "Looked at them."},
			timelineEntry{Kind: "stage_ended", Stage: "look"},
		)
		texts("idle", "Look at the names", "All of *them*.")

		run.passes(step)
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		run.attemptsIn(repository.AttemptCancelled)
		run.happened(
			timelineEntry{Kind: "human_action", Author: byAnn, Text: "Closed"},
			timelineEntry{Kind: "attempt_cancelled", Attempt: 1},
		)
		run.passes(step)
		texts("closed", "Look at the names", "All of *them*.")
	})
}

// timeline-merges-conversation-and-state, of an answer that is a comment (UI-Q6,
// Q17, Q44): bob answers the round on the Linked Issue for the whole round, and
// corrects his comment later. The timeline shows the answer with his login, the
// link to the comment, and what it says now, with or without the command's line.
func TestTimelineOfAnAnswerOnTheLinkedIssue(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": timelineWorkflow}
	pageScenario(t, "timeline-merges-conversation-and-state answered on the Linked Issue", files, func(t *testing.T, run *pageRun) {
		run.create()
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.Step()
		run.Script(baseline.Developer, askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.acts(configurabletarget.ActionStart, "delivery", "")
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."),
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("published", "Added the greeting."))
		const command = "/omnigrex answer R1\n"
		comment := run.commented(run.bob, number, command+"Use English.")
		run.Step()

		answered := timelineEntry{Kind: "answer", Author: onTheCodeHost("bob"), Reference: "A1", Target: "R1", Text: "Use English.", URL: comment.HTMLURL}
		wants := func(what string) {
			t.Helper()
			page, served := run.page("running")
			if served && !slices.ContainsFunc(page.Timeline, func(got timelineEntry) bool {
				got.Text = strings.TrimPrefix(got.Text, command)
				return answered.matches(got)
			}) {
				t.Errorf("the timeline of the answer %s lacks\n%s\nin\n%s", what, describedTimeline([]timelineEntry{answered}), describedTimeline(page.Timeline))
			}
		}
		wants("on the Linked Issue")
		run.must(run.GitHub().EditComment(run.bob, comment.ID, command+"Use Polish."))
		run.Step()
		answered.Text, answered.Edited = "Use Polish.", true
		wants("that was edited")
	})
}

// planPath is where the API returns the text of the plan revision reference.
func planPath(reference string) string { return workItemsPath + "/W-1/plan-revisions/" + reference }

// plan-revision-readable (UI-Q7; M9 plan sections 2.4 and 4.1): the Planner
// writes P1 and P2, a Stage publishes P2, and the Planner writes P3. The page
// lists all three with their times, and tells that P2 was published, although P3
// is newer. The timeline names each where it was written, without its text. Each
// can be read in full, byte for byte, the earlier ones too, without a credential
// of the deployment that the Planner wrote into it.
func TestPlanRevisionReadable(t *testing.T) {
	t.Parallel()
	workflow := strings.Replace(s7Planning, "version: 1\n", "version: 1\n"+startedByHuman, 1) + publishDefinition("plan", "")
	pageScenario(t, "plan-revision-readable", map[string]string{".omnigrex/workflows/milestone.yaml": workflow}, func(t *testing.T, run *pageRun) {
		plans := []string{milestonePlanOne, milestonePlanTwo, milestonePlanThree}
		run.create()
		run.Script(planner, planned(plans[0]))
		run.acts(configurabletarget.ActionStart, "milestone", "")
		run.passes(step)
		run.Script(planner, planned(plans[1]))
		run.acts(configurabletarget.ActionDeclared, "replan", "")
		run.passes(step)
		run.acts(configurabletarget.ActionDeclared, "publish", "")
		run.passes(step)
		run.Script(planner, planned(plans[2]+"\nThe key is "+scenario.ProviderAPIKey+".\n"))
		run.acts(configurabletarget.ActionDeclared, "replan", "")
		run.attemptsIn(repository.AttemptActive)
		if pulls := run.GitHub().Projection().PullRequests; len(pulls) != 1 {
			t.Fatalf("Pull Requests = %+v, want the one that publishes P2", pulls)
		}

		if page, served := run.page("idle"); served {
			if len(page.PlanRevisions) != len(plans) {
				t.Fatalf("the page lists the plan revisions %+v, want P1, P2, and P3", page.PlanRevisions)
			}
			for index, age := range []time.Duration{3 * step, 2 * step, 0} {
				got, reference := page.PlanRevisions[index], fmt.Sprintf("P%d", index+1)
				if got.Reference != reference || got.Published != (reference == "P2") {
					t.Errorf("plan revision %d of the page is %+v, want %s, published: %t", index+1, got, reference, reference == "P2")
				}
				run.wantAge("the plan revision "+reference, got.WrittenAt, age)
			}
			var written []timelineEntry
			for _, entry := range page.Timeline {
				if entry.Kind == "stage_output" {
					written = append(written, entry)
				}
			}
			if !slices.EqualFunc(written, plans, func(entry timelineEntry, _ string) bool {
				return timelineEntry{
					Kind: "stage_output", Author: &timelineAuthor{Kind: "agent", Name: planner}, Stage: "planning", Outcome: "planned",
					PlanRevision: cmp.Or(entry.PlanRevision, "none"),
				}.matches(entry)
			}) || len(written) == len(plans) && (written[0].PlanRevision != "P1" || written[1].PlanRevision != "P2" || written[2].PlanRevision != "P3") {
				t.Errorf("the Stage outputs of the timeline are\n%s\nwant P1, P2, and P3 by the Planner, named and without their texts (UI-Q7)", describedTimeline(written))
			}
		}

		for index, plan := range plans {
			var got struct {
				Reference string `json:"reference"`
				Text      string `json:"text"`
			}
			reference := fmt.Sprintf("P%d", index+1)
			if !run.read(proxied, planPath(reference), annSigned, &got) {
				continue
			}
			if index == 2 {
				plan += "\nThe key is " + redacted + ".\n"
			}
			if got.Reference != reference || got.Text != plan {
				t.Errorf("the API returns %+v, want %s with the whole text %q", got, reference, plan)
			}
		}
	})
}

// What does not exist is not found (UI-Q2; M9 plan section 2.2): a Work Item, or a
// plan revision of one, that there is not, whatever its reference looks like. The
// answer names what was asked for, so a person sees which reference is wrong.
func TestAWorkItemThatDoesNotExistIsNotFound(t *testing.T) {
	t.Parallel()
	pageScenario(t, "a-missing-work-item-is-not-found", workflowFile(nativeWorkflow), func(t *testing.T, run *pageRun) {
		run.create()
		for path, named := range map[string]string{
			workItemsPath + "/W-2":                    "W-2",
			workItemsPath + "/W-0":                    "W-0",
			workItemsPath + "/W-99999999999999999999": "W-99999999999999999999",
			workItemsPath + "/1":                      "1",
			workItemsPath + "/W-one":                  "W-one",
			workItemsPath + "/W-2/plan-revisions/P1":  "W-2",
			planPath("P1"):                            "P1",
			planPath("P0"):                            "P0",
			planPath("first"):                         "first",
		} {
			response := run.request(proxied, nil, http.MethodGet, path, annSigned)
			if response.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d %q, want 404", path, response.Code, response.Body)
				continue
			}
			run.wantContract(path, response)
			if !strings.Contains(response.Body.String(), named) {
				t.Errorf("GET %s = %q, want it to name %s", path, response.Body, named)
			}
		}
	})
}

// The page of a Work Item has an address of its own, to which every mirrored entry
// links when the UI has an address (UI-Q17, Q43): Ann writes in Omnigrex, and the
// comment on the Linked Issue links to a page that the listener serves with the
// application.
func TestAMirroredEntryLinksToThePage(t *testing.T) {
	t.Parallel()
	const address, index = "https://omnigrex.example", "<!doctype html><title>The built application</title>"
	mirrorScenario(t, "a-mirrored-entry-links-to-the-page", workflowFile(nativeWorkflow), address, func(t *testing.T, mirror *mirrorRun) {
		run := &pageRun{uiRun: &uiRun{mirror}}
		run.create()
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
		run.Step()
		run.must(run.core.PostMessage(t.Context(), ann, "W-1", "Keep it short."))
		run.Step()
		comments := run.mirrored(number)
		link := regexp.MustCompile(regexp.QuoteMeta(address) + `(/[^\s)]+)`).FindStringSubmatch(strings.Join(comments, "\n"))
		if link == nil {
			t.Fatalf("Omnigrex's comments on the Issue are %q, want one with a link to W-1", comments)
		}
		built := fstest.MapFS{"index.html": {Data: []byte(index)}}
		if response := run.request(proxied, built, http.MethodGet, link[1], annSigned); response.Code != http.StatusOK || response.Body.String() != index {
			t.Errorf("GET %s, to which the comment links, = %d %q, want 200 with the application (UI-Q17)", link[1], response.Code, response.Body)
		}
	})
}
