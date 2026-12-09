package repositorytest

// Phase-two slice V6 after merging V3: a Human Handoff of an Attempt whose
// activation waits for a human answer ends that activation and closes its
// open wait in the same write (decision 0076, Q12). A closed wait records
// that the wait ended without a continuation: it has neither a continuation
// nor answers, its activation ended with the Turn request that began the
// wait, and it never changes again. Human input is admitted only while the
// Work Item has an ACTIVE Attempt, so a Work Item in Human Handoff admits
// none, and a closed wait is never answered.

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// closedWait is item, whose activation-1 waits, handed off for cause with
// its wait closed.
func closedWait(item repository.WorkItem, cause repository.HandoffCause) repository.WorkItem {
	item = item.Clone()
	handOff(&item, cause)
	item.Waits[0].Closed = true
	return item
}

// runClosedWaits checks the closed waits of handed-off activations.
func runClosedWaits(t *testing.T, binding Binding) {
	for _, cause := range handoffCauses {
		t.Run("SaveStoresTheClosedWaitOfAHandoff"+string(cause), func(t *testing.T) {
			repositories := binding.Open(t)
			item := waiting(repositories, t, create(t, repositories, "work-item-1"))
			stored := saved(t, repositories, closedWait(item, cause))
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := openWait()
			want.Closed = true
			wantWaits(t, "Get() of a closed wait", got, []repository.Wait{want})
			if got.Revision != stored.Revision || got.Attempts[0].State != repository.AttemptHumanHandoff || got.Attempts[0].Activations[0].State != repository.ActivationEnded {
				t.Errorf("Get() = %+v, want the handed-off Attempt with its activation ENDED", got.Attempts)
			}
			if _, waiting := got.Waiting("activation-1"); waiting || got.Resumable(got.Attempts[0].Activations[0]) {
				t.Errorf("the closed wait %+v waits or is resumable, want neither", got.Waits[0])
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*repository.WorkItem)
	}{
		{"AHandoffThatLeavesTheWaitOpen", func(item *repository.WorkItem) { item.Waits[0].Closed = false }},
		{"AClosedWaitOfAnActiveActivation", func(item *repository.WorkItem) {
			item.Attempts[0].State, item.Attempts[0].Handoff = repository.AttemptActive, nil
			item.Attempts[0].Activations[0].State = repository.ActivationActive
		}},
		{"AClosedWaitWithAContinuation", func(item *repository.WorkItem) {
			item.Waits[0].Continuation = "turn-request-1.1"
			item.Waits[0].Answers = []repository.Answer{{Reference: "A1", Source: "4001"}}
		}},
		{"AClosedWaitWithAnswers", func(item *repository.WorkItem) {
			item.Waits[0].Answers = []repository.Answer{{Reference: "A1", Source: "4001"}}
		}},
		{"AClosedWaitOfAnActivationThatRunsAnotherTurnRequest", func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].TurnRequestID = "turn-request-1.1"
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := waiting(repositories, t, create(t, repositories, "work-item-1"))
			changed := closedWait(item, repository.HandoffEffectFailed)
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
	// A closed wait changes once, from open to closed: it is never
	// reopened, continued, or answered afterwards, and never removed.
	for _, tc := range []struct {
		name   string
		change func(*repository.WorkItem)
	}{
		{"Reopening", func(item *repository.WorkItem) { item.Waits[0].Closed = false }},
		{"Continuing", func(item *repository.WorkItem) {
			item.Waits[0].Closed = false
			item.Waits[0].Continuation = "turn-request-1.1"
			item.Waits[0].Answers = []repository.Answer{{Reference: "A1", Source: "4001"}}
		}},
		{"Answering", func(item *repository.WorkItem) {
			item.Waits[0].Answers = []repository.Answer{{Reference: "A1", Source: "4001"}}
		}},
		{"Removing", func(item *repository.WorkItem) { item.Waits = nil }},
	} {
		t.Run("SaveRejects"+tc.name+"AClosedWait", func(t *testing.T) {
			repositories := binding.Open(t)
			item := saved(t, repositories, closedWait(waiting(repositories, t, create(t, repositories, "work-item-1")), repository.HandoffEffectFailed))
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
}

// runCollaborationAfterHandoff checks that a Work Item in Human Handoff
// admits no human input and that its closed wait is never answered.
func runCollaborationAfterHandoff(t *testing.T, binding Binding) {
	t.Run("InputDuringHumanHandoffIsIgnoredSilently", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		item := c.item.Clone()
		item.Attempts[0].Activations[0].State = repository.ActivationEnded
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffTurnFailed, Activation: "activation-1", Detail: "The Turn failed."}
		saved(t, c.repositories, item)
		before := c.state(t)
		for _, command := range []collaboration.Command{answer(round, "Use English."), steer("Please make the greeting English.")} {
			receipt, err := c.repositories.Collaboration.AdmitHumanInput(t.Context(), webhook.HumanInput{
				WorkItemID: collaborationWorkItem, Command: command, Authorized: true, At: time.Now(),
				Actor:  collaboration.Actor{ID: "alice", Name: "alice"},
				Source: collaboration.Source{Channel: "github_issue_comment", ID: fmt.Sprint(4000 + humanSources.Add(1))},
			})
			if err != nil || receipt.ID != "" || receipt.Feedback != "" || receipt.ResponseID != "" {
				t.Errorf("AdmitHumanInput(%s) during Human Handoff = %+v, %v, want the zero Receipt and no error", command.Kind, receipt, err)
			}
		}
		if state := c.state(t); len(state.Inputs) != len(before.Inputs) || len(state.Receipts) != len(before.Receipts) {
			t.Errorf("collaboration = %d inputs and %d receipts (%+v), want those before the input: %d and %d", len(state.Inputs), len(state.Receipts), state.Receipts, len(before.Inputs), len(before.Receipts))
		}
	})
	t.Run("AnsweredExcludesAClosedWait", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		item := c.item.Clone()
		activation := &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
		item = saved(t, c.repositories, item)
		activation = &item.Attempts[0].Activations[0]
		item.Waits = append(item.Waits, repository.Wait{
			Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: c.developer.ID,
			Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
		})
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
		item = saved(t, c.repositories, item)
		c.admit(t, answer(round, "English."))
		answered := func() bool {
			t.Helper()
			ids, err := c.repositories.WorkItems.Answered(t.Context(), 10)
			if err != nil {
				t.Fatalf("Answered() error = %v", err)
			}
			return slices.Contains(ids, collaborationWorkItem)
		}
		if !answered() {
			t.Fatal("Answered() excludes the waiting developer with the maintainer's answer, want it answered")
		}

		item, err := c.repositories.WorkItems.Get(t.Context(), collaborationWorkItem)
		if err != nil {
			t.Fatal(err)
		}
		item.Attempts[0].Activations[0].State = repository.ActivationEnded
		item.Attempts[0].State = repository.AttemptHumanHandoff
		item.Attempts[0].Handoff = &repository.Handoff{Cause: repository.HandoffTurnFailed, Activation: "activation-1", Detail: "The Turn failed."}
		item.Waits[0].Closed = true
		saved(t, c.repositories, item)
		if answered() {
			t.Error("Answered() includes the Work Item whose wait a Human Handoff closed, want it excluded")
		}
	})
}
