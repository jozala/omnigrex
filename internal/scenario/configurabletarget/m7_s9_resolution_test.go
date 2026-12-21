package configurabletarget_test

// One round of checks and acceptance per round of slices (M7-Q1, Q60, Q69,
// Q78). A slice's merge into the default branch closes its Issue, as GitHub
// does for the "Closes #N" of its Change Proposal, so each merged slice wakes
// the Dispatcher twice: with slice.finished and with work_item.closed. The
// dispatcher Profile declares all_resolved once, on the wake that resolved
// the last slice, and waiting on the extra wake; the scripted Dispatcher
// follows that rule. These scenarios pin that the extra wake then starts no
// second main_checks or acceptance, in the normal timing, with a closure that
// arrives while main_checks waits, and in a round of follow-up slices after
// gaps_found, whose acceptance budget the extra wake must not spend.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// resolvedComment starts the comment of the Dispatcher's all_resolved.
const resolvedComment = "Every slice of this milestone is resolved."

// waitingTurn is the Dispatcher's Turn on a wake after it declared
// all_resolved for the last slice: it reads its slices and declares waiting.
func waitingTurn() []scriptedagent.Intent {
	return []scriptedagent.Intent{listWorkItems(), scriptedagent.Finish("waiting", wokenSum)}
}

// mainUnfinished reports the default branch's head with its CI still running.
func mainUnfinished(server *fakegithub.Server, head string) error {
	if err := server.SetCheckRun(head, "check", "in_progress", ""); err != nil {
		return err
	}
	return server.SetCheckSuite(head, "CI", "in_progress", "")
}

// wantOneRoundEach checks the milestone's outcomes: the Dispatcher's
// outcomes are dispatch, main_checks decided passed once per round, and
// acceptance decided accept once per round, and the all_resolved comment was
// posted once per round.
func (run *s9Run) wantOneRoundEach(dispatch, accept []string) {
	run.t.Helper()
	attempt := run.latest(run.milestone)
	if outcomes := outcomesOf(attempt, "dispatch"); !slices.Equal(outcomes, dispatch) {
		run.t.Errorf("dispatch outcomes = %q, want %q", outcomes, dispatch)
	}
	passes := slices.Repeat([]string{"passed"}, len(accept))
	if checks := activationsOf(attempt, "main_checks"); len(checks) != len(accept) || !slices.Equal(outcomesOf(attempt, "main_checks"), passes) {
		run.t.Errorf("main_checks activations = %+v, want %d, each passed: one per round of slices", checks, len(accept))
	}
	if outcomes := outcomesOf(attempt, "acceptance"); !slices.Equal(outcomes, accept) {
		run.t.Errorf("acceptance outcomes = %q, want %q: one per round of slices", outcomes, accept)
	}
	resolved := 0
	for _, body := range omnigrexCommentsOn(run.t, run.Run, run.milestone) {
		if strings.Contains(body, resolvedComment) {
			resolved++
		}
	}
	if resolved != len(accept) {
		run.t.Errorf("all_resolved comments on the milestone = %d, want %d", resolved, len(accept))
	}
	if attempt.State != repository.AttemptCompleted {
		run.t.Errorf("milestone Attempt = %s, want COMPLETED by publish_final; Omnigrex reported %q", attempt.State, omnigrexCommentBodies(run.t, run.Run))
	}
	run.wantNoHandoffs(run.milestone)
}

// wantSliceClosed checks that the slice's Issue is closed.
func (run *s9Run) wantSliceClosed(number int) {
	run.t.Helper()
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == number && issue.State == "closed" {
			return
		}
	}
	run.t.Errorf("the slice #%d is not closed", number)
}

func TestMergeClosingASliceStartsOneAcceptance(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		var head string
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, pinnedPlanning()...)
		run.scriptSliceAfterPlanning(false)
		run.Script(dispatcher, run.resolved(&head, mainPassed)...)
		run.Script(dispatcher, waitingTurn()...)
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		run.dispatch()

		run.wantSliceClosed(run.startedIssue("S1"))
		run.wantOneRoundEach([]string{"dispatched", "all_resolved", "waiting"}, []string{"accepted"})
	})
}

func TestLateSliceClosureDuringMainChecksStartsOneAcceptance(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		// The merge closes no Issue, so the closure that GitHub delivers
		// late arrives here only when the scenario closes the Issue, while
		// main_checks waits for the default branch's CI.
		run.GitHub().KeepReferencedIssuesOpen()
		run.design(s9PlanOne)
		var head string
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, pinnedPlanning()...)
		run.scriptSliceAfterPlanning(false)
		run.Script(dispatcher, run.resolved(&head, mainUnfinished)...)
		run.dispatch()
		s1 := run.startedIssue("S1")
		if checks := activationsOf(run.latest(run.milestone), "main_checks"); len(checks) != 1 || checks[0].Outcome != "" {
			t.Fatalf("main_checks activations = %+v, want one still waiting for the default branch's CI", checks)
		}

		run.Script(dispatcher, waitingTurn()...)
		run.CloseIssue(run.maintainer, s1)
		run.Step()
		settle(run.Run)
		if checks := activationsOf(run.latest(run.milestone), "main_checks"); len(checks) != 1 || checks[0].Outcome != "" {
			t.Fatalf("main_checks activations after the late closure = %+v, want the one that still waits", checks)
		}

		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		if err := mainPassed(run.GitHub(), head); err != nil {
			t.Fatal(err)
		}
		settle(run.Run)

		run.wantDispatcherWokenBy(len(run.Effects().Admissions)-2, "work_item.closed", s1)
		run.wantOneRoundEach([]string{"dispatched", "all_resolved", "waiting"}, []string{"accepted"})
	})
}

func TestMergeClosingSlicesStartsOneAcceptancePerGapsRound(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		var first, second string
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, pinnedPlanning()...)
		run.scriptSliceAfterPlanning(false)
		run.Script(dispatcher, run.resolved(&first, mainPassed)...)
		run.Script(dispatcher, waitingTurn()...)
		run.Script(planner, scriptedagent.FinishWithOutput("gaps_found", "The README does not say the greeting.", s9GapsPlan))
		run.Script(dispatcher, starting(s9Slice("S3"))...)
		run.Script(planner, pinnedPlanning()...)
		run.scriptSliceAfterPlanning(false)
		run.Script(dispatcher, run.resolved(&second, mainPassed)...)
		run.Script(dispatcher, waitingTurn()...)
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		run.dispatch()

		run.wantSliceClosed(run.startedIssue("S1"))
		run.wantSliceClosed(run.startedIssue("S3"))
		run.wantOneRoundEach(
			[]string{"dispatched", "all_resolved", "waiting", "dispatched", "all_resolved", "waiting"},
			[]string{"gaps_found", "accepted"})
		run.wantPlanReads(s9PlanOne, s9GapsPlan)
	})
}
