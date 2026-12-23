//go:build integration

package configurabletarget_test

import (
	"net/http"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// GitHub accepts the Reviewer's review, the response is lost, and bob
// dismisses the review before recovery reads it. Recovery records the Review
// with the verdict that the Reviewer gave (UI-Q53). As in
// TestAReviewWhoseResponseWasLostIsRecordedOnce, PostgreSQL alone recovers it.
func TestAReviewDismissedBeforeItsRecoveryIsRecorded(t *testing.T) {
	t.Parallel()
	const text = "The greeting is wrong."
	run := newReviewedRun(t, conversationTargets["postgres"], workflowFile(evidenceWorkflow))
	lost := run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: reviewedPullPath + "/reviews", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
	})
	run.Script(baseline.Reviewer, submit(githubapi.ReviewRequestChanges, text),
		run.during(func() error { return run.dismiss(scenario.ReviewerApp + "[bot]") }),
		scriptedagent.Finish("stuck", "The review did not answer."))
	run.propose()
	for range 10 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	settle(run.Run)

	if native := run.nativeReviews(); lost() != 1 || len(native) != 1 || native[0].State != "DISMISSED" {
		t.Fatalf("lost responses = %d and native reviews = %+v, want one each, the review dismissed", lost(), native)
	}
	activations := run.stageActivations("review")
	if len(activations) != 1 {
		t.Fatalf("review activations = %+v, want one", activations)
	}
	run.wantReviews(of(activations[0].ID, recorded(theReviewer, configurabletarget.VerdictChangesRequested, run.reviewed().HeadSHA, text)))
}
