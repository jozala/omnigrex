//go:build integration

package store_test

// Issue closure and a published recovered result that the legacy result
// consumer has not interpreted yet, and the replay of recovery publication. Either order retires the result without
// business reduction: closure settlement cancels its delivery, or the
// consumer, finding closure in charge, settles the recovery itself. Both keep
// the checkpoint as evidence and leave no pending delivery.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// recoveredClosureScenario is a recovered result published before the Issue
// closed, for one of the two recovery continuations closure can meet.
type recoveredClosureScenario struct {
	name         string
	definition   bool
	continuation string
	handoffJobs  int
}

var recoveredClosureScenarios = []recoveredClosureScenario{
	{name: "pending infrastructure failure", continuation: "CLOSURE_CANCELLED"},
	{name: "definition-incompatible Human Handoff", definition: true, continuation: "WORKFLOW_DEFINITION_HANDOFF_APPLIED", handoffJobs: 1},
}

func TestClosureSettlementRetiresUnconsumedRecoveredResult(t *testing.T) {
	for index, scenario := range recoveredClosureScenarios {
		t.Run(scenario.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			number := 1841 + index
			workflowID, lease, published := publishRecoveredResultThenClose(t, database, pool, ctx, number, scenario)

			// No consumer pass runs before closure settlement.
			completeClosureWithPendingLiveResult(t, database, pool, ctx, workflowID)
			assertRecoveredResultRetiredByClosure(t, database, pool, ctx, lease, published, scenario, string(store.JobCancelled))
		})
	}
}

func TestRecoveredResultConsumerRetiresUnderClosureBeforeClosureSettlement(t *testing.T) {
	for index, scenario := range recoveredClosureScenarios {
		t.Run(scenario.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			number := 1851 + index
			workflowID, lease, published := publishRecoveredResultThenClose(t, database, pool, ctx, number, scenario)

			// The consumer itself retires the result while the Workflow is
			// CLOSING, before closure settlement runs.
			reconciler := &liveResultReconciler{}
			consumer := newLiveResultConsumer(t, database, reconciler, "closing-recovered-consumer")
			if processed, err := consumer.ProcessNext(ctx); err != nil || !processed {
				t.Fatalf("consumer ProcessNext() under closure = (%t, %v), want the recovered result consumed", processed, err)
			}
			var receipt json.RawMessage
			if err := pool.QueryRow(ctx, `SELECT result FROM jobs WHERE id = $1`, published.ResultJobID).Scan(&receipt); err != nil {
				t.Fatal(err)
			}
			var decoded struct {
				Continuation string `json:"recovery_continuation"`
			}
			if err := json.Unmarshal(receipt, &decoded); err != nil || decoded.Continuation != scenario.continuation {
				t.Fatalf("consumer receipt under closure = %s (%v), want continuation %s", receipt, err, scenario.continuation)
			}
			assertRecoveredResultRetiredByClosure(t, database, pool, ctx, lease, published, scenario, string(store.JobSucceeded))

			completeClosureWithPendingLiveResult(t, database, pool, ctx, workflowID)
			if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
				t.Fatalf("consumer ProcessNext() after closure settlement = (%t, %v), want idle", processed, err)
			}
			if calls, _ := reconciler.snapshot(); calls != 0 {
				t.Fatalf("consumer read fresh business evidence %d times", calls)
			}
		})
	}
}

// publishRecoveredResultThenClose fences a Developer Turn into recovery,
// acknowledges its stop barrier so that the recovered result is published,
// and then closes the Issue so the Workflow is CLOSING.
func publishRecoveredResultThenClose(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, scenario recoveredClosureScenario) (string, store.AgentTurnLease, store.AgentTurnResult) {
	t.Helper()
	var workflowID string
	var lease store.AgentTurnLease
	if scenario.definition {
		var fixture agentFixture
		fixture, lease, _ = prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
		workflowID = fixture.workflowID
		var stage string
		if err := pool.QueryRow(ctx, `SELECT current_stage FROM workflow_attempts WHERE id = $1`, fixture.attemptID).Scan(&stage); err != nil {
			t.Fatal(err)
		}
		if application := applyIncompatibleDefinitionEdit(t, database, pool, ctx, fixture, number); application.State != workflow.StateNeedsHuman {
			t.Fatalf("incompatible definition edit = %#v, want NEEDS_HUMAN", application)
		}
		// A compatible deployment returns before the Issue closes, so closure
		// applies normally while the recovery is still pending.
		if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = $2 WHERE id = $1`, fixture.attemptID, stage); err != nil {
			t.Fatal(err)
		}
	} else {
		var fixture agentFixture
		fixture, lease, _ = fenceExpiredDeveloperTurn(t, database, pool, ctx, number, false, false)
		workflowID = fixture.workflowID
	}
	before := readRecoveryReductionFootprint(t, pool, ctx, workflowID)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "closure-order-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
	closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
	return workflowID, lease, published
}

// assertRecoveredResultRetiredByClosure requires the recovered result to be
// retired without business reduction: its checkpoint kept, its delivery in
// the expected terminal status and no longer pending, the Turn interrupted
// with its recovery settled on the expected continuation, and no settlement,
// successor, infrastructure-budget charge, or Human Handoff beyond the one
// the definition-incompatible event already applied.
func assertRecoveredResultRetiredByClosure(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult, scenario recoveredClosureScenario, deliveryStatus string) {
	t.Helper()
	stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil || stored.ResultJobID != published.ResultJobID || stored.Digest != published.Digest {
		t.Fatalf("checkpoint after closure retirement = (%#v, %v), want the published checkpoint kept", stored, err)
	}
	var status, turnStatus, continuation string
	var active, settled bool
	var pendingDeliveries, settlements, failures, preparations, handoffs, corroborations int
	if err := pool.QueryRow(ctx, `
SELECT delivery.status,
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind = $4 AND status IN ('AVAILABLE', 'LEASED')),
       turn.status, turn.active, turn.recovery_settled_at IS NOT NULL, COALESCE(turn.recovery_continuation, ''),
       (SELECT count(*) FROM agent_turn_settlements WHERE workflow_id = turn.workflow_id),
       (SELECT COALESCE(sum(infrastructure_failures), 0) FROM workflow_attempts WHERE workflow_id = turn.workflow_id),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind = 'PREPARE_AGENT_TURN' AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'ESCALATE_WORKFLOW_ACTION_FAILURE')),
       (SELECT count(*) FROM agent_turn_corroborations WHERE agent_turn_id = turn.id)
FROM agent_turns AS turn JOIN jobs AS delivery ON delivery.id = $3
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch, published.ResultJobID,
		store.ConsumeAgentTurnResultJobKind).Scan(
		&status, &pendingDeliveries, &turnStatus, &active, &settled, &continuation,
		&settlements, &failures, &preparations, &handoffs, &corroborations); err != nil {
		t.Fatal(err)
	}
	if status != deliveryStatus || pendingDeliveries != 0 {
		t.Errorf("recovered delivery after closure retirement = %s with %d pending deliveries, want %s and none", status, pendingDeliveries, deliveryStatus)
	}
	if turnStatus != string(store.AgentTurnInterrupted) || active || !settled || continuation != scenario.continuation {
		t.Errorf("recovered Turn after closure retirement = %s active %t settled %t continuation %s, want INTERRUPTED settled %s",
			turnStatus, active, settled, continuation, scenario.continuation)
	}
	if settlements != 0 || failures != 0 || preparations != 0 || handoffs != scenario.handoffJobs || corroborations != 0 {
		t.Errorf("closure retirement reduced the recovered result: %d settlements, budget %d, %d successors, %d Human Handoffs (want %d), %d corroborations",
			settlements, failures, preparations, handoffs, scenario.handoffJobs, corroborations)
	}
}

// TestRecoveryPublicationReplayRequiresTheSameDigest covers the final
// recovery acknowledgment finding a recovered checkpoint already recorded for
// its Turn/epoch. Only the identical recovered result is accepted as a
// replay; a checkpoint with another digest is a conflict that rolls the
// acknowledgment back and is never replaced.
func TestRecoveryPublicationReplayRequiresTheSameDigest(t *testing.T) {
	for index, test := range []struct {
		name     string
		digest   func(turnID string, epoch int64) []byte
		conflict bool
	}{
		{name: "identical recovered result", digest: recoveredResultDigest},
		{name: "different digest", digest: func(string, int64) []byte {
			other := sha256.Sum256([]byte("another recovered result"))
			return other[:]
		}, conflict: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			fixture, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, 1861+index, false, false)
			stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "replayed-publication-stop")
			ownerHash := sha256.Sum256([]byte(lease.OwnerToken))
			// The checkpoint a lost commit acknowledgment of this final
			// acknowledgment would have left, bound to an existing Job.
			if _, err := pool.Exec(ctx, `
INSERT INTO agent_turn_results (
    agent_turn_id, execution_epoch, workflow_id, route, result_job_id,
    execution_job_id, execution_job_attempt_number, execution_job_lease_owner,
    execution_job_lease_token, execution_owner_id, execution_owner_token_sha256,
    technical, digest, recovery_job_id, recovery_job_kind, recovery_job_attempt_number,
    recovery_job_lease_owner, recovery_job_lease_token)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, '{"recovery":{}}', $12, $5, $13, $14, $15, $16)`,
				lease.ID, lease.ExecutionEpoch, fixture.workflowID, store.LegacyAgentTurnResultRoute, stop.ID,
				lease.JobLease.ID, lease.JobLease.Attempt, lease.JobLease.LeaseOwner, lease.JobLease.LeaseToken,
				lease.OwnerID, ownerHash[:], test.digest(lease.ID, lease.ExecutionEpoch),
				stop.Kind, stop.Attempt, stop.LeaseOwner, stop.LeaseToken); err != nil {
				t.Fatal(err)
			}
			_, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop)
			var stopStatus string
			var stopped bool
			var resultJobs int
			if scanErr := pool.QueryRow(ctx, `
SELECT stop.status, turn.runtime_stopped_at IS NOT NULL,
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND kind = $3)
FROM agent_turns AS turn JOIN jobs AS stop ON stop.id = $4
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch,
				store.ConsumeAgentTurnResultJobKind, stop.ID).Scan(&stopStatus, &stopped, &resultJobs); scanErr != nil {
				t.Fatal(scanErr)
			}
			if resultJobs != 0 {
				t.Errorf("replayed recovery publication enqueued %d more result-ready Jobs, want none", resultJobs)
			}
			if test.conflict {
				if !errors.Is(err, store.ErrAgentTurnResultConflict) || stopStatus != string(store.JobLeased) || stopped {
					t.Fatalf("acknowledgment over a different recovered checkpoint = %v, stop Job %s, stopped %t; want a rolled-back conflict",
						err, stopStatus, stopped)
				}
				return
			}
			if err != nil || stopStatus != string(store.JobSucceeded) || !stopped {
				t.Fatalf("acknowledgment over the identical recovered checkpoint = %v, stop Job %s, stopped %t; want an idempotent success",
					err, stopStatus, stopped)
			}
		})
	}
}

// recoveredResultDigest is the checkpoint digest of a recovered result
// without runtime OOM or reconciliation exhaustion for the Turn/epoch.
func recoveredResultDigest(turnID string, epoch int64) []byte {
	encoded, err := json.Marshal(struct {
		AgentTurnID    string          `json:"agent_turn_id"`
		ExecutionEpoch int64           `json:"execution_epoch"`
		Technical      json.RawMessage `json:"technical"`
	}{turnID, epoch, json.RawMessage(`{"recovery":{}}`)})
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(encoded)
	return digest[:]
}
