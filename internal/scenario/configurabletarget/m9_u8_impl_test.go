package configurabletarget_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/ui"
)

// What a person is told before and after an action, so that none of them seems to
// do nothing (M9 slice U8).

type reviewStart struct {
	Verdict string `json:"verdict"`
	Stage   string `json:"stage"`
	Warning string `json:"warning"`
	Note    string `json:"note"`
	Reason  string `json:"reason"`
}

type listedAction struct {
	Kind, Name, Reason, Warning, Note string
	Admissible, Merged                bool
}

// reads is what the API lists of W-1 beside its actions.
func (run *movingRun) reads() (listed struct {
	Actions      []listedAction `json:"actions"`
	ReviewStarts []reviewStart  `json:"review_starts"`
	ReviewUnread string         `json:"review_unread"`
}) {
	run.t.Helper()
	response := run.request(proxied, nil, http.MethodGet, actionsPath, annSigned)
	run.wantAnswer(http.MethodGet, actionsPath, response, http.StatusOK)
	run.must(json.Unmarshal(response.Body.Bytes(), &listed))
	return listed
}

// submits gives a Review with verdict of the commit that the API offers, and returns
// which Stage it waits for and whether a new commit drops it.
func (run *movingRun) submits(verdict string) (waitsFor string, dropped bool) {
	run.t.Helper()
	response := run.sends(reviewsPath, withKey(actingAnn, uuid.NewString()), givenReview{Verdict: verdict, Text: "Shorten it.", Commit: run.offered().ReviewCommit})
	return run.queued(reviewsPath, response)
}

// queued is what the accepted response of path tells of the Stage that it waits for.
func (run *movingRun) queued(path string, response *httptest.ResponseRecorder) (waitsFor string, dropped bool) {
	run.t.Helper()
	run.wantAnswer(http.MethodPost, path, response, http.StatusOK)
	var decided struct {
		Accepted bool   `json:"accepted"`
		WaitsFor string `json:"waits_for"`
		Dropped  bool   `json:"dropped_on_new_commit"`
	}
	run.must(json.Unmarshal(response.Body.Bytes(), &decided))
	if !decided.Accepted {
		run.t.Fatalf("%s was refused: %s", path, response.Body)
	}
	return decided.WaitsFor, decided.Dropped
}

// wantReviewStarts checks what the API tells that a Review with each verdict starts,
// approved, changes_requested, and commented:
// a Stage, or nothing for a reason that holds what is wanted.
func (run *movingRun) wantReviewStarts(when string, want ...reviewStart) {
	run.t.Helper()
	listed := run.reads()
	for index := range want {
		want[index].Verdict = []string{"approved", "changes_requested", "commented"}[index]
		if index < len(listed.ReviewStarts) && want[index].Reason != "" && strings.Contains(listed.ReviewStarts[index].Reason, want[index].Reason) {
			want[index].Reason = listed.ReviewStarts[index].Reason
		}
	}
	if !reflect.DeepEqual(listed.ReviewStarts, want) {
		run.t.Errorf("%s the Reviews start %+v, want %+v", when, listed.ReviewStarts, want)
	}
}

// Before Ann gives a Review, the API tells which verdict starts a Stage of the
// Workflow and why another one starts none, and the Review does just that.
func TestAReviewTellsBeforeWhatItStarts(t *testing.T) {
	t.Parallel()
	nothing := func(reason string) reviewStart { return reviewStart{Reason: reason} }
	movingScenario(t, "a-review-tells-before-what-it-starts", movingFiles(actedWorkflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.wantReviewStarts("while the work is idle",
			nothing("no Stage of the Workflow `delivery` starts for a Review that approves"),
			reviewStart{Stage: "respond"},
			nothing("no Stage of the Workflow `delivery` starts for a Review that only comments"))

		gives := func(verdict string) {
			t.Helper()
			review := givenReview{Verdict: verdict, Text: "Shorten it.", Commit: run.offered().ReviewCommit}
			run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		}
		turns := len(run.AgentTurns())
		gives("approved")
		if started := len(run.AgentTurns()) - turns; started != 0 {
			t.Errorf("a Review that starts nothing started %d Turns", started)
		}
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		gives("changes_requested")
		if started := len(run.AgentTurns()) - turns; started != 1 {
			t.Errorf("a Review that starts a Stage started %d Turns, want one", started)
		}

		run.attemptsIn(repository.AttemptHumanHandoff)
		run.wantReviewStarts("in Human Handoff",
			nothing("no Stage of the Workflow"),
			nothing("the work is in Human Handoff, and a Review that requests changes does not start it again"),
			nothing("no Stage of the Workflow"))

		run.acts(configurabletarget.ActionClose, "", "")
		run.wantReviewStarts("closed", nothing("the Work Item is closed"), nothing("the Work Item is closed"), nothing("the Work Item is closed"))
	})
	limited := strings.Replace(actedWorkflow, "    inputs: [change_proposal, review]\n", "    inputs: [change_proposal, review]\n    max_activations_per_attempt: 1\n", 1)
	movingScenario(t, "a-review-tells-that-it-hands-off", movingFiles(limited), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		review := givenReview{Verdict: "changes_requested", Text: "Shorten it.", Commit: run.offered().ReviewCommit}
		run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		run.wantReviewStarts("after the only run of the Stage", nothing("no Stage of the Workflow"),
			reviewStart{Warning: "the Stage `respond` used up its runs in this Attempt, so this moves the work to Human Handoff."},
			nothing("no Stage of the Workflow"))
	})
}

// An action that is accepted while the Stage of another one waits is queued, which
// the answer tells with that Stage. One that starts at once tells of none, and nor
// does the repetition of one, which changes nothing.
func TestAnActionTellsWhichStageItWaitsFor(t *testing.T) {
	t.Parallel()
	movingScenario(t, "an-action-tells-which-stage-it-waits-for", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		clicks := func(action offeredAction) string {
			t.Helper()
			path := actionsPath + "/" + action.Name
			response := run.sends(path, withKey(actingAnn, action.Key), map[string]string{})
			run.wantAnswer(http.MethodPost, path, response, http.StatusOK)
			var decided struct {
				Accepted bool   `json:"accepted"`
				WaitsFor string `json:"waits_for"`
			}
			run.must(json.Unmarshal(response.Body.Bytes(), &decided))
			if !decided.Accepted {
				t.Errorf("the action %s was refused: %s", action.Name, response.Body)
			}
			return decided.WaitsFor
		}
		run.begins(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		queued := run.sees("polish")
		if stage := clicks(queued); stage != "look" {
			t.Errorf("polish waits for %q while the Stage look waits for an answer, want look", stage)
		}
		if stage := clicks(queued); stage != "" {
			t.Errorf("polish, clicked again, waits for %q, want nothing told of the first click", stage)
		}
		run.acts(configurabletarget.ActionClose, "", "")
		run.acts(configurabletarget.ActionReopen, "", "")
		run.looks()
		if stage := clicks(run.sees("revisit")); stage != "" {
			t.Errorf("revisit starts at once and waits for %q, want nothing", stage)
		}
	})
}

// The API tells at which Stage a resume starts a new Attempt: at the one that
// stopped after a Human Handoff, and at the first one after a completed Attempt.
func TestAResumeTellsItsStage(t *testing.T) {
	t.Parallel()
	for state, intent := range map[string]scriptedagent.Intent{
		"human_handoff": scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."),
		"completed":     scriptedagent.Finish("finished", "Finished the greeting."),
	} {
		movingScenario(t, "a-resume-tells-its-stage "+state, movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
			stage := map[string]string{"human_handoff": "polish", "completed": "look"}[state]
			if stage == "polish" {
				run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
				run.Script(baseline.Developer, intent)
				run.wantAccepted("polish", run.clicks(actingAnn, run.sees("polish"), ""), actingAnn)
			} else {
				run.begins(intent)
			}
			run.inState(state)
			var listed struct {
				Actions []struct {
					Kind  string `json:"kind"`
					Stage string `json:"stage"`
				} `json:"actions"`
			}
			run.read(proxied, actionsPath, annSigned, &listed)
			for _, action := range listed.Actions {
				if want := map[string]string{"resume": stage}[action.Kind]; action.Stage != want {
					t.Errorf("the action %s starts the Stage %q, want %q", action.Kind, action.Stage, want)
				}
			}
			run.looks()
			run.wantAccepted("resume", run.clicks(actingAnn, run.sees("resume"), ""), actingAnn)
			page, _ := run.page("idle")
			if started := page.Timeline[lastOf(&wayRun{pageRun: run.pageRun}, page.Timeline, "stage_started")]; started.Stage != stage {
				t.Errorf("the resume started the Stage %s, want %s", started.Stage, stage)
			}
		})
	}
}

// The page of a completed Work Item tells what becomes of it once a person merges
// its open Change Proposal, as its Definition says, and the timeline tells of the
// merge that it closed the Work Item, if it did.
func TestACompletedWorkItemTellsWhatTheMergeDoes(t *testing.T) {
	t.Parallel()
	const merged = "Merged the Change Proposal, which closes the Work Item."
	const finishing = "      finished:\n        kind: done\n        ends_attempt: true\n"
	open := strings.Replace(actionsWorkflow, "version: 1\n", "version: 1\nclose_on_merge: false\n", 1)
	for _, tc := range []struct{ workflow, after, state, told string }{
		{actionsWorkflow, "closes", "closed", merged},
		{open, "stays_open", "completed", ""},
	} {
		movingScenario(t, "a-completed-work-item-tells-what-the-merge-does "+tc.after, map[string]string{
			".omnigrex/workflows/delivery.yaml": strings.Replace(tc.workflow, "stages:\n", startedByHuman+"stages:\n", 1) + finishing,
		}, func(t *testing.T, run *movingRun) {
			wantAfterMerge := func(when, want string) {
				t.Helper()
				var page struct {
					AfterMerge string `json:"after_merge"`
				}
				if run.read(proxied, workItemsPath+"/W-1", annSigned, &page); page.AfterMerge != want {
					t.Errorf("%s the page tells that a merge %q, want %q", when, page.AfterMerge, want)
				}
			}
			wantAfterMerge("before the start", "")
			run.begins(scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("opened", "Added it."))
			run.inState("idle")
			wantAfterMerge("while the work is idle with an open Change Proposal", "")
			run.Script(baseline.Developer, scriptedagent.Hook(func(context.Context) error {
				wantAfterMerge("while an agent works on the open Change Proposal", "")
				return nil
			}), scriptedagent.Finish("finished", "Looked at it."))
			run.acts(configurabletarget.ActionDeclared, "revisit", "")
			run.inState("completed")
			wantAfterMerge("once it is completed", tc.after)

			run.must(run.GitHub().MergePullRequest(run.bob, run.proposal().Number))
			run.Step()
			run.inState(tc.state)
			wantAfterMerge("after the merge", "")
			var told string
			for _, entry := range run.entriesBy("human_action", *onTheCodeHost("bob")) {
				told += entry.Text
			}
			if told != tc.told {
				t.Errorf("the timeline tells of the merge %q, want %q", told, tc.told)
			}
		})
	}
}

// An action whose Stage used up its budget stays admissible (decision 0108), and the
// API tells before the click what it does then: it stops the Stage that waits and
// moves the work to Human Handoff, or it starts the Stage of on_limit_exhausted.
// Nothing of that is told of an action within its budget, or of one that starts a
// new Attempt, which has a budget of its own.
func TestAnActionOverItsBudgetTellsWhatItDoes(t *testing.T) {
	t.Parallel()
	limit := func(workflow, instructions string) string {
		stage := "    instructions: " + instructions + "\n    inputs: [work_item]\n    max_activations_per_attempt: "
		return v4Replace(t, workflow, stage+"9\n", stage+"1\n")
	}
	once := limit(limit(actionsWorkflow, "Polish the greeting."), "Look at the greeting once more.")
	once = v4Replace(t, once, "        input: required\n    outcomes:\n", "        input: required\n    outcomes:\n      needs_input:\n        kind: needs_human_input\n")
	routed := v4Replace(t, once, "    instructions: Polish the greeting.\n", "    instructions: Polish the greeting.\n    on_limit_exhausted: [{omnigrex_event: polish.exhausted}]\n")
	routed = v4Replace(t, routed, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: polish.exhausted\n")
	for name, tc := range map[string]struct {
		workflow, idle, waiting string
		handsOff                bool
	}{
		"without on_limit_exhausted": {once,
			"the Stage `polish` used up its runs in this Attempt, so this moves the work to Human Handoff.",
			"the Stage `polish` used up its runs in this Attempt, so this stops the Stage `translate`, which has not ended, and moves the work to Human Handoff.", true},
		"with on_limit_exhausted": {routed,
			"the Stage `polish` used up its runs in this Attempt, so this starts the Stage `look` in its place.",
			"the Stage `polish` used up its runs in this Attempt, so this starts the Stage `look` in its place.", false},
	} {
		workflow := v4Replace(t, tc.workflow, "  look:\n    profile: developer\n    instructions: Look at the Work Item.\n    inputs: [work_item]\n",
			"  look:\n    profile: developer\n    instructions: Look at the Work Item.\n    inputs: [work_item]\n    max_activations_per_attempt: 9\n")
		movingScenario(t, "an-action-over-its-budget-tells-what-it-does "+name, movingFiles(workflow), func(t *testing.T, run *movingRun) {
			wantWarning := func(when, name, want string) {
				t.Helper()
				var listed struct {
					Actions []struct {
						Name       string `json:"name"`
						Admissible bool   `json:"admissible"`
						Warning    string `json:"warning"`
					} `json:"actions"`
				}
				response := run.request(proxied, nil, http.MethodGet, actionsPath, annSigned)
				run.wantAnswer(http.MethodGet, actionsPath, response, http.StatusOK)
				run.must(json.Unmarshal(response.Body.Bytes(), &listed))
				for _, action := range listed.Actions {
					if action.Name != name {
						continue
					}
					if !action.Admissible || action.Warning != want {
						t.Errorf("%s the API lists %+v, want it admissible with the warning %q", when, action, want)
					}
					return
				}
				t.Errorf("%s the API does not list %s", when, name)
			}
			clicks := func(name, text string) {
				t.Helper()
				run.wantAccepted(name, run.clicks(actingAnn, run.sees(name), text), actingAnn)
			}
			run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
			wantWarning("within its budget", "polish", "")
			for _, name := range []string{"polish", "revisit"} {
				run.looks()
				clicks(name, "")
			}
			wantWarning("over its budget", "polish", tc.idle)
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
			clicks("translate", "Into Polish.")
			wantWarning("while another Stage waits", "polish", tc.waiting)
			clicks("polish", "")
			if !tc.handsOff {
				run.inState("waiting_for_input")
				return
			}
			run.attemptsIn(repository.AttemptHumanHandoff)
			wantWarning("in Human Handoff, where it starts a new Attempt", "revisit", "")
		})
	}
}

// A reopened Work Item whose Change Proposal was merged says of all that would work
// on it that further work needs a new Work Item (UI-Q55), and neither to resume it
// first nor that an agent reads something later.
func TestReopenedMergedWorkNeedsANewWorkItem(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"looked", baseline.OutcomeBlocked} {
		movingScenario(t, "reopened-merged-work-needs-a-new-work-item after "+outcome, movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
			run.begins(scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("opened", "Added it."))
			run.Script(baseline.Developer, scriptedagent.Finish(outcome, "Polished."))
			run.acts(configurabletarget.ActionDeclared, "polish", "")
			run.must(run.GitHub().MergePullRequest(run.bob, run.proposal().Number))
			run.Step()
			run.acts(configurabletarget.ActionReopen, "", "")

			const newWork = "Further work needs a new Work Item."
			var listed struct {
				Actions []struct{ Kind, Name, Reason string } `json:"actions"`
			}
			response := run.request(proxied, nil, http.MethodGet, actionsPath, annSigned)
			run.wantAnswer(http.MethodGet, actionsPath, response, http.StatusOK)
			run.must(json.Unmarshal(response.Body.Bytes(), &listed))
			told := 0
			for _, action := range listed.Actions {
				if action.Kind != "declared" && action.Kind != "resume" {
					continue
				}
				if told++; !strings.HasSuffix(action.Reason, newWork) {
					t.Errorf("the action %s%s is refused with %q, want the merge as the reason", action.Kind, action.Name, action.Reason)
				}
			}
			if told != 4 {
				t.Errorf("the API lists %d actions that work on the Work Item, want 4", told)
			}
			var page struct {
				SteeringRefusal string `json:"steering_refusal"`
			}
			const pagePath = workItemsPath + "/W-1"
			response = run.request(proxied, nil, http.MethodGet, pagePath, annSigned)
			run.wantAnswer(http.MethodGet, pagePath, response, http.StatusOK)
			if run.must(json.Unmarshal(response.Body.Bytes(), &page)); !strings.HasSuffix(page.SteeringRefusal, newWork) {
				t.Errorf("an instruction is refused with %q, want the merge as the reason", page.SteeringRefusal)
			}
		})
	}
}

// How a request that waits behind another Stage is lost, when it is of no commit, and
// when it is.
const (
	unlessItStops      = "unless the work ends or stops first."
	unlessItStopsOrNew = "unless the work ends or stops first or the Change Proposal has a new commit by then."
)

// queueWorkflow is actedWorkflow with the Stage fix, which may ask and which an action
// starts, a Stage that checks the Change Proposal, and one Review Stage whose used up
// runs start look.
var queueWorkflow = strings.NewReplacer(
	"    inputs: [change_proposal, review]\n", "    inputs: [change_proposal, review]\n    max_activations_per_attempt: 1\n    on_limit_exhausted: [{omnigrex_event: respond.exhausted}]\n",
	"      - omnigrex_action: again\n", "      - omnigrex_event: respond.exhausted\n      - omnigrex_action: again\n",
).Replace(actedWorkflow) + `  fix:
    profile: developer
    instructions: Fix the greeting.
    inputs: [work_item]
    triggers:
      - omnigrex_action: fix
        description: Fixes the greeting.
    outcomes:
      fixed:
        kind: done
      finished:
        kind: done
        ends_attempt: true
      blocked:
        kind: blocked
      needs_input:
        kind: needs_human_input
  ci:
    kind: github_checks
    checks: [{name: ci}]
    deadline: 60m
    triggers:
      - omnigrex_action: check
        description: Checks the Change Proposal.
    outcomes:
      passed: {}
      failed: {}
`

// A Review, and an action whose Stage evaluates the checks, are of one commit, so what
// they queue behind a Stage is dropped when a new commit comes first. The API tells that
// before and after the click, and the timeline tells of the drop.
func TestWhatIsQueuedForACommitTellsThatANewOneDropsIt(t *testing.T) {
	t.Parallel()
	const waits = " starts once the Stage `fix` has ended, "
	movingScenario(t, "what-is-queued-for-a-commit", movingFiles(queueWorkflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		noteOf := func(name string) string {
			t.Helper()
			for _, action := range run.reads().Actions {
				if action.Name == name {
					return action.Warning + action.Note
				}
			}
			t.Fatalf("the API does not list %s", name)
			return ""
		}
		if note := noteOf("check"); note != "" {
			t.Errorf("with nothing to wait for, check tells %q", note)
		}
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.acts(configurabletarget.ActionDeclared, "fix", "")
		if note := noteOf("check"); note != "the Stage `ci`"+waits+unlessItStopsOrNew {
			t.Errorf("check tells %q, want that a new commit drops it, too", note)
		}
		if note := noteOf("again"); note != "the Stage `look`"+waits+unlessItStops {
			t.Errorf("again, which is of no commit, tells %q, want that it is lost when the work ends", note)
		}
		run.wantReviewStarts("while fix waits", reviewStart{Reason: "no Stage of the Workflow"},
			reviewStart{Stage: "respond", Note: "the Stage `respond`" + waits + unlessItStopsOrNew}, reviewStart{Reason: "no Stage of the Workflow"})

		// The second one replaces the first, which the timeline does not tell.
		for range 2 {
			if stage, dropped := run.submits("changes_requested"); stage != "fix" || !dropped {
				t.Errorf("the Review waits for %q and is dropped on a new commit: %t, want fix and true", stage, dropped)
			}
		}
		check := run.sees("check")
		if stage, dropped := run.queued(actionsPath+"/check", run.sends(actionsPath+"/check", withKey(actingAnn, check.Key), map[string]string{})); stage != "fix" || !dropped {
			t.Errorf("check waits for %q and is dropped on a new commit: %t, want fix and true", stage, dropped)
		}
		run.Script(baseline.Developer, scriptedagent.AssessInput("In Polish."), scriptedagent.PublishChanges("Greet in Polish."), scriptedagent.Finish("fixed", "Fixed it."))
		answered, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ann, Key: "answer-1"})
		if run.must(err); !answered.Accepted {
			t.Fatalf("the answer = %+v, want it accepted", answered)
		}
		run.Step()
		var told []string
		page, _ := run.page("idle")
		for _, entry := range page.Timeline {
			if entry.Stage == "respond" || entry.Stage == "ci" {
				told = append(told, entry.Kind+" "+entry.Stage)
			}
		}
		if want := []string{"stage_dropped respond", "stage_dropped ci"}; !reflect.DeepEqual(told, want) {
			t.Errorf("the timeline tells %q of what was queued, want %q", told, want)
		}
	})
}

// When the used up runs of a Stage start another one in its place, that one waits, too,
// which the answer to a Review tells, and an action that a commit does not concern is
// never dropped.
func TestTheStageInPlaceOfAnotherWaits(t *testing.T) {
	t.Parallel()
	movingScenario(t, "the-stage-in-place-of-another-waits", movingFiles(queueWorkflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		if stage, dropped := run.submits("changes_requested"); stage != "" || dropped {
			t.Errorf("a Review that starts at once waits for %q, dropped on a new commit: %t", stage, dropped)
		}
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.acts(configurabletarget.ActionDeclared, "fix", "")
		run.wantReviewStarts("over the runs of respond", reviewStart{Reason: "no Stage of the Workflow"},
			reviewStart{Stage: "look", Warning: "the Stage `respond` used up its runs in this Attempt, so this starts the Stage `look` in its place.", Note: "the Stage `look` starts once the Stage `fix` has ended, " + unlessItStops},
			reviewStart{Reason: "no Stage of the Workflow"})
		if stage, dropped := run.submits("changes_requested"); stage != "fix" || dropped {
			t.Errorf("the Stage in place of respond waits for %q, dropped on a new commit: %t, want fix and false", stage, dropped)
		}
	})
}

// What waits behind a Stage that ends the Attempt or hands it off never starts, and the
// timeline tells so at the end. It tells nothing of a request that a newer one of its
// Stage replaced, and no more than the closing when a person closes the Work Item.
func TestWhatIsLostWhenTheWorkEndsOrStopsIsTold(t *testing.T) {
	t.Parallel()
	const lost = "stage_not_started look"
	for name, tc := range map[string]struct {
		outcome, state string
		want           []string
	}{
		"the Stage ends the Attempt": {"finished", "completed", []string{"stage_ended fix", lost, "attempt_completed "}},
		"the Stage is blocked":       {baseline.OutcomeBlocked, "human_handoff", []string{"stage_ended fix", lost}},
		"a person closes it":         {"", "closed", []string{"stage_ended fix", "attempt_cancelled "}},
	} {
		movingScenario(t, "what-is-lost-is-told when "+name, movingFiles(queueWorkflow), func(t *testing.T, run *movingRun) {
			run.proposes()
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
			run.acts(configurabletarget.ActionDeclared, "fix", "")
			for range 2 {
				again := run.sees("again")
				if stage, dropped := run.queued(actionsPath+"/again", run.sends(actionsPath+"/again", withKey(actingAnn, again.Key), map[string]string{})); stage != "fix" || dropped {
					t.Errorf("again waits for %q and is dropped on a new commit: %t, want fix and false", stage, dropped)
				}
			}
			turns := len(run.AgentTurns())
			if tc.outcome == "" {
				run.acts(configurabletarget.ActionClose, "", "")
			} else {
				run.Script(baseline.Developer, scriptedagent.AssessInput("In Polish."), scriptedagent.Finish(tc.outcome, "Fixed it."))
				answered, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In Polish.", By: ann, Key: "answer-1"})
				if run.must(err); !answered.Accepted {
					t.Fatalf("the answer = %+v, want it accepted", answered)
				}
				run.Step()
				turns++
			}
			if started := len(run.AgentTurns()) - turns; started != 0 {
				t.Errorf("%d Turns started after the end", started)
			}
			var told []string
			page, _ := run.page(tc.state)
			for _, entry := range page.Timeline {
				if entry.Kind == "stage_ended" && entry.Stage == "fix" || len(told) != 0 && entry.Author == nil {
					told = append(told, entry.Kind+" "+entry.Stage)
				}
			}
			if !reflect.DeepEqual(told, tc.want) {
				t.Errorf("from the end of fix the timeline tells %q, want %q", told, tc.want)
			}
		})
	}
}

// After the merge no agent reads a Review any more, whether the Work Item stays open,
// also with an active Attempt, is closed, or was reopened (UI-Q55), also before Omnigrex
// learns of the merge. The API tells why, never to reopen the Work Item first, and
// offers no action that starts an agent.
func TestAReviewAfterTheMergeIsReadByNobody(t *testing.T) {
	t.Parallel()
	keepsOpen := func(workflow string) string {
		return strings.Replace(workflow, "version: 1\n", "version: 1\nclose_on_merge: false\n", 1)
	}
	const newWork = "was merged, so no Stage works on it again. Further work needs a new Work Item."
	const unread = "the Change Proposal of the Work Item was merged, so no agent would read this. Further work needs a new Work Item."
	for name, tc := range map[string]struct {
		workflow, state          string
		learns, reopens, running bool
	}{
		"not known yet":                        {keepsOpen(actionsWorkflow), "completed", false, false, false},
		"stays open":                           {keepsOpen(actionsWorkflow), "completed", true, false, false},
		"closed":                               {actionsWorkflow, "closed", true, false, false},
		"reopened":                             {actionsWorkflow, "dormant", true, true, false},
		"not known yet while the work is idle": {keepsOpen(queueWorkflow), "idle", false, false, false},
		"while the work is idle":               {keepsOpen(queueWorkflow), "idle", true, false, false},
		"while an agent waits":                 {keepsOpen(queueWorkflow), "waiting_for_input", true, false, false},
		"while an agent runs":                  {keepsOpen(queueWorkflow), "running", true, false, true},
	} {
		movingScenario(t, "a-review-after-the-merge "+name, movingFiles(tc.workflow), func(t *testing.T, run *movingRun) {
			run.proposes()
			if unread := run.reads().ReviewUnread; unread != "" {
				t.Errorf("before the merge nobody reads a Review: %q", unread)
			}
			active := strings.Contains(tc.workflow, "  fix:\n")
			check := func() {
				run.must(run.GitHub().MergePullRequest(run.bob, run.proposal().Number))
				switch {
				case tc.running:
					run.must(run.StepOthers(t.Context()))
				case tc.learns:
					run.Step()
				}
				if tc.reopens {
					run.acts(configurabletarget.ActionReopen, "", "")
				}
				run.inState(tc.state)
				listed := run.reads()
				if listed.ReviewUnread != unread {
					t.Errorf("a Review is read by nobody because %q, want %q", listed.ReviewUnread, unread)
				}
				for _, start := range listed.ReviewStarts {
					if start.Stage != "" || start.Warning != "" || start.Note != "" || start.Reason == "" || start.Verdict == "changes_requested" && !strings.HasSuffix(start.Reason, newWork) {
						t.Errorf("a Review after the merge starts %+v, want nothing because of the merge", start)
					}
				}
				for _, action := range listed.Actions {
					works := action.Kind == "declared" || action.Kind == "resume" && !active
					if (tc.learns || active) && works && (action.Admissible || !action.Merged || !strings.HasSuffix(action.Reason, newWork)) {
						t.Errorf("the action %s%s is %+v, want it refused with the merge as the reason", action.Kind, action.Name, action)
					}
				}
				if !active || !tc.learns {
					return
				}
				var page struct {
					WorkItem struct {
						Merged bool `json:"merged"`
					} `json:"work_item"`
					Timeline []struct {
						Open bool `json:"open"`
					} `json:"timeline"`
					SteeringRefusal string `json:"steering_refusal"`
				}
				run.read(proxied, workItemsPath+"/W-1", annSigned, &page)
				if !page.WorkItem.Merged {
					t.Error("the page does not tell of the merge")
				}
				for _, entry := range page.Timeline {
					if entry.Open {
						t.Error("a question round waits for an answer that no agent goes on with")
					}
				}
				if page.SteeringRefusal != unread {
					t.Errorf("an instruction is refused with %q, want %q", page.SteeringRefusal, unread)
				}
				for _, input := range []configurabletarget.HumanAction{{Kind: configurabletarget.ActionAnswer, Target: "R1"}, {Kind: configurabletarget.ActionSteer}} {
					if input.Target != "" && tc.state != "waiting_for_input" {
						continue
					}
					input.Text, input.By, input.Key = "In Polish.", ann, string(input.Kind)+"-1"
					given, err := run.core.Act(t.Context(), "W-1", input)
					if run.must(err); given.Accepted || given.Reason != "Not queued: "+unread {
						t.Errorf("the input %s = %+v, want it refused with the merge as the reason", input.Kind, given)
					}
				}
				var inbox struct {
					Entries []struct {
						Needed []struct {
							Open bool `json:"open"`
						} `json:"needed"`
					} `json:"entries"`
				}
				run.read(proxied, "/api/inbox", annSigned, &inbox)
				if !tc.running && (len(inbox.Entries) != 1 || slices.ContainsFunc(inbox.Entries[0].Needed, func(entry struct {
					Open bool `json:"open"`
				}) bool {
					return entry.Open
				})) {
					t.Errorf("the inbox has %+v, want W-1, which somebody may close, without an open question round", inbox)
				}
				if stage, _ := run.submits("changes_requested"); stage != "" {
					t.Errorf("the Review waits for %q, want it to start nothing", stage)
				}
			}
			switch tc.state {
			case "waiting_for_input":
				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
				run.acts(configurabletarget.ActionDeclared, "fix", "")
			case "running":
				run.Script(baseline.Developer, scriptedagent.Hook(func(context.Context) error { check(); return nil }), scriptedagent.Finish("fixed", "Fixed it."))
				run.acts(configurabletarget.ActionDeclared, "fix", "")
				run.inState("idle")
				if fixed := run.item(1).Attempts[0].Activations[1]; fixed.Outcome != "fixed" {
					t.Errorf("the outcome of the agent that ran = %q, want the one that it declared", fixed.Outcome)
				}
				return
			}
			turns := len(run.AgentTurns())
			check()
			if active && tc.learns {
				run.Step()
				run.inState(tc.state)
			}
			if started := len(run.AgentTurns()) - turns; started != 0 {
				t.Errorf("%d Turns started after the merge", started)
			}
		})
	}
}

// After the merge of an active Attempt, Omnigrex refuses an amendment that the agent
// would read when it next runs, and does not say that another Workflow could start once
// the Attempt has ended. An approving Review does not start the checks of its Change
// Proposal.
func TestMergedWorkReadsAndChecksNothingMore(t *testing.T) {
	t.Parallel()
	workflow := strings.NewReplacer("version: 1\n", "version: 1\nclose_on_merge: false\n",
		"      - omnigrex_action: check\n", "      - review: approved\n      - omnigrex_action: check\n").Replace(queueWorkflow)
	movingScenario(t, "merged-work-reads-and-checks-nothing-more", movingFiles(workflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.acts(configurabletarget.ActionDeclared, "fix", "")
		run.Script(baseline.Developer, scriptedagent.AssessInput("In Polish."), scriptedagent.Finish("fixed", "Fixed it."))
		gives := func(kind configurabletarget.ActionKind, target string) configurabletarget.ActionResult {
			t.Helper()
			result, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: kind, Target: target, Text: "In Polish.", By: ann, Key: string(kind) + "-1"})
			run.must(err)
			return result
		}
		if answered := gives(configurabletarget.ActionAnswer, "R1"); !answered.Accepted {
			t.Fatalf("the answer = %+v, want it accepted", answered)
		}
		run.Step()
		run.must(run.GitHub().MergePullRequest(run.bob, run.proposal().Number))
		run.Step()
		run.inState("idle")

		if amended := gives(configurabletarget.ActionAmend, "A1"); amended.Accepted {
			t.Errorf("the amendment = %+v, want it refused, since its agent never runs again", amended)
		}
		var listed struct {
			Workflows []struct {
				Admissible bool   `json:"admissible"`
				Reason     string `json:"reason"`
			} `json:"workflows"`
		}
		run.read(proxied, workItemsPath+"/W-1/workflows", annSigned, &listed)
		if len(listed.Workflows) == 0 {
			t.Error("the API lists no Workflow")
		}
		for _, start := range listed.Workflows {
			if start.Admissible || !strings.HasSuffix(start.Reason, "Further work needs a new Work Item.") {
				t.Errorf("the start of a Workflow is %+v, want it refused with the merge as the reason", start)
			}
		}
		run.submits("approved")
		run.inState("idle")
	})
}

// A warning and a note of an action or a Review, and why a Review starts nothing, are without the
// credentials of the deployment.
func TestAWarningHoldsNoCredential(t *testing.T) {
	t.Parallel()
	const secret, redacted = "s3cr3t", "[REDACTED]"
	composed := &composition{repositories: repositorymemory.New(), configure: func(config *configurabletarget.Composition) {
		config.Core.Redact = strings.NewReplacer(secret, redacted, "that only comments", redacted).Replace
	}}
	workflow := strings.NewReplacer("  respond:\n", "  "+secret+":\n    max_activations_per_attempt: 1\n", "      - review: changes_requested\n",
		"      - review: changes_requested\n      - omnigrex_action: respond\n        description: Responds again.\n",
		"inputs: [change_proposal, review]", "inputs: [change_proposal]").Replace(actedWorkflow)
	run, maintainer, issue := composedRun(t, composed, map[string]string{".omnigrex/workflows/x.yaml": workflow, ".omnigrex/team/planner.md": plannerProfile})
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	listed := func() string {
		handler := ui.NewHandler(ui.Config{Coordinator: composed.coordinator(), Identity: proxied, Logger: slog.New(slog.DiscardHandler)})
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://omnigrex.example"+actionsPath, nil)
		for name, value := range annSigned {
			request.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Body.String()
	}
	waiting := ""
	run.Script("planner", scriptedagent.Hook(func(context.Context) error { waiting = listed(); return nil }), scriptedagent.FinishWithOutput("planned", "Planned.", "# Plan"))
	run.Comment(maintainer, issue, "/omnigrex again")
	run.Step()
	settle(run)
	if strings.Count(waiting, "the Stage `"+redacted+"` starts once the Stage `look` has ended") != 2 || strings.Contains(waiting, "`"+secret+"`") {
		t.Errorf("while look runs the API lists %s, want the notes of the action and the Review without the credential", waiting)
	}
	run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
	run.Comment(maintainer, issue, "/omnigrex respond")
	run.Step()
	settle(run)
	if body := listed(); strings.Count(body, "the Stage `"+redacted+"` used up its runs") != 2 || strings.Contains(body, secret) {
		t.Errorf("the API lists %s, want the warnings of the action and the Review without the credential", body)
	} else if !strings.Contains(body, "a Review "+redacted) {
		t.Errorf("the API lists %s, want why a Review starts nothing without the credential", body)
	}
}

// When the Code Host refuses a read, but not that of the Change Proposal, the list has all
// else that a person can do, and the verdicts say why nobody can tell what they start.
func TestTheActionsStayWhenAVerdictCannotBeJudged(t *testing.T) {
	t.Parallel()
	workflow := v4Replace(t, actedWorkflow, "      - review: changes_requested\n", "      - review: changes_requested\n        reactivates: true\n")
	workflow = v4Replace(t, workflow, "      published:\n        kind: change_proposal_published\n", "      published:\n        kind: change_proposal_published\n        ends_attempt: true\n")
	movingScenario(t, "the-actions-stay-when-a-verdict-cannot-be-judged", movingFiles(workflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.inState("completed")
		pull := fmt.Sprintf("/pulls/%d", run.proposal().Number)
		before := len(run.GitHub().Requests())
		run.wantReviewStarts("while the Code Host answers", reviewStart{Reason: "no Stage"}, reviewStart{Stage: "respond"}, reviewStart{Reason: "no Stage"})
		failed := map[string]bool{}
		for _, read := range run.GitHub().Requests()[before:] {
			if failed[read.Path] || strings.HasSuffix(read.Path, pull) {
				continue
			}
			failed[read.Path] = true
			back := run.GitHub().InjectOutage(fakegithub.Fault{Method: read.Method, Path: read.Path, Status: http.StatusForbidden, Message: "Resource not accessible by integration"})
			listed := run.reads()
			back()
			closes := slices.ContainsFunc(listed.Actions, func(action listedAction) bool { return action.Kind == "close" && action.Admissible })
			if !closes || len(listed.ReviewStarts) != 3 || !strings.HasPrefix(listed.ReviewStarts[1].Reason, "the Code Host cannot be read, so nobody can tell what a Review starts") {
				t.Errorf("while %s cannot be read, the API lists %+v, want close, and that nobody can tell what a Review starts", read.Path, listed)
			}
		}
		if len(failed) == 0 {
			t.Error("nothing is read of the Code Host while the verdicts are judged")
		}
	})
}
