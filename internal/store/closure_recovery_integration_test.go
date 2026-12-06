//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriers covers
// Issue closure that arrives after expired-execution recovery has fenced the
// Turn but before its stop or mutation-reconciliation barrier is acknowledged.
// Closure must not reactivate the Turn, fabricate stop or mutation evidence,
// retire the recovery jobs, charge the infrastructure budget, or schedule a
// successor. It deliberately stops before closure settlement and recovery
// acknowledgement, whose interaction with a closed Workflow is not yet pinned.
func TestIssueClosureDuringPendingExecutionRecoveryKeepsRecoveryBarriers(t *testing.T) {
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
			fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, test.number, workflow.RoleDeveloper, "")
			var mutation store.MutationReservation
			if test.unresolvedMutation {
				var err error
				mutation, err = database.ReserveMutation(ctx, lease, store.MutationSpec{
					OperationID: "closure-during-recovery", ToolName: "comment_on_issue",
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
				(recovery.ReconcileMutationsJobID != "") != test.unresolvedMutation {
				t.Fatalf("expired recovery = %#v", recovery)
			}
			if test.stopBeforeClosure {
				stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-before-closure")
				if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
					t.Fatal(err)
				}
			}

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
			var settlements, successors, infrastructureFailures int
			if err := pool.QueryRow(ctx, `
SELECT turn.active, turn.recovery_started_at IS NOT NULL, turn.recovery_settled_at IS NOT NULL,
       turn.runtime_stopped_at IS NOT NULL,
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind = 'PREPARE_AGENT_TURN'
            AND status IN ('AVAILABLE', 'LEASED')),
       attempt.infrastructure_failures
FROM agent_turns AS turn
JOIN workflow_attempts AS attempt ON attempt.id = turn.workflow_attempt_id
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch).Scan(
				&active, &recoveryStarted, &recoverySettled, &runtimeStopped,
				&settlements, &successors, &infrastructureFailures); err != nil {
				t.Fatal(err)
			}
			if active || !recoveryStarted || recoverySettled || runtimeStopped != test.wantRuntimeStopped ||
				settlements != 0 || successors != 0 || infrastructureFailures != 0 {
				t.Fatalf("closure changed pending recovery: active=%t started=%t settled=%t stopped=%t settlements=%d successors=%d infrastructure=%d (Workflow %s)",
					active, recoveryStarted, recoverySettled, runtimeStopped, settlements, successors, infrastructureFailures, fixture.workflowID)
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
