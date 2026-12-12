package coordinator_test

// Phase-two V3 review fix round 1, T4 (J4), guards that are green before the
// fix round: the projection job of a Work Item (Q19, decision 0069) projects
// its latest Attempt on the Issue apart from the ordered effect queue.
//
//   - It runs before the effects that follow a change, so the Issue shows
//     the change before, for example, the next Turn is submitted.
//   - A failed try never holds back the effect queue; it is retried a
//     minute later, twice as long after each further try, eight tries in
//     all, and then it is FAILED for that request and never tried again.
//   - A later change of the projected state requests it again with fresh
//     retries, due at once, also after its retries were exhausted.
//   - A change requested while a try holds the claim is projected by a
//     further try: a successful try projects only the requests before its
//     claim, and a failed one leaves the new request due at once.
//   - A try whose claim another drain took over after its lease records
//     nothing.
//
// The coordinator's clock is the test's, so the schedule of the tries is
// measured on it.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	developingLabel   = "omnigrex:developing"
	humanHandoffLabel = "omnigrex:human-handoff"
)

// developingSkeleton is the walking skeleton whose development Stage shows
// developingLabel while it is active, and whose Human Handoff shows
// humanHandoffLabel (V12: a Definition declares its indicators, Q31, Q32).
var developingSkeleton = strings.Replace(
	strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: "+developingLabel+"}\n", 1),
	"version: 1\n", "version: 1\nstates:\n  human_handoff: {github_label: "+humanHandoffLabel+"}\n", 1)

// hookedGitHub runs added after every Issue label addition that reached
// GitHub, with the labels it added and its error.
type hookedGitHub struct {
	githubprovider.GitHub

	mutex sync.Mutex
	added func(labels []string, err error)
}

func (github *hookedGitHub) AddIssueLabels(ctx context.Context, credential, owner, repository string, issue int, labels []string) ([]githubapi.Label, error) {
	result, err := github.GitHub.AddIssueLabels(ctx, credential, owner, repository, issue, labels)
	github.mutex.Lock()
	added := github.added
	github.mutex.Unlock()
	if added != nil {
		added(labels, err)
	}
	return result, err
}

func (github *hookedGitHub) onAdd(added func(labels []string, err error)) {
	github.mutex.Lock()
	github.added = added
	github.mutex.Unlock()
}

// labelsAtSubmission records the Issue's labels whenever a Turn is
// submitted.
type labelsAtSubmission struct {
	*fakeTurns
	labels func() []string

	mutex    sync.Mutex
	recorded [][]string
}

func (turns *labelsAtSubmission) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	labels := turns.labels()
	turns.mutex.Lock()
	turns.recorded = append(turns.recorded, labels)
	turns.mutex.Unlock()
	return turns.fakeTurns.Submit(ctx, request)
}

// projectionHarness is a harness on the test's clock, with the Definition
// developingSkeleton, hooked label additions, the Issue's labels recorded
// at every Turn submission, and results the test publishes.
type projectionHarness struct {
	*harness
	clock     *testClock
	items     *createdWorkItems
	github    *hookedGitHub
	submitted *labelsAtSubmission
	results   *oneResult
	issue     int
}

func newProjectionHarness(t *testing.T) *projectionHarness {
	t.Helper()
	h := &projectionHarness{harness: newHarness(t), clock: &testClock{at: time.Now()}, results: &oneResult{}}
	if _, err := h.harness.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": developingSkeleton}); err != nil {
		t.Fatal(err)
	}
	h.issue = h.openIssue()
	h.items = &createdWorkItems{WorkItems: h.config.Core.Repositories.WorkItems}
	h.github = &hookedGitHub{GitHub: h.config.Provider.GitHub}
	h.submitted = &labelsAtSubmission{fakeTurns: h.turns, labels: h.issueLabels}
	config := h.config
	config.Core.Repositories.WorkItems, config.Provider.GitHub, config.Core.Now = h.items, h.github, h.clock.now
	config.Core.Turns, config.Core.Results = h.submitted, h.results
	var err error
	if err = h.recompose(config); err != nil {
		t.Fatal(err)
	}
	return h
}

// issueLabels returns the Issue's labels.
func (h *projectionHarness) issueLabels() []string {
	for _, issue := range h.harness.github.Projection().Issues {
		if issue.Number == h.issue {
			labels := slices.Clone(issue.Labels)
			slices.Sort(labels)
			return labels
		}
	}
	return nil
}

// bindIssue binds the Issue to Workflow x, which drains what the binding
// queued.
func (h *projectionHarness) bindIssue() {
	h.t.Helper()
	delivery := h.labelAsUser(h.maintainer, h.issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		h.t.Fatalf("Complete() error = %v", err)
	}
}

// item reads the Work Item.
func (h *projectionHarness) item() repository.WorkItem {
	h.t.Helper()
	item, err := h.items.Get(context.Background(), h.items.only())
	if err != nil {
		h.t.Fatal(err)
	}
	return item
}

// endWithoutAnOutcome publishes the result of the development Turn, which
// declared nothing, so its consumption moves the Work Item to Human
// Handoff: a change of the projected state.
func (h *projectionHarness) endWithoutAnOutcome() {
	h.t.Helper()
	activation := h.item().Attempts[0].Activations[0]
	h.results.publish(turnexecution.PublishedResult{
		RequestID: activation.TurnRequestID, AgentTurnID: "turn-" + activation.TurnRequestID, ExecutionEpoch: 1, Route: route,
		Technical: turnexecution.TechnicalResult{},
	})
	if consumed, err := h.coordinator.ConsumeResult(context.Background()); err != nil || !consumed {
		h.t.Fatalf("ConsumeResult() = %t, %v, want the result consumed", consumed, err)
	}
}

// processEffects runs the effect worker until nothing is due.
func (h *projectionHarness) processEffects() {
	h.t.Helper()
	for range 20 {
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			h.t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			return
		}
	}
	h.t.Fatal("ProcessEffects() never ran out of due work")
}

// failStatusLabel makes every addition of the status label fail and returns
// the number of additions that reached GitHub.
func (h *projectionHarness) failStatusLabel(times int) func() int {
	return h.harness.github.InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: developingLabel, Status: http.StatusBadGateway, Times: times,
	})
}

// The projection runs before the effects that follow the change it
// projects: the Turn is submitted once the Issue shows the Stage's status
// label, and the projection is recorded as done.
func TestTheProjectionRunsBeforeTheEffectsOfAChange(t *testing.T) {
	h := newProjectionHarness(t)
	h.bindIssue()
	if len(h.submitted.recorded) != 1 || !slices.Contains(h.submitted.recorded[0], developingLabel) {
		t.Fatalf("Issue labels at the Turn submissions = %q, want one submission after %s was projected", h.submitted.recorded, developingLabel)
	}
	projection := h.item().Projection
	if projection.Requested == 0 || projection.Projected != projection.Requested || projection.Tries != 1 || projection.LastError != "" || projection.Failed {
		t.Errorf("Projection = %+v, want every request projected by one try", projection)
	}
}

// A failed projection never holds back the effect queue, and it is retried
// with backoff: a minute after the first try, twice as long after each
// further one, until eight tries failed. Then it is FAILED for the request,
// never tried again, and nothing it requested counts as projected.
func TestAFailedProjectionIsRetriedWithBackoffUntilItsTriesAreExhausted(t *testing.T) {
	h := newProjectionHarness(t)
	hits := h.failStatusLabel(-1)
	h.bindIssue()
	if len(h.turns.submitted()) != 1 {
		t.Fatalf("submitted Turns = %d, want the Turn submitted although its projection failed", len(h.turns.submitted()))
	}
	for try := 1; try <= 8; try++ {
		projection := h.item().Projection
		if hits() != try || projection.Tries != try || projection.LastError == "" || projection.Projected != 0 || !projection.ClaimedUntil.IsZero() {
			t.Fatalf("after try %d: %d status label additions, Projection %+v, want %d failed tries recorded", try, hits(), projection, try)
		}
		if try == 8 {
			if !projection.Failed {
				t.Fatalf("Projection after eight tries = %+v, want it FAILED", projection)
			}
			break
		}
		backoff := time.Minute << (try - 1)
		if projection.Failed || !projection.NotBefore.Equal(h.clock.now().Add(backoff)) {
			t.Fatalf("Projection after try %d = %+v, want a retry %s later", try, projection, backoff)
		}
		h.clock.advance(backoff - time.Second)
		h.processEffects()
		if hits() != try {
			t.Fatalf("the projection was tried again %s after try %d, want it to wait %s", backoff-time.Second, try, backoff)
		}
		h.clock.advance(time.Second)
		h.processEffects()
	}
	h.clock.advance(7 * 24 * time.Hour)
	if processed, err := h.coordinator.ProcessEffects(context.Background()); err != nil || processed {
		t.Errorf("ProcessEffects() after the exhausted projection = %t, %v, want nothing due", processed, err)
	}
	if hits() != 8 {
		t.Errorf("status label additions = %d, want 8 and no more", hits())
	}
}

// A later change of the projected state requests the projection again,
// with fresh retries, due at once, after its retries were exhausted. The
// Human Handoff adds no status label, so the fault does not fail it.
func TestANewChangeRequestsAnExhaustedProjectionAgain(t *testing.T) {
	h := newProjectionHarness(t)
	h.failStatusLabel(-1)
	h.bindIssue()
	for range 8 {
		h.clock.advance(3 * time.Hour)
		h.processEffects()
	}
	if projection := h.item().Projection; !projection.Failed {
		t.Fatalf("Projection = %+v, want its retries exhausted", projection)
	}

	h.endWithoutAnOutcome()
	projection := h.item().Projection
	if projection.Failed || projection.Projected != projection.Requested || projection.Tries != 1 || projection.LastError != "" {
		t.Errorf("Projection = %+v, want the new request projected by its first fresh try", projection)
	}
	if labels := h.issueLabels(); !slices.Equal(labels, []string{humanHandoffLabel, "omnigrex:workflow:x"}) {
		t.Errorf("Issue labels = %q, want the Human Handoff projected", labels)
	}
}

// A change requested while a try holds the claim is projected by a further
// try, without a clock advance, whether the claimed try fails or succeeds:
// a successful try counts as projected only what was requested before its
// claim, and a failed one leaves the new request due at once.
func TestAChangeDuringAProjectionTryIsProjectedByAnotherTry(t *testing.T) {
	for name, fail := range map[string]bool{"a failed try": true, "a successful try": false} {
		t.Run(name, func(t *testing.T) {
			h := newProjectionHarness(t)
			hits := func() int { return 0 }
			if fail {
				hits = h.failStatusLabel(1)
			}
			var once sync.Once
			h.github.onAdd(func(labels []string, _ error) {
				if slices.Contains(labels, developingLabel) {
					once.Do(h.endWithoutAnOutcome)
				}
			})
			h.bindIssue()

			if fail && hits() != 1 {
				t.Fatalf("status label additions that failed = %d, want the claimed try's", hits())
			}
			projection := h.item().Projection
			if projection.Requested < 2 || projection.Projected != projection.Requested || projection.Failed || !projection.NotBefore.IsZero() {
				t.Errorf("Projection = %+v, want the change during the try projected by a further try", projection)
			}
			if labels := h.issueLabels(); !slices.Equal(labels, []string{humanHandoffLabel, "omnigrex:workflow:x"}) {
				t.Errorf("Issue labels = %q, want the Human Handoff projected without a clock advance", labels)
			}
		})
	}
}

// A try that outlived its claim's lease records nothing: another drain
// took the projection over and projected it, so the stale try's failure
// neither schedules a retry nor records its error.
func TestAStaleProjectionTryRecordsNothing(t *testing.T) {
	h := newProjectionHarness(t)
	h.failStatusLabel(1)
	var once sync.Once
	h.github.onAdd(func(labels []string, err error) {
		if err != nil && slices.Contains(labels, developingLabel) {
			once.Do(func() {
				h.clock.advance(2 * time.Minute)
				h.processEffects()
			})
		}
	})
	h.bindIssue()

	projection := h.item().Projection
	if projection.Projected != projection.Requested || projection.Tries != 2 || projection.LastError != "" || !projection.NotBefore.IsZero() || projection.Failed {
		t.Errorf("Projection = %+v, want the takeover's success recorded and nothing of the stale try", projection)
	}
	if labels := h.issueLabels(); !slices.Equal(labels, []string{developingLabel, "omnigrex:workflow:x"}) {
		t.Errorf("Issue labels = %q, want the status label projected by the takeover", labels)
	}
}
