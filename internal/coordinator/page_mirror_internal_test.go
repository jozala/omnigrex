package coordinator

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// tellsOfMirroring checks what the page tells: whether it has a mirror, which is
// pending or not, and the failures as their part and advice.
func (run *mirroringRun) tellsOfMirroring(when string, mirror *PageMirror, want ...string) {
	run.t.Helper()
	got, failures, err := run.mirroringOf(run.t.Context(), run.item())
	run.must(err)
	told := []string{}
	for _, failure := range failures {
		if failure.Reason == "" || !failure.FailedAt.Equal(run.now) {
			run.t.Errorf("%s the failure %+v has no reason or another time than now", when, failure)
		}
		told = append(told, fmt.Sprintf("%s: %s", failure.Part, failure.Advice))
	}
	if (got == nil) != (mirror == nil) || got != nil && *got != *mirror || !slices.Equal(told, want) {
		run.t.Errorf("%s the page tells of the mirror %+v and the failures %q, want %+v and %q", when, got, told, mirror, want)
	}
}

func (run *mirroringRun) givesUp(lane repository.MirrorLane) {
	run.t.Helper()
	lanes, err := run.config.Repositories.Mirroring.Lanes(run.t.Context(), run.reference.ID)
	run.must(err)
	for _, stored := range lanes {
		if stored.Lane == lane {
			next := stored
			next.Failure, next.FailedAt = fmt.Errorf("%w: GitHub said %s", integration.ErrPermanent, mirroredSecret).Error(), run.now
			if lane == repository.MirrorIssue {
				next.Handled = run.item().Mirror.Changes
			}
			run.must(run.config.Repositories.Mirroring.Save(run.t.Context(), stored, next))
			return
		}
	}
	run.t.Fatalf("there is no lane %s", lane)
}

// An Issue is being created from when a person asks for it until it is there or
// the mirroring gave up, which is a failure with the advice for a Work Item
// without an Issue. Asking again, under a new key, starts anew, and nothing tells of
// the last failure then (UI-Q12, Q15, Q41). A closed Work Item gets no Issue, and the
// page tells why.
func TestThePageTellsThatTheIssueIsBeingCreated(t *testing.T) {
	run := mirroringOf(t, false)
	run.tellsOfMirroring("without an Issue", &PageMirror{Kind: "Issue", Key: "mirror"})
	run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
	run.tellsOfMirroring("while it is closed", &PageMirror{Kind: "Issue", Reason: "W-1 is closed; reopen it first."})
	run.did(run.Reopen(t.Context(), run.reference.ID, run.anew()))
	run.did(run.CreateIssue(t.Context(), run.reference.ID, run.anew()))
	run.tellsOfMirroring("after asking for one", &PageMirror{Kind: "Issue", Pending: true})
	run.givesUp(repository.MirrorIssue)
	run.tellsOfMirroring("after giving up", &PageMirror{Kind: "Issue", Key: fmt.Sprintf("mirror:%d", run.now.UnixMicro())}, "work_item: ISSUE linked false")
	run.did(run.CreateIssue(t.Context(), run.reference.ID, run.anew()))
	run.tellsOfMirroring("after asking again", &PageMirror{Kind: "Issue", Pending: true})
}

// While GitHub collaboration is off, the page tells nothing about an Issue. A
// Review goes on the Change Proposal then, too, so its failure shows (UI-Q41).
func TestThePageTellsOfFailedReviewsWithTheCollaborationOff(t *testing.T) {
	run := mirroringOf(t, true)
	for _, lane := range []repository.MirrorLane{repository.MirrorConversation, repository.MirrorIssue, repository.MirrorReviews} {
		run.givesUp(lane)
	}
	run.tellsOfMirroring("while it is on", &PageMirror{Kind: "Issue", Name: "Issue #7", URL: "https://example.com/7"},
		"conversation: CONVERSATION linked true", "work_item: ISSUE linked true", "reviews: REVIEWS linked true")
	run.config.CollaborationOff = true
	run.tellsOfMirroring("while it is off", nil, "reviews: REVIEWS linked true")
	if kind := run.MirrorKind(); kind != "" {
		t.Errorf("MirrorKind() = %q while it is off, want none", kind)
	}
	_, failures, err := run.mirroringOf(t.Context(), run.item())
	if run.must(err); failures[0].Reason != "GitHub said [REDACTED]" {
		t.Errorf("the reason is %q, want it without the credential", failures[0].Reason)
	}
}
