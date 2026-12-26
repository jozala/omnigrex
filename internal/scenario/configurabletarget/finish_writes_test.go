package configurabletarget_test

// What a person sent counts whether or not they wait for the answer: a browser that
// leaves the page ends its request, and nothing that the request started.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// submissions are the submissions of Turns for the Work Item number: how many are done,
// and whether one runs now.
func (run *movingRun) submissions(ctx context.Context, number int64) (done int, runs bool, err error) {
	items := run.repositories().WorkItems
	id, err := items.Numbered(ctx, number)
	if errors.Is(err, repository.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	item, err := items.Get(ctx, id)
	for _, effect := range item.Effects {
		if effect.Kind != repository.EffectKindSubmitTurn {
			continue
		}
		if effect.State == repository.EffectDone {
			done++
		}
		runs = runs || !effect.ClaimedUntil.IsZero()
	}
	return done, runs, err
}

// sendsAndLeaves sends body to path as Ann's browser does, which leaves while Omnigrex
// submits the Turn that this starts for the Work Item number. It returns once Omnigrex
// is done with the request.
func (run *movingRun) sendsAndLeaves(path, key string, body any, number int64) {
	run.t.Helper()
	handler := run.core.UI(proxied, nil)
	ended, served := make(chan struct{}), make(chan struct{})
	listener := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		defer close(served)
		context.AfterFunc(request.Context(), func() { close(ended) })
		handler.ServeHTTP(response, request)
	}))
	defer listener.Close()

	ctx, leave := context.WithCancel(run.t.Context())
	defer leave()
	left := false
	// The submission reads the Agent Profiles, which other parts of a write may do, too.
	var beforeProfiles func()
	beforeProfiles = func() {
		_, runs, err := run.submissions(run.t.Context(), number)
		if err != nil {
			run.t.Error(err)
		}
		if !runs {
			run.GitHub().BeforeCall(http.MethodGet, profilesPath, beforeProfiles)
			return
		}
		left = true
		leave()
		<-ended
	}
	run.GitHub().BeforeCall(http.MethodGet, profilesPath, beforeProfiles)

	encoded, err := json.Marshal(body)
	run.must(err)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, listener.URL+path, bytes.NewReader(encoded))
	run.must(err)
	request.Header.Set("Content-Type", "application/json")
	for name, value := range withKey(actingAnn, key) {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err == nil {
		_ = response.Body.Close()
		run.t.Fatalf("POST %s = %d, want Ann to leave before the answer", path, response.StatusCode)
	}
	<-served
	if !left {
		run.t.Fatalf("POST %s failed with %v before a Turn was submitted", path, err)
	}
}

// profilesPath is where the Code Host lists the Agent Profiles.
const profilesPath = "/repos/acme/widgets/contents/.omnigrex/team"

// Ann sends something that starts a Stage and leaves the page while Omnigrex submits
// the Turn. The Turn is submitted all the same, at once: no time passes here, so
// nothing waits for a retry.
func TestWhatAPersonSentIsDoneWhenTheyLeave(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		number int64
		stage  string
		sends  func(run *movingRun)
	}{
		"a Review": {1, "respond", func(run *movingRun) {
			run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
			run.sendsAndLeaves(reviewsPath, uuid.NewString(), givenReview{Verdict: "changes_requested", Text: "Shorten it.", Commit: run.offered().ReviewCommit}, 1)
		}},
		"an action": {1, "look", func(run *movingRun) {
			run.Script(planner, planned("Look twice."))
			run.sendsAndLeaves(actionsPath+"/again", run.sees("again").Key, map[string]string{}, 1)
		}},
		"a new Work Item with a Workflow": {2, "develop", func(run *movingRun) {
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
			item := greeting
			item.Workflow = "delivery"
			run.sendsAndLeaves(workItemsPath, uuid.NewString(), item, 2)
		}},
	} {
		movingScenario(t, "what-a-person-sent-is-done-when-they-leave/"+name, movingFiles(actedWorkflow), func(t *testing.T, run *movingRun) {
			run.proposes()
			before, _, err := run.submissions(t.Context(), tc.number)
			run.must(err)
			tc.sends(run)
			after, runs, err := run.submissions(t.Context(), tc.number)
			if run.must(err); after != before+1 || runs {
				t.Errorf("%d Turns were submitted, and one is still claimed: %t, want one and none", after-before, runs)
			}
			run.Step()
			if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"develop", tc.stage}) {
				t.Errorf("the Stages %q ran, want %s after develop, without a wait", stages, tc.stage)
			}
		})
	}
}
