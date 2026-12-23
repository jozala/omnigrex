package coordinator_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
)

// M6 P5 (plan section 3.4): every try of an action's effect tells its
// provider its number, from 1, and when the effect's first try was claimed,
// the same for every try, so a provider can skip looking for what an earlier
// try did on the first try and bound that lookup on a retry.
func TestAnActionRequestCarriesItsTryAndTheEffectsFirstTry(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(onStartLabel)
	start := time.Now()
	clock := &testClock{at: start}
	failed := false
	spy := &providerSpy{}
	spy.act = func(ctx context.Context, request integration.ActionRequest) (integration.Published, error) {
		if request.Kind == githubprovider.ActionLabelAdd && !failed {
			failed = true
			return integration.Published{}, errors.New("GitHub is unavailable")
		}
		return spy.Provider.Act(ctx, request)
	}
	h.spied(spy, func(config *configurabletarget.Composition) { config.Core.Now = clock.now })
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	clock.advance(2 * time.Minute)
	for range 10 {
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}

	var tries []integration.ActionRequest
	for _, request := range spy.requests() {
		if request.Kind == githubprovider.ActionLabelAdd {
			tries = append(tries, request)
		}
	}
	if len(tries) != 2 {
		t.Fatalf("label action requests = %+v, want the failed try and its retry", tries)
	}
	if tries[0].Try != 1 || tries[1].Try != 2 {
		t.Errorf("tries = %d and %d, want 1 and 2", tries[0].Try, tries[1].Try)
	}
	if !tries[0].FirstTry.Equal(start) || !tries[1].FirstTry.Equal(start) {
		t.Errorf("first tries = %s and %s, want both the first claim's time %s", tries[0].FirstTry, tries[1].FirstTry, start)
	}
}
