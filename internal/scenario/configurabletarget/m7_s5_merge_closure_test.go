package configurabletarget_test

// M7 slice S5 (M7-Q25; design section 3.7): the Issue that the merged
// Change Proposal closes. GitHub closes the Issue that the Pull Request's
// body references when the merge lands on the default branch, and the
// closure must not cancel the Attempt whose merged outcome is still
// running its actions, however the closure and the merge's poll
// interleave. A human closure of the Issue while the merge Stage polls an
// unmerged Change Proposal still cancels the Attempt (Q12).

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// branchRefPath is the REST path of the Change Proposal's head branch.
const branchRefPath = "/repos/acme/widgets/git/refs/heads/" + branch

// wantIssueClosed checks that the Work Item's Issue is closed on GitHub.
func wantIssueClosed(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == workItem && issue.State != "closed" {
			t.Errorf("Issue #%d is %s, want it closed by the merge of the Change Proposal that references it", workItem, issue.State)
		}
	}
}

// wantMergedOnce checks that the Change Proposal was merged once, at
// approved, that its head branch is gone, and that the Work Item's one
// Attempt COMPLETED with one merged outcome.
func wantMergedOnce(t *testing.T, run *scenario.Run, read workItemReader, approved string) {
	t.Helper()
	wantMergedAt(t, run, approved)
	if got := merges(run); len(got) != 1 {
		t.Errorf("merge calls = %+v, want exactly one", got)
	}
	attempt := wantCompleted(t, run, read)
	if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
		t.Errorf("merge outcomes = %q, want one merged", outcomes)
	}
	wantIssueClosed(t, run)
}

// The merge closes the Issue, whose closure the coordinator takes in while
// the poll that merged still deletes the head branch: the closure records
// the merged outcome, which completes the Attempt, instead of cancelling
// it, and the poll, which finds its activation ended, records nothing.
func TestMergeStageCompletesWhenTheMergeClosesTheIssueDuringBranchDeletion(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		var during repository.WorkItem
		var hookErr error
		run.GitHub().BeforeCall(http.MethodDelete, branchRefPath, func() {
			if hookErr = run.StepOthers(t.Context()); hookErr == nil {
				during, hookErr = read(t.Context())
			}
		})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if hookErr != nil {
			t.Fatal(hookErr)
		}
		if !during.Closed || len(during.Attempts) != 1 || during.Attempts[0].State == repository.AttemptCancelled {
			t.Errorf("Work Item while the poll deleted the head branch: closed %t, Attempts %s; want it closed with its Attempt not cancelled", during.Closed, described(during.Attempts))
		}
		if outcomes := outcomesOf(during.Attempts[0], "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes the closure recorded = %q, want merged", outcomes)
		}
		wantMergedOnce(t, run, read, *approved)
	})
}

// A merge whose response GitHub lost after it merged leaves the merge Stage
// polling; the Issue's closure, which the merge caused, finds the Change
// Proposal merged at the approved head, deletes its head branch, and
// records merged without merging again.
func TestMergeStageCompletesAMergeWhoseResponseWasLost(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantMergedOnce(t, run, read, *approved)
		if _, found := run.GitHub().Branch(branch); found {
			t.Errorf("head branch %s is kept, want it deleted", branch)
		}
		if item := mustRead(t, read); !item.Closed {
			t.Errorf("Work Item is open, want it closed with its Issue")
		}
	})
}

// A human who closes the Issue while the merge Stage polls a Change
// Proposal that is not merged cancels the Attempt: nothing is merged, and
// the head branch stays.
func TestMergeStageIsCancelledWhenAHumanClosesTheIssue(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		run.Step()
		if err := run.GitHub().SetMergeability(pullRequest, "clean"); err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptCancelled {
			t.Errorf("Attempts = %s, want the one Attempt CANCELLED by the human closure", described(attempts))
		}
		wantNotMerged(t, run)
	})
}
