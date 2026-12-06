//go:build integration

package store_test

// Issue closure of a live Agent Turn whose execution is then recovered by
// startup (or the expired-execution monitor) before closure settles, and the
// successor policy of a recovery that closure retired (phase-one plan
// sections 6.5, 7.4 and 7.5, WP4 step 4; delivery slice S8).
//
// Closure applied to a live Turn records a closure barrier bound to that Turn
// and moves it to CANCELLING. If the process owning the Turn dies before the
// closure stop and settlement Jobs finish, expired-execution recovery fences
// the CANCELLING Turn with its own durable stop and mutation-reconciliation
// barriers, as section 6.5 requires for restart recovery. Closure must then
// still complete: the recovered Turn is retired with its recorded technical
// proofs and no business reduction, closure settles and schedules retention,
// and neither closure worker reports a fence loss that would keep the
// Workflow CLOSING forever.
//
// No new API is assumed; the scenarios drive the real closure, stop, and
// mutation-recovery workers and the legacy result consumer.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workflowaction"
)

func TestClosureCompletesAfterStartupRecoversItsCancellingTurn(t *testing.T) {
	for index, test := range []struct {
		name                string
		mutationInFlight    bool
		closureStopFirst    bool
		wantMutationSettled bool
	}{
		{name: "closure stop pending"},
		{name: "closure stop acknowledged before recovery", closureStopFirst: true},
		{name: "mutation in flight at closure", mutationInFlight: true, wantMutationSettled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			number := 1931 + index
			fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
			var mutationID string
			if test.mutationInFlight {
				mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
					OperationID: "closing-in-flight", ToolName: "comment_on_issue",
					Request: json.RawMessage(`{"body":"in flight at closure"}`),
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
					t.Fatal(err)
				}
				mutationID = mutation.ID
			}
			closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			var turnStatus string
			if err := pool.QueryRow(ctx, `SELECT status FROM agent_turns WHERE id = $1`, lease.ID).Scan(&turnStatus); err != nil {
				t.Fatal(err)
			}
			if turnStatus != string(store.AgentTurnCancelling) {
				t.Fatalf("live Turn after Issue closure = %s, want CANCELLING under the closure barrier", turnStatus)
			}

			closureStop := newClosureRecoveryStopWorker(t, database, "closure-stop-before-recovery")
			if test.closureStopFirst {
				if processed, err := closureStop.ProcessNext(ctx); err != nil || !processed {
					t.Fatalf("closure stop before startup recovery = (%t, %v)", processed, err)
				}
			}

			// The process owning the Turn dies; startup recovery fences it.
			expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
			recovery, recovered, err := database.ClaimAndRecoverExpiredAgentTurn(ctx)
			if err != nil || !recovered || recovery.TurnID != lease.ID {
				t.Fatalf("ClaimAndRecoverExpiredAgentTurn() for the CANCELLING Turn = (%#v, recovered %t, %v)", recovery, recovered, err)
			}

			errs := driveClosureAndRecoveryWorkers(t, database, pool, ctx, fixture.workflowID, closureStop)
			if len(errs) != 0 {
				t.Errorf("workers reported %d errors while closure and recovery finished, want none:\n%s", len(errs), strings.Join(errs, "\n"))
			}
			assertClosureSettledAfterRecoveredTurnRetired(t, pool, ctx, fixture.workflowID, lease, mutationID, test.wantMutationSettled)
		})
	}
}

// driveClosureAndRecoveryWorkers runs the real closure stop and settlement
// workers, the stale-runtime stop and mutation-recovery workers, and the
// legacy result consumer in rounds until the Workflow leaves CLOSING or the
// round budget ends. Closure workers run first in each round, so they meet the
// recovered Turn before its recovery barriers are acknowledged. It returns
// every worker error it observed.
func driveClosureAndRecoveryWorkers(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, workflowID string, closureStop *workflowaction.ClosureStopWorker) []string {
	t.Helper()
	closureSettlement, err := workflowaction.NewClosureSettlementWorker(database, phaseNineFoundReconciler{}, closureLivenessConfig("closure-settler-after-recovery"))
	if err != nil {
		t.Fatal(err)
	}
	recoveryStop, err := agentturn.NewStopWorker(database, &phaseNineExactCleaner{}, phaseNineWorkspaceDiscarder{}, agentturn.StopWorkerConfig{
		ClaimOwner: "recovery-stop-under-closure", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
		TerminalCaptureRequired: database.AgentTurnTerminalCaptureRequired,
	})
	if err != nil {
		t.Fatal(err)
	}
	recoveryMutations, err := legacyworkflow.NewRecoveryWorker(database, phaseNineFoundReconciler{}, legacyworkflow.RecoveryWorkerConfig{
		ClaimOwner: "recovery-mutations-under-closure", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	consumer := newLiveResultConsumer(t, database, &liveResultReconciler{}, "consumer-under-closure")
	workers := []struct {
		name    string
		process func(context.Context) (bool, error)
	}{
		{"closure stop", closureStop.ProcessNext},
		{"closure settlement", closureSettlement.ProcessNext},
		{"recovery stop", recoveryStop.ProcessNext},
		{"recovery mutations", recoveryMutations.ProcessNext},
		{"result consumer", consumer.ProcessNext},
	}
	var errs []string
	for round := 1; round <= 40; round++ {
		for _, worker := range workers {
			if _, err := worker.process(ctx); err != nil {
				errs = append(errs, fmt.Sprintf("round %d %s: %v", round, worker.name, err))
			}
		}
		var state string
		if err := pool.QueryRow(ctx, `SELECT status FROM workflows WHERE id = $1`, workflowID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != string(workflow.StateClosing) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return errs
}

// assertClosureSettledAfterRecoveredTurnRetired requires the completed
// closure: the Workflow CLOSED with its barrier settled and retention
// scheduled, no closure Job still pending, and the recovered Turn retired
// with stop evidence, its recovery settled as cancelled by closure, its
// mutations terminal, no pending recovery Job or result delivery, and no
// settlement, successor, infrastructure-budget charge, or Human Handoff.
func assertClosureSettledAfterRecoveredTurnRetired(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string, lease store.AgentTurnLease, mutationID string, wantMutationSettled bool) {
	t.Helper()
	var state string
	var barrierSettled bool
	var collections, pendingClosureJobs, succeededSettlements int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status,
       EXISTS (SELECT 1 FROM workflow_closure_barriers WHERE workflow_id = workflow.id AND settled_at IS NOT NULL),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = $2 AND status = 'AVAILABLE'),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind IN ($3, $4) AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = $4 AND status = 'SUCCEEDED')
FROM workflows AS workflow WHERE workflow.id = $1`, workflowID, store.CollectAssignmentsJobKind,
		store.StopAgentTurnJobKind, store.SettleClosureJobKind).Scan(
		&state, &barrierSettled, &collections, &pendingClosureJobs, &succeededSettlements); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateClosed) || !barrierSettled || collections != 1 || pendingClosureJobs != 0 || succeededSettlements != 1 {
		t.Errorf("closure after startup recovery of its Turn: Workflow %s, barrier settled %t, %d collection Jobs, %d pending closure Jobs, %d succeeded settlements; want CLOSED, settled, retention scheduled, no pending closure Job",
			state, barrierSettled, collections, pendingClosureJobs, succeededSettlements)
	}

	var turnStatus, continuation string
	var active, recoveryStarted, recoverySettled, stopEvidence bool
	var pendingRecoveryJobs, pendingDeliveries, settlements, successors, failures, handoffs, unsettledMutations int
	if err := pool.QueryRow(ctx, `
SELECT turn.status, turn.active, turn.recovery_started_at IS NOT NULL, turn.recovery_settled_at IS NOT NULL,
       COALESCE(turn.recovery_continuation, ''),
       turn.runtime_stopped_at IS NOT NULL OR EXISTS (
           SELECT 1 FROM workflow_closure_barriers WHERE workflow_id = turn.workflow_id
             AND source_turn_id = turn.id AND runtime_stopped_at IS NOT NULL),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch
            AND queue = $3 AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND kind = $4 AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM agent_turn_settlements WHERE workflow_id = turn.workflow_id),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind = 'PREPARE_AGENT_TURN'
            AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT COALESCE(sum(infrastructure_failures), 0) FROM workflow_attempts WHERE workflow_id = turn.workflow_id),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id
            AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'ESCALATE_WORKFLOW_ACTION_FAILURE')),
       (SELECT count(*) FROM tool_invocations WHERE agent_turn_id = turn.id AND kind = 'MUTATION'
            AND state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING'))
FROM agent_turns AS turn WHERE turn.id = $1 AND turn.execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch, store.AgentTurnRecoveryQueue, store.ConsumeAgentTurnResultJobKind).Scan(
		&turnStatus, &active, &recoveryStarted, &recoverySettled, &continuation, &stopEvidence,
		&pendingRecoveryJobs, &pendingDeliveries, &settlements, &successors, &failures, &handoffs, &unsettledMutations); err != nil {
		t.Fatal(err)
	}
	if turnStatus != string(store.AgentTurnInterrupted) || active || !recoveryStarted || !recoverySettled ||
		continuation != "CLOSURE_CANCELLED" || !stopEvidence || pendingRecoveryJobs != 0 || pendingDeliveries != 0 {
		t.Errorf("recovered Turn after closure = %s active %t, recovery started %t settled %t continuation %q, stop evidence %t, %d pending recovery Jobs, %d pending deliveries; want INTERRUPTED, recovery retired as CLOSURE_CANCELLED with stop evidence and nothing pending",
			turnStatus, active, recoveryStarted, recoverySettled, continuation, stopEvidence, pendingRecoveryJobs, pendingDeliveries)
	}
	if settlements != 0 || successors != 0 || failures != 0 || handoffs != 0 {
		t.Errorf("closure of a recovered Turn reduced it: %d settlements, %d successors, infrastructure budget %d, %d Human Handoff Jobs",
			settlements, successors, failures, handoffs)
	}
	if wantMutationSettled && unsettledMutations != 0 {
		t.Errorf("closure settled with %d uncertain mutations of the recovered Turn (mutation %s)", unsettledMutations, mutationID)
	}
}

// TestClosureCancelledRecoveryAllowsNoSuccessor covers the successor policy
// reported for a recovery that Issue closure retired: whichever path retires
// it (the final recovery acknowledgment under closure, the result consumer
// under closure, or closure settlement retiring a published recovered
// result), the settled recovery has the CLOSURE_CANCELLED continuation and
// allows no successor, also when read again.
func TestClosureCancelledRecoveryAllowsNoSuccessor(t *testing.T) {
	pendingInfrastructure := recoveredClosureScenarios[0]
	for index, test := range []struct {
		name   string
		retire func(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (store.AgentTurnLease, store.AgentTurnRecovery)
	}{
		{name: "final recovery acknowledgment under closure", retire: func(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (store.AgentTurnLease, store.AgentTurnRecovery) {
			_, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, number, false, false)
			closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "closure-cancelled-stop")
			recovery, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop)
			if err != nil {
				t.Fatalf("AcknowledgeRecoveredRuntimeStopped() under closure error = %v", err)
			}
			return lease, recovery
		}},
		{name: "result consumer under closure", retire: func(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (store.AgentTurnLease, store.AgentTurnRecovery) {
			_, lease, published := publishRecoveredResultThenClose(t, database, pool, ctx, number, pendingInfrastructure)
			delivery := claimLiveResultDelivery(t, database, ctx, "closure-cancelled-consumer")
			if delivery.ID != published.ResultJobID {
				t.Fatalf("claimed delivery %s, want the recovered result %s", delivery.ID, published.ResultJobID)
			}
			recovery, err := database.ConsumeRecoveredAgentTurnResult(ctx, delivery)
			if err != nil {
				t.Fatalf("ConsumeRecoveredAgentTurnResult() under closure error = %v", err)
			}
			replayed, err := database.ConsumeRecoveredAgentTurnResult(ctx, delivery)
			if err != nil || replayed.Continuation != recovery.Continuation || replayed.SuccessorAllowed != recovery.SuccessorAllowed {
				t.Fatalf("replayed ConsumeRecoveredAgentTurnResult() = (%#v, %v), want %#v", replayed, err, recovery)
			}
			return lease, recovery
		}},
		{name: "closure settlement retires the published result", retire: func(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (store.AgentTurnLease, store.AgentTurnRecovery) {
			workflowID, lease, _ := publishRecoveredResultThenClose(t, database, pool, ctx, number, pendingInfrastructure)
			completeClosureWithPendingLiveResult(t, database, pool, ctx, workflowID)
			recovery, err := database.CompleteAgentTurnRecovery(ctx, lease.ID, lease.ExecutionEpoch)
			if err != nil {
				t.Fatalf("CompleteAgentTurnRecovery() after closure settlement error = %v", err)
			}
			return lease, recovery
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			lease, recovery := test.retire(t, database, pool, ctx, 1941+index)
			if recovery.RecoverySettledAt == nil || recovery.Continuation != "CLOSURE_CANCELLED" || recovery.SuccessorAllowed {
				t.Fatalf("recovery retired by closure = settled %v, continuation %q, successor allowed %t; want settled CLOSURE_CANCELLED without successor",
					recovery.RecoverySettledAt, recovery.Continuation, recovery.SuccessorAllowed)
			}
			read, err := database.CompleteAgentTurnRecovery(ctx, lease.ID, lease.ExecutionEpoch)
			if err != nil || read.Continuation != "CLOSURE_CANCELLED" || read.SuccessorAllowed {
				t.Fatalf("CompleteAgentTurnRecovery() after closure retirement = (continuation %q, successor allowed %t, %v), want CLOSURE_CANCELLED without successor",
					read.Continuation, read.SuccessorAllowed, err)
			}
			if replayed, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch); err != nil ||
				replayed.Continuation != "CLOSURE_CANCELLED" || replayed.SuccessorAllowed {
				t.Fatalf("RecoverExpiredAgentTurn() replay after closure retirement = (continuation %q, successor allowed %t, %v)",
					replayed.Continuation, replayed.SuccessorAllowed, err)
			}
		})
	}
}

func newClosureRecoveryStopWorker(t *testing.T, database *store.Store, owner string) *workflowaction.ClosureStopWorker {
	t.Helper()
	worker, err := workflowaction.NewClosureStopWorker(database, &closureLivenessCleaner{}, closureLivenessConfig(owner))
	if err != nil {
		t.Fatal(err)
	}
	return worker
}
