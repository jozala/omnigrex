//go:build integration

package configurabletarget_test

import (
	"net/http"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// review-is-recorded-by-recovery (UI-Q25; M8 plan section 2.5): GitHub
// accepts the Reviewer's review and the response is lost. Once recovery found
// the review, which it does not post again, the conversation holds it once,
// with the activation that submitted it. The memory platform recovers no
// mutation of a completed Turn, so the scenario runs on PostgreSQL alone.
func TestAReviewWhoseResponseWasLostIsRecordedOnce(t *testing.T) {
	t.Parallel()
	const text = "The greeting is right."
	run := newReviewedRun(t, conversationTargets["postgres"], workflowFile(evidenceWorkflow))
	lost := run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: reviewedPullPath + "/reviews", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
	})
	run.Script(baseline.Reviewer, submit(githubapi.ReviewApprove, text), scriptedagent.Finish("stuck", "The review did not answer."))
	run.propose()
	for range 10 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	settle(run.Run)

	if native := run.nativeReviews(); lost() != 1 || len(native) != 1 {
		t.Fatalf("lost responses = %d and native reviews = %+v, want one each", lost(), native)
	}
	activations := run.stageActivations("review")
	if len(activations) != 1 {
		t.Fatalf("review activations = %+v, want one", activations)
	}
	run.wantReviews(of(activations[0].ID, recorded(theReviewer, configurabletarget.VerdictApproved, run.reviewed().HeadSHA, text)))
}
