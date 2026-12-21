package configurabletarget_test

// M7 slice S10 (plan section 3.14; M7-Q66, Q76): which head a github_checks
// Stage on the default branch evaluates and what its timeout reports,
// beyond the scenarios of m7_s10_test.go.
//
//   - The Stage evaluates the default branch's head as it was when its
//     activation started, also when its first read of the head failed and
//     a commit landed before the read was retried (M7-Q66).
//   - A timeout keeps the checks that already failed: the summary of
//     timed_out names the failed and the unfinished checks (M7-Q66, Q76).

import (
	"net/http"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The first poll of main_checks, in the Step that starts it, cannot read
// the default branch's head; a commit lands on the default branch before
// the next poll. The retried read still evaluates the head as it was when
// main_checks started, whose checks pass, and not the newer one, whose
// checks fail (M7-Q66).
func TestDefaultBranchChecksKeepTheHeadAtTheStartAfterAFailedRead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, map[string]string{".omnigrex/workflows/x.yaml": defaultBranchChecksWorkflow, ".omnigrex/team/planner.md": plannerProfile})
		run.Script(baseline.Developer, scriptedagent.Finish("resolved", "Every part of the Issue has merged."))
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The default branch delivers the Issue.", "## Status\n\nDelivered and accepted."))
		head := run.GitHub().DefaultBranchHead()
		// delivery's Turn reads the Issue's comments last before its
		// outcome starts main_checks, whose first poll then reads the
		// default branch's head.
		var hits func() int
		run.GitHub().BeforeCall(http.MethodGet, "/repos/acme/widgets/issues/1/comments", func() {
			hits = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/commits/main", Status: http.StatusBadGateway, Times: 1})
		})
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		checks := activationsOf(mustRead(t, read).Attempts[0], "main_checks")
		if hits == nil || hits() != 1 || len(checks) != 1 || checks[0].Checks == nil || checks[0].Checks.Head != "" {
			t.Fatalf("main_checks activations = %+v, want one whose first read of the default branch's head failed", checks)
		}

		run.AdvanceClock(5 * time.Second)
		later := run.CommitDefaultBranch(maintainer, map[string]string{"docs/later.md": "A change that landed after main_checks started.\n"})
		run.SetCheckSuite(later, "CI", "completed", "failure")
		run.SetCheckRun(later, "check", "completed", "failure")
		run.SetCheckSuite(head, "CI", "completed", "success")
		run.SetCheckRun(head, "check", "completed", "success")
		defaultBranch := defaultBranchRun{Run: run, maintainer: maintainer, read: read, head: head}
		defaultBranch.poll()

		defaultBranch.wantAcceptance(t, "main.passed", "passed", nil, []string{later})
		if checks := activationsOf(mustRead(t, read).Attempts[0], "main_checks"); checks[0].Checks.Head != head {
			t.Errorf("main_checks evaluated %s, want the head %s at its start, not %s", checks[0].Checks.Head, head, later)
		}
	})
}

// A check run fails while another stays in progress past the deadline:
// main_checks decides timed_out, whose summary in acceptance's event input
// names both the failed and the unfinished check, so the Planner can
// report both as gaps (M7-Q66, Q76).
func TestDefaultBranchTimeoutNamesFailedAndUnfinishedChecks(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startDefaultBranchChecks(t, target, defaultBranchChecksWorkflow)
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.SetCheckRun(run.head, "deploy-smoke", "completed", "failure")
		run.SetCheckRun(run.head, "deploy-smoke-microsandbox", "in_progress", "")
		run.SetCheckSuite(run.head, "CI", "in_progress", "")
		run.AdvanceClock(4*time.Hour + baseline.CIPollInterval)
		run.Step()

		run.wantAcceptance(t, "main.timed_out", "timed_out", []string{"Check run deploy-smoke #", ": failure.", "Unfinished: deploy-smoke-microsandbox (check run, in_progress)"},
			[]string{"Check run check #"})
	})
}
