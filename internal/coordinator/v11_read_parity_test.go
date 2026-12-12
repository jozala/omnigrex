package coordinator_test

// Slice V11 fix round 1 (correctness nit 4, integrity N3): the repository
// environment (.omnigrex/environment.yaml, LL1, decision 0012) is read only
// when a Participant is bound, at the start of an Attempt or the first
// submission of a Participant in it, and from the listing of .omnigrex that
// the submission already makes at the same commit. Any other submission of
// a Turn, such as a retry or a later Stage of a Participant already bound in
// the Attempt, costs the base reads: one listing of .omnigrex and no read
// of the environment. The retries here are the retry of a failed
// submission effect and the infrastructure retry (V7), a new Turn request
// of the same activation and Participant.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	omnigrexListing       = "GET /repos/acme/widgets/contents/.omnigrex"
	environmentRead       = "GET /repos/acme/widgets/contents/.omnigrex/environment.yaml"
	readParityEnvironment = "version: 1\nimage: registry.example/widgets-environment@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nplatform: linux/amd64\nrequirements: [tool-installation]\n"
)

// failingTurns fails the next failures Turn submissions, after every read
// the submission makes, as an unavailable platform does.
type failingTurns struct {
	*fakeTurns

	mutex    sync.Mutex
	failures int
}

func (turns *failingTurns) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	turns.mutex.Lock()
	fail := turns.failures > 0
	if fail {
		turns.failures--
	}
	turns.mutex.Unlock()
	if fail {
		return turnexecution.TurnAcceptance{}, errors.New("the platform is unavailable")
	}
	return turns.fakeTurns.Submit(ctx, request)
}

func (turns *failingTurns) failNext(failures int) {
	turns.mutex.Lock()
	defer turns.mutex.Unlock()
	turns.failures = failures
}

func countOf(requests []string, request string) int {
	count := 0
	for _, got := range requests {
		if got == request {
			count++
		}
	}
	return count
}

// wantSubmissionReads checks that requests list .omnigrex at most once,
// one listing shared by the Profile and environment reads (a cached read
// makes none), and read the repository environment environmentReads times.
func wantSubmissionReads(t *testing.T, requests []string, environmentReads int, submission string) {
	t.Helper()
	if listings := countOf(requests, omnigrexListing); listings > 1 {
		t.Errorf("%s listed .omnigrex %d times, want at most once, shared by the Profile and the environment reads:\n  %q", submission, listings, requests)
	}
	if reads := countOf(requests, environmentRead); reads != environmentReads {
		t.Errorf("%s read %s %d times, want %d", submission, environmentRead, reads, environmentReads)
	}
}

func TestOnlyBindingAParticipantReadsTheRepositoryEnvironment(t *testing.T) {
	h := &retryHarness{harness: newHarness(t), results: &queuedResults{}}
	h.items = &createdWorkItems{WorkItems: h.config.Core.Repositories.WorkItems}
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/environment.yaml": readParityEnvironment}); err != nil {
		t.Fatal(err)
	}
	clock := &testClock{at: time.Now()}
	turns := &failingTurns{fakeTurns: h.turns}
	h.config.Core.Repositories.WorkItems, h.config.Core.Results = h.items, h.results
	h.config.Core.InfrastructureRetryLimit = 1
	h.config.Core.Now, h.config.Core.Turns = clock.now, turns
	counted := h.counting()
	issue := h.openIssue()

	// The binding's first submission binds the developer Participant and
	// fails after its reads.
	turns.failNext(1)
	binding := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	counted.reset()
	if err := h.complete(h.claim(binding), h.normalized(binding), 1); err != nil {
		t.Fatalf("Complete() of the binding error = %v", err)
	}
	wantSubmissionReads(t, counted.all(), 1, "the submission that binds the developer Participant")
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Fatalf("Turn requests after the failed submission = %+v, want none", requests)
	}

	counted.reset()
	clock.advance(2 * time.Minute)
	for drained := 0; ; drained++ {
		if drained == 20 {
			t.Fatal("ProcessEffects never ran out of due effects")
		}
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}
	requests := h.turns.submitted()
	if len(requests) != 1 {
		t.Fatalf("Turn requests after the retried submission = %+v, want development's", requests)
	}
	wantSubmissionReads(t, counted.all(), 0, "the retried submission effect")

	counted.reset()
	h.end(requests[0], 1, turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure, PromptDiagnostic: "the Runtime Process exited"})
	retried := h.turns.submitted()
	if len(retried) != 2 || retried[1].SessionID != requests[0].SessionID {
		t.Fatalf("Turn requests = %+v, want the infrastructure retry in the Agent Session of the same Participant", retried)
	}
	wantSubmissionReads(t, counted.all(), 0, "the infrastructure retry's submission")
}
