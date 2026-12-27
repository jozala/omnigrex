package coordinator_test

// Phase-two slice V6 review fix round 3, nit N-5: the D7 backoff of a Work
// Item is forgotten whenever it resumes by any path. Written before the
// fix.

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// toggledResumption fails every read of one Work Item's collaboration while
// failing is set, and otherwise holds pending human input for its
// Participant.
type toggledResumption struct {
	repository.Collaboration
	workItem, participant string
	failing               *atomic.Bool
}

func (collaborations toggledResumption) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	if workItem != collaborations.workItem {
		return collaborations.Collaboration.Get(ctx, workItem)
	}
	if collaborations.failing.Load() {
		return collaboration.State{}, errUnreadableCollaboration
	}
	return failingResumption{Collaboration: collaborations.Collaboration, answered: workItem, participant: collaborations.participant}.Get(ctx, workItem)
}

// Round 3, N-5: a Work Item backed off after a failed resumption that then
// resumes by another path, here the consumption of its asking Turn's
// result, forgets its backoff. When its continued Turn waits again and is
// answered, the effect worker continues it at once, not after the stale
// backoff. Written before the fix.
func TestAResumptionByAnotherPathClearsTheBackoff(t *testing.T) {
	h := newHarness(t)
	item, request := h.waitingWorkItem()
	activation := item.Attempts[0].Activations[0]

	failing := &atomic.Bool{}
	failing.Store(true)
	results := &oneResult{}
	now := time.Now()
	config := h.config
	config.Core.Now = func() time.Time { return now }
	config.Core.Results = results
	config.Core.Repositories.WorkItems = answeredInOrder{WorkItems: h.config.Core.Repositories.WorkItems, answered: []string{item.ID}}
	config.Core.Repositories.Collaboration = toggledResumption{Collaboration: h.config.Core.Repositories.Collaboration, workItem: item.ID, participant: activation.Participant, failing: failing}
	worker, err := compose(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := worker.ProcessEffects(ctx); err == nil {
		t.Fatal("ProcessEffects() with an unreadable collaboration succeeded, want the resumption failed and backed off")
	}

	// The asking Turn's result arrives: settlement finds the wait and
	// continues it with the now readable answer.
	failing.Store(false)
	results.publish(turnexecution.PublishedResult{RequestID: request.ID, AgentTurnID: "turn-" + request.ID, ExecutionEpoch: 1, Route: route, Technical: turnexecution.TechnicalResult{}})
	if consumed, err := worker.ConsumeResult(ctx); err != nil || !consumed {
		t.Fatalf("ConsumeResult() = %t, %v, want the result consumed", consumed, err)
	}
	first := activation.ID + ".1"
	stored, err := h.config.Core.Repositories.WorkItems.Get(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if index := slices.IndexFunc(stored.Waits, func(wait repository.Wait) bool { return wait.Continuation == first }); index < 0 {
		t.Fatalf("waits = %+v, want the wait continued as %s by the result's consumption", stored.Waits, first)
	}

	// The continued Turn asks again and waits; the answer is pending.
	waiting := stored.Clone()
	current := &waiting.Attempts[0].Activations[0]
	current.Outcome, current.OutcomeSummary, current.OutcomeOperation = "needs_input", "Which variant?", "operation-ask-again"
	waiting.DeclaredAt = time.Now()
	if waiting, err = h.config.Core.Repositories.WorkItems.Save(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	current = &waiting.Attempts[0].Activations[0]
	waiting.Waits = append(waiting.Waits, repository.Wait{
		Activation: current.ID, TurnRequestID: current.TurnRequestID, AgentTurn: "turn-" + current.TurnRequestID,
		Outcome: current.Outcome, Summary: current.OutcomeSummary, Operation: current.OutcomeOperation,
	})
	current.Outcome, current.OutcomeSummary, current.OutcomeOperation = "", "", ""
	if _, err = h.config.Core.Repositories.WorkItems.Save(ctx, waiting); err != nil {
		t.Fatal(err)
	}

	if _, err := worker.ProcessEffects(ctx); err != nil {
		t.Errorf("ProcessEffects() error = %v", err)
	}
	second := activation.ID + ".2"
	if !slices.ContainsFunc(h.turns.submitted(), func(request turnexecution.TurnRequest) bool { return request.ID == second }) {
		t.Errorf("Turn requests = %d, want the answered second wait continued as %s at once, not after the stale backoff", len(h.turns.submitted()), second)
	}
}
