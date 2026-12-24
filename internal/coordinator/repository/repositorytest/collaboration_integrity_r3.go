package repositorytest

// Phase-two slice V6 integrity review round 3: the conformance gaps it
// found.
//
//   - Guard (D3, D8): an activation that declared its waiting outcome but
//     was not settled yet still yields to human input. A steer, and an
//     answer to its round, are queued for its Participant, undelivered, so
//     its continuation delivers them; refusing them as already declared
//     would lose them.
//   - Recovery of request_clarification without questions never reports
//     CLARIFICATION_WAIT (D5): a request the Turn lost before it ran stays
//     unproven even while human input is pending for the Participant, and a
//     recorded request rejection is found as that rejection.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
)

// recoveryLedger is the binding's collaboration as the clarification
// group's recovery ledger, with every optional ledger, as the coordinator
// composes it.
type recoveryLedger struct{ repository.Collaboration }

func (ledger recoveryLedger) ConfirmClarificationPublication(ctx context.Context, workItem, round string, source collaboration.Source) error {
	return ledger.ConfirmPublication(ctx, workItem, round, source)
}

func runCollaborationIntegrityRound3(t *testing.T, binding Binding) {
	t.Run("InputForAnActivationThatDeclaredItsWaitIsQueuedForItsContinuation", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		item := c.current(t)
		activation := &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
		saved(t, c.repositories, item)
		for _, tc := range []struct {
			what    string
			command collaboration.Command
		}{
			{"steer", steer("Please make the greeting English.")},
			{"answer", answer(round, "English.")},
		} {
			receipt := c.admit(t, tc.command)
			if !queued.MatchString(receipt.Feedback) {
				t.Errorf("%s: receipt = %+v, want it queued: the activation declared that it waits for human input", tc.what, receipt)
				continue
			}
			if input := c.input(t, receipt); input.ParticipantID != c.developer.Participant || input.DeliveredTo != "" {
				t.Errorf("%s: input = %+v, want it queued, undelivered, for the Developer's continuation", tc.what, input)
			}
		}
	})
	t.Run("RecoveryOfARequestWithoutQuestionsNeverWaits", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		if input := c.input(t, c.admit(t, steer("Please make the greeting English."))); input.ParticipantID != c.developer.Participant || input.DeliveredTo != "" {
			t.Fatalf("steer = %+v, want it pending, undelivered, for the Developer", input)
		}
		reconciler, err := mcptest.NewRecoveryReconciler(mcptest.RecoveryReconcilerConfig{
			GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publications: &mcptest.ReconciliationPublications{},
			Clarifications: recoveryLedger{c.repositories.Collaboration},
		})
		if err != nil {
			t.Fatal(err)
		}
		key := c.developer.Fence.Authority().Key
		recovered := mcptest.ReconciliationContext()
		recovered.OwnerID = collaborationWorkItem
		recovered.Turn.ID, recovered.Turn.AgentParticipantID, recovered.Turn.ExecutionEpoch = key.AgentTurnID, c.developer.Participant, key.ExecutionEpoch
		reconcile := func(operation string) (mcp.MutationReconciliation, error) {
			request, _ := json.Marshal(map[string]any{"operation_id": "ask-without-questions", "questions": []any{}})
			mutation := mcptest.ReconciliationMutation(mcp.ToolRequestClarification, string(request))
			mutation.ID = operation
			mutation.Provenance = mcp.MutationProvenance{AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch}
			return reconciler.Reconcile(t.Context(), recovered, mutation)
		}

		lost := c.developer.Reserve(t, "request_clarification", map[string]any{"questions": []any{}})
		reconciliation, err := reconcile(lost)
		if reconciliation.Disposition == mcp.ReconciliationFound || strings.Contains(string(reconciliation.Result), "CLARIFICATION_WAIT") {
			t.Errorf("ReconcileMutation() of a request lost before it ran = %+v (%s), %v, want it unproven: a request without questions never waits, whatever input is pending", reconciliation, reconciliation.Result, err)
		}

		rejected := c.developer.Reserve(t, "request_clarification", map[string]any{"questions": []any{}})
		var rejection *collaboration.RequestValidationError
		if round, err := c.repositories.Collaboration.Request(t.Context(), c.developer.Fence, collaborationWorkItem, rejected, "", nil, nil); !errors.As(err, &rejection) || round.ID != "" {
			t.Fatalf("Request() without questions = %+v, %v, want a request rejection and no round", round, err)
		}
		reconciliation, err = reconcile(rejected)
		if err != nil || reconciliation.Disposition != mcp.ReconciliationFound || strings.Contains(string(reconciliation.Result), "CLARIFICATION_WAIT") || !collaboration.IsRequestRejection(reconciliation.Result) {
			t.Errorf("ReconcileMutation() of a rejected request = %+v (%s), %v, want FOUND as its recorded request rejection", reconciliation, reconciliation.Result, err)
		}
	})
}
