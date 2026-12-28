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
	t.Parallel()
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

// A Runtime Process can be OOM-killed before it binds its first Session,
// which is then still CREATING. Its cleanup records the backend-confirmed
// evidence under the same full lease fence, idempotently, and a stale
// execution cannot record any.
func TestLiveOOMObservationOnCreatingSessionUnderTheLease(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedCreatingAgentSession(t, pool, 941)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, turn), turn.ControlRevision, "oom-before-bind", time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ReserveAgentSessionRuntime(ctx, lease); err != nil {
		t.Fatalf("ReserveAgentSessionRuntime() error = %v", err)
	}
	if status := sessionStatus(t, pool, ctx, fixture.sessionID); status != string(store.AgentSessionCreating) {
		t.Fatalf("Session before Bind = %s, want CREATING", status)
	}
	if err := database.RecordAgentTurnRuntimeOOM(ctx, lease, "container-941", 137); err != nil {
		t.Fatalf("RecordAgentTurnRuntimeOOM() on a CREATING Session under the lease error = %v", err)
	}
	if err := database.RecordAgentTurnRuntimeOOM(ctx, lease, "container-941", 137); err != nil {
		t.Fatalf("idempotent OOM observation on a CREATING Session: %v", err)
	}
	stale := lease
	stale.ExecutionEpoch++
	if err := database.RecordAgentTurnRuntimeOOM(ctx, stale, "container-stale", 137); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("stale epoch accepted OOM evidence on a CREATING Session: %v", err)
	}
	var resourceRef string
	var exitCode int
	if err := pool.QueryRow(ctx, `SELECT runtime_oom_resource_ref, runtime_oom_exit_code FROM agent_turns WHERE id = $1`, lease.ID).Scan(&resourceRef, &exitCode); err != nil || resourceRef != "container-941" || exitCode != 137 {
		t.Fatalf("durable OOM evidence = (%q, %d, %v)", resourceRef, exitCode, err)
	}
	if status := sessionStatus(t, pool, ctx, fixture.sessionID); status != string(store.AgentSessionCreating) {
		t.Fatalf("Session after the OOM observation = %s, want CREATING", status)
	}
}

func TestPromptEndingIsCheckpointedBeforeRuntimeCleanup(t *testing.T) {
	t.Parallel()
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
		OperationID: "after-end-turn", ToolName: "post_message", Request: json.RawMessage(`{}`),
	}); !errors.Is(err, store.ErrMutationAdmissionClosed) {
		t.Fatalf("mutation admitted after recorded prompt ending: %v", err)
	}
}
