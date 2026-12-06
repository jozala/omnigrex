//go:build integration

package store_test

// Exhausted result delivery through the legacy Workflow action failure path,
// and idempotent safety escalation across Workflow changes (phase-one plan
// section 7.5 "Delivery attempts are exhausted", section 9's action
// exhaustion row "retain escalation and barrier policy; integrate
// result-delivery failure", WP4 step 4, inventory section 3.2; decision 0074
// leaves delivery-failure escalation through the Workflow action failure path
// to slice S8).
//
// Contract specified here, without new API:
//
//   - An exhausted result-ready Job, whether its final attempt is
//     acknowledged as failed by the consumer or its lease expires, records
//     exactly one Workflow action failure for that Job
//     (workflow_action_failures, source_kind CONSUME_AGENT_TURN_RESULT) and
//     surfaces exactly one legacy escalation for it (the safety Human
//     Handoff or the Workflow action failure escalation Job), however often
//     delivery exhausts again.
//   - Delivery keeps retrying: the Job is never failed, consumed, or
//     cancelled by exhaustion, the checkpoint and the pending Turn barrier
//     stay, and no Workflow budget is charged or replenished.
//   - The retained escalation barrier policy holds: while the result is
//     pending the escalation applies no Human Handoff reduction, and the
//     real failure worker reports no error.
//   - Once a later delivery consumes the result, the recorded failure never
//     applies a Human Handoff after the fact: the failure worker resolves it
//     without reduction and without error.
//
// Repeated exhaustion of the same irreversible Job (closure stop, result
// delivery) after the Workflow revision changed must stay idempotent: the
// failure acknowledgment and lease reclamation keep one safety escalation per
// source Job, release the Job for its next retry, and never fail with a Job
// idempotency conflict that would block claiming every Job of that kind.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workflowaction"
)

// TestResultDeliveryExhaustionEscalatesThroughWorkflowActionFailure keeps
// business evidence unavailable until delivery of a live result exhausts,
// then lets the result be consumed.
func TestResultDeliveryExhaustionEscalatesThroughWorkflowActionFailure(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, 1951)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	reconciler := &liveResultReconciler{reconcile: func(context.Context, agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
		return store.AgentTurnSettlementObservation{}, agentturn.ErrOutcomeReconciliationUnavailable
	}}
	consumer := newLiveResultConsumer(t, database, reconciler, "exhausting-escalation-consumer")
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)

	exhaustResultDelivery(t, pool, ctx, published.ResultJobID, func() { _, _ = consumer.ProcessNext(ctx) })
	for extra := 0; extra < 3; extra++ {
		_, _ = consumer.ProcessNext(ctx)
		makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
	}
	assertDeliveryFailureRecorded(t, pool, ctx, published.ResultJobID)
	assertExhaustedLiveResultStillPending(t, database, pool, ctx, lease, published)

	failures := newDeliveryFailureWorker(t, database)
	for pass := 1; pass <= 3; pass++ {
		if _, err := failures.ProcessNext(ctx); err != nil {
			t.Fatalf("failure worker pass %d with the result pending error = %v", pass, err)
		}
	}
	if after := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID); after.State != before.State ||
		after.Revision != before.Revision || after.WorkflowHandoff || after.AttemptHandoffs != 0 || after.Settlements != 0 {
		t.Fatalf("delivery-failure escalation reduced the Workflow while the result was pending:\n before %+v\n after  %+v", before, after)
	}
	assertDeliveryFailureStatusNot(t, pool, ctx, published.ResultJobID, "APPLIED")

	// Evidence returns: the Turn ended blocked, which hands the Workflow to a
	// human without a successor, so no completion barrier holds the recorded
	// delivery failure any more.
	reconciler.setReconcile(func(context.Context, agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
		return store.AgentTurnSettlementObservation{
			ObservedAt: time.Date(2026, time.September, 4, 10, 0, 0, 0, time.UTC),
			Outcome:    workflow.TurnOutcomeBlocked, Diagnostic: "Agent reported it is blocked",
			Completion: store.AgentTurnCompletion{Status: store.AgentTurnSucceeded},
		}, nil
	})
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	consumed := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if consumed.ResultJobStatus != string(store.JobSucceeded) || consumed.TurnActive || consumed.Settlements != 1 ||
		consumed.Successors != 0 || consumed.InfrastructureFailures != 0 {
		t.Fatalf("delivery after exhaustion footprint = %+v, want the result consumed once without successor or budget charge", consumed)
	}
	var handoffReason string
	var revision int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(human_handoff_reason, ''), state_revision FROM workflows WHERE id = $1`,
		fixture.workflowID).Scan(&handoffReason, &revision); err != nil {
		t.Fatal(err)
	}
	for pass := 1; pass <= 3; pass++ {
		if _, err := failures.ProcessNext(ctx); err != nil {
			t.Fatalf("failure worker pass %d after the result was consumed error = %v", pass, err)
		}
	}
	assertDeliveryFailureStatus(t, pool, ctx, published.ResultJobID, "TERMINAL")
	var laterReason string
	var laterRevision int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(human_handoff_reason, ''), state_revision FROM workflows WHERE id = $1`,
		fixture.workflowID).Scan(&laterReason, &laterRevision); err != nil {
		t.Fatal(err)
	}
	if laterReason != handoffReason || laterRevision != revision {
		t.Fatalf("recorded delivery failure applied after consumption: handoff %q revision %d, want %q revision %d unchanged",
			laterReason, laterRevision, handoffReason, revision)
	}
}

// TestResultDeliveryLeaseExpiryOnFinalAttemptEscalatesThroughWorkflowActionFailure
// loses every delivery attempt to lease expiry, as when the consumer process
// dies while reading evidence. Lease reclamation of the final attempt keeps
// the result pending and records the same single Workflow action failure;
// claiming never fails, and a later consumer applies the result once.
func TestResultDeliveryLeaseExpiryOnFinalAttemptEscalatesThroughWorkflowActionFailure(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1952)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))

	exhaustResultDelivery(t, pool, ctx, published.ResultJobID, func() {
		delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "dying-consumer", time.Minute)
		if err != nil {
			t.Fatalf("claim result delivery after lease expiry error = %v", err)
		}
		if delivery != nil {
			expirePhaseNineJob(t, pool, ctx, *delivery)
		}
	})
	// A further claim reclaims any attempt still expired and finds the
	// delivery waiting for its next retry.
	if delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "reclaiming-consumer", time.Minute); err != nil {
		t.Fatalf("claim after the final delivery lease expired error = %v", err)
	} else if delivery != nil {
		expirePhaseNineJob(t, pool, ctx, *delivery)
	}
	assertDeliveryFailureRecorded(t, pool, ctx, published.ResultJobID)
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, published.ResultJobID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == string(store.JobFailed) || status == string(store.JobSucceeded) || status == string(store.JobCancelled) {
		t.Fatalf("result delivery after its final lease expired = %s, want it to keep retrying", status)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after delivery exhaustion = (%#v, %v)", stored, err)
	}
	if footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID); !footprint.TurnActive ||
		footprint.Settlements != 0 || footprint.Successors != 0 || footprint.InfrastructureFailures != 0 {
		t.Fatalf("lease-expired delivery exhaustion footprint = %+v, want the result pending without reduction", footprint)
	}

	deliverUntilConsumed(t, newLiveResultConsumer(t, database, &liveResultReconciler{}, "healthy-consumer"), pool, ctx, published.ResultJobID)
	if footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID); footprint.ResultJobStatus != string(store.JobSucceeded) ||
		footprint.TurnActive || footprint.Settlements != 1 {
		t.Fatalf("delivery after lease-expired exhaustion footprint = %+v, want the result consumed once", footprint)
	}
	if escalations := countDeliveryEscalations(t, pool, ctx, published.ResultJobID); escalations != 1 {
		t.Fatalf("lease-expired delivery exhaustion surfaced %d legacy escalations, want 1", escalations)
	}
}

// TestRepeatedClosureStopExhaustionAcrossRevisionChangeIsIdempotent exhausts
// a closure stop Job, records a closure cancellation (Issue reopened while
// CLOSING, which changes the Workflow revision), and exhausts the same Job
// again through the real closure stop worker or through lease expiry.
func TestRepeatedClosureStopExhaustionAcrossRevisionChangeIsIdempotent(t *testing.T) {
	for index, test := range []struct {
		name         string
		leaseExpires bool
	}{
		{name: "acknowledged failure"},
		{name: "lease expired on the final attempt", leaseExpires: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			number := 1961 + index
			fixture := seedClosingWorkflowWithTurn(t, database, pool, ctx, number)
			failure := errors.New("Docker temporarily unavailable")
			cleaner := &closureLivenessCleaner{results: []error{failure, failure, failure, failure}}
			worker, err := workflowaction.NewClosureStopWorker(database, cleaner, closureLivenessConfig("exhausting-stopper"))
			if err != nil {
				t.Fatal(err)
			}
			for attempt := 1; attempt <= 3; attempt++ {
				if processed, err := worker.ProcessNext(ctx); !processed || !errors.Is(err, failure) {
					t.Fatalf("stop attempt %d = (%t, %v)", attempt, processed, err)
				}
				time.Sleep(2 * time.Millisecond)
			}
			stopJobID := closureJobID(t, pool, ctx, fixture.workflowID, store.StopAgentTurnJobKind)
			requireClosureSafetyHandoffs(t, pool, ctx, fixture.workflowID, 1)
			revision := workflowRevision(t, pool, ctx, fixture.workflowID)
			if application, err := applyReopenApplication(database, ctx, number, fmt.Sprintf("95700000-0000-4000-8000-%012d", number)); err != nil ||
				application.State != workflow.StateClosing || application.Revision <= uint64(revision) {
				t.Fatalf("reopen while CLOSING = (%#v, %v), want an applied closure cancellation that changes revision %d", application, err, revision)
			}

			if test.leaseExpires {
				final, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.StopAgentTurnJobKind, "dying-stopper", time.Minute)
				if err != nil || final == nil {
					t.Fatalf("claim final closure stop attempt = (%#v, %v)", final, err)
				}
				expirePhaseNineJob(t, pool, ctx, *final)
				if _, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.StopAgentTurnJobKind, "reclaiming-stopper", time.Minute); err != nil {
					t.Fatalf("claim after the final closure stop lease expired across a revision change error = %v, want no idempotency conflict", err)
				}
			} else {
				_, err := worker.ProcessNext(ctx)
				if !errors.Is(err, failure) || errors.Is(err, store.ErrJobIdempotencyConflict) {
					t.Fatalf("stop attempt after the revision change error = %v, want only the stop failure", err)
				}
			}
			var status string
			if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, stopJobID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != string(store.JobAvailable) {
				t.Fatalf("closure stop Job after repeated exhaustion = %s, want AVAILABLE for its next safe retry", status)
			}
			requireClosureSafetyHandoffs(t, pool, ctx, fixture.workflowID, 1)

			makeLiveResultDeliveryDue(t, pool, ctx, stopJobID)
			cleaner.mutex.Lock()
			cleaner.results = nil
			cleaner.mutex.Unlock()
			if processed, err := worker.ProcessNext(ctx); err != nil || !processed {
				t.Fatalf("recovering stop attempt = (%t, %v)", processed, err)
			}
			if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, stopJobID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != string(store.JobSucceeded) {
				t.Fatalf("closure stop Job after recovery = %s, want SUCCEEDED", status)
			}
		})
	}
}

// TestRepeatedRecoveredResultDeliveryExhaustionAcrossRevisionChangeIsIdempotent
// exhausts delivery of a recovered result, applies a definition-incompatible
// Human Handoff (which changes the Workflow revision while the recovered
// result stays pending), and exhausts the same delivery again. Neither the
// consumer's failure acknowledgment nor lease reclamation may fail with an
// idempotency conflict, and another Workflow's result stays deliverable.
func TestRepeatedRecoveredResultDeliveryExhaustionAcrossRevisionChangeIsIdempotent(t *testing.T) {
	for index, test := range []struct {
		name         string
		leaseExpires bool
	}{
		{name: "acknowledged failure"},
		{name: "lease expired on the final attempt", leaseExpires: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			number := 1971 + 2*index
			fixture, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, number, false, false)
			before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
			stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "repeated-exhaustion-stop")
			if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
				t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
			}
			published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
			failing := &failingRecoveredConsumptionStore{Store: database, err: errors.New("recovered consumption temporarily unavailable")}
			consumer := newLiveResultConsumer(t, failing, &liveResultReconciler{}, "failing-recovered-consumer")
			exhaustResultDelivery(t, pool, ctx, published.ResultJobID, func() { _, _ = consumer.ProcessNext(ctx) })
			escalations := countDeliveryEscalations(t, pool, ctx, published.ResultJobID)
			if escalations != 1 {
				t.Fatalf("first recovered delivery exhaustion surfaced %d legacy escalations, want 1", escalations)
			}

			revision := workflowRevision(t, pool, ctx, fixture.workflowID)
			if application := applyIncompatibleDefinitionEdit(t, database, pool, ctx, fixture, number); application.State != workflow.StateNeedsHuman ||
				application.Revision <= uint64(revision) {
				t.Fatalf("incompatible definition edit with a pending recovered result = %#v, want NEEDS_HUMAN at a new revision", application)
			}

			_, otherLease := prepareLiveResultTurn(t, database, pool, ctx, number+1)
			other := publishLiveResult(t, database, ctx, otherLease, failedLiveTechnicalResult("runtime transport failed"))
			makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
			if test.leaseExpires {
				final, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "dying-recovered-consumer", time.Minute)
				if err != nil || final == nil {
					t.Fatalf("claim a result delivery = (%#v, %v)", final, err)
				}
				if final.ID != published.ResultJobID {
					// The other result was claimed first; release it unchanged.
					expirePhaseNineJob(t, pool, ctx, *final)
					if final, err = database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "dying-recovered-consumer", time.Minute); err != nil || final == nil || final.ID != published.ResultJobID {
						t.Fatalf("claim the final recovered delivery attempt = (%#v, %v)", final, err)
					}
				}
				expirePhaseNineJob(t, pool, ctx, *final)
			} else {
				for attempt := 1; attempt <= 3; attempt++ {
					_, err := consumer.ProcessNext(ctx)
					if errors.Is(err, store.ErrJobIdempotencyConflict) {
						t.Fatalf("recovered delivery attempt after the revision change error = %v, want no idempotency conflict", err)
					}
					makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
				}
			}

			healthy := newLiveResultConsumer(t, database, &liveResultReconciler{}, "healthy-other-consumer")
			for attempt := 1; attempt <= 10; attempt++ {
				if _, err := healthy.ProcessNext(ctx); err != nil && errors.Is(err, store.ErrJobIdempotencyConflict) {
					t.Fatalf("result delivery claim after repeated exhaustion error = %v, want no idempotency conflict", err)
				}
				makeLiveResultDeliveryDue(t, pool, ctx, other.ResultJobID)
			}
			var otherStatus, status string
			if err := pool.QueryRow(ctx, `SELECT (SELECT status FROM jobs WHERE id = $1), (SELECT status FROM jobs WHERE id = $2)`,
				other.ResultJobID, published.ResultJobID).Scan(&otherStatus, &status); err != nil {
				t.Fatal(err)
			}
			if otherStatus != string(store.JobSucceeded) {
				t.Fatalf("another Workflow's result delivery after repeated exhaustion = %s, want SUCCEEDED", otherStatus)
			}
			if status == string(store.JobFailed) || status == string(store.JobCancelled) {
				t.Fatalf("recovered delivery after repeated exhaustion = %s, want it pending or consumed, never failed", status)
			}
			if escalations := countDeliveryEscalations(t, pool, ctx, published.ResultJobID); escalations != 1 {
				t.Fatalf("repeated recovered delivery exhaustion surfaced %d legacy escalations, want 1", escalations)
			}
		})
	}
}

// exhaustResultDelivery runs failing delivery attempts until the result-ready
// Job has surfaced a legacy escalation, failing the test if it never does.
func exhaustResultDelivery(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string, attempt func()) {
	t.Helper()
	for round := 1; round <= 50; round++ {
		attempt()
		makeLiveResultDeliveryDue(t, pool, ctx, resultJobID)
		if countDeliveryEscalations(t, pool, ctx, resultJobID) != 0 || deliveryFailureRecords(t, pool, ctx, resultJobID) != 0 {
			return
		}
	}
	t.Fatal("exhausted result delivery surfaced no legacy escalation")
}

// deliverUntilConsumed runs the consumer, making retries due at once, until
// the result-ready Job has succeeded.
func deliverUntilConsumed(t *testing.T, consumer *agentturn.ResultConsumer, pool *pgxpool.Pool, ctx context.Context, resultJobID string) {
	t.Helper()
	for attempt := 1; attempt <= 20; attempt++ {
		_, _ = consumer.ProcessNext(ctx)
		makeLiveResultDeliveryDue(t, pool, ctx, resultJobID)
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, resultJobID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == string(store.JobSucceeded) {
			return
		}
	}
	t.Fatal("result delivery was not consumed")
}

// countDeliveryEscalations counts the legacy escalations of one result-ready
// Job: its safety Human Handoff and its Workflow action failure escalation.
func countDeliveryEscalations(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FROM jobs AS escalation
JOIN jobs AS delivery ON delivery.id = $1 AND delivery.workflow_id = escalation.workflow_id
WHERE (escalation.kind = 'PUBLISH_HUMAN_HANDOFF' AND escalation.payload->>'reason' = 'agent_turn_result_delivery_exhausted')
   OR (escalation.kind = 'ESCALATE_WORKFLOW_ACTION_FAILURE' AND escalation.payload->>'source_job_id' = $1::text)`,
		resultJobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func deliveryFailureRecords(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workflow_action_failures WHERE source_job_id = $1`, resultJobID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// assertDeliveryFailureRecorded requires exactly one Workflow action failure
// for the exhausted result-ready Job and exactly one legacy escalation.
func assertDeliveryFailureRecorded(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string) {
	t.Helper()
	var records int
	var sourceKind, status, diagnostic string
	if err := pool.QueryRow(ctx, `
SELECT count(*) OVER (), source_kind, status, diagnostic
FROM workflow_action_failures WHERE source_job_id = $1`, resultJobID).Scan(&records, &sourceKind, &status, &diagnostic); err != nil {
		t.Fatalf("exhausted result delivery recorded no Workflow action failure for result-ready Job %s: %v", resultJobID, err)
	}
	if records != 1 || sourceKind != store.ConsumeAgentTurnResultJobKind || status == "APPLIED" || diagnostic == "" {
		t.Fatalf("Workflow action failure for exhausted delivery = %d records, kind %s, status %s, diagnostic %q; want one unapplied CONSUME_AGENT_TURN_RESULT failure",
			records, sourceKind, status, diagnostic)
	}
	if escalations := countDeliveryEscalations(t, pool, ctx, resultJobID); escalations != 1 {
		t.Fatalf("exhausted result delivery surfaced %d legacy escalations, want exactly 1", escalations)
	}
}

func assertDeliveryFailureStatus(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID, want string) {
	t.Helper()
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM workflow_action_failures WHERE source_job_id = $1`, resultJobID).Scan(&status); err != nil {
		t.Fatalf("read Workflow action failure for result-ready Job %s: %v", resultJobID, err)
	}
	if status != want {
		t.Fatalf("Workflow action failure for the consumed result = %s, want %s", status, want)
	}
}

func assertDeliveryFailureStatusNot(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID, unwanted string) {
	t.Helper()
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM workflow_action_failures WHERE source_job_id = $1`, resultJobID).Scan(&status); err != nil {
		t.Fatalf("read Workflow action failure for result-ready Job %s: %v", resultJobID, err)
	}
	if status == unwanted {
		t.Fatalf("Workflow action failure for the pending result = %s while the result is pending", status)
	}
}

// assertExhaustedLiveResultStillPending requires delivery to keep retrying
// with the checkpoint and pending Turn barrier preserved and no reduction.
func assertExhaustedLiveResultStillPending(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if footprint.ResultJobStatus != string(store.JobAvailable) || footprint.TurnStatus != string(store.AgentTurnSettling) ||
		!footprint.TurnActive || footprint.TurnCompleted || footprint.Settlements != 0 || footprint.Successors != 0 ||
		footprint.InfrastructureFailures != 0 || footprint.RecoveryJobs != 0 || footprint.WorkflowHandoff {
		t.Fatalf("exhausted delivery footprint = %+v, want the result pending and retrying without reduction", footprint)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after delivery exhaustion = (%#v, %v)", stored, err)
	}
}

func newDeliveryFailureWorker(t *testing.T, database *store.Store) *workflowaction.FailureWorker {
	t.Helper()
	worker, err := workflowaction.NewFailureWorker(database, workflowaction.FailureWorkerConfig{
		ClaimOwner: "delivery-failure-worker", LeaseDuration: time.Minute, IdlePollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

func closureJobID(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID, kind string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM jobs WHERE workflow_id = $1 AND kind = $2`, workflowID, kind).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func requireClosureSafetyHandoffs(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string, want int) {
	t.Helper()
	var handoffs int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FROM jobs
WHERE workflow_id = $1 AND kind = 'PUBLISH_HUMAN_HANDOFF' AND payload->>'reason' = 'closure_cleanup_exhausted'`,
		workflowID).Scan(&handoffs); err != nil {
		t.Fatal(err)
	}
	if handoffs != want {
		t.Fatalf("closure safety Human Handoffs = %d, want %d", handoffs, want)
	}
}

func workflowRevision(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string) int64 {
	t.Helper()
	var revision int64
	if err := pool.QueryRow(ctx, `SELECT state_revision FROM workflows WHERE id = $1`, workflowID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	return revision
}

// failingRecoveredConsumptionStore fails every recovered-result consumption
// transaction before it starts, as a transient database failure would.
type failingRecoveredConsumptionStore struct {
	*store.Store
	mutex sync.Mutex
	err   error
}

func (database *failingRecoveredConsumptionStore) ConsumeRecoveredAgentTurnResult(context.Context, store.JobLease) (store.AgentTurnRecovery, error) {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return store.AgentTurnRecovery{}, database.err
}
