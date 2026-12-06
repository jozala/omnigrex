//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriersThroughClosureTransition
// covers Issue closure that arrives after expired-execution recovery has fenced
// the Turn but before its stop or mutation-reconciliation barrier is
// acknowledged. The closure transition must not reactivate the Turn, fabricate
// stop or mutation evidence, retire the recovery jobs, charge the
// infrastructure budget, or schedule or allocate a successor. It deliberately
// stops before closure settlement and recovery acknowledgement, whose current
// interaction with a closing or closed Workflow is defective and not pinned.
func TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriersThroughClosureTransition(t *testing.T) {
	for _, test := range []struct {
		name                string
		number              int
		unresolvedMutation  bool
		stopBeforeClosure   bool
		wantRuntimeStopped  bool
		wantPendingRecovery []string
	}{
		{
			name: "stop pending", number: 1301,
			wantPendingRecovery: []string{store.StopStaleRuntimeJobKind},
		},
		{
			name: "stop and mutation reconciliation pending", number: 1302, unresolvedMutation: true,
			wantPendingRecovery: []string{store.ReconcileAgentTurnMutationsJobKind, store.StopStaleRuntimeJobKind},
		},
		{
			name: "mutation reconciliation pending after stop", number: 1303, unresolvedMutation: true,
			stopBeforeClosure: true, wantRuntimeStopped: true,
			wantPendingRecovery: []string{store.ReconcileAgentTurnMutationsJobKind},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, test.unresolvedMutation, test.stopBeforeClosure)

			delivery := workflowDelivery(fmt.Sprintf("95000000-0000-4000-8000-%012d", test.number))
			delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = int64(test.number), int64(test.number), int64(test.number)
			delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
			claim := claimWorkflowDelivery(t, database, ctx, delivery)
			application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
				normalizedPayload(claim.DeliveryID, "closed"),
				store.WorkflowLocator{RepositoryID: int64(test.number), IssueID: int64(test.number), IssueNumber: int64(test.number)},
				func(eventContext store.WorkflowEventContext) (workflow.Event, error) {
					return workflow.IssueClosedEvent{
						EventMetadata: eventContext.Metadata, ClosureID: fmt.Sprintf("closure-%d", test.number),
						RetainUntil: time.Now().UTC().Add(24 * time.Hour), RetentionToken: fmt.Sprintf("retain-%d", test.number),
					}, nil
				})
			if err != nil || application.State != workflow.StateClosing {
				t.Fatalf("close Workflow with pending recovery = (%#v, %v)", application, err)
			}

			var active, recoveryStarted, recoverySettled, runtimeStopped bool
			var settlements, successors, otherTurns, infrastructureFailures int
			if err := pool.QueryRow(ctx, `
SELECT turn.active, turn.recovery_started_at IS NOT NULL, turn.recovery_settled_at IS NOT NULL,
       turn.runtime_stopped_at IS NOT NULL,
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind = 'PREPARE_AGENT_TURN'
            AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = turn.workflow_id AND id <> turn.id),
       attempt.infrastructure_failures
FROM agent_turns AS turn
JOIN workflow_attempts AS attempt ON attempt.id = turn.workflow_attempt_id
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch).Scan(
				&active, &recoveryStarted, &recoverySettled, &runtimeStopped,
				&settlements, &successors, &otherTurns, &infrastructureFailures); err != nil {
				t.Fatal(err)
			}
			if active || !recoveryStarted || recoverySettled || runtimeStopped != test.wantRuntimeStopped ||
				settlements != 0 || successors != 0 || otherTurns != 0 || infrastructureFailures != 0 {
				t.Fatalf("closure changed pending recovery: active=%t started=%t settled=%t stopped=%t settlements=%d successors=%d other Turns=%d infrastructure=%d (Workflow %s)",
					active, recoveryStarted, recoverySettled, runtimeStopped, settlements, successors, otherTurns, infrastructureFailures, fixture.workflowID)
			}
			rows, err := pool.Query(ctx, `
SELECT kind FROM jobs
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND queue = $3 AND status = 'AVAILABLE'
ORDER BY kind`, lease.ID, lease.ExecutionEpoch, store.AgentTurnRecoveryQueue)
			if err != nil {
				t.Fatal(err)
			}
			var pending []string
			for rows.Next() {
				var kind string
				if err := rows.Scan(&kind); err != nil {
					t.Fatal(err)
				}
				pending = append(pending, kind)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(pending) != fmt.Sprint(test.wantPendingRecovery) {
				t.Fatalf("pending recovery jobs after closure = %v, want %v", pending, test.wantPendingRecovery)
			}
			if test.unresolvedMutation {
				var state string
				if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(&state); err != nil {
					t.Fatal(err)
				}
				if state != string(store.MutationUnknown) {
					t.Fatalf("closure resolved uncertain mutation as %s", state)
				}
			}
		})
	}
}

// TestHumanSessionControlWaitsForPendingExecutionRecovery covers cancellation
// of automation by human Session control while expired-execution recovery of
// that Session's Turn is still pending. The transfer must be rejected by the
// unsettled-recovery barrier, not by an active Turn or a pending terminal
// revalidation, and must leave Session control unchanged.
func TestHumanSessionControlWaitsForPendingExecutionRecovery(t *testing.T) {
	for _, test := range []struct {
		name               string
		number             int
		unresolvedMutation bool
		stopBeforeTransfer bool
	}{
		{name: "stop pending", number: 1311},
		{name: "mutation reconciliation pending after stop", number: 1312, unresolvedMutation: true, stopBeforeTransfer: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			fixture, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, test.unresolvedMutation, test.stopBeforeTransfer)

			session, err := database.GetAgentSessionForParticipant(ctx, lease.AgentParticipantID)
			if err != nil || session.ID != lease.AgentSessionID || session.ControlOwner != store.SessionControlAutomation {
				t.Fatalf("recovering Session = (%#v, %v)", session, err)
			}
			var activeTurns, revalidations int
			if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_turns WHERE workflow_id = $1 AND active),
       (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'REVALIDATE_TERMINAL_INTENT'
            AND status IN ('AVAILABLE', 'LEASED'))`, fixture.workflowID).Scan(&activeTurns, &revalidations); err != nil {
				t.Fatal(err)
			}
			if activeTurns != 0 || revalidations != 0 {
				t.Fatalf("fixture reaches an earlier control guard: active Turns %d, revalidations %d", activeTurns, revalidations)
			}

			if _, err := database.TransferAgentSessionControl(ctx, session.ID, session.ControlRevision, store.SessionControlHuman, "human-1"); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
				t.Fatalf("TransferAgentSessionControl() during pending recovery error = %v, want ErrAgentTurnRecoveryUnsettled", err)
			}
			var owner string
			var revision int64
			var recoverySettled bool
			if err := pool.QueryRow(ctx, `
SELECT session.control_owner, session.control_revision, turn.recovery_settled_at IS NOT NULL
FROM agent_sessions AS session
JOIN agent_turns AS turn ON turn.agent_session_id = session.id
WHERE session.id = $1 AND turn.id = $2`, session.ID, lease.ID).Scan(&owner, &revision, &recoverySettled); err != nil {
				t.Fatal(err)
			}
			if owner != string(store.SessionControlAutomation) || revision != session.ControlRevision || recoverySettled {
				t.Fatalf("rejected transfer changed state: owner %s revision %d (want %d) recovery settled %t", owner, revision, session.ControlRevision, recoverySettled)
			}
		})
	}
}

// fenceExpiredDeveloperTurn leaves one Developer Turn in expired-execution
// recovery with its stop barrier pending, optionally with an uncertain
// mutation, and optionally with the stop barrier already acknowledged.
func fenceExpiredDeveloperTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, unresolvedMutation, acknowledgeStop bool) (agentFixture, store.AgentTurnLease, store.MutationReservation) {
	t.Helper()
	fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
	var mutation store.MutationReservation
	if unresolvedMutation {
		var err error
		mutation, err = database.ReserveMutation(ctx, lease, store.MutationSpec{
			OperationID: "pending-recovery", ToolName: "comment_on_issue",
			Request: json.RawMessage(`{"body":"ambiguous"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
			t.Fatal(err)
		}
		if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("response lost")); err != nil {
			t.Fatal(err)
		}
	} else if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	recovery, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil {
		t.Fatal(err)
	}
	if recovery.SuccessorAllowed || recovery.RecoverySettledAt != nil || recovery.StopRuntimeJobID == "" ||
		(recovery.ReconcileMutationsJobID != "") != unresolvedMutation {
		t.Fatalf("expired recovery = %#v", recovery)
	}
	if acknowledgeStop {
		stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-before-transition")
		if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
			t.Fatal(err)
		}
	}
	return fixture, lease, mutation
}

// closureRecoveryStates are the expired-execution recovery states in which
// Issue closure can arrive: the stop barrier pending, the stop and mutation
// barriers pending, and only the mutation barrier pending after stop.
var closureRecoveryStates = []struct {
	name               string
	unresolvedMutation bool
	stopBeforeClosure  bool
}{
	{name: "stop pending"},
	{name: "stop and mutation reconciliation pending", unresolvedMutation: true},
	{name: "mutation reconciliation pending after stop", unresolvedMutation: true, stopBeforeClosure: true},
}

// TestClosureSettlementWaitsForPendingExecutionRecoveryAndRecoveryRetiresWithoutReduction
// covers the specified closure order: closure stays CLOSING while the
// recovery stop or mutation barrier is unacknowledged, each acknowledgment
// succeeds under recovery-job authority during CLOSING, the final one retires
// the recovery without business reduction, and only then closure settles and
// schedules retention.
func TestClosureSettlementWaitsForPendingExecutionRecoveryAndRecoveryRetiresWithoutReduction(t *testing.T) {
	for index, test := range closureRecoveryStates {
		number := 1321 + index
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, number, test.unresolvedMutation, test.stopBeforeClosure)
			closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
			if before.State != string(workflow.StateClosing) {
				t.Fatalf("Workflow after closure transition = %s, want CLOSING", before.State)
			}

			requireClosureSettlementWaitsForRecovery(t, database, pool, ctx, fixture.workflowID, "before any recovery acknowledgment")
			acknowledgeClosureRecoveryBarriers(t, database, pool, ctx, lease, mutation, test.unresolvedMutation, test.stopBeforeClosure, func() {
				requireClosureSettlementWaitsForRecovery(t, database, pool, ctx, fixture.workflowID, "after stop with the mutation barrier pending")
			})
			assertRecoveryRetiredWithoutReduction(t, database, pool, ctx, lease, before)

			completeClosureSettlementAfterRecovery(t, database, pool, ctx, fixture.workflowID)
		})
	}
}

// TestRecoveryAcknowledgedAfterOldOrderClosureRetiresWithoutReduction covers
// rows written by the previous closure order: the Workflow is already CLOSED
// while its expired-execution recovery is unsettled. Every later
// acknowledgment must retire the recovery without a fence-lost error and
// without business reduction, so stuck deployments heal without migration.
func TestRecoveryAcknowledgedAfterOldOrderClosureRetiresWithoutReduction(t *testing.T) {
	for index, test := range closureRecoveryStates {
		number := 1331 + index
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, number, test.unresolvedMutation, test.stopBeforeClosure)
			closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			settleClosureInOldOrder(t, database, pool, ctx, lease)
			before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
			if before.State != string(workflow.StateClosed) {
				t.Fatalf("Workflow after old-order closure = %s, want CLOSED", before.State)
			}

			acknowledgeClosureRecoveryBarriers(t, database, pool, ctx, lease, mutation, test.unresolvedMutation, test.stopBeforeClosure, nil)
			assertRecoveryRetiredWithoutReduction(t, database, pool, ctx, lease, before)
		})
	}
}

// TestMutationReconciliationExhaustionDuringClosureRetiresRecoveryWithoutHandoff
// covers mutation-reconciliation exhaustion while the Workflow is CLOSING and
// after an old-order CLOSED. Exhaustion must not panic, must record the
// unknowable mutations FAILED, and must retire the recovery without a Human
// Handoff or any other business reduction.
func TestMutationReconciliationExhaustionDuringClosureRetiresRecoveryWithoutHandoff(t *testing.T) {
	for _, test := range []struct {
		name     string
		number   int
		oldOrder bool
	}{
		{name: "closing", number: 1341},
		{name: "closed in old order", number: 1342, oldOrder: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, true, true)
			closeWorkflowDuringRecovery(t, database, pool, ctx, test.number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			if test.oldOrder {
				settleClosureInOldOrder(t, database, pool, ctx, lease)
			}
			before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)

			for attempt := 1; ; attempt++ {
				if attempt > 50 {
					t.Fatal("mutation reconciliation did not exhaust its attempt budget")
				}
				reconcile := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, fmt.Sprintf("exhausting-reconcile-%d", attempt))
				acknowledgement, err := acknowledgeMutationReconciliationFailureWithoutPanic(ctx, database, reconcile, errors.New("GitHub search inconclusive"))
				if err != nil {
					t.Fatalf("AcknowledgeAgentTurnMutationReconciliationFailure() attempt %d during closure error = %v", attempt, err)
				}
				if !acknowledgement.RetryScheduled {
					break
				}
			}
			var state string
			if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state != string(store.MutationFailed) {
				t.Fatalf("exhausted uncertain mutation = %s, want FAILED", state)
			}
			assertRecoveryRetiredWithoutReduction(t, database, pool, ctx, lease, before)
			if !test.oldOrder {
				completeClosureSettlementAfterRecovery(t, database, pool, ctx, fixture.workflowID)
			}
		})
	}
}

// TestAssignmentCollectionWaitsForPendingExecutionRecovery covers a due
// Assignment collection of an old-order CLOSED Workflow whose recovery is
// still pending. Collection must not be authorized, and must not delete
// evidence, until the recovery is retired.
func TestAssignmentCollectionWaitsForPendingExecutionRecovery(t *testing.T) {
	const number = 1351
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	fixture, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, number, false, false)
	observedAt := time.Now().UTC().Add(-2 * time.Hour)
	closeWorkflowDuringRecovery(t, database, pool, ctx, number, observedAt, observedAt.Add(time.Hour))
	settleClosureInOldOrder(t, database, pool, ctx, lease)

	collection, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.CollectAssignmentsJobKind, "recovery-collector", time.Minute)
	if err != nil || collection == nil {
		t.Fatalf("claim due Assignment collection = (%#v, %v)", collection, err)
	}
	if _, err := database.AuthorizeAssignmentCollection(ctx, *collection); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Fatalf("AuthorizeAssignmentCollection() during pending recovery error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	var collecting, deletedAssignments int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM assignment_retention_generations WHERE workflow_id = $1 AND status <> 'SCHEDULED'),
       (SELECT count(*) FROM agent_participants WHERE workflow_id = $1 AND state_deleted_at IS NOT NULL)`,
		fixture.workflowID).Scan(&collecting, &deletedAssignments); err != nil {
		t.Fatal(err)
	}
	if collecting != 0 || deletedAssignments != 0 {
		t.Fatalf("refused collection changed retention: %d generations past SCHEDULED, %d deleted Assignments", collecting, deletedAssignments)
	}

	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "collection-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() after old-order closure error = %v", err)
	}
	authorization, err := database.AuthorizeAssignmentCollection(ctx, *collection)
	if err != nil || len(authorization.Targets) == 0 {
		t.Fatalf("AuthorizeAssignmentCollection() after retired recovery = (%#v, %v)", authorization, err)
	}
}

// TestReopenAfterClosureRetiredExecutionRecoveryPreparesNewTurn covers reopen
// and retrigger after closure retired the recovery, in the specified order and
// after an old-order CLOSED. Retirement must not leave a permanent recovery
// barrier that rejects every later preparation.
func TestReopenAfterClosureRetiredExecutionRecoveryPreparesNewTurn(t *testing.T) {
	for _, test := range []struct {
		name     string
		number   int
		oldOrder bool
	}{
		{name: "closing", number: 1361},
		{name: "closed in old order", number: 1362, oldOrder: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, false, false)
			closeWorkflowDuringRecovery(t, database, pool, ctx, test.number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			if test.oldOrder {
				settleClosureInOldOrder(t, database, pool, ctx, lease)
			}
			acknowledgeClosureRecoveryBarriers(t, database, pool, ctx, lease, mutation, false, false, nil)
			if !test.oldOrder {
				completeClosureSettlementAfterRecovery(t, database, pool, ctx, fixture.workflowID)
			}

			applyReopen(t, database, ctx, test.number, fmt.Sprintf("95100000-0000-4000-8000-%012d", test.number))
			applyTrigger(t, database, ctx, fixture, test.number,
				fmt.Sprintf("95200000-0000-4000-8000-%012d", test.number), fmt.Sprintf("95300000-0000-4000-8000-%012d", test.number))
			participant, err := database.GetAgentParticipant(ctx, lease.AgentParticipantID)
			if err != nil {
				t.Fatal(err)
			}
			spec := preparationSpec("reopened-after-recovery", "openai/reopened-after-recovery")
			updateStagePreparation(&spec, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
				preparation.Binding = participant.ParticipantRuntimeBinding
			})
			prepared, err := prepareWithFixtureAdmission(t, database, ctx, claimPreparationJob(t, database, ctx), spec)
			if err != nil {
				t.Fatalf("PrepareAgentTurn() after retired recovery error = %v", err)
			}
			if prepared.Turn.ID == "" || prepared.Turn.ID == lease.ID {
				t.Fatalf("PrepareAgentTurn() after retired recovery = %#v, want a new Turn", prepared.Turn)
			}
		})
	}
}

// TestStopWorkerRetiresExecutionRecoveryDuringClosureWithoutExiting drives the
// real stale-runtime stop worker against a CLOSING Workflow and an old-order
// CLOSED Workflow. The worker must acknowledge the stop, retire the recovery,
// and keep running: it must neither report an error nor return a fence loss
// that would stop the process.
func TestStopWorkerRetiresExecutionRecoveryDuringClosureWithoutExiting(t *testing.T) {
	for _, test := range []struct {
		name     string
		number   int
		oldOrder bool
	}{
		{name: "closing", number: 1371},
		{name: "closed in old order", number: 1372, oldOrder: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fixture, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, false, false)
			closeWorkflowDuringRecovery(t, database, pool, ctx, test.number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			if test.oldOrder {
				settleClosureInOldOrder(t, database, pool, ctx, lease)
			}
			before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)

			reported := make(chan error, 16)
			worker, err := agentturn.NewStopWorker(database, &phaseNineExactCleaner{}, phaseNineWorkspaceDiscarder{}, agentturn.StopWorkerConfig{
				ClaimOwner: "closure-recovery-stop", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
				IdlePollInterval: 5 * time.Millisecond, CleanupRetryInterval: time.Millisecond,
				TerminalCaptureRequired: database.AgentTurnTerminalCaptureRequired,
				OnError: func(err error) {
					select {
					case reported <- err:
					default:
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			runCtx, stopRun := context.WithCancel(ctx)
			defer stopRun()
			done := make(chan error, 1)
			go func() { done <- worker.Run(runCtx) }()
			deadline := time.After(10 * time.Second)
			for settled := false; !settled; {
				select {
				case err := <-done:
					t.Fatalf("StopWorker.Run() exited during closure recovery: %v", err)
				case err := <-reported:
					stopRun()
					<-done
					t.Fatalf("StopWorker reported an error during closure recovery: %v", err)
				case <-deadline:
					stopRun()
					<-done
					t.Fatal("StopWorker did not retire the closure recovery")
				case <-time.After(10 * time.Millisecond):
					if err := pool.QueryRow(ctx, `SELECT recovery_settled_at IS NOT NULL FROM agent_turns WHERE id = $1 AND execution_epoch = $2`,
						lease.ID, lease.ExecutionEpoch).Scan(&settled); err != nil {
						t.Fatal(err)
					}
				}
			}
			stopRun()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("StopWorker.Run() after retirement = %v, want context.Canceled", err)
			}
			assertRecoveryRetiredWithoutReduction(t, database, pool, ctx, lease, before)
			if !test.oldOrder {
				completeClosureSettlementAfterRecovery(t, database, pool, ctx, fixture.workflowID)
			}
		})
	}
}

// closeWorkflowDuringRecovery applies Issue closure to the recovering
// Workflow. A non-zero observedAt backdates the closure delivery.
func closeWorkflowDuringRecovery(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, observedAt, retainUntil time.Time) {
	t.Helper()
	delivery := workflowDelivery(fmt.Sprintf("95000000-0000-4000-8000-%012d", number))
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = int64(number), int64(number), int64(number)
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	claim := claimWorkflowDelivery(t, database, ctx, delivery)
	if !observedAt.IsZero() {
		if _, err := pool.Exec(ctx, `UPDATE webhook_deliveries SET received_at = $2 WHERE delivery_id = $1`, claim.DeliveryID, observedAt); err != nil {
			t.Fatal(err)
		}
	}
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "closed"),
		store.WorkflowLocator{RepositoryID: int64(number), IssueID: int64(number), IssueNumber: int64(number)},
		func(eventContext store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.IssueClosedEvent{
				EventMetadata: eventContext.Metadata, ClosureID: fmt.Sprintf("closure-%d", number),
				RetainUntil: retainUntil, RetentionToken: fmt.Sprintf("retain-%d", number),
			}, nil
		})
	if err != nil || application.State != workflow.StateClosing {
		t.Fatalf("close Workflow with pending recovery = (%#v, %v)", application, err)
	}
}

// settleClosureInOldOrder produces the row shape left by the previous closure
// order: a CLOSED Workflow with retention scheduled while expired-execution
// recovery is unsettled. The corrected CompleteClosureSettlement refuses to
// create that order, and no other operation can reach it (recovery starts only
// from an active Turn, and closure of an active Turn settles that Turn), so
// the real closure settlement runs while the Turn's recovery barrier is masked
// as settled. agent_turns_recovery_barrier_check requires stop evidence for a
// settled recovery, so the mask also sets runtime_stopped_at when it is NULL.
// Both columns are restored exactly before the helper returns; nothing else is
// written directly.
func settleClosureInOldOrder(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	var runtimeStoppedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT runtime_stopped_at FROM agent_turns WHERE id = $1 AND execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch).Scan(&runtimeStoppedAt); err != nil {
		t.Fatal(err)
	}
	masked, err := pool.Exec(ctx, `
UPDATE agent_turns
SET runtime_stopped_at = COALESCE(runtime_stopped_at, clock_timestamp()), recovery_settled_at = clock_timestamp()
WHERE id = $1 AND execution_epoch = $2 AND recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL`,
		lease.ID, lease.ExecutionEpoch)
	if err != nil || masked.RowsAffected() != 1 {
		t.Fatalf("mask pending recovery for old-order closure = (%d, %v)", masked.RowsAffected(), err)
	}
	settlementJob, claimErr := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.SettleClosureJobKind, "old-order-closure-settler", time.Minute)
	var settlementErr error
	if claimErr == nil && settlementJob != nil {
		_, settlementErr = database.CompleteClosureSettlement(ctx, *settlementJob)
	}
	restored, err := pool.Exec(ctx, `
UPDATE agent_turns SET recovery_settled_at = NULL, runtime_stopped_at = $3
WHERE id = $1 AND execution_epoch = $2 AND recovery_settled_at IS NOT NULL`,
		lease.ID, lease.ExecutionEpoch, runtimeStoppedAt)
	if err != nil || restored.RowsAffected() != 1 {
		t.Fatalf("restore pending recovery after old-order closure = (%d, %v)", restored.RowsAffected(), err)
	}
	if claimErr != nil || settlementJob == nil || settlementErr != nil {
		t.Fatalf("old-order closure settlement = (job %#v, claim %v, settlement %v)", settlementJob, claimErr, settlementErr)
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT workflow.status FROM agent_turns AS turn JOIN workflows AS workflow ON workflow.id = turn.workflow_id WHERE turn.id = $1`, lease.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateClosed) {
		t.Fatalf("old-order closure left Workflow %s, want CLOSED", state)
	}
}

// acknowledgeClosureRecoveryBarriers acknowledges every pending recovery
// barrier under its recovery-job authority. betweenBarriers runs after the
// stop acknowledgment when the mutation barrier is still pending.
func acknowledgeClosureRecoveryBarriers(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, mutation store.MutationReservation, unresolvedMutation, stopAcknowledged bool, betweenBarriers func()) {
	t.Helper()
	if !stopAcknowledged {
		stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "closure-recovery-stop")
		recovery, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop)
		if err != nil {
			t.Fatalf("AcknowledgeRecoveredRuntimeStopped() during closure error = %v", err)
		}
		if recovery.RuntimeStoppedAt == nil {
			t.Fatalf("stop acknowledgment during closure recorded no stop: %#v", recovery)
		}
		if unresolvedMutation {
			if recovery.RecoverySettledAt != nil {
				t.Fatalf("recovery settled before its mutation barrier: %#v", recovery)
			}
			if betweenBarriers != nil {
				betweenBarriers()
			}
		}
	}
	if !unresolvedMutation {
		return
	}
	reconcile := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, "closure-recovery-reconcile")
	if _, err := database.ReconcileRecoveredMutation(ctx, reconcile, mutation.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"comment_id":7}`),
	}); err != nil {
		t.Fatalf("ReconcileRecoveredMutation() during closure error = %v", err)
	}
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, reconcile); err != nil {
		t.Fatalf("CompleteAgentTurnMutationReconciliation() during closure error = %v", err)
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(store.MutationSucceeded) {
		t.Fatalf("reconciled mutation during closure = %s, want SUCCEEDED", state)
	}
}

// requireClosureSettlementWaitsForRecovery claims the closure settlement Job
// and requires it to wait on the pending recovery through the closure wait
// path, which releases the lease without consuming the failure budget.
func requireClosureSettlementWaitsForRecovery(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, workflowID, when string) {
	t.Helper()
	var remainingBeforeClaim int
	if err := pool.QueryRow(ctx, `SELECT max_attempts - attempt_count FROM jobs WHERE workflow_id = $1 AND kind = $2`,
		workflowID, store.SettleClosureJobKind).Scan(&remainingBeforeClaim); err != nil {
		t.Fatal(err)
	}
	settlement, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.SettleClosureJobKind, "closure-settler", time.Minute)
	if err != nil || settlement == nil {
		t.Fatalf("claim closure settlement %s = (%#v, %v)", when, settlement, err)
	}
	if _, err := database.CompleteClosureSettlement(ctx, *settlement); !errors.Is(err, store.ErrClosureSettlementUnsettled) {
		t.Fatalf("CompleteClosureSettlement() %s error = %v, want ErrClosureSettlementUnsettled", when, err)
	}
	acknowledgement, err := database.AcknowledgeClosureSettlementWait(ctx, *settlement, 0)
	if err != nil || !acknowledgement.RetryScheduled || acknowledgement.EscalationScheduled {
		t.Fatalf("AcknowledgeClosureSettlementWait() %s = (%#v, %v)", when, acknowledgement, err)
	}
	var status, state string
	var remaining int
	var barrierSettled bool
	if err := pool.QueryRow(ctx, `
SELECT job.status, job.max_attempts - job.attempt_count, workflow.status,
       EXISTS (SELECT 1 FROM workflow_closure_barriers WHERE workflow_id = workflow.id AND settled_at IS NOT NULL)
FROM jobs AS job JOIN workflows AS workflow ON workflow.id = job.workflow_id
WHERE job.id = $1`, settlement.ID).Scan(&status, &remaining, &state, &barrierSettled); err != nil {
		t.Fatal(err)
	}
	if status != string(store.JobAvailable) || remaining != remainingBeforeClaim || state != string(workflow.StateClosing) || barrierSettled {
		t.Fatalf("closure wait %s: Job %s with %d attempts left (want %d), Workflow %s, barrier settled %t",
			when, status, remaining, remainingBeforeClaim, state, barrierSettled)
	}
}

// completeClosureSettlementAfterRecovery requires closure settlement to
// complete once the recovery is retired and to schedule retention.
func completeClosureSettlementAfterRecovery(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, workflowID string) {
	t.Helper()
	settlement, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.SettleClosureJobKind, "closure-settler-after-recovery", time.Minute)
	if err != nil || settlement == nil {
		t.Fatalf("claim closure settlement after recovery = (%#v, %v)", settlement, err)
	}
	if _, err := database.CompleteClosureSettlement(ctx, *settlement); err != nil {
		t.Fatalf("CompleteClosureSettlement() after retired recovery error = %v", err)
	}
	var state string
	var collections int
	if err := pool.QueryRow(ctx, `
SELECT status, (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = $2 AND status = 'AVAILABLE')
FROM workflows WHERE id = $1`, workflowID, store.CollectAssignmentsJobKind).Scan(&state, &collections); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateClosed) || collections != 1 {
		t.Fatalf("closure after retired recovery: Workflow %s, %d collection Jobs; want CLOSED with retention scheduled", state, collections)
	}
}

// recoveryReductionFootprint is the Workflow state that a business reduction
// of recovery would change: lifecycle state and revision, Human Handoff,
// infrastructure budget, successor Turns and preparation, and settlements.
type recoveryReductionFootprint struct {
	State                  string
	Revision               int64
	WorkflowHandoff        bool
	AttemptHandoffs        int64
	InfrastructureFailures int64
	Turns                  int64
	PendingPreparations    int64
	HandoffJobs            int64
	Settlements            int64
}

func readRecoveryReductionFootprint(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string) recoveryReductionFootprint {
	t.Helper()
	var footprint recoveryReductionFootprint
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.human_handoff_reason IS NOT NULL,
       (SELECT count(*) FROM workflow_attempts WHERE workflow_id = workflow.id AND human_handoff_reason IS NOT NULL),
       (SELECT COALESCE(sum(infrastructure_failures), 0) FROM workflow_attempts WHERE workflow_id = workflow.id),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = workflow.id),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = 'PREPARE_AGENT_TURN'
            AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id
            AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'ESCALATE_WORKFLOW_ACTION_FAILURE')),
       (SELECT count(*) FROM agent_turn_settlements WHERE workflow_id = workflow.id)
FROM workflows AS workflow WHERE workflow.id = $1`, workflowID).Scan(
		&footprint.State, &footprint.Revision, &footprint.WorkflowHandoff, &footprint.AttemptHandoffs,
		&footprint.InfrastructureFailures, &footprint.Turns, &footprint.PendingPreparations,
		&footprint.HandoffJobs, &footprint.Settlements); err != nil {
		t.Fatal(err)
	}
	return footprint
}

// assertRecoveryRetiredWithoutReduction requires the recovery to be retired
// with its stop proof and no pending recovery Job, and the Workflow footprint
// to be unchanged and free of handoff, budget charge, successor, or settlement.
func assertRecoveryRetiredWithoutReduction(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, before recoveryReductionFootprint) {
	t.Helper()
	var workflowID, status, continuation string
	var active, runtimeStopped, recoverySettled bool
	var pendingRecoveryJobs int
	if err := pool.QueryRow(ctx, `
SELECT turn.workflow_id::text, turn.status, turn.active, turn.runtime_stopped_at IS NOT NULL,
       turn.recovery_settled_at IS NOT NULL, COALESCE(turn.recovery_continuation, ''),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch
            AND queue = $3 AND status IN ('AVAILABLE', 'LEASED'))
FROM agent_turns AS turn WHERE turn.id = $1 AND turn.execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch, store.AgentTurnRecoveryQueue).Scan(
		&workflowID, &status, &active, &runtimeStopped, &recoverySettled, &continuation, &pendingRecoveryJobs); err != nil {
		t.Fatal(err)
	}
	switch continuation {
	case "PENDING_INFRASTRUCTURE_FAILURE", "INFRASTRUCTURE_FAILURE_APPLIED", "MUTATION_RECONCILIATION_HANDOFF_APPLIED",
		"WORKFLOW_DEFINITION_HANDOFF_APPLIED", "TERMINAL_CORROBORATION_PENDING":
		t.Errorf("closure recovery continuation = %s, want a closure retirement without reduction", continuation)
	}
	if active || status != string(store.AgentTurnInterrupted) || !runtimeStopped || !recoverySettled || pendingRecoveryJobs != 0 {
		t.Errorf("closure recovery not retired: active=%t status=%s stopped=%t settled=%t pending recovery Jobs=%d",
			active, status, runtimeStopped, recoverySettled, pendingRecoveryJobs)
	}
	after := readRecoveryReductionFootprint(t, pool, ctx, workflowID)
	if after != before || after.WorkflowHandoff || after.AttemptHandoffs != 0 || after.InfrastructureFailures != 0 ||
		after.PendingPreparations != 0 || after.HandoffJobs != 0 || after.Settlements != 0 || after.Turns != 1 {
		t.Errorf("closure recovery applied a business reduction:\n before %+v\n after  %+v", before, after)
	}
	if recovery, err := database.CompleteAgentTurnRecovery(ctx, lease.ID, lease.ExecutionEpoch); err != nil || recovery.RecoverySettledAt == nil {
		t.Errorf("CompleteAgentTurnRecovery() after closure retirement = (%#v, %v)", recovery, err)
	}
}

// acknowledgeMutationReconciliationFailureWithoutPanic reports a panic in the
// failure acknowledgment as an error so that the test fails cleanly.
func acknowledgeMutationReconciliationFailureWithoutPanic(ctx context.Context, database *store.Store, lease store.JobLease, cause error) (acknowledgement store.AgentTurnMutationReconciliationAcknowledgement, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panicked: %v", recovered)
		}
	}()
	return database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, lease, cause, 0)
}
