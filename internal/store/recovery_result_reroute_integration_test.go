//go:build integration

package store_test

// Helpers for scenarios that recover an Agent Turn. Recovery acknowledgments
// no longer reduce business state: the acknowledgment that closes the last
// stop or mutation-reconciliation barrier publishes the recovered technical
// result, and the legacy result consumer applies the recovery policy under
// the result-ready job's own delivery lease. These helpers drive exactly that
// production path after a scenario acknowledged its recovery barriers.

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
)

// consumeRecoveredResult runs the real legacy result consumer until the
// recovered result published for the Turn/epoch is no longer pending, and
// requires that the consumer acknowledged its delivery without asking the
// outcome reconciler for a fresh business reading.
func consumeRecoveredResult(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, turnID string, epoch int64) store.AgentTurnResult {
	t.Helper()
	published, err := database.GetAgentTurnResult(ctx, turnID, epoch)
	if err != nil || published.Technical.Recovery == nil {
		t.Fatalf("recovered result for Turn %s epoch %d = (%#v, %v), want a published recovered result", turnID, epoch, published, err)
	}
	reconciler := &liveResultReconciler{}
	drainLiveResultConsumer(t, newLiveResultConsumer(t, database, reconciler, "recovered-result-consumer"), pool, ctx, published.ResultJobID)
	if calls, _ := reconciler.snapshot(); calls != 0 {
		t.Fatalf("recovered result consumption read fresh business evidence %d times", calls)
	}
	var status, lastError string
	if err := pool.QueryRow(ctx, `SELECT status, COALESCE(last_error, '') FROM jobs WHERE id = $1`, published.ResultJobID).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != string(store.JobSucceeded) {
		t.Fatalf("recovered result-ready Job after consumption = %s (%s), want SUCCEEDED", status, lastError)
	}
	return published
}

// completeConsumedRecovery is the rerouted form of CompleteAgentTurnRecovery
// after the final recovery acknowledgment: it requires that the
// acknowledgment published a recovered result rather than settling, consumes
// that result through the real legacy result consumer, and returns the
// recovery the consumer settled.
func completeConsumedRecovery(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, turnID string, epoch int64) (store.AgentTurnRecovery, error) {
	t.Helper()
	published, err := database.CompleteAgentTurnRecovery(ctx, turnID, epoch)
	if err != nil {
		return published, err
	}
	if published.RecoverySettledAt != nil || published.ResultJobID == "" || published.SettlementID != "" {
		t.Fatalf("recovery after its final acknowledgment = %#v, want a published, unsettled recovered result", published)
	}
	consumeRecoveredResult(t, database, pool, ctx, turnID, epoch)
	return database.CompleteAgentTurnRecovery(ctx, turnID, epoch)
}
