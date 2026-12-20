package configurabletarget_test

// M7 slice S5 (M7-Q25, Q26; design section 3.7): the github_merge Stage's
// failures beside a conflict, each of which merges nothing that was not
// approved and hands the Work Item off with its cause, and the merge whose
// response GitHub lost, which a later poll completes. They extend the
// acceptance scenarios of m7_s5_merge_test.go with the causes those leave
// out.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// unapprovedMergeWorkflow merges the published Change Proposal without a
// review, so its Attempts never hold a review_approved declaration.
const unapprovedMergeWorkflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  merge:
    kind: github_merge
    method: merge
    deadline: 1h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        ends_attempt: true
`

// mergeDeadline is the deadline of mergeWorkflow's merge Stage.
const mergeDeadline = 2 * time.Hour

// wantMergeHandoff checks that the Work Item's one Attempt handed off on
// its one merge activation for cause, with a detail that contains detail,
// and returns the Handoff.
func wantMergeHandoff(t *testing.T, run *scenario.Run, read workItemReader, cause repository.HandoffCause, detail string) repository.Handoff {
	t.Helper()
	attempt := wantHandoff(t, mustRead(t, read), cause)
	merge := activationsOf(attempt, "merge")
	if len(merge) != 1 || attempt.Handoff.Activation != merge[0].ID || merge[0].Outcome != "" {
		t.Errorf("Handoff %+v, merge activations %+v: want the one merge activation handed off without an outcome", attempt.Handoff, merge)
	}
	if !strings.Contains(attempt.Handoff.Detail, detail) {
		t.Errorf("Handoff detail = %q, want it to contain %q", attempt.Handoff.Detail, detail)
	}
	if labels := issueLabelsOf(run); !slices.Contains(labels, "omnigrex:human-handoff") {
		t.Errorf("Issue labels = %q, want omnigrex:human-handoff", labels)
	}
	return *attempt.Handoff
}

// A merge Stage in an Attempt without a review_approved declaration has no
// approved head, so it merges nothing and hands off (section 3.7).
func TestMergeStageWithoutApprovalHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(unapprovedMergeWorkflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantNotMerged(t, run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeRefused, "no review_approved declaration")
	})
}

// A Change Proposal that a human closed while the merge Stage waited for
// GitHub's mergeability is merged by nobody: the Stage hands off (M7-Q25).
func TestMergeStageHandsOffAClosedChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if err := run.GitHub().ClosePullRequest(maintainer, pullRequest); err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		if got := merges(run); len(got) != 0 {
			t.Errorf("merge calls = %+v, want none", got)
		}
		wantMergeHandoff(t, run, read, repository.HandoffChangeProposalChanged, "was closed")
	})
}

// A merge Stage whose deadline passes while GitHub still computes the
// mergeability hands off (M7-Q26).
func TestMergeStageTimesOutWhileGitHubComputesMergeability(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s within the deadline, want the Attempt ACTIVE", described(attempts))
		}
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}

		wantNotMerged(t, run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeTimedOut, "within 2h0m0s")
	})
}

// A merge that GitHub refuses, for a reason other than a conflict, or for
// which it denies the Developer App permission, hands off with GitHub's
// message and merges nothing (M7-Q25).
func TestMergeStageHandsOffARefusedMerge(t *testing.T) {
	t.Parallel()
	for name, refusal := range map[string]struct {
		status          int
		message, detail string
	}{
		"refused merge":     {http.StatusMethodNotAllowed, `Required status check "ci" is expected.`, `GitHub refused to merge Pull Request #2: Required status check "ci" is expected.`},
		"denied permission": {http.StatusForbidden, "Resource not accessible by integration", "GitHub denied the Developer App permission to merge Pull Request #2: Resource not accessible by integration"},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := mergeRun(t, target)
				hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: refusal.status, Message: refusal.message, Times: -1})
				scriptProposal(run)
				approveWith(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)

				if hits() != 1 {
					t.Errorf("merge tries = %d, want one", hits())
				}
				wantNotMerged(t, run)
				wantMergeHandoff(t, run, read, repository.HandoffMergeRefused, refusal.detail)
			})
		})
	}
}

// A merge whose response GitHub lost after it merged waits for the next
// poll, which finds the Change Proposal merged at the approved head,
// deletes its head branch, and decides merged without merging again.
func TestMergeStageCompletesAMergeWhoseResponseWasLost(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s after the lost response, want the Attempt ACTIVE until the next poll", described(attempts))
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantMergedAt(t, run, *approved)
		attempt := wantCompleted(t, run, read)
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}

// A head branch that GitHub refuses to delete stays, and the merge, which
// happened, still decides merged, whose summary says the branch remains.
func TestMergeStageKeepsAHeadBranchGitHubRefusesToDelete(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodDelete, Path: "/repos/acme/widgets/git/refs/heads/" + branch, Status: http.StatusForbidden, Times: -1})
		scriptProposal(run)
		approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if pull := projectedPull(t, run); !pull.Merged {
			t.Errorf("Change Proposal = %+v, want it merged", pull)
		}
		if _, found := run.GitHub().Branch(branch); !found {
			t.Errorf("head branch %s is gone, want it kept", branch)
		}
		attempt := wantCompleted(t, run, read)
		merge := activationsOf(attempt, "merge")
		if len(merge) != 1 || merge[0].Outcome != "merged" || !strings.Contains(merge[0].OutcomeSummary, "could not be deleted") {
			t.Errorf("merge activations = %+v, want merged with a summary that says the head branch could not be deleted", merge)
		}
	})
}
