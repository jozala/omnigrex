//go:build integration

package store_test

// Result delivery past its attempt budget. Delivering a published result is
// an irreversible barrier: whether the consumer releases its final attempt
// or loses its lease on it, the result stays pending with its checkpoint and
// its Turn barrier, delivery keeps retrying, it is never marked consumed,
// failed, or cancelled by exhaustion, and a later delivery consumes it once.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// TestResultDeliveryExhaustionKeepsTheResultPending keeps the consumer's
// evidence unavailable until delivery attempts are exhausted, keeps failing
// past the budget, and then lets the same delivery consume the result.
func TestResultDeliveryExhaustionKeepsTheResultPending(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1701)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	budget := readStoredJob(t, pool, ctx, published.ResultJobID).MaxAttempts
	release := func() {
		t.Helper()
		delivery, claimed, err := database.ResultDeliveries().ClaimResult(ctx, conformanceRoute, "exhausting-consumer", 5*time.Second)
		if err != nil || !claimed || delivery.Result().AgentTurnID != lease.ID {
			t.Fatalf("claim result delivery = (%v, %t, %v)", delivery, claimed, err)
		}
		if err := delivery.Release(ctx, errors.New("business evidence unavailable"), time.Millisecond); err != nil {
			t.Fatalf("release failed result delivery: %v", err)
		}
		makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
	}

	exhaustResultDelivery(t, pool, ctx, published.ResultJobID, budget, release)
	for extra := 0; extra < 3; extra++ {
		release()
	}
	exhausted := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if exhausted.ResultJobStatus == string(store.JobSucceeded) || exhausted.ResultJobStatus == string(store.JobCancelled) ||
		exhausted.ResultJobStatus == string(store.JobFailed) || exhausted.TurnStatus != string(store.AgentTurnSettling) ||
		!exhausted.TurnActive || exhausted.TurnCompleted || exhausted.RecoveryJobs != 0 ||
		resultReceipts(t, pool, ctx, published.ResultJobID) != 0 {
		t.Fatalf("exhausted delivery footprint = %+v", exhausted)
	}
	assertExhaustedLiveResultStillPending(t, database, pool, ctx, lease, published)
	if job := readStoredJob(t, pool, ctx, published.ResultJobID); job.AttemptCount <= budget {
		t.Fatalf("result delivery attempts = %d, want more than the budget of %d", job.AttemptCount, budget)
	}

	deliverUntilConsumed(t, database, pool, ctx, published.ResultJobID, "healed-consumer")
	healed := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if healed.ResultJobStatus != string(store.JobSucceeded) || healed.TurnActive ||
		resultReceipts(t, pool, ctx, published.ResultJobID) != 1 {
		t.Fatalf("delivery after exhaustion footprint = %+v, want the result consumed once", healed)
	}
}

// TestResultDeliveryLeaseExpiryOnFinalAttemptKeepsTheResultPending loses
// every delivery attempt to lease expiry, as when the consumer process dies
// while reading evidence. Lease reclamation of the final attempt keeps the
// result pending; claiming never fails, and a later consumer consumes the
// result once.
func TestResultDeliveryLeaseExpiryOnFinalAttemptKeepsTheResultPending(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1952)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	budget := readStoredJob(t, pool, ctx, published.ResultJobID).MaxAttempts

	exhaustResultDelivery(t, pool, ctx, published.ResultJobID, budget, func() {
		delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "dying-consumer", time.Minute)
		if err != nil {
			t.Fatalf("claim result delivery after lease expiry error = %v", err)
		}
		if delivery != nil {
			expireJobLease(t, pool, ctx, *delivery)
		}
		makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
	})
	// A further claim reclaims any attempt still expired and finds the
	// delivery waiting for its next retry.
	if delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "reclaiming-consumer", time.Minute); err != nil {
		t.Fatalf("claim after the final delivery lease expired error = %v", err)
	} else if delivery != nil {
		expireJobLease(t, pool, ctx, *delivery)
	}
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
		resultReceipts(t, pool, ctx, published.ResultJobID) != 0 {
		t.Fatalf("lease-expired delivery exhaustion footprint = %+v, want the result pending and unconsumed", footprint)
	}

	deliverUntilConsumed(t, database, pool, ctx, published.ResultJobID, "healthy-consumer")
	if footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID); footprint.ResultJobStatus != string(store.JobSucceeded) ||
		footprint.TurnActive || resultReceipts(t, pool, ctx, published.ResultJobID) != 1 {
		t.Fatalf("delivery after lease-expired exhaustion footprint = %+v, want the result consumed once", footprint)
	}
}

// exhaustResultDelivery runs failing delivery attempts until the
// result-ready job has used its whole attempt budget and continued past it,
// failing the test if it never does.
func exhaustResultDelivery(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string, budget int, attempt func()) {
	t.Helper()
	for round := 1; round <= 50; round++ {
		attempt()
		if job := readStoredJob(t, pool, ctx, resultJobID); job.AttemptCount >= budget && job.MaxAttempts > budget {
			return
		}
	}
	t.Fatal("result delivery did not exhaust its attempt budget")
}

// deliverUntilConsumed claims and acknowledges the result through the
// production result delivery, making retries due at once, until the
// result-ready job has succeeded.
func deliverUntilConsumed(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, resultJobID, owner string) {
	t.Helper()
	for attempt := 1; attempt <= 20; attempt++ {
		makeLiveResultDeliveryDue(t, pool, ctx, resultJobID)
		delivery, claimed, err := database.ResultDeliveries().ClaimResult(ctx, conformanceRoute, owner, time.Minute)
		if err != nil {
			t.Fatalf("claim result delivery: %v", err)
		}
		if claimed {
			if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-" + uuid.NewString()}); err != nil {
				t.Fatalf("acknowledge result delivery: %v", err)
			}
		}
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

// assertExhaustedLiveResultStillPending requires delivery to keep retrying
// with the checkpoint and the pending Turn barrier preserved.
func assertExhaustedLiveResultStillPending(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if footprint.ResultJobStatus != string(store.JobAvailable) || footprint.TurnStatus != string(store.AgentTurnSettling) ||
		!footprint.TurnActive || footprint.TurnCompleted || footprint.RecoveryJobs != 0 ||
		resultReceipts(t, pool, ctx, published.ResultJobID) != 0 {
		t.Fatalf("exhausted delivery footprint = %+v, want the result pending and retrying", footprint)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after delivery exhaustion = (%#v, %v)", stored, err)
	}
}

// resultReceipts counts the consumption receipts of one result-ready job.
func resultReceipts(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string) int {
	t.Helper()
	var receipts int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_turn_result_receipts WHERE result_job_id = $1`, resultJobID).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	return receipts
}

// expireJobLease expires the lease of a job's current attempt.
func expireJobLease(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.JobLease) {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE id = $1`, lease.ID); err != nil {
		t.Fatalf("expire Job lease: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE job_id = $1 AND attempt_number = $2`, lease.ID, lease.Attempt); err != nil {
		t.Fatalf("expire Job attempt lease: %v", err)
	}
}

// makeLiveResultDeliveryDue makes a retried result-ready job claimable now,
// so retry delays chosen by the implementation do not slow the test.
func makeLiveResultDeliveryDue(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE jobs SET available_at = clock_timestamp() WHERE id = $1 AND status = 'AVAILABLE'`, resultJobID); err != nil {
		t.Fatal(err)
	}
}
