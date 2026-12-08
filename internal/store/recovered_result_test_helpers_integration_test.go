//go:build integration

package store_test

// Helpers for scenarios that recover an Agent Turn. The acknowledgment that
// closes the last stop or mutation-reconciliation barrier publishes the
// recovered technical result; its owner consumes it through the production
// result delivery, which settles the recovery.

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// claimRecoveryJob claims the next recovery job of kind.
func claimRecoveryJob(t *testing.T, database *store.Store, ctx context.Context, kind, owner string) store.JobLease {
	t.Helper()
	lease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, kind, owner, 10*time.Second)
	if err != nil || lease == nil {
		t.Fatalf("ClaimJobKind(%s) = (%#v, %v)", kind, lease, err)
	}
	return *lease
}

// consumeRecoveredResult consumes the recovered result published for the
// Turn/epoch through the production result delivery and requires that its
// result-ready job succeeded.
func consumeRecoveredResult(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, turnID string, epoch int64) store.AgentTurnResult {
	t.Helper()
	published, err := database.GetAgentTurnResult(ctx, turnID, epoch)
	if err != nil || published.Technical.Recovery == nil {
		t.Fatalf("recovered result for Turn %s epoch %d = (%#v, %v), want a published recovered result", turnID, epoch, published, err)
	}
	delivery, claimed, err := database.ResultDeliveries().ClaimResult(ctx, turnexecution.ResultRoute(published.Route), "recovered-result-consumer", time.Minute)
	if err != nil || !claimed || delivery.Result().AgentTurnID != turnID {
		t.Fatalf("claim recovered result of %s = (%v, %t, %v)", turnID, delivery, claimed, err)
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-" + uuid.NewString()}); err != nil {
		t.Fatalf("acknowledge recovered result of %s: %v", turnID, err)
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

// completeConsumedRecovery completes recovery after its final
// acknowledgment: it requires that the acknowledgment published a recovered
// result rather than settling, consumes that result, and returns the settled
// recovery.
func completeConsumedRecovery(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, turnID string, epoch int64) (store.AgentTurnRecovery, error) {
	t.Helper()
	published, err := database.CompleteAgentTurnRecovery(ctx, turnID, epoch)
	if err != nil {
		return published, err
	}
	if published.RecoverySettledAt != nil || published.ResultJobID == "" {
		t.Fatalf("recovery after its final acknowledgment = %#v, want a published, unsettled recovered result", published)
	}
	consumeRecoveredResult(t, database, pool, ctx, turnID, epoch)
	return database.CompleteAgentTurnRecovery(ctx, turnID, epoch)
}
