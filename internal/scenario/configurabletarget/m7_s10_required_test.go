package configurabletarget_test

// M7 slice S10 (plan section 3.14, M7-Q66): a github_checks Stage on the
// default branch with checks: required evaluates the checks that the
// default branch requires on its head, as a Stage on a Change Proposal does
// on the Change Proposal's base branch, and its outcome verifies no Change
// Proposal head. The scenarios of m7_s10_test.go cover checks: all.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// requiredDefaultBranchWorkflow ends the Attempt with main_checks, which
// evaluates the required checks of the default branch's head.
const requiredDefaultBranchWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  delivery:
    profile: developer
    instructions: Deliver the Issue and declare resolved once every part of it has merged.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      resolved:
        kind: done
        actions:
          - omnigrex_event: work.resolved
  main_checks:
    kind: github_checks
    on: default_branch
    checks: required
    deadline: 1h
    triggers:
      - omnigrex_event: work.resolved
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

func TestDefaultBranchRequiredChecksDecideTheStage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, conclusion, outcome string
	}{
		{name: "passed", conclusion: "success", outcome: "passed"},
		{name: "failed", conclusion: "failure", outcome: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, workflowFile(requiredDefaultBranchWorkflow))
				run.ProtectBranch("main", fakegithub.RequiredCheck{Context: "check"})
				run.Script(baseline.Developer, scriptedagent.Finish("resolved", "Every part of the Issue has merged."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				head := run.GitHub().DefaultBranchHead()
				run.SetCheckRun(head, "check", "completed", tc.conclusion)
				// A check that the default branch does not require never
				// decides the Stage.
				run.SetCheckRun(head, "lint", "completed", "failure")
				run.AdvanceClock(baseline.CIPollInterval)
				run.Step()

				attempt := mustRead(t, read).Attempts[0]
				checks := activationsOf(attempt, "main_checks")
				if len(checks) != 1 || checks[0].Outcome != tc.outcome || attempt.State != repository.AttemptCompleted {
					t.Fatalf("main_checks activations = %+v in Attempt %s, want one that ended with %s and completed the Attempt", checks, attempt.State, tc.outcome)
				}
				if checks[0].OutcomeHead != "" || checks[0].Checks == nil || checks[0].Checks.Head != head || !checks[0].Checks.ProviderHead {
					t.Errorf("main_checks activation = %+v, want it to evaluate the default branch's head %s and verify no Change Proposal head", checks[0], head)
				}
				summary := checks[0].OutcomeSummary
				if !strings.Contains(summary, "the default branch's head "+head) || strings.Contains(summary, "lint") {
					t.Errorf("main_checks summary = %q, want it to name the default branch's head and no unrequired check", summary)
				}
				if tc.outcome == "failed" && !strings.Contains(summary, "check") {
					t.Errorf("main_checks summary = %q, want it to name the failed required check", summary)
				}
				if stages := admittedStages(run); !slices.Equal(stages, []string{"delivery"}) {
					t.Errorf("admitted Stages = %q, want only delivery", stages)
				}
			})
		})
	}
}
