//go:build integration

package store_test

// Phase-two slice V6 (N6): a wait of the configurable coordinator is
// append-only in the database itself, as its events are: the declaration it
// records never changes, and it changes only once, when its continuation
// starts; no wait is ever deleted.

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestCoordinatorWaitsChangeOnlyOnceByTheirContinuation(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	ctx := t.Context()
	item := coordinatorWorkItem(t, repositories)

	declared := item.Clone()
	activation := &declared.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
	declared.DeclaredAt = time.Now()
	declared, err := repositories.WorkItems.Save(ctx, declared)
	if err != nil {
		t.Fatalf("record the declaration: %v", err)
	}
	waiting := declared.Clone()
	activation = &waiting.Attempts[0].Activations[0]
	waiting.Waits = append(waiting.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: "agent-turn-1",
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	})
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
	waiting, err = repositories.WorkItems.Save(ctx, waiting)
	if err != nil {
		t.Fatalf("begin the wait: %v", err)
	}

	for name, statement := range map[string]string{
		"the outcome":      `UPDATE coordinator_waits SET outcome = 'other' WHERE work_item_id = $1`,
		"the summary":      `UPDATE coordinator_waits SET outcome_summary = 'Another question?' WHERE work_item_id = $1`,
		"the operation":    `UPDATE coordinator_waits SET outcome_operation = 'operation-other' WHERE work_item_id = $1`,
		"the asking Turn":  `UPDATE coordinator_waits SET agent_turn_id = 'agent-turn-2' WHERE work_item_id = $1`,
		"the Turn request": `UPDATE coordinator_waits SET turn_request_id = 'turn-request-2' WHERE work_item_id = $1`,
		"the position":     `UPDATE coordinator_waits SET "position" = 1 WHERE work_item_id = $1`,
		"when it began":    `UPDATE coordinator_waits SET began_at = clock_timestamp() WHERE work_item_id = $1`,
		"a deletion":       `DELETE FROM coordinator_waits WHERE work_item_id = $1`,
	} {
		if _, err := pool.Exec(ctx, statement, item.ID); err == nil {
			t.Errorf("%s of an open wait changed, want the change refused", name)
		}
	}

	continued := waiting.Clone()
	continued.Waits[0].Continuation = continued.Attempts[0].Activations[0].ID + ".1"
	continued.Waits[0].Answers = []repository.Answer{{Reference: "A1", Source: "4001"}}
	continued.Attempts[0].Activations[0].TurnRequestID = continued.Waits[0].Continuation
	if _, err := repositories.WorkItems.Save(ctx, continued); err != nil {
		t.Fatalf("continue the wait: %v", err)
	}
	for name, statement := range map[string]string{
		"its continuation again": `UPDATE coordinator_waits SET continuation_turn_request_id = 'activation-1.2' WHERE work_item_id = $1`,
		"its answers":            `UPDATE coordinator_waits SET answers = '[]'::jsonb WHERE work_item_id = $1`,
		"when it began":          `UPDATE coordinator_waits SET began_at = clock_timestamp() WHERE work_item_id = $1`,
		"a deletion":             `DELETE FROM coordinator_waits WHERE work_item_id = $1`,
	} {
		if _, err := pool.Exec(ctx, statement, item.ID); err == nil {
			t.Errorf("%s of a continued wait changed, want the change refused", name)
		}
	}
	stored, err := repositories.WorkItems.Get(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Waits) != 1 || stored.Waits[0].Continuation != continued.Waits[0].Continuation || stored.Waits[0].Summary != "Which greeting?" {
		t.Errorf("waits = %+v, want the one continued wait unchanged", stored.Waits)
	}
}
