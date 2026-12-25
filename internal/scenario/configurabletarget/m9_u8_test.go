package configurabletarget_test

// M9 slice U8: the whole way from creating a Work Item to its merge, through the
// API as the page uses it.
//
// Every single operation has its scenarios in the files of the slices U1 to U7.
// Here the keys, the commit of a Review, the Workflows, and the actions are those
// that the API offered just before, and never made up.

import (
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// wayRun is a pageRun whose people start work and then move it on, and of which
// it is known what the Turns used so far.
type wayRun struct {
	*pageRun
	starting *startRun
	moving   *movingRun
	total    shownUsage
	stages   map[string]shownUsage
	// uninvolved tells that Ann neither did nor wrote anything on W-1 yet.
	uninvolved bool
}

func newWayRun(run *pageRun) *wayRun {
	return &wayRun{pageRun: run, starting: &startRun{run}, moving: &movingRun{run}, stages: map[string]shownUsage{}}
}

// proxiedAnn is Ann as annSigned has her.
var proxiedAnn = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: ann.Name, ExternalID: annSigned["Remote-User"]}

// oneCall is what each Turn of the scenarios uses: one call that costs a quarter.
var oneCall = tokens{Input: 100, Output: 20, CacheRead: 30, CacheWrite: 4}

// works is a Turn of the Stage stage, which uses oneCall and then makes intents.
func (run *wayRun) works(profile, stage string, intents ...scriptedagent.Intent) {
	add := func(used shownUsage) shownUsage {
		calls := used.Input/oneCall.Input + 1
		return ofOneModel(solModel, fmt.Sprintf("%.2f", 0.25*float64(calls)), tokens{
			Input: calls * oneCall.Input, Output: calls * oneCall.Output, CacheRead: calls * oneCall.CacheRead, CacheWrite: calls * oneCall.CacheWrite,
		})
	}
	run.total, run.stages[stage] = add(run.total), add(run.stages[stage])
	run.Script(profile, append([]scriptedagent.Intent{finished(uuid.NewString(), solModel, "0.25", oneCall)}, intents...)...)
}

// tells checks that everything a person can look at tells the same of W-1 now:
// the overview and the page have it in state with activeStage, "" for none, the
// timeline holds what happened, the usage is that of the Turns so far, and the
// inbox has it exactly when it needs a person, for the last entry of kind needed
// in the timeline, "" when it needs nobody.
func (run *wayRun) tells(state, activeStage, needed string) {
	run.t.Helper()
	page, served := run.page(state)
	if !served {
		run.t.FailNow()
	}
	if page.WorkItem.ActiveStage != activeStage {
		run.t.Errorf("W-1 is %s in the Stage %q, want %q (UI-Q23)", state, page.WorkItem.ActiveStage, activeStage)
	}
	run.wantTimeline(page.Timeline)
	run.wantItemUsage("W-1", state, run.total, run.stages)
	var spent struct {
		Repositories []struct {
			Usage shownUsage `json:"usage"`
		} `json:"repositories"`
	}
	if run.read(proxied, usagePath, annSigned, &spent); len(spent.Repositories) != 1 {
		run.t.Errorf("the usage tells of %d repositories, want one", len(spent.Repositories))
	} else {
		run.wantUsage("the repository", &spent.Repositories[0].Usage, run.total)
	}
	for query, listed := range map[string]bool{"": needed != "", "?involving_me=true": needed != "" && !run.uninvolved} {
		waiting, waits := run.inboxOf(proxiedAnn, query)["W-1"]
		switch {
		case waits != listed:
			run.t.Errorf("the inbox%s has W-1, which is %s: %t, want %t (UI-Q18, Q22)", query, state, waits, listed)
		case waits:
			last := page.Timeline[lastOf(run, page.Timeline, needed)]
			if waiting.WorkItem != page.WorkItem || len(waiting.Needed) != 1 || !reflect.DeepEqual(last, waiting.Needed[0].timelineEntry) {
				run.t.Errorf("the inbox%s has %+v, want W-1 as on its page, %+v, with\n%s", query, waiting, page.WorkItem, describedTimeline([]timelineEntry{last}))
			}
		}
	}
}

// lastOf is the index of the last entry of kind in timeline.
func lastOf(run *wayRun, timeline []timelineEntry, kind string) int {
	run.t.Helper()
	for index, entry := range slices.Backward(timeline) {
		if entry.Kind == kind {
			return index
		}
	}
	run.t.Fatalf("the timeline has no %s:\n%s", kind, describedTimeline(timeline))
	return -1
}

// ui-only-delivery-reaches-merge (UI-Q3, Q9, Q10, Q12, Q14, Q22, Q23, Q25, Q30,
// Q34, Q40, Q47): GitHub collaboration is off, and Ann delivers a change in
// Omnigrex. She creates a Work Item with the shipped development Workflow, answers
// the round of the Developer, resumes the Human Handoff with a note, and approves
// the Change Proposal, which bob merges on the Code Host. Omnigrex closes W-1.
//
// At every step the inbox, the overview, the page, the timeline, and the usage
// tell the same. No Issue was read or written, and no label.
func TestUIOnlyDeliveryReachesMerge(t *testing.T) {
	t.Parallel()
	const (
		asked   = "Asked about the greeting."
		reason  = "The licence needs a decision."
		note    = "CC0 it is."
		added   = "Added the greeting."
		right   = "The greeting is right."
		praised = "Just what I asked for."
	)
	startScenario(t, "ui-only-delivery-reaches-merge", shippedFiles(t), uiAddress, func(t *testing.T, started *startRun) {
		run := newWayRun(started.pageRun)
		run.must(run.observed.Restart(func(deployment *scenario.Deployment) { deployment.GitHubCollaborationOff = true }))
		run.Step()

		run.starting.wantOffered("at the start", widgetsName)
		if offered := run.request(proxied, nil, http.MethodGet, workflowsPath+"?repository="+widgetsName, annSigned).Body.String(); !strings.Contains(offered, `"name":"`+developmentFlow+`"`) {
			t.Fatalf("the Workflows offered are %s, want %s among them (UI-Q38)", offered, developmentFlow)
		}

		run.works(baseline.Developer, "development", askRound(t, greetingRound), scriptedagent.Finish("needs_input", asked))
		item := greeting
		item.Workflow = developmentFlow
		run.starting.wantAccepted("starting the delivery", run.starting.creates(item, "W-1").Start, byAnn)
		run.Step()
		run.happened(
			timelineEntry{Kind: "human_action", Author: byAnn, Text: developmentFlow},
			timelineEntry{Kind: "attempt_started", Attempt: 1},
			timelineEntry{Kind: "stage_started", Stage: "development"},
			roundOf("R1", greetingRound),
			timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: "development", Outcome: "needs_input", Text: asked},
		)
		run.tells("waiting_for_input", "development", "question_round")
		if !run.asked("W-1")["R1"] {
			t.Error("the round R1 is not open, want Ann to be able to answer it")
		}

		run.passes(step)
		answers := []questionAnswer{{Question: "q-language", Option: "pl"}, {Question: "q-file", Text: "Call it welcome.txt."}}
		run.works(baseline.Developer, "development", scriptedagent.AssessInputUnresolved("Read the answer."), scriptedagent.Finish("blocked", reason))
		run.accepts(written(proxiedAnn, toAnswer, uuid.NewString(), map[string]any{"target": "R1", "answers": answers}), proxiedAnn)
		run.Step()
		run.attemptsIn(repository.AttemptHumanHandoff)
		run.happened(
			timelineEntry{Kind: "answer", Author: byAnn, Reference: "A1", Target: "R1", Answers: answers},
			timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: "development", Outcome: "blocked", Text: reason},
			timelineEntry{Kind: "stage_ended", Stage: "development"},
			timelineEntry{Kind: "human_handoff", Author: byOmnigrex, Attempt: 1, Cause: "blocked", Text: reason},
		)
		run.tells("human_handoff", "", "human_handoff")

		run.passes(step)
		run.works(baseline.Developer, "development", scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("published", added))
		run.moving.wantAccepted("resume with a note", run.moving.clicks(actingAnn, run.moving.sees("resume"), note), actingAnn)
		wantSaid(t, run.moving.latestPromptOf(baseline.Developer), note, ann.Name)
		pull := run.moving.proposal()
		wantNamed(t, pull, "W-1")
		run.happened(
			timelineEntry{Kind: "human_action", Author: byAnn, Text: "development"},
			timelineEntry{Kind: "message", Author: byAnn, Text: note},
			timelineEntry{Kind: "attempt_started", Attempt: 2},
			timelineEntry{Kind: "stage_started", Stage: "development"},
			timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: "development", Outcome: "published", Text: added},
			timelineEntry{Kind: "stage_ended", Stage: "development"},
			timelineEntry{Kind: "stage_started", Stage: "ci"},
		)
		run.tells("running", "ci", "")

		run.works(baseline.Reviewer, "review", scriptedagent.Finish("approved", right))
		run.SetCheckRun(pull.Head.SHA, baseline.CheckName, "completed", "success")
		run.passes(baseline.CIPollInterval)
		run.Step()
		run.attemptsIn(repository.AttemptHumanHandoff, repository.AttemptCompleted)
		run.happened(
			timelineEntry{Kind: "outcome", Author: byOmnigrex, Stage: "ci", Outcome: "passed"},
			timelineEntry{Kind: "stage_ended", Stage: "ci"},
			timelineEntry{Kind: "stage_started", Stage: "review"},
			timelineEntry{Kind: "review", Author: byReviewer, Text: right, Review: &shownReview{Verdict: "approved", Commit: pull.Head.SHA}},
			timelineEntry{Kind: "outcome", Author: byReviewer, Stage: "review", Outcome: "approved", Text: right},
			timelineEntry{Kind: "stage_ended", Stage: "review"},
			timelineEntry{Kind: "attempt_completed", Attempt: 2},
		)
		run.tells("completed", "", "outcome")

		run.passes(step)
		review := givenReview{Verdict: "approved", Text: praised, Commit: run.moving.offered().ReviewCommit}
		run.moving.wantAccepted("Ann's Review", run.moving.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		run.happened(timelineEntry{Kind: "review", Author: byAnn, Text: praised, Review: &shownReview{Verdict: "approved", Commit: pull.Head.SHA}})
		run.tells("completed", "", "outcome")

		run.passes(step)
		run.must(run.GitHub().MergePullRequest(run.bob, pull.Number))
		run.Step()
		run.happened(
			timelineEntry{Kind: "human_action", Author: onTheCodeHost("bob"), Text: "Merged"},
		)
		run.tells("closed", "", "")

		shipped := &shippedRun{settingRun: &settingRun{creatingRun: &creatingRun{&lifecycleRun{started.mirrorRun}}}}
		shipped.wantGitHubWithoutIssues()
		shipped.wantNothingLeft("W-1")
		run.starting.wantNothingPersonalLogged()
	})
}

// issue-born-work-continues-in-ui (UI-Q3, Q5, Q6, Q7, Q10, Q11, Q12, Q14, Q17,
// Q33, Q43): alice wrote an Issue, and bob's label starts the shipped
// planned-development Workflow on it. From there on Ann and Carl work in Omnigrex:
// an answer, a comment, a resumed Human Handoff, an instruction, the declared
// action replan, closing, and reopening. Bob goes on writing on the Issue.
//
// Each thing stands once in the timeline, under the name of the person or the
// login on the Code Host, and once on the Issue, under the display name and with a
// link to the Work Item. The Issue is closed and open with the Work Item.
func TestIssueBornWorkContinuesInUI(t *testing.T) {
	t.Parallel()
	const (
		asked    = "Asked about the greeting."
		aside    = "I would like it short."
		request  = "Please keep the old greeting, too."
		reason   = "The licence needs a decision."
		note     = "CC0 it is."
		order    = "Plan for one file only."
		first    = "# Greeting\n\nWrite greeting.txt."
		feedback = "Say where the link goes."
		wish     = "Take what bob wrote into account."
		// published starts what the shipped Workflow comments once there is a plan.
		published = "The plan is in the description."
		second    = "# Greeting\n\nWrite greeting.txt and link it."
	)
	startScenario(t, "issue-born-work-continues-in-ui", shippedFiles(t), uiAddress, func(t *testing.T, started *startRun) {
		run := newWayRun(started.pageRun)
		run.uninvolved = true
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		var onIssue []func(comment string) string
		mirrors := func(checks ...func(comment string) string) {
			t.Helper()
			onIssue = append(onIssue, checks...)
			wantComments(t, run.mirrored(number), onIssue...)
		}
		byBob := func(text string) timelineEntry {
			t.Helper()
			comment := run.commented(run.bob, number, text)
			run.Step()
			return timelineEntry{Kind: "message", Author: onTheCodeHost("bob"), Text: text, URL: comment.HTMLURL}
		}
		byPlanner := &timelineAuthor{Kind: "agent", Name: planner}
		round := func(reference string) timelineEntry {
			entry := roundOf(reference, greetingRound[:1])
			entry.Author = byPlanner
			return entry
		}

		// commented is the last comment of the Workflow, which goes on in its own words.
		commented := func(text string) timelineEntry {
			t.Helper()
			said := run.moving.entriesBy("message", *byOmnigrex)
			if len(said) == 0 || !strings.HasPrefix(said[len(said)-1].Text, text) {
				t.Fatalf("Omnigrex said\n%s\nwant %q last", describedTimeline(said), text)
			}
			return timelineEntry{Kind: "message", Author: byOmnigrex, Text: said[len(said)-1].Text}
		}

		run.works(planner, "planning", askRound(t, greetingRound[:1]), scriptedagent.Finish("needs_input", asked))
		run.bind(run.GitHub(), number, bindingLabelOf(plannedFlow))
		run.happened(
			timelineEntry{Kind: "human_action", Author: onTheCodeHost("bob"), Text: plannedFlow},
			timelineEntry{Kind: "attempt_started", Attempt: 1},
			timelineEntry{Kind: "stage_started", Stage: "planning"},
			round("R1"),
			timelineEntry{Kind: "outcome", Author: byPlanner, Stage: "planning", Outcome: "needs_input", Text: asked},
		)
		run.tells("waiting_for_input", "planning", "question_round")
		run.starting.wantMirror("W-1", number)
		mirrors(holds(greetingRound[0].Body, "R1"))

		run.passes(step)
		run.accepts(written(proxiedAnn, toComment, uuid.NewString(), map[string]string{"text": aside}), proxiedAnn)
		run.uninvolved = false
		run.Step()
		run.happened(timelineEntry{Kind: "message", Author: byAnn, Text: aside})
		run.passes(step)
		run.happened(byBob(request))
		run.tells("waiting_for_input", "planning", "question_round")
		mirrors(saidBy(ann, aside, uiAddress))

		run.passes(step)
		run.works(planner, "planning", scriptedagent.AssessInputUnresolved("Read the answer."), scriptedagent.Finish("blocked", reason))
		answers := []questionAnswer{{Question: "q-language", Option: "pl"}}
		run.accepts(written(proxiedAnn, toAnswer, uuid.NewString(), map[string]any{"target": "R1", "answers": answers}), proxiedAnn)
		run.Step()
		wantSaid(t, run.moving.latestPromptOf(planner), request, "bob")
		run.happened(
			timelineEntry{Kind: "answer", Author: byAnn, Reference: "A1", Target: "R1", Answers: answers},
			timelineEntry{Kind: "outcome", Author: byPlanner, Stage: "planning", Outcome: "blocked", Text: reason},
			timelineEntry{Kind: "stage_ended", Stage: "planning"},
			timelineEntry{Kind: "human_handoff", Author: byOmnigrex, Attempt: 1, Cause: "blocked", Text: reason},
		)
		run.tells("human_handoff", "", "human_handoff")
		linked := holds("**"+ann.Name+"** in Omnigrex:", "R1", "Polish with diacritics", uiAddress+"/work-items/W-1")
		mirrors(linked, holds("needs a human", reason))

		run.passes(step)
		run.works(planner, "planning", askRound(t, greetingRound[:1]), scriptedagent.Finish("needs_input", asked))
		run.moving.wantAccepted("resume with a note", run.moving.clicks(actingCarl, run.moving.sees("resume"), note), actingCarl)
		run.happened(
			timelineEntry{Kind: "human_action", Author: &actingCarl.author, Text: "planning"},
			timelineEntry{Kind: "message", Author: &actingCarl.author, Text: note},
			timelineEntry{Kind: "attempt_started", Attempt: 2},
			timelineEntry{Kind: "stage_started", Stage: "planning"},
			round("R2"),
			timelineEntry{Kind: "outcome", Author: byPlanner, Stage: "planning", Outcome: "needs_input", Text: asked},
		)
		run.tells("waiting_for_input", "planning", "question_round")
		mirrors(didBy(carl, "resume"), saidBy(carl, note, uiAddress), holds(greetingRound[0].Body, "R2"))

		run.passes(step)
		run.works(planner, "planning", scriptedagent.AssessInputUnresolved("Read the instruction."), planned(first))
		run.accepts(written(proxiedAnn, toSteer, uuid.NewString(), map[string]string{"text": order}), proxiedAnn)
		run.Step()
		run.happened(
			timelineEntry{Kind: "steering", Author: byAnn, Reference: "A2", Text: order},
			timelineEntry{Kind: "stage_output", Author: byPlanner, Stage: "planning", Outcome: "planned", PlanRevision: "P1"},
			commented(published),
			timelineEntry{Kind: "outcome", Author: byPlanner, Stage: "planning", Outcome: "planned", Text: "Planned the work."},
			timelineEntry{Kind: "stage_ended", Stage: "planning"},
		)
		run.tells("idle", "", "outcome")
		mirrors(saidBy(ann, order, uiAddress), holds(published))
		if issue := run.issue(number); !strings.HasPrefix(issue.Body, first) {
			t.Errorf("the Issue has the body\n%s\nwant the plan (UI-Q5)", issue.Body)
		}

		run.passes(step)
		run.happened(byBob(feedback))
		run.passes(step)
		run.works(planner, "planning", planned(second))
		run.moving.wantAccepted("replan", run.moving.clicks(actingAnn, run.moving.sees("replan"), wish), actingAnn)
		wantSaid(t, run.moving.latestPromptOf(planner), wish, ann.Name)
		wantSaid(t, run.moving.latestPromptOf(planner), feedback, "bob")
		run.happened(
			timelineEntry{Kind: "human_action", Author: byAnn, Text: wish},
			timelineEntry{Kind: "stage_started", Stage: "planning"},
			timelineEntry{Kind: "stage_output", Author: byPlanner, Stage: "planning", Outcome: "planned", PlanRevision: "P2"},
			commented(published),
			timelineEntry{Kind: "outcome", Author: byPlanner, Stage: "planning", Outcome: "planned", Text: "Planned the work."},
			timelineEntry{Kind: "stage_ended", Stage: "planning"},
		)
		run.tells("idle", "", "outcome")
		mirrors(didBy(ann, "replan"), holds(published))

		run.passes(step)
		run.moving.wantAccepted("close", run.moving.clicks(actingCarl, run.moving.sees("close"), ""), actingCarl)
		run.happened(
			timelineEntry{Kind: "human_action", Author: &actingCarl.author, Text: "Closed"},
			timelineEntry{Kind: "attempt_cancelled", Attempt: 2},
		)
		run.tells("closed", "", "")
		mirrors(didBy(carl, "closed"))
		if state := run.issue(number).State; state != "closed" {
			t.Errorf("the Issue is %s after Carl closed W-1, want it closed (UI-Q5)", state)
		}

		run.passes(step)
		run.moving.wantAccepted("reopen", run.moving.clicks(actingAnn, run.moving.sees("reopen"), ""), actingAnn)
		run.happened(timelineEntry{Kind: "human_action", Author: byAnn, Text: "Reopened"})
		run.tells("dormant", "", "")
		mirrors(didBy(ann, "reopened"))
		if state := run.issue(number).State; state != "open" {
			t.Errorf("the Issue is %s after Ann reopened W-1, want it open (UI-Q5)", state)
		}

		// Nothing is told later, when what Omnigrex wrote comes back from GitHub.
		settle(run.Run)
		mirrors()
		if texts := run.item(1).Texts; len(texts) != 3 || texts[2].Description != second {
			t.Errorf("W-1 has the texts %+v, want alice's, and the two plans once each (UI-Q5)", texts)
		}
	})
}

var webAddress = regexp.MustCompile(`https?://[^\s)>\]"]+`)

// onGitHub are all texts of the Issues and pull requests of the repository.
func (run *wayRun) onGitHub() []string {
	run.t.Helper()
	projection, texts := run.GitHub().Projection(), []string{}
	comments := func(number int) {
		for _, comment := range run.commentsOn(number) {
			texts = append(texts, comment.Body)
		}
	}
	for _, issue := range projection.Issues {
		texts = append(texts, run.issue(issue.Number).Title, run.issue(issue.Number).Body)
		comments(issue.Number)
	}
	for _, pull := range run.pullRequestsOf(run.GitHub(), scenario.Repository) {
		texts = append(texts, pull.Title, pull.Body)
		comments(pull.Number)
		reviews, err := reviewsOf(run.t, run.Run, pull.Number)
		run.must(err)
		for _, review := range reviews {
			texts = append(texts, review.Body)
		}
	}
	return texts
}

// no-link-without-ui-address (UI-Q16, Q17, Q26, Q43): Ann has an Issue created
// with her Work Item, starts the shipped development Workflow, answers its round,
// comments, resumes it with a note, and approves the Change Proposal. All of that
// reaches GitHub. Without the address of the UI, no text there links to anything
// but GitHub. With it, the Issue, and each comment that has what Ann did or said,
// has one link, which leads to W-1: the listener serves the application there.
//
// The record has a link to the Work Item only. That the page opens at the round or
// the entry which an address names is checked in the browser
// (ui/browser/navigation.spec.ts).
func TestNoLinkWithoutUIAddress(t *testing.T) {
	t.Parallel()
	const index = "<!doctype html><title>The built application</title>"
	for name, address := range map[string]string{"without an address": "", "with an address": uiAddress} {
		startScenario(t, "no-link-without-ui-address/"+name, shippedFiles(t), address, func(t *testing.T, started *startRun) {
			run := newWayRun(started.pageRun)
			run.Step()
			run.Script(baseline.Developer, askRound(t, greetingRound), scriptedagent.Finish("needs_input", "Asked about the greeting."))
			item := greeting
			item.Workflow, item.Mirror = developmentFlow, true
			run.starting.wantAccepted("starting the delivery", run.starting.creates(item, "W-1").Start, byAnn)
			run.Step()
			run.starting.wantMirror("W-1", 1)

			run.accepts(written(proxiedAnn, toComment, uuid.NewString(), map[string]string{"text": "I would like it short."}), proxiedAnn)
			run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."), scriptedagent.Finish("blocked", "The licence needs a decision."))
			answers := []questionAnswer{{Question: "q-file", Text: "Call it welcome.txt."}}
			run.accepts(written(proxiedAnn, toAnswer, uuid.NewString(), map[string]any{"target": "R1", "answers": answers}), proxiedAnn)
			run.Step()
			run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("published", "Added the greeting."))
			run.moving.wantAccepted("resume with a note", run.moving.clicks(actingAnn, run.moving.sees("resume"), "CC0 it is."), actingAnn)
			pull := run.moving.proposal()
			run.Script(baseline.Reviewer, scriptedagent.Finish("approved", "The greeting is right."))
			run.decideCI(pull, "success")
			review := givenReview{Verdict: "approved", Text: "Just what I asked for.", Commit: run.moving.offered().ReviewCommit}
			run.moving.wantAccepted("Ann's Review", run.moving.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
			run.page("completed")

			var ofAnn, links int
			for _, text := range run.onGitHub() {
				if strings.HasPrefix(text, "**"+ann.Name+"** in Omnigrex") {
					ofAnn++
				}
				for _, link := range webAddress.FindAllString(text, -1) {
					if strings.HasPrefix(link, "https://github.com/") {
						continue
					}
					links++
					path, leads := strings.CutPrefix(link, address)
					if address == "" || !leads {
						t.Errorf("GitHub links to %s, want links to the UI only, and only when it has an address, %q (UI-Q43):\n%s", link, address, text)
						continue
					}
					built := fstest.MapFS{"index.html": {Data: []byte(index)}}
					if response := run.request(proxied, built, http.MethodGet, path, annSigned); path != "/work-items/W-1" || response.Code != http.StatusOK || response.Body.String() != index {
						t.Errorf("GitHub links to %s, where the UI answers %d, want the page of W-1 (UI-Q17)", link, response.Code)
					}
				}
				if address == "" && strings.Contains(text, "in Omnigrex](") {
					t.Errorf("GitHub shows a link to the UI, which has no address (UI-Q43):\n%s", text)
				}
			}
			// The start, the comment, the answer, the resumption, its note, and the Review.
			if ofAnn != 6 {
				t.Errorf("GitHub has %d comments of what Ann did and said, want 6 (UI-Q33):\n%s", ofAnn, strings.Join(run.onGitHub(), "\n---\n"))
			}
			if want := ofAnn + 1; address != "" && links != want {
				t.Errorf("GitHub has %d links to the UI, want one in the Issue and in each comment of Ann's, %d (UI-Q16, Q17):\n%s", links, want, strings.Join(run.onGitHub(), "\n---\n"))
			}
		})
	}
}
