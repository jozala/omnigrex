package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// runConsumedDeliveryFencingConformance requires that a delivery attempt
// whose lease expired cannot acknowledge a result that a later attempt
// already consumed, not even with the consumer's own receipt identity, and
// that the consuming attempt keeps replaying its receipt.
func runConsumedDeliveryFencingConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	harness := newHarness(t)
	session := harness.NewSession(t)
	request := platformRequest(session, "request-"+uuid.NewString(), "count")
	submitPlatform(t, session, request)
	publishPlatform(t, claimPlatform(t, harness, "worker-1", 8))

	const lease = 500 * time.Millisecond
	stale := requireDelivery(t, harness, conformanceRoute, "consumer-1", lease)
	time.Sleep(3 * lease)
	current := awaitDelivery(t, harness, conformanceRoute, "consumer-2")
	receipt := turnexecution.ConsumptionReceipt{ID: "receipt-" + request.ID}
	if err := current.Acknowledge(ctx, receipt); err != nil {
		t.Fatalf("current Acknowledge() error = %v", err)
	}

	requireAuthorityLostError(t, "stale Acknowledge() after consumption", stale.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "stale"}))
	requireAuthorityLostError(t, "stale Acknowledge() with the consumed receipt", stale.Acknowledge(ctx, receipt))
	requireAuthorityLostError(t, "stale Heartbeat() after consumption", stale.Heartbeat(ctx, lease))
	if err := current.Acknowledge(ctx, receipt); err != nil {
		t.Fatalf("replayed current Acknowledge() error = %v, want the recorded receipt", err)
	}
	requireNoDelivery(t, harness, conformanceRoute, "a consumed result is never delivered again")
}

func TestMemoryConsumedDeliveryFencingConformance(t *testing.T) {
	t.Parallel()
	runConsumedDeliveryFencingConformance(t, newMemoryPlatformHarness)
}
