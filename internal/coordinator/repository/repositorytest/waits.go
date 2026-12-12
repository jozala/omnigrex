package repositorytest

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runWaits checks the waits of activations for human answers (phase-two V6,
// decision 0055): a declaration that waits moves, unchanged, from the
// activation to an open Wait, the activation stays ACTIVE with its Turn
// request, and the answer that ends the wait continues the activation with
// its next Turn request. A Wait is append-only and changes only once.
func runWaits(t *testing.T, binding Binding) {
	t.Run("SaveStoresAWaitAndItsContinuation", func(t *testing.T) {
		repositories := binding.Open(t)
		item := waiting(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWaits(t, "Get() of a waiting activation", got, []repository.Wait{openWait()})
		if activation := got.Attempts[0].Activations[0]; activation.State != repository.ActivationActive || activation.Outcome != "" || activation.TurnRequestID != "turn-request-1" {
			t.Errorf("waiting activation = %+v, want ACTIVE with turn-request-1 and no declaration", activation)
		}
		continued := continuation(got)
		stored := saved(t, repositories, continued)
		got, err = repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWaits(t, "Get() of a continued activation", got, continued.Waits)
		if got.Revision != stored.Revision || got.Attempts[0].Activations[0].TurnRequestID != "turn-request-1.1" {
			t.Errorf("continued activation = %+v, want Turn request turn-request-1.1", got.Attempts[0].Activations[0])
		}
	})
	for _, tc := range []struct {
		name   string
		change func(*repository.WorkItem)
	}{
		{"AWaitOfAnUnknownActivation", func(item *repository.WorkItem) { item.Waits[0].Activation = "activation-unknown" }},
		{"AWaitWithoutItsDeclaration", func(item *repository.WorkItem) { item.Waits[0].Summary = "" }},
		{"AWaitThatChangesItsDeclaration", func(item *repository.WorkItem) { item.Waits[0].Summary = "Another question." }},
		{"ASecondOpenWaitOfTheActivation", func(item *repository.WorkItem) {
			second := openWait()
			second.TurnRequestID, second.AgentTurn = "turn-request-1.1", "agent-turn-2"
			item.Waits = append(item.Waits, second)
		}},
		{"AContinuationWithoutAnswers", func(item *repository.WorkItem) {
			*item = continuation(*item)
			item.Waits[0].Answers = nil
		}},
		{"AContinuationTheActivationDoesNotRequest", func(item *repository.WorkItem) {
			*item = continuation(*item)
			item.Attempts[0].Activations[0].TurnRequestID = "turn-request-1"
		}},
		{"AWaitingActivationThatEnded", func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].State = repository.ActivationEnded
		}},
		{"ARemovedWait", func(item *repository.WorkItem) { item.Waits = nil }},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := waiting(repositories, t, create(t, repositories, "work-item-1"))
			changed := item.Clone()
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWaits(t, "Get() after a rejected change", got, item.Waits)
		})
	}
	// The continued Turn may ask again: its request begins the activation's
	// next wait, which another answer continues.
	t.Run("SaveStoresTheNextWaitOfAContinuedActivation", func(t *testing.T) {
		repositories := binding.Open(t)
		item := saved(t, repositories, continuation(waiting(repositories, t, create(t, repositories, "work-item-1"))))
		activation := &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which colour?", "operation-ask-again"
		item = saved(t, repositories, item)
		activation = &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
		item.Waits = append(item.Waits, repository.Wait{
			Activation: "activation-1", TurnRequestID: "turn-request-1.1", AgentTurn: "agent-turn-2",
			Outcome: "needs_input", Summary: "Which colour?", Operation: "operation-ask-again",
		})
		item = saved(t, repositories, item)
		item.Waits[1].Continuation = "turn-request-1.2"
		item.Waits[1].Answers = []repository.Answer{{Reference: "A2", Source: "4002"}}
		item.Attempts[0].Activations[0].TurnRequestID = "turn-request-1.2"
		stored := saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWaits(t, "Get() after the second continuation", got, stored.Waits)
		if got.Attempts[0].Activations[0].TurnRequestID != "turn-request-1.2" {
			t.Errorf("continued activation = %+v, want Turn request turn-request-1.2", got.Attempts[0].Activations[0])
		}
	})
	t.Run("ContinuedWaitNeverChanges", func(t *testing.T) {
		repositories := binding.Open(t)
		item := saved(t, repositories, continuation(waiting(repositories, t, create(t, repositories, "work-item-1"))))
		changed := item.Clone()
		changed.Waits[0].Answers[0].Source = "4002"
		if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
			t.Fatalf("Save() of changed answers error = %v, want ErrInvalid", err)
		}
	})
}

// waiting stores Attempt 1 whose active activation declared the outcome
// needs_input of turn-request-1, which moved to an open Wait.
func waiting(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	t.Helper()
	item = activeAttempt(repositories, t, item)
	activation := &item.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
	item = saved(t, repositories, item)
	item.Attempts[0].Activations[0].Outcome = ""
	item.Attempts[0].Activations[0].OutcomeSummary = ""
	item.Attempts[0].Activations[0].OutcomeOperation = ""
	item.Waits = append(item.Waits, openWait())
	return saved(t, repositories, item)
}

func openWait() repository.Wait {
	return repository.Wait{
		Activation: "activation-1", TurnRequestID: "turn-request-1", AgentTurn: "agent-turn-1",
		Outcome: "needs_input", Summary: "Which greeting?", Operation: "operation-ask",
	}
}

// continuation is item whose open wait an answer ended, continuing the
// activation with Turn request turn-request-1.1.
func continuation(item repository.WorkItem) repository.WorkItem {
	item = item.Clone()
	item.Waits[0].Continuation = "turn-request-1.1"
	item.Waits[0].Answers = []repository.Answer{{Reference: "A1", Source: "4001"}}
	item.Attempts[0].Activations[0].TurnRequestID = "turn-request-1.1"
	return item
}

func wantWaits(t *testing.T, what string, got repository.WorkItem, want []repository.Wait) {
	t.Helper()
	if !equalOrEmpty(got.Waits, want) {
		t.Errorf("%s: Waits = %+v, want %+v", what, got.Waits, want)
	}
}
