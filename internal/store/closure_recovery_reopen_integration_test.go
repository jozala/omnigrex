//go:build integration

package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// TestRecoveryAcknowledgedAfterOldOrderClosureAndReopenRetiresWithoutReduction
// covers rows written by the previous closure order that were reopened, and
// optionally retriggered, before the expired-execution recovery was
// acknowledged. Issue closure ended the recovered Turn's Workflow Attempt, so
// every later acknowledgment, including mutation-reconciliation exhaustion,
// must retire the recovery without a fence-lost error and without business
// reduction, and the reopened Workflow must then prepare a new Turn.
func TestRecoveryAcknowledgedAfterOldOrderClosureAndReopenRetiresWithoutReduction(t *testing.T) {
	for _, test := range []struct {
		name               string
		number             int
		unresolvedMutation bool
		stopBeforeClosure  bool
		exhaustMutations   bool
		retriggerFirst     bool
	}{
		{name: "stop pending", number: 1391},
		{name: "stop and mutation reconciliation pending", number: 1392, unresolvedMutation: true},
		{name: "mutation reconciliation pending after stop", number: 1393, unresolvedMutation: true, stopBeforeClosure: true},
		{name: "mutation reconciliation exhausted", number: 1394, unresolvedMutation: true, stopBeforeClosure: true, exhaustMutations: true},
		{name: "stop pending after retrigger", number: 1395, retriggerFirst: true},
		{name: "mutation reconciliation exhausted after retrigger", number: 1396, unresolvedMutation: true, stopBeforeClosure: true, exhaustMutations: true, retriggerFirst: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, test.unresolvedMutation, test.stopBeforeClosure)
			closeWorkflowDuringRecovery(t, database, pool, ctx, test.number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
			settleClosureInOldOrder(t, database, pool, ctx, lease)
			applyReopen(t, database, ctx, test.number, fmt.Sprintf("95400000-0000-4000-8000-%012d", test.number))
			retrigger := func() {
				applyTrigger(t, database, ctx, fixture, test.number,
					fmt.Sprintf("95500000-0000-4000-8000-%012d", test.number), fmt.Sprintf("95600000-0000-4000-8000-%012d", test.number))
			}
			wantState := workflow.StateDormant
			if test.retriggerFirst {
				retrigger()
				wantState = workflow.StateDeveloping
			}
			before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
			if before.State != string(wantState) {
				t.Fatalf("Workflow after old-order closure and reopen = %s, want %s", before.State, wantState)
			}

			if test.exhaustMutations {
				for attempt := 1; ; attempt++ {
					if attempt > 50 {
						t.Fatal("mutation reconciliation did not exhaust its attempt budget")
					}
					reconcile := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, fmt.Sprintf("reopened-exhausting-reconcile-%d", attempt))
					acknowledgement, err := acknowledgeMutationReconciliationFailureWithoutPanic(ctx, database, reconcile, errors.New("GitHub search inconclusive"))
					if err != nil {
						t.Fatalf("AcknowledgeAgentTurnMutationReconciliationFailure() attempt %d after reopen error = %v", attempt, err)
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
					t.Fatalf("exhausted uncertain mutation after reopen = %s, want FAILED", state)
				}
			} else {
				acknowledgeClosureRecoveryBarriers(t, database, pool, ctx, lease, mutation, test.unresolvedMutation, test.stopBeforeClosure, nil)
			}
			requireReopenedRecoveryRetiredWithoutReduction(t, database, pool, ctx, lease, before)

			if !test.retriggerFirst {
				retrigger()
			}
			participant, err := database.GetAgentParticipant(ctx, lease.AgentParticipantID)
			if err != nil {
				t.Fatal(err)
			}
			spec := preparationSpec("reopened-after-old-order", "openai/reopened-after-old-order")
			updateStagePreparation(&spec, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
				preparation.Binding = participant.ParticipantRuntimeBinding
			})
			prepared, err := prepareWithFixtureAdmission(t, database, ctx, claimPreparationJob(t, database, ctx), spec)
			if err != nil {
				t.Fatalf("PrepareAgentTurn() after retired old-order recovery error = %v", err)
			}
			if prepared.Turn.ID == "" || prepared.Turn.ID == lease.ID {
				t.Fatalf("PrepareAgentTurn() after retired old-order recovery = %#v, want a new Turn", prepared.Turn)
			}
		})
	}
}

// requireReopenedRecoveryRetiredWithoutReduction requires closure retirement
// of the recovery and an unchanged Workflow footprint. Unlike the closing
// assertions it allows the preparation already scheduled by a retrigger.
func requireReopenedRecoveryRetiredWithoutReduction(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, before recoveryReductionFootprint) {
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
	if continuation != "CLOSURE_CANCELLED" || active || status != string(store.AgentTurnInterrupted) ||
		!runtimeStopped || !recoverySettled || pendingRecoveryJobs != 0 {
		t.Fatalf("reopened recovery not retired by closure: continuation=%s active=%t status=%s stopped=%t settled=%t pending recovery Jobs=%d",
			continuation, active, status, runtimeStopped, recoverySettled, pendingRecoveryJobs)
	}
	after := readRecoveryReductionFootprint(t, pool, ctx, workflowID)
	if after != before || after.WorkflowHandoff || after.AttemptHandoffs != 0 || after.InfrastructureFailures != 0 ||
		after.HandoffJobs != 0 || after.Settlements != 0 || after.Turns != 1 {
		t.Fatalf("reopened recovery applied a business reduction:\n before %+v\n after  %+v", before, after)
	}
	if recovery, err := database.CompleteAgentTurnRecovery(ctx, lease.ID, lease.ExecutionEpoch); err != nil || recovery.RecoverySettledAt == nil {
		t.Fatalf("CompleteAgentTurnRecovery() after reopened closure retirement = (%#v, %v)", recovery, err)
	}
}
