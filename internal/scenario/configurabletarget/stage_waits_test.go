package configurabletarget_test

// Slice D2 "What a Stage waits for" of the redesign of the UI (plan
// docs/plans/2026-12-27-ui-redesign.md, sections 3.4 and 5.1; RD-12, RD-13). The
// scenarios run on every target (memory, and postgres in the integration tier) and
// read Omnigrex through the REST API and the event stream of the UI's listener. They
// are written from the plan and the record before the implementation.
//
// The reading of the plan that they take:
//
//   - The list of the Work Items and the page of one tell the same stage_waits.
//   - "When the active Stage started" is the time of its stage_started entry in the
//     timeline, and not when the Attempt started, when its Turn was queued, or when the
//     checks were last read.
//   - A Turn leaves the queue when an agent takes it, before its Runtime Process is
//     launched. The event stream tells that then, and not only with the prompt.
//   - A Turn waits for its next try while Omnigrex holds it back after a failure. It
//     then has no stage_waits, also when all agents are busy meanwhile.

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What a Stage can wait for (plan section 3.4).
const (
	forChecks    = "checks"
	forFreeAgent = "free_agent"
	forNothing   = ""
)

// waitingWorkflow asks a person, publishes a Change Proposal, waits for its checks, and
// has it reviewed. Its look is a Stage that a person starts while the work is idle.
const waitingWorkflow = `version: 1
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
      noted:
        kind: done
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
      blocked:
        kind: blocked
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [work_item]
    triggers:
      - omnigrex_action: look
        description: Look at the Work Item.
    outcomes:
      seen:
        kind: done
`

// waitsScenario runs play as the scenario name on every target, each with deployment.
func waitsScenario(t *testing.T, name string, deployment scenario.Deployment, play func(t *testing.T, run *uiRun)) {
	t.Helper()
	files := map[string]string{".omnigrex/workflows/survey.yaml": surveyWorkflow, ".omnigrex/workflows/waiting.yaml": waitingWorkflow}
	deployedScenario(t, name, files, deployment, func(t *testing.T, run *mirrorRun) { play(t, &uiRun{run}) })
}

// waitingRow is what the API tells of the Stage of a Work Item.
type waitingRow struct {
	Reference   string `json:"reference"`
	State       string `json:"state"`
	ActiveStage string `json:"active_stage"`
	StageWaits  *struct {
		For   string    `json:"for"`
		Since time.Time `json:"since"`
	} `json:"stage_waits"`
}

// waitsFor is what the Stage waits for, or forNothing.
func (row waitingRow) waitsFor() string {
	if row.StageWaits == nil {
		return forNothing
	}
	return row.StageWaits.For
}

// wantWaits checks that the Work Item reference is in state with the active Stage
// stage, "" for none, and that this waits for what want says since it started, or has no
// stage_waits when want is forNothing: on the page of the Work Item, and where the list
// has it.
func (run *uiRun) wantWaits(when, reference, state, stage, want string) {
	run.t.Helper()
	var page struct {
		WorkItem waitingRow      `json:"work_item"`
		Timeline []timelineEntry `json:"timeline"`
	}
	var list struct {
		WorkItems []waitingRow `json:"work_items"`
	}
	if !run.read(proxied, workItemsPath+"/"+reference, annSigned, &page) || !run.read(proxied, workItemsPath+"?state="+state, annSigned, &list) {
		return
	}
	index := slices.IndexFunc(list.WorkItems, func(row waitingRow) bool { return row.Reference == reference })
	if index < 0 {
		run.t.Errorf("%s the list of the Work Items in the state %s lacks %s (RD-12)", when, state, reference)
		return
	}
	var started time.Time
	for _, entry := range page.Timeline {
		if entry.Kind == "stage_started" && entry.Stage == stage {
			started = entry.At
		}
	}
	for place, row := range map[string]waitingRow{"the page": page.WorkItem, "the list": list.WorkItems[index]} {
		if row.State != state || row.ActiveStage != stage {
			run.t.Errorf("%s %s has %s in the state %q with the active Stage %q, want %q with %q", when, place, reference, row.State, row.ActiveStage, state, stage)
		}
		if row.waitsFor() != want {
			run.t.Errorf("%s %s has %s with the stage_waits %s, want them for %q (plan section 3.4)", when, place, reference, asJSON(row.StageWaits), want)
		} else if want != forNothing && (started.IsZero() || !row.StageWaits.Since.Truncate(time.Microsecond).Equal(started)) {
			run.t.Errorf("%s %s has %s waiting since %s, want since its Stage %s started at %s", when, place, reference, row.StageWaits.Since, stage, started)
		}
	}
}

// requests has Ann do the action name of kind on the Work Item reference. Omnigrex works
// on it with the next step.
func (run *uiRun) requests(reference string, kind configurabletarget.ActionKind, name string) {
	run.t.Helper()
	result, err := run.core.Act(run.t.Context(), reference, configurabletarget.HumanAction{Kind: kind, Name: name, By: ann, Key: uuid.NewString()})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("%s %q on %s = %+v, want it accepted", kind, name, reference, result)
	}
}

// meanwhile runs all that Omnigrex can do while the Turn of the hook runs, which are
// other Turns, too, as long as an agent is free.
func (run *uiRun) meanwhile() {
	run.t.Helper()
	run.must(run.StepOthers(run.t.Context()))
}

// wantRan stops the test unless count Turns ran, so that no check of a hook is left out.
func (run *uiRun) wantRan(count int) {
	run.t.Helper()
	if ran := len(run.AgentTurns()); ran != count {
		run.t.Fatalf("%d Turns ran, want %d", ran, count)
	}
}

// waiting-for-checks-told (RD-13; plan section 3.4): the Stage of W-1 that waits for the
// checks of the Code Host tells so, since it started, however often Omnigrex looked at
// them. Nothing is told while an agent works, before the checks and after them, while a
// person has to answer, and in a Human Handoff.
func TestWaitingForChecksTold(t *testing.T) {
	t.Parallel()
	waitsScenario(t, "waiting-for-checks-told", scenario.Deployment{}, func(t *testing.T, run *uiRun) {
		working := func(when, stage string) scriptedagent.Intent {
			return whileLive(func() { run.wantWaits(when, "W-1", "running", stage, forNothing) })
		}
		run.starts(ann, run.creates(ann, unlinkedTitle), "waiting",
			working("while the Developer works", "develop"), askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.wantWaits("while a person has to answer", "W-1", "waiting_for_input", "develop", forNothing)

		run.AdvanceClock(time.Hour)
		run.accepts(written(carl, toAnswer, "answer-1", answersText("a.txt")), carl)
		run.Script(baseline.Developer, scriptedagent.AssessInput("It is called a.txt."),
			scriptedagent.OpenChangeProposal("a greeting", "Implements it."), scriptedagent.Finish("published", "Added it."))
		run.Step()
		run.wantWaits("once the Change Proposal is published", "W-1", "running", "ci", forChecks)
		run.AdvanceClock(step)
		run.Step()
		run.wantWaits("after the checks ran for a while", "W-1", "running", "ci", forChecks)

		run.Script(baseline.Reviewer, working("while the Reviewer works", "review"), scriptedagent.Finish("blocked", "The licence needs a decision."))
		run.decideCI(run.pullRequestsOf(run.GitHub(), scenario.Repository)[0], "success")
		run.wantRan(3)
		run.wantWaits("in the Human Handoff", "W-1", "human_handoff", "", forNothing)
	})
}

// third-turn-waits-for-free-agent (RD-12; plan section 3.4): two agents may work at once,
// and those of W-1 and W-2 do. The Stage that somebody starts on W-3 meanwhile, an hour
// after its Attempt started, waits for a free agent since then, while W-3 is still
// running. The other two do not wait, and neither does W-3 once an agent works on it.
func TestThirdTurnWaitsForFreeAgent(t *testing.T) {
	t.Parallel()
	waitsScenario(t, "third-turn-waits-for-free-agent", scenario.Deployment{AgentTurnConcurrencyLimit: 2}, func(t *testing.T, run *uiRun) {
		for _, title := range []string{"the names", "the docs", "the logo"} {
			run.creates(ann, title)
		}
		run.starts(ann, "W-3", "waiting", scriptedagent.Finish("noted", "Looked at it."))
		run.AdvanceClock(time.Hour)
		open := run.hears(run.serves().URL, nil)

		run.Script(baseline.Developer, whileLive(func() {
			run.requests("W-2", configurabletarget.ActionStart, "survey")
			run.meanwhile()
		}), scriptedagent.Finish("noted", "Looked at W-1."))
		run.Script(baseline.Developer, whileLive(func() {
			run.wantWaits("with an agent for each", "W-2", "running", "look", forNothing)
			run.requests("W-3", configurabletarget.ActionDeclared, "look")
			run.meanwhile()
			open.wantTurns("while two agents work", runningTurn{WorkItem: "W-1", Stage: "look"}, runningTurn{WorkItem: "W-2", Stage: "look"})
			run.wantWaits("while two agents work", "W-1", "running", "look", forNothing)
			run.wantWaits("while two agents work", "W-2", "running", "look", forNothing)
			run.wantWaits("while two agents work", "W-3", "running", "look", forFreeAgent)
		}), scriptedagent.Finish("noted", "Looked at W-2."))
		run.Script(baseline.Developer, whileLive(func() {
			run.wantWaits("once an agent works on it", "W-3", "running", "look", forNothing)
		}), scriptedagent.Finish("seen", "Looked at W-3."))
		run.requests("W-1", configurabletarget.ActionStart, "survey")
		run.Step()
		run.wantRan(4)
	})
}

// shownWaits is what the open application shows the Work Item reference waiting for, on
// its page and in the list.
func (application *openApplication) shownWaits(reference string) (page, list string) {
	application.run.t.Helper()
	application.mutex.Lock()
	defer application.mutex.Unlock()
	var opened struct {
		WorkItem waitingRow `json:"work_item"`
	}
	var listed struct {
		WorkItems []waitingRow `json:"work_items"`
	}
	application.run.must(json.Unmarshal([]byte(application.shown[workItemsPath+"/"+reference]), &opened))
	application.run.must(json.Unmarshal([]byte(application.shown[workItemsPath]), &listed))
	for _, row := range listed.WorkItems {
		if row.Reference == reference {
			return opened.WorkItem.waitsFor(), row.waitsFor()
		}
	}
	return opened.WorkItem.waitsFor(), "not listed"
}

// wantShown checks that the application, which reads again only what the stream says
// changed, shows within a few seconds that reference waits for want.
func (application *openApplication) wantShown(when, reference, want string) {
	application.run.t.Helper()
	if eventually(func() bool {
		page, list := application.shownWaits(reference)
		return page == want && list == want
	}) {
		return
	}
	page, list := application.shownWaits(reference)
	application.run.t.Errorf("%s the open application shows %s waiting for %q on its page and for %q in the list, want %q (plan section 3.4)", when, reference, page, list, want)
}

// claimed-turn-updates-open-page (RD-12, UI-Q36; plan section 3.4): an application that
// has the page of W-3 open shows that it waits for a free agent, and that it does not any
// more as soon as an agent took its Turn, while the Runtime Process of the agent is still
// launched, which can take minutes, and so before the agent does anything.
func TestClaimedTurnUpdatesOpenPage(t *testing.T) {
	t.Parallel()
	waitsScenario(t, "claimed-turn-updates-open-page", scenario.Deployment{AgentTurnConcurrencyLimit: 2}, func(t *testing.T, run *uiRun) {
		for _, title := range []string{"the names", "the docs", "the logo"} {
			run.creates(ann, title)
		}
		open := run.opensOn("W-3")
		launched := false
		run.Script(baseline.Developer, whileLive(func() {
			run.requests("W-2", configurabletarget.ActionStart, "survey")
			run.meanwhile()
		}), scriptedagent.Finish("noted", "Looked at W-1."))
		run.Script(baseline.Developer, whileLive(func() {
			run.requests("W-3", configurabletarget.ActionStart, "survey")
			run.meanwhile()
			open.wantShown("while two agents work", "W-3", forFreeAgent)
			run.OnNextLaunch(func() {
				launched = true
				run.wantRan(2)
				run.wantWaits("once an agent took the Turn", "W-3", "running", "look", forNothing)
				open.wantShown("once an agent took the Turn", "W-3", forNothing)
			})
		}), scriptedagent.Finish("noted", "Looked at W-2."))
		run.Script(baseline.Developer, scriptedagent.Finish("noted", "Looked at W-3."))
		run.requests("W-1", configurabletarget.ActionStart, "survey")
		run.Step()
		run.wantRan(3)
		if !launched {
			t.Fatal("no agent was launched for W-3 after it waited")
		}
	})
}

// retry-is-not-a-free-agent (RD-12; plan section 3.4): the agent of W-1 crashed, and the
// Code Host failed when Omnigrex requested the Turn again, so W-1 waits a minute for its
// next try. The one agent works on W-2 meanwhile. W-3 waits for that agent, and W-1 does
// not: it is running without stage_waits, also when the agent is free again, until the
// minute is over and its next try begins.
func TestRetryIsNotAFreeAgent(t *testing.T) {
	t.Parallel()
	waitsScenario(t, "retry-is-not-a-free-agent", scenario.Deployment{InfrastructureRetryLimit: 1}, func(t *testing.T, run *uiRun) {
		for _, title := range []string{"the names", "the docs", "the logo"} {
			run.creates(ann, title)
		}
		var failed func() int
		run.starts(ann, "W-1", "survey", whileLive(func() {
			failed = run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodGet, Path: "/repos/acme/widgets/contents/.omnigrex/team/developer.md", Status: http.StatusBadGateway, Times: 1,
			})
		}), scriptedagent.Crash())
		if failed() != 1 {
			t.Fatalf("the Code Host failed %d times, want once, when the Turn is requested again", failed())
		}

		open := run.hears(run.serves().URL, nil)
		run.Script(baseline.Developer, whileLive(func() {
			run.requests("W-3", configurabletarget.ActionStart, "survey")
			run.meanwhile()
			open.wantTurns("while the one agent works", runningTurn{WorkItem: "W-2", Stage: "look"})
			run.wantWaits("while the one agent works", "W-3", "running", "look", forFreeAgent)
			run.wantWaits("while it waits for its next try", "W-1", "running", "look", forNothing)
		}), scriptedagent.Finish("noted", "Looked at W-2."))
		run.Script(baseline.Developer, scriptedagent.Finish("noted", "Looked at W-3."))
		run.requests("W-2", configurabletarget.ActionStart, "survey")
		run.Step()
		run.wantRan(3)
		run.wantWaits("with a free agent, before its next try", "W-1", "running", "look", forNothing)

		run.Script(baseline.Developer, whileLive(func() {
			run.wantWaits("during its next try", "W-1", "running", "look", forNothing)
		}), scriptedagent.Finish("noted", "Looked at W-1."))
		run.AdvanceClock(time.Minute)
		run.Step()
		run.wantRan(4)
	})
}
