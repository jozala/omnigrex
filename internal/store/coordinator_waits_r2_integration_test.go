//go:build integration

package store_test

// Phase-two slice V6 review fix round 2, integrity gap N6c: a wait names
// the activation it began for once and for all. The database refuses to
// move a wait to another activation of the Work Item, alone or together
// with the one change a wait may make, whether it is open or not.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestCoordinatorWaitsNeverMoveToAnotherActivation(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	ctx := t.Context()
	waiting := storeWaiting(t, repositories, coordinatorWorkItem(t, repositories))

	// A second activation of the same Attempt exists, so only the wait's
	// own rule can refuse the move, never the activation's foreign key.
	another := waiting.Clone()
	another.Attempts[0].Activations = append(another.Attempts[0].Activations, repository.Activation{
		ID: "activation-2", Stage: "development", Trigger: "workflow.started", State: repository.ActivationPending,
		Participant: "participant-developer", TurnRequestID: "turn-request-2",
	})
	if _, err := repositories.WorkItems.Save(ctx, another); err != nil {
		t.Fatalf("store the second activation: %v", err)
	}

	for name, statement := range map[string]string{
		"alone":                 `UPDATE coordinator_waits SET activation_id = 'activation-2' WHERE work_item_id = $1`,
		"with its continuation": `UPDATE coordinator_waits SET activation_id = 'activation-2', continuation_turn_request_id = 'activation-2.1', answers = '[]'::jsonb WHERE work_item_id = $1`,
		"with its closing":      `UPDATE coordinator_waits SET activation_id = 'activation-2', closed = true WHERE work_item_id = $1`,
	} {
		if _, err := pool.Exec(ctx, statement, waiting.ID); err == nil {
			t.Errorf("moving an open wait to another activation %s succeeded, want it refused", name)
		}
	}
	stored, err := repositories.WorkItems.Get(ctx, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Waits) != 1 || stored.Waits[0].Activation != "activation-1" || !stored.Waits[0].Open() {
		t.Errorf("waits = %+v, want the one open wait of activation-1", stored.Waits)
	}
}
