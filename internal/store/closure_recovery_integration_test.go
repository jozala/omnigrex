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
