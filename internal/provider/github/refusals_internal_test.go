package github

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// A refusal speaks of the Issue on a Work Item that has one, and of the Work
// Item otherwise, whose conversation alone tells it.
func TestARefusalNamesWhatTheWorkItemHas(t *testing.T) {
	linked := integration.WorkItemReference{Issue: repository.LinkedIssue{ID: 1, Number: 1}}
	for _, tc := range []struct {
		refusal            integration.Refusal
		withIssue, without string
	}{
		{
			integration.Refusal{Cause: integration.RefusedSubjectClosed},
			"the Issue is closed, and a closed Issue starts no work. Reopen it, then trigger it again.",
			"the Work Item is closed, and a closed Work Item starts no work. Reopen it, then trigger it again.",
		},
		{
			integration.Refusal{Cause: integration.RefusedFinishing, Closure: true, Attempt: 1},
			"the Turn that the closure of the Issue stopped in Attempt 1 is still finishing. Trigger it again once it has finished.",
			"the Turn that the closure of the Work Item stopped in Attempt 1 is still finishing. Trigger it again once it has finished.",
		},
		{
			integration.Refusal{Cause: integration.RefusedMerged, ChangeProposal: 2},
			"its Change Proposal, Pull Request #2, was merged, so no Stage works on it again. Open a new Issue for further work.",
			"its Change Proposal, Pull Request #2, was merged, so no Stage works on it again. Open a new Work Item for further work.",
		},
	} {
		if got := attemptReason(tc.refusal, ""); got != tc.without {
			t.Errorf("without a Linked Issue: %q, want %q", got, tc.without)
		}
		tc.refusal.WorkItem = linked
		if got := attemptReason(tc.refusal, ""); got != tc.withIssue {
			t.Errorf("with a Linked Issue: %q, want %q", got, tc.withIssue)
		}
	}
}
