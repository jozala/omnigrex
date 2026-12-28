package configurabletarget_test

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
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
