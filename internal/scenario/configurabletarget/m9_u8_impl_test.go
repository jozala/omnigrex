package configurabletarget_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What a person is told before and after an action, so that none of them seems to
// do nothing (M9 slice U8).

type reviewStart struct {
	Verdict string `json:"verdict"`
	Stage   string `json:"stage"`
	Reason  string `json:"reason"`
}

// wantReviewStarts checks what the API tells that a Review with each verdict starts,
// approved, changes_requested, and commented:
// a Stage, or nothing for a reason that holds what is wanted.
func (run *movingRun) wantReviewStarts(when string, want ...reviewStart) {
	run.t.Helper()
	var listed struct {
		ReviewStarts []reviewStart `json:"review_starts"`
	}
	response := run.request(proxied, nil, http.MethodGet, actionsPath, annSigned)
	run.wantAnswer(http.MethodGet, actionsPath, response, http.StatusOK)
	run.read(proxied, actionsPath, annSigned, &listed)
	for index := range want {
		want[index].Verdict = []string{"approved", "changes_requested", "commented"}[index]
		if index < len(listed.ReviewStarts) && want[index].Reason != "" && strings.Contains(listed.ReviewStarts[index].Reason, want[index].Reason) {
			want[index].Reason = listed.ReviewStarts[index].Reason
		}
	}
	if !reflect.DeepEqual(listed.ReviewStarts, want) {
		run.t.Errorf("%s the Reviews start %+v, want %+v", when, listed.ReviewStarts, want)
	}
}

// Before Ann gives a Review, the API tells which verdict starts a Stage of the
// Workflow and why another one starts none, and the Review does just that.
func TestAReviewTellsBeforeWhatItStarts(t *testing.T) {
	t.Parallel()
	nothing := func(reason string) reviewStart { return reviewStart{Reason: reason} }
	movingScenario(t, "a-review-tells-before-what-it-starts", movingFiles(actedWorkflow), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.wantReviewStarts("while the work is idle",
			nothing("no Stage of the Workflow `delivery` starts for a Review that approves"),
			reviewStart{Stage: "respond"},
			nothing("no Stage of the Workflow `delivery` starts for a Review that only comments"))

		gives := func(verdict string) {
			t.Helper()
			review := givenReview{Verdict: verdict, Text: "Shorten it.", Commit: run.offered().ReviewCommit}
			run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		}
		turns := len(run.AgentTurns())
		gives("approved")
		if started := len(run.AgentTurns()) - turns; started != 0 {
			t.Errorf("a Review that starts nothing started %d Turns", started)
		}
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		gives("changes_requested")
		if started := len(run.AgentTurns()) - turns; started != 1 {
			t.Errorf("a Review that starts a Stage started %d Turns, want one", started)
		}

		run.attemptsIn(repository.AttemptHumanHandoff)
		run.wantReviewStarts("in Human Handoff",
			nothing("no Stage of the Workflow"),
			nothing("the work is in Human Handoff, and a Review that requests changes does not start it again"),
			nothing("no Stage of the Workflow"))

		run.acts(configurabletarget.ActionClose, "", "")
		run.wantReviewStarts("closed", nothing("no Stage of the Workflow"), nothing("the Work Item is closed"), nothing("no Stage of the Workflow"))
	})
	limited := strings.Replace(actedWorkflow, "    inputs: [change_proposal, review]\n", "    inputs: [change_proposal, review]\n    max_activations_per_attempt: 1\n", 1)
	movingScenario(t, "a-review-tells-that-it-hands-off", movingFiles(limited), func(t *testing.T, run *movingRun) {
		run.proposes()
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		review := givenReview{Verdict: "changes_requested", Text: "Shorten it.", Commit: run.offered().ReviewCommit}
		run.wantAccepted("the Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
		run.wantReviewStarts("after the only run of the Stage", nothing("no Stage of the Workflow"),
			nothing("the Stage `respond` ran as often as the Workflow allows, so a Review that requests changes moves the work to Human Handoff."),
			nothing("no Stage of the Workflow"))
	})
}
