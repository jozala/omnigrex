package store_test

// Slice V11, decision 0074: the exhaustion notices of a result route
// (turnexecution.Exhaustions) on every binding of the platform ports, the
// memory one here and the PostgreSQL one in
// exhaustion_conformance_integration_test.go. A result delivery whose
// consumption keeps failing exhausts its attempts and keeps retrying; its
// first exhaustion records one notice for its route, which is returned until
// it is acknowledged, and a later exhaustion of the same Job records none.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// exhaustionsOf is the harness's exhaustion notices: every binding's result
// delivery records them.
func exhaustionsOf(t *testing.T, harness platformHarness) turnexecution.Exhaustions {
	t.Helper()
	exhaustions, ok := harness.Deliveries().(turnexecution.Exhaustions)
	if !ok {
		t.Fatalf("result delivery %T records no exhaustion notices", harness.Deliveries())
	}
	return exhaustions
}

func requireNoExhaustion(t *testing.T, exhaustions turnexecution.Exhaustions, route turnexecution.ResultRoute, reason string) {
	t.Helper()
	if exhausted, found, err := exhaustions.NextExhaustion(context.Background(), route); err != nil || found {
		t.Fatalf("NextExhaustion(%s) = (%#v, %t, %v), want none: %s", route, exhausted, found, err, reason)
	}
}

func runExhaustionConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	const cause = "the consumer's database is unavailable"

	t.Run("routes", func(t *testing.T) {
		exhaustions := exhaustionsOf(t, newHarness(t))
		requireNoExhaustion(t, exhaustions, conformanceRoute, "no Job exhausted")
		if _, _, err := exhaustions.NextExhaustion(ctx, conformanceUnknown); !errors.Is(err, turnexecution.ErrResultRouteUnregistered) {
			t.Fatalf("NextExhaustion() of an unregistered route error = %v, want ErrResultRouteUnregistered", err)
		}
		if err := exhaustions.AcknowledgeExhaustion(ctx, conformanceUnknown, uuid.NewString()); !errors.Is(err, turnexecution.ErrResultRouteUnregistered) {
			t.Fatalf("AcknowledgeExhaustion() of an unregistered route error = %v, want ErrResultRouteUnregistered", err)
		}
	})

	t.Run("result delivery", func(t *testing.T) {
		harness := newHarness(t)
		exhaustions := exhaustionsOf(t, harness)
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "exhausting")
		submitPlatform(t, session, request)
		publishPlatform(t, claimPlatform(t, harness, "worker-"+uuid.NewString()[:8], 8))
		fail := func() {
			t.Helper()
			delivery := awaitDelivery(t, harness, conformanceRoute, "failing-consumer")
			if err := delivery.Release(ctx, errors.New(cause), 0); err != nil {
				t.Fatalf("Release() error = %v", err)
			}
		}

		var exhausted turnexecution.ExhaustedJob
		for attempt := 1; ; attempt++ {
			if attempt > 10 {
				t.Fatal("the failing result delivery never exhausted its attempts")
			}
			fail()
			var found bool
			var err error
			if exhausted, found, err = exhaustions.NextExhaustion(ctx, conformanceRoute); err != nil {
				t.Fatalf("NextExhaustion() error = %v", err)
			}
			if found {
				break
			}
		}
		if exhausted.ID == "" || exhausted.Kind != turnexecution.ExhaustedResultDelivery || exhausted.RequestID != request.ID ||
			!strings.Contains(exhausted.Diagnostic, cause) {
			t.Fatalf("exhaustion notice = %#v, want the result delivery of %s with its failure", exhausted, request.ID)
		}
		requireNoExhaustion(t, exhaustions, conformanceOtherRoute, "the exhausted Job is of another route")
		if again, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute); err != nil || !found || again.ID != exhausted.ID {
			t.Fatalf("NextExhaustion() before the acknowledgment = (%#v, %t, %v), want the notice again", again, found, err)
		}

		if err := exhaustions.AcknowledgeExhaustion(ctx, conformanceOtherRoute, exhausted.ID); err != nil {
			t.Fatalf("AcknowledgeExhaustion() of another route error = %v", err)
		}
		if again, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute); err != nil || !found || again.ID != exhausted.ID {
			t.Fatalf("NextExhaustion() after another route's acknowledgment = (%#v, %t, %v), want the notice", again, found, err)
		}
		for range 2 {
			if err := exhaustions.AcknowledgeExhaustion(ctx, conformanceRoute, exhausted.ID); err != nil {
				t.Fatalf("AcknowledgeExhaustion() error = %v", err)
			}
		}
		requireNoExhaustion(t, exhaustions, conformanceRoute, "the notice is acknowledged")

		fail()
		fail()
		requireNoExhaustion(t, exhaustions, conformanceRoute, "the Job's later exhaustions record no further notice")
		consumeDelivery(t, awaitDelivery(t, harness, conformanceRoute, "healed-consumer"))
		requireNoDelivery(t, harness, conformanceRoute, "the exhausted delivery was consumed once")
	})

	t.Run("lease expiry", func(t *testing.T) {
		harness := newHarness(t)
		exhaustions := exhaustionsOf(t, harness)
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), "expiring")
		submitPlatform(t, session, request)
		publishPlatform(t, claimPlatform(t, harness, "worker-"+uuid.NewString()[:8], 8))
		const lease = 200 * time.Millisecond
		deadline := time.Now().Add(30 * time.Second)
		for {
			if time.Now().After(deadline) {
				t.Fatal("the result delivery whose leases expire never exhausted its attempts")
			}
			if exhausted, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute); err != nil {
				t.Fatalf("NextExhaustion() error = %v", err)
			} else if found {
				if exhausted.Kind != turnexecution.ExhaustedResultDelivery || exhausted.RequestID != request.ID {
					t.Fatalf("exhaustion notice = %#v, want the result delivery of %s", exhausted, request.ID)
				}
				break
			}
			// A claim reclaims the expired lease of the attempt before.
			claimDelivery(t, harness, conformanceRoute, "dying-consumer", lease)
			time.Sleep(lease + 50*time.Millisecond)
		}
	})
}

func TestMemoryExhaustionConformance(t *testing.T) {
	runExhaustionConformance(t, newMemoryPlatformHarness)
}
