package coordinator_test

// Phase-two slice V6 review fix round 2, decision D7 (n3) with the
// integrity review's N1a: a Work Item whose resumption keeps failing backs
// off on its own. It neither stops other answered Work Items from
// continuing nor makes every run of the effect worker fail, and it is tried
// again once its backoff passes. Written before the fix.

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

// answeredInOrder reports the same Work Items as answered on every call, in
// order, as the repository does while their waits stay open with pending
// human input.
type answeredInOrder struct {
	repository.WorkItems
	answered []string
}

func (items answeredInOrder) Answered(context.Context, int) ([]string, error) {
	return slices.Clone(items.answered), nil
}

// failingResumption fails every read of one Work Item's collaboration,
// counting the reads, and holds pending human input for the Participant of
// another.
type failingResumption struct {
	repository.Collaboration
	failing, answered, participant string
	reads                          *atomic.Int64
}

func (collaborations failingResumption) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	if workItem == collaborations.failing {
		collaborations.reads.Add(1)
		return collaboration.State{}, errUnreadableCollaboration
	}
	state, err := collaborations.Collaboration.Get(ctx, workItem)
	if err != nil || workItem != collaborations.answered {
		return state, err
	}
	state.Inputs = append(state.Inputs, collaboration.Input{
		Reference: "A1", ID: "input-1", Kind: "answer", Body: "Use English.", ParticipantID: collaborations.participant,
		Actor: collaboration.Actor{ID: "alice"}, Source: collaboration.Source{Channel: "github_issue_comment", ID: "4002"}, AcceptedAt: time.Now(),
	})
	return state, nil
}

func TestAPersistentlyFailingResumptionBacksOffAlone(t *testing.T) {
	h := newHarness(t)
	failing, _ := h.waitingWorkItem()
	answered, _ := h.waitingWorkItem()
	activation := answered.Attempts[0].Activations[0]

	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	reads := &atomic.Int64{}
	config := h.config
	config.Now = func() time.Time { return time.Unix(0, now.Load()) }
	config.Repositories.WorkItems = answeredInOrder{WorkItems: h.config.Repositories.WorkItems, answered: []string{failing.ID, answered.ID}}
	config.Repositories.Collaboration = failingResumption{
		Collaboration: h.config.Repositories.Collaboration, failing: failing.ID, answered: answered.ID, participant: activation.Participant, reads: reads,
	}
	worker, err := coordinator.New(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var failed int
	for range 10 {
		if _, err := worker.ProcessEffects(ctx); err != nil {
			failed++
		}
	}

	continuation := activation.ID + ".1"
	continued := 0
	for _, request := range h.turns.submitted() {
		if request.ID == continuation {
			continued++
		}
	}
	if continued != 1 {
		t.Errorf("continuations %s of the answered Work Item submitted %d times, want once beside the failing Work Item", continuation, continued)
	}
	if failed == 10 {
		t.Errorf("all 10 runs of the effect worker failed, want the failing resumption backed off on its own instead of failing every run")
	}
	if tries := reads.Load(); tries == 0 || tries >= 10 {
		t.Errorf("resumptions of the failing Work Item tried %d times in 10 runs at one instant, want it tried and then backed off", tries)
	}

	before := reads.Load()
	now.Add(int64(24 * time.Hour))
	_, _ = worker.ProcessEffects(ctx)
	if reads.Load() == before {
		t.Errorf("the failing Work Item was never tried again a day later, want it retried once its backoff passed")
	}
	stored, err := h.config.Repositories.WorkItems.Get(ctx, failing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(stored.Waits, repository.Wait.Open) {
		t.Errorf("waits of the failing Work Item = %+v, want its wait still open", stored.Waits)
	}
}
