//go:build integration

package store_test

// Technical evidence that a live Turn records before Runtime Process cleanup:
// a backend-confirmed OOM observation and the prompt ending. Both are
// accepted only under the current Turn fence, replay idempotently, and never
// change once recorded.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/store"
)

func TestLiveOOMObservationRequiresCurrentTurnFence(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	lease := openLiveTurn(t, database, pool, ctx, 939)
	if err := database.RecordAgentTurnRuntimeOOM(ctx, lease, "container-939", 137); err != nil {
		t.Fatal(err)
	}
	if err := database.RecordAgentTurnRuntimeOOM(ctx, lease, "container-939", 137); err != nil {
		t.Fatalf("idempotent live observation: %v", err)
	}
	stale := lease
	stale.ExecutionEpoch++
	if err := database.RecordAgentTurnRuntimeOOM(ctx, stale, "container-stale", 137); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("stale epoch accepted OOM evidence: %v", err)
	}
	var containerID string
	if err := pool.QueryRow(ctx, `SELECT runtime_oom_resource_ref FROM agent_turns WHERE id = $1`, lease.ID).Scan(&containerID); err != nil || containerID != "container-939" {
		t.Fatalf("durable live evidence = (%q, %v)", containerID, err)
	}
}

func TestPromptEndingIsCheckpointedBeforeRuntimeCleanup(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lease := openLiveTurn(t, database, pool, ctx, 995)
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
		t.Fatalf("repeat identical prompt ending: %v", err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "aborted", ""); !errors.Is(err, store.ErrAgentTurnPromptEvidenceConflict) {
		t.Fatalf("contradictory prompt ending error = %v", err)
	}
	var stop, promptError string
	var recorded bool
	if err := pool.QueryRow(ctx, `
SELECT COALESCE(prompt_stop_reason, ''), COALESCE(prompt_error_class, ''),
       prompt_recorded_at IS NOT NULL FROM agent_turns WHERE id = $1`, lease.ID).Scan(&stop, &promptError, &recorded); err != nil {
		t.Fatal(err)
	}
	if stop != "completed" || promptError != "" || !recorded {
		t.Fatalf("stored prompt classification = %q/%q recorded %t", stop, promptError, recorded)
	}
	if _, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "after-end-turn", ToolName: "comment_on_issue", Request: json.RawMessage(`{}`),
	}); !errors.Is(err, store.ErrMutationAdmissionClosed) {
		t.Fatalf("mutation admitted after recorded prompt ending: %v", err)
	}
}
