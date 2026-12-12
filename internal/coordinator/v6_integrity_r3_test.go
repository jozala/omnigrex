package coordinator_test

// Phase-two slice V6 integrity review round 3, the D7 pins of the
// resumption backoff: backed-off Work Items never fill the answered page,
// so the Work Items after them still continue; a backed-off Work Item is
// skipped, not the end of the run; the backoff doubles with every failure;
// and it never exceeds an hour.

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// answeredPage reports the answered Work Items in order, at most limit of
// them, as the repository pages them.
type answeredPage struct {
	repository.WorkItems
	answered *[]string
}

func (items answeredPage) Answered(_ context.Context, limit int) ([]string, error) {
	return slices.Clone((*items.answered)[:min(limit, len(*items.answered))]), nil
}

// backedOffCollaboration fails every read of the collaboration of the
// failing Work Items, counting the reads, and holds pending human input for
// the Participant of answered.
type backedOffCollaboration struct {
	repository.Collaboration
	failing               map[string]bool
	answered, participant string
	reads                 *atomic.Int64
}

func (collaborations backedOffCollaboration) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	if collaborations.failing[workItem] {
		collaborations.reads.Add(1)
		return collaboration.State{}, errUnreadableCollaboration
	}
	return failingResumption{Collaboration: collaborations.Collaboration, answered: collaborations.answered, participant: collaborations.participant}.Get(ctx, workItem)
}

// backoff is an effect worker over the harness's repositories whose
// answered Work Items are answered, in order, whose failing Work Items
// cannot be resumed, and whose clock is now.
type backoff struct {
	h      *harness
	worker *coordinator.Coordinator
	now    *time.Time
	reads  *atomic.Int64
}

func newBackoff(t *testing.T, h *harness, answered *[]string, failing map[string]bool, healthy repository.WorkItem) backoff {
	t.Helper()
	now := time.Now()
	reads := &atomic.Int64{}
	config := h.config
	config.Core.Now = func() time.Time { return now }
	config.Core.Repositories.WorkItems = answeredPage{WorkItems: h.config.Core.Repositories.WorkItems, answered: answered}
	participant := ""
	if healthy.ID != "" {
		participant = healthy.Attempts[0].Activations[0].Participant
	}
	config.Core.Repositories.Collaboration = backedOffCollaboration{Collaboration: h.config.Core.Repositories.Collaboration, failing: failing, answered: healthy.ID, participant: participant, reads: reads}
	worker, err := compose(config)
	if err != nil {
		t.Fatal(err)
	}
	return backoff{h: h, worker: worker, now: &now, reads: reads}
}

// run runs the effect worker once and returns the resumptions of failing
// Work Items it tried.
func (b backoff) run() int64 {
	before := b.reads.Load()
	_, _ = b.worker.ProcessEffects(context.Background())
	return b.reads.Load() - before
}

// continued counts the submitted continuations of the waiting activation
// of item.
func (b backoff) continued(item repository.WorkItem) int {
	continuation := item.Attempts[0].Activations[0].ID + ".1"
	count := 0
	for _, request := range b.h.turns.submitted() {
		if request.ID == continuation {
			count++
		}
	}
	return count
}

// D7: a full page of backed-off Work Items is skipped without using up the
// run. The page is extended by the backed-off Work Items, so the answered
// Work Item listed after them still continues. Kills: an Answered limit of
// maxResumed alone, a break at the first backed-off Work Item, and counting
// a skipped Work Item as resumed.
func TestBackedOffWorkItemsDoNotFillTheAnsweredPage(t *testing.T) {
	h := newHarness(t)
	failing := map[string]bool{}
	var answered []string
	for range 17 {
		item, _ := h.waitingWorkItem()
		failing[item.ID] = true
		answered = append(answered, item.ID)
	}
	healthy, _ := h.waitingWorkItem()
	answered = append(answered, healthy.ID)
	b := newBackoff(t, h, &answered, failing, healthy)

	if tried := b.run(); tried != 16 {
		t.Fatalf("first run tried %d failing resumptions, want a full page of 16", tried)
	}
	if continued := b.continued(healthy); continued != 0 {
		t.Fatalf("first run continued the 18th answered Work Item %d times, want it beyond the page", continued)
	}
	b.run()
	if continued := b.continued(healthy); continued != 1 {
		t.Errorf("continuations of the answered Work Item after 16 backed-off ones = %d, want 1: backed-off Work Items must not fill the page", continued)
	}
}

// D7: a backed-off Work Item is skipped, and the answered Work Items after
// it continue in the same run. Kills: a break instead of a continue.
func TestABackedOffWorkItemDoesNotHoldUpTheOnesAfterIt(t *testing.T) {
	h := newHarness(t)
	failing, _ := h.waitingWorkItem()
	healthy, _ := h.waitingWorkItem()
	answered := []string{failing.ID}
	b := newBackoff(t, h, &answered, map[string]bool{failing.ID: true}, healthy)

	if tried := b.run(); tried != 1 {
		t.Fatalf("first run tried %d failing resumptions, want 1", tried)
	}
	answered = []string{failing.ID, healthy.ID}
	if tried := b.run(); tried != 0 {
		t.Errorf("second run at the same instant tried the backed-off Work Item %d times, want it skipped", tried)
	}
	if continued := b.continued(healthy); continued != 1 {
		t.Errorf("continuations of the Work Item after the backed-off one = %d, want 1 in the same run", continued)
	}
}

// D7: the backoff starts at a minute, doubles with every further failure,
// and never exceeds an hour. Kills: a constant backoff, and an uncapped one.
func TestAFailingResumptionBacksOffExponentiallyUpToAnHour(t *testing.T) {
	h := newHarness(t)
	failing, _ := h.waitingWorkItem()
	answered := []string{failing.ID}
	b := newBackoff(t, h, &answered, map[string]bool{failing.ID: true}, repository.WorkItem{})

	if tried := b.run(); tried != 1 {
		t.Fatalf("first run tried %d failing resumptions, want 1", tried)
	}
	for failures, backoff := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
		*b.now = b.now.Add(backoff - time.Second)
		if tried := b.run(); tried != 0 {
			t.Fatalf("after %d failures: retried a second before its backoff of %s passed", failures+1, backoff)
		}
		*b.now = b.now.Add(time.Second)
		if tried := b.run(); tried != 1 {
			t.Fatalf("after %d failures: not retried once its backoff of %s passed (tried %d)", failures+1, backoff, tried)
		}
	}
}
