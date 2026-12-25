package configurabletarget_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What a person is told before and after an action, so that none of them seems to
// do nothing (M9 slice U8).

type reviewStart struct {
	Verdict string `json:"verdict"`
	Stage   string `json:"stage"`
	Reason  string `json:"reason"`
}

// wantReviewStarts checks what the API tells that a Review with each verdict starts,
// approved, changes_requested, and commented:
// a Stage, or nothing for a reason that holds what is wanted.
func (run *movingRun) wantReviewStarts(when string, want ...reviewStart) {
	run.t.Helper()
	var listed struct {
		ReviewStarts []reviewStart `json:"review_starts"`
	}
	response := run.request(proxied, nil, http.MethodGet, actionsPath, annSigned)
	run.wantAnswer(http.MethodGet, actionsPath, response, http.StatusOK)
	run.read(proxied, actionsPath, annSigned, &listed)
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
		run.wantReviewStarts("closed", nothing("no Stage of the Workflow"), nothing("the Work Item is closed"), nothing("no Stage of the Workflow"))
	})
	limited := strings.Replace(actedWorkflow, "    inputs: [change_proposal, review]\n", "    inputs: [change_proposal, review]\n    max_activations_per_attempt: 1\n", 1)
	movingScenario(t, "a-review-tells-that-it-hands-off", movingFiles(limited), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		review := givenReview{Verdict: "changes_requested", Text: "Shorten it.", Commit: run.offered().ReviewCommit}
		run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		run.wantReviewStarts("after the only run of the Stage", nothing("no Stage of the Workflow"),
			nothing("the Stage `respond` used up its runs in this Attempt, so this moves the work to Human Handoff."),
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
	open := strings.Replace(actionsWorkflow, "version: 1\n", "version: 1\nclose_on_merge: false\n", 1)
	for _, tc := range []struct{ workflow, after, state, told string }{
		{actionsWorkflow, "closes", "closed", merged},
		{open, "stays_open", "completed", ""},
	} {
		movingScenario(t, "a-completed-work-item-tells-what-the-merge-does "+tc.after, map[string]string{
			".omnigrex/workflows/delivery.yaml": strings.Replace(tc.workflow, "stages:\n", startedByHuman+"stages:\n", 1),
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
			run.proposes()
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
			"the Stage `polish` used up its runs in this Attempt, so this starts the Stage `look` in its place, once the Stage `translate` has ended.", false},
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
					if action.Name == name && (!action.Admissible || action.Warning != want) {
						t.Errorf("%s the API lists %+v, want it admissible with the warning %q", when, action, want)
					}
				}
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
