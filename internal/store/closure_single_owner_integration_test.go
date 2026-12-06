//go:build integration

package store_test

// Issue closure keeps one owner for each barrier of a Turn that is pending a
// result or recovery when it closes (delivery slice S8).
//
// When expired-execution recovery fences the closing Turn, recovery alone
// stops its Runtime Process and reconciles its mutations: closure's stop
// waits for recovery's stop (which records exit and OOM evidence before
// removal) and then only confirms the exact identity absent, and closure's
// settlement neither lists nor reconciles the Turn's mutations. When closure
// owns a pending live result, delivery exhaustion only waits for closure to
// retire it: it schedules no safety Human Handoff and records no Workflow
// action failure.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workflowaction"
)

func TestClosureLeavesRecoveryFencedTurnStopAndMutationsToRecovery(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1991
	fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "single-owner-in-flight", ToolName: "comment_on_issue",
		Request: json.RawMessage(`{"body":"in flight at closure"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	if recovery, recovered, err := database.ClaimAndRecoverExpiredAgentTurn(ctx); err != nil || !recovered || recovery.TurnID != lease.ID {
		t.Fatalf("ClaimAndRecoverExpiredAgentTurn() for the CANCELLING Turn = (%#v, recovered %t, %v)", recovery, recovered, err)
	}

	// Closure's stop waits for recovery's stop and touches no Runtime Process.
	closureCleaner := &countingClosureCleaner{}
	closureStop, err := workflowaction.NewClosureStopWorker(database, closureCleaner, closureLivenessConfig("closure-stop-single-owner"))
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := closureStop.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("closure stop before recovery's stop = (%t, %v), want a wait", processed, err)
	}
	if calls := closureCleaner.count(); calls != 0 {
		t.Fatalf("closure stop removed the recovery-fenced Runtime Process %d times before recovery stopped it", calls)
	}
	requireClosureStopState(t, ctx, pool, fixture.workflowID, string(store.JobAvailable), false)

	recoveryStop, err := agentturn.NewStopWorker(database, &phaseNineExactCleaner{}, phaseNineWorkspaceDiscarder{}, agentturn.StopWorkerConfig{
		ClaimOwner: "recovery-stop-single-owner", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
		TerminalCaptureRequired: database.AgentTurnTerminalCaptureRequired,
	})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := recoveryStop.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("recovery stop = (%t, %v)", processed, err)
	}
	time.Sleep(5 * time.Millisecond)
	if processed, err := closureStop.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("closure stop after recovery's stop = (%t, %v)", processed, err)
	}
	if calls := closureCleaner.count(); calls != 1 {
		t.Fatalf("closure stop confirmed the exact Runtime Process absent %d times after recovery stopped it, want 1", calls)
	}
	requireClosureStopState(t, ctx, pool, fixture.workflowID, string(store.JobSucceeded), true)

	// Closure's settlement neither lists nor reconciles the recovery's mutation.
	settlement, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.SettleClosureJobKind, "closure-settler-probe", time.Minute)
	if err != nil || settlement == nil {
		t.Fatalf("claim closure settlement = (%#v, %v)", settlement, err)
	}
	listed, err := database.ListClosureMutationsForReconciliation(ctx, *settlement)
	if err != nil || len(listed) != 0 {
		t.Fatalf("ListClosureMutationsForReconciliation() for a recovery-fenced Turn = (%d mutations, %v), want none", len(listed), err)
	}
	if _, err := database.ReconcileClosureMutation(ctx, *settlement, mutation.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"comment_id":1991}`),
	}); !errors.Is(err, store.ErrClosureSettlementUnsettled) {
		t.Fatalf("ReconcileClosureMutation() for a recovery-fenced Turn error = %v, want %v", err, store.ErrClosureSettlementUnsettled)
	}
	if unsettled := unsettledTurnMutations(t, ctx, pool, lease.ID); unsettled != 1 {
		t.Fatalf("closure settlement settled the recovery's mutation: %d unsettled, want 1", unsettled)
	}
	if _, err := database.AcknowledgeClosureSettlementWait(ctx, *settlement, 0); err != nil {
		t.Fatalf("release probed closure settlement: %v", err)
	}

	// The real workers finish closure with recovery as the only reconciler.
	closureReconciler, recoveryReconciler := &countingMutationReconciler{}, &countingMutationReconciler{}
	closureSettlement, err := workflowaction.NewClosureSettlementWorker(database, closureReconciler, closureLivenessConfig("closure-settler-single-owner"))
	if err != nil {
		t.Fatal(err)
	}
	recoveryMutations, err := legacyworkflow.NewRecoveryWorker(database, recoveryReconciler, legacyworkflow.RecoveryWorkerConfig{
		ClaimOwner: "recovery-mutations-single-owner", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	var state string
	for round := 1; round <= 40 && state != string(workflow.StateClosed); round++ {
		for name, process := range map[string]func(context.Context) (bool, error){
			"closure settlement": closureSettlement.ProcessNext, "recovery mutations": recoveryMutations.ProcessNext,
		} {
			if _, err := process(ctx); err != nil {
				t.Errorf("round %d %s: %v", round, name, err)
			}
		}
		if err := pool.QueryRow(ctx, `SELECT status FROM workflows WHERE id = $1`, fixture.workflowID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if state != string(workflow.StateClosed) {
		t.Fatalf("Workflow after closure and recovery workers = %s, want CLOSED", state)
	}
	if closureCalls, recoveryCalls := closureReconciler.count(), recoveryReconciler.count(); closureCalls != 0 || recoveryCalls != 1 {
		t.Fatalf("mutation reconciliations: closure %d, recovery %d; want recovery as the single reconciler", closureCalls, recoveryCalls)
	}
	if unsettled := unsettledTurnMutations(t, ctx, pool, lease.ID); unsettled != 0 {
		t.Fatalf("%d mutations of the recovered Turn unsettled after closure, want none", unsettled)
	}
}

func TestDeliveryExhaustionWhileClosureOwnsLiveResultDoesNotEscalate(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1992
	fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, number)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
	var turnStatus string
	var maxAttempts int
	if err := pool.QueryRow(ctx, `
SELECT turn.status, delivery.max_attempts FROM agent_turns AS turn, jobs AS delivery
WHERE turn.id = $1 AND delivery.id = $2`, lease.ID, published.ResultJobID).Scan(&turnStatus, &maxAttempts); err != nil {
		t.Fatal(err)
	}
	if turnStatus != string(store.AgentTurnCancelling) {
		t.Fatalf("Turn with a pending live result after Issue closure = %s, want CANCELLING", turnStatus)
	}

	// Every delivery attempt dies with its lease, past the original budget.
	// A claim that reclaims an expired attempt finds the retry not yet due.
	for claimed, round := 0, 1; claimed < maxAttempts+2; round++ {
		if round > 4*maxAttempts+8 {
			t.Fatalf("result delivery under closure was claimed %d times, want %d", claimed, maxAttempts+2)
		}
		delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "dying-consumer-under-closure", time.Minute)
		if err != nil {
			t.Fatalf("claim result delivery under closure error = %v", err)
		}
		if delivery != nil {
			claimed++
			expirePhaseNineJob(t, pool, ctx, *delivery)
		}
		makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
	}
	if delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "reclaiming-consumer-under-closure", time.Minute); err != nil {
		t.Fatalf("claim after the final delivery lease expired under closure error = %v", err)
	} else if delivery != nil {
		expirePhaseNineJob(t, pool, ctx, *delivery)
	}
	var attempts int
	var status string
	if err := pool.QueryRow(ctx, `SELECT attempt_count, status FROM jobs WHERE id = $1`, published.ResultJobID).Scan(&attempts, &status); err != nil {
		t.Fatal(err)
	}
	if attempts <= maxAttempts || status == string(store.JobFailed) {
		t.Fatalf("result delivery under closure = %s after %d attempts, want it retrying past its original %d attempts", status, attempts, maxAttempts)
	}
	if escalations, records := countDeliveryEscalations(t, pool, ctx, published.ResultJobID), deliveryFailureRecords(t, pool, ctx, published.ResultJobID); escalations != 0 || records != 0 {
		t.Fatalf("delivery exhaustion while closure owns the result surfaced %d escalations and %d Workflow action failures, want none", escalations, records)
	}

	completeClosureWithPendingLiveResult(t, database, pool, ctx, fixture.workflowID)
	assertLiveResultRetiredByClosure(t, database, pool, ctx, lease, published)
	if escalations, records := countDeliveryEscalations(t, pool, ctx, published.ResultJobID), deliveryFailureRecords(t, pool, ctx, published.ResultJobID); escalations != 0 || records != 0 {
		t.Fatalf("closure retirement surfaced %d delivery escalations and %d Workflow action failures, want none", escalations, records)
	}
}

func requireClosureStopState(t *testing.T, ctx context.Context, pool *pgxpool.Pool, workflowID, wantStatus string, wantStopped bool) {
	t.Helper()
	var status string
	var stopped bool
	if err := pool.QueryRow(ctx, `
SELECT job.status, barrier.runtime_stopped_at IS NOT NULL
FROM workflow_closure_barriers AS barrier JOIN jobs AS job ON job.id = barrier.stop_job_id
WHERE barrier.workflow_id = $1`, workflowID).Scan(&status, &stopped); err != nil {
		t.Fatal(err)
	}
	if status != wantStatus || stopped != wantStopped {
		t.Fatalf("closure stop Job %s with barrier stopped %t, want %s and %t", status, stopped, wantStatus, wantStopped)
	}
}

func unsettledTurnMutations(t *testing.T, ctx context.Context, pool *pgxpool.Pool, turnID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FROM tool_invocations WHERE agent_turn_id = $1 AND kind = 'MUTATION'
  AND state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING')`, turnID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

type countingClosureCleaner struct {
	mutex sync.Mutex
	calls int
}

func (cleaner *countingClosureCleaner) EnsureKeyAbsent(context.Context, store.AgentTurnRuntimeIdentity) error {
	cleaner.mutex.Lock()
	defer cleaner.mutex.Unlock()
	cleaner.calls++
	return nil
}

func (cleaner *countingClosureCleaner) count() int {
	cleaner.mutex.Lock()
	defer cleaner.mutex.Unlock()
	return cleaner.calls
}

type countingMutationReconciler struct {
	mutex sync.Mutex
	calls int
}

func (reconciler *countingMutationReconciler) Reconcile(ctx context.Context, reconciliation store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (mcpgithub.MutationReconciliationResult, error) {
	reconciler.mutex.Lock()
	reconciler.calls++
	reconciler.mutex.Unlock()
	return phaseNineFoundReconciler{}.Reconcile(ctx, reconciliation, mutation)
}

func (reconciler *countingMutationReconciler) count() int {
	reconciler.mutex.Lock()
	defer reconciler.mutex.Unlock()
	return reconciler.calls
}
