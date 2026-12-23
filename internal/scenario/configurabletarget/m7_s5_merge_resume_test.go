package configurabletarget_test

// M7 slice S5 (M7-Q26; design section 3.7): the approved head that a merge
// Stage merges is the one the Work Item's latest review_approved
// declaration verified, in whichever Attempt, so a merge Stage that a
// resume starts in a new Attempt merges it; a later review declaration of
// another kind supersedes it.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// rereviewedMergeWorkflow re-reviews a Change Proposal whose merge
// conflicted, and merges after either review outcome, so a merge can
// follow a review that requested changes after an earlier approval.
const rereviewedMergeWorkflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: merge.conflicted
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
      changes_requested:
        kind: review_changes_requested
        actions:
          - omnigrex_event: review.changes
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_event: review.approved
      - omnigrex_event: review.changes
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        actions:
          - omnigrex_event: merge.conflicted
`

// A merge that GitHub refuses because the approvals bypass is missing hands
// off; once the repository owner grants it, omnigrex:run resumes the merge
// Stage in a new Attempt, which holds no review_approved declaration of its
// own, and merges the head that the first Attempt's review approved.
func TestMergeStageResumedAfterARefusalMergesTheApprovedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusMethodNotAllowed,
			Message: "At least 1 approving review is required by reviewers with write access.", Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeRefused, "At least 1 approving review is required")

		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 2 resumed by omnigrex:run and COMPLETED; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
		}
		if outcomes := outcomesOf(item.Attempts[1], "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("Attempt 2 merge outcomes = %q, want one merged", outcomes)
		}
		if reviews := activationsOf(item.Attempts[1], "review"); len(reviews) != 0 {
			t.Errorf("Attempt 2 review activations = %+v, want none: the resume restarts the merge Stage", reviews)
		}
		wantMergedAt(t, run, *approved)
	})
}

// A review that requests changes after an earlier approval supersedes it:
// the merge Stage that follows has no approved head, merges nothing, and
// hands off.
func TestMergeStageRefusesAnApprovalThatALaterReviewSuperseded(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(rereviewedMergeWorkflow))
		scriptProposal(run)
		approveWith(run, setMergeability(run, "dirty"))
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeChangesRequested, "The conflict shows the greeting is outdated."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffMergeRefused)
		if outcomes := outcomesOf(attempt, "review"); !slices.Equal(outcomes, []string{"approved", "changes_requested"}) {
			t.Errorf("review outcomes = %q, want approved and then changes_requested", outcomes)
		}
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"conflicted", ""}) {
			t.Errorf("merge outcomes = %q, want conflicted and then the handed-off merge", outcomes)
		}
		if detail := attempt.Handoff.Detail; !strings.Contains(detail, "no review_approved declaration") {
			t.Errorf("Handoff detail = %q, want it to name the missing approval", detail)
		}
		if got := merges(run); len(got) != 0 {
			t.Errorf("merge calls = %+v, want none", got)
		}
	})
}
