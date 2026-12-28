package configurabletarget_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A Stage that merges is evaluated by the Code Host as one with checks is, but it does
// not wait for any, also while the Code Host does not know yet whether it can merge.
func TestAMergeDoesNotWaitForChecks(t *testing.T) {
	t.Parallel()
	deployedScenario(t, "merge", movingFiles(mergedWorkflow), scenario.Deployment{}, func(t *testing.T, mirrored *mirrorRun) {
		run := &uiRun{mirrored}
		run.starts(ann, run.creates(ann, unlinkedTitle), "delivery",
			scriptedagent.OpenChangeProposal("a greeting", "Implements it."), scriptedagent.Finish("published", "Added it."))
		run.requests("W-1", configurabletarget.ActionDeclared, "ci")
		run.Step()
		run.wantWaits("during the checks", "W-1", "running", "ci", forChecks)
		pull := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0]
		run.decideCI(pull, "success")

		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "It greets."))
		run.requests("W-1", configurabletarget.ActionDeclared, "check")
		run.Step()
		run.must(run.GitHub().SetMergeability(pull.Number, "unknown"))
		run.requests("W-1", configurabletarget.ActionDeclared, "merge")
		run.Step()
		run.wantWaits("during the merge", "W-1", "running", "merge", forNothing)
	})
}

// The Stage of W-1 goes on with the answer of a person while the one agent works on W-2,
// and waits for that agent since it started, and not since the answer.
func TestAnAnsweredStageWaitsSinceItStarted(t *testing.T) {
	t.Parallel()
	waitsScenario(t, "answered", scenario.Deployment{}, func(t *testing.T, run *uiRun) {
		for _, title := range []string{"the names", "the docs"} {
			run.creates(ann, title)
		}
		run.starts(ann, "W-1", "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.AdvanceClock(time.Hour)
		run.Script(baseline.Developer, whileLive(func() {
			run.accepts(written(carl, toAnswer, "answer-1", answersText("a.txt")), carl)
			run.meanwhile()
			run.wantWaits("after the answer", "W-1", "running", "look", forFreeAgent)
		}), scriptedagent.Finish("noted", "Looked at W-2."))
		run.Script(baseline.Developer, scriptedagent.AssessInput("It is called a.txt."), scriptedagent.Finish("noted", "Looked at W-1."))
		run.requests("W-2", configurabletarget.ActionStart, "survey")
		run.Step()
		run.wantRan(3)
	})
}

// A Stage that publishes a plan and merges it waits for the required checks of its Side
// Pull Request, and is told so since it started. One without merge waits for none, also
// between the two polls in which it writes the plan.
func TestOnlyAPublishThatMergesWaitsForChecks(t *testing.T) {
	t.Parallel()
	for name, published := range map[string]struct{ merge, waits string }{
		"with merge":    {withMerge, forChecks},
		"without merge": {"", forNothing},
	} {
		workflow := strings.Replace(s7Planning, "version: 1\n", "version: 1\n"+startedByHuman, 1) + publishDefinition("plan", published.merge)
		deployedScenario(t, name, map[string]string{".omnigrex/workflows/milestone.yaml": workflow}, scenario.Deployment{}, func(t *testing.T, mirrored *mirrorRun) {
			run := &uiRun{mirrored}
			run.ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName})
			run.creates(ann, unlinkedTitle)
			run.Script(planner, planned(milestonePlanOne))
			run.requests("W-1", configurabletarget.ActionStart, "milestone")
			run.Step()
			run.requests("W-1", configurabletarget.ActionDeclared, "publish")
			run.Step()
			run.wantWaits("while the plan is written", "W-1", "running", publishStage, published.waits)
			run.AdvanceClock(publishWait)
			run.Step()
			if published.merge != "" {
				run.wantWaits("during the checks", "W-1", "running", publishStage, forChecks)
				run.SetCheckRun(run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Head.SHA, baseline.CheckName, "completed", "success")
				run.AdvanceClock(publishWait)
				run.Step()
			}
			run.wantWaits("once the plan is published", "W-1", "idle", "", forNothing)
		})
	}
}

// The next try of W-1 is in the queue once its minute is over, and then waits for the one
// agent, which works on W-2, like any other Turn.
func TestAQueuedRetryWaitsForAFreeAgent(t *testing.T) {
	t.Parallel()
	waitsScenario(t, "queued-retry", scenario.Deployment{InfrastructureRetryLimit: 1}, func(t *testing.T, run *uiRun) {
		for _, title := range []string{"the names", "the docs"} {
			run.creates(ann, title)
		}
		run.starts(ann, "W-1", "survey", whileLive(func() {
			run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodGet, Path: "/repos/acme/widgets/contents/.omnigrex/team/developer.md", Status: http.StatusBadGateway, Times: 1,
			})
		}), scriptedagent.Crash())
		run.Script(baseline.Developer, whileLive(func() {
			run.wantWaits("while it waits for its next try", "W-1", "running", "look", forNothing)
			run.AdvanceClock(time.Minute)
			run.meanwhile()
			run.wantRan(2)
			run.wantWaits("once its next try is in the queue", "W-1", "running", "look", forFreeAgent)
		}), scriptedagent.Finish("noted", "Looked at W-2."))
		run.Script(baseline.Developer, whileLive(func() {
			run.wantWaits("during its next try", "W-1", "running", "look", forNothing)
		}), scriptedagent.Finish("noted", "Looked at W-1."))
		run.requests("W-2", configurabletarget.ActionStart, "survey")
		run.Step()
		run.wantRan(3)
	})
}
