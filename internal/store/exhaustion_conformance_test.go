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
	if exhausted, found, err := exhaustions.NextExhaustion(context.Background(), route, time.Now()); err != nil || found {
		t.Fatalf("NextExhaustion(%s) = (%#v, %t, %v), want none: %s", route, exhausted, found, err, reason)
	}
}

func runExhaustionConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	const cause = "the consumer's database is unavailable"

	t.Run("routes", func(t *testing.T) {
		exhaustions := exhaustionsOf(t, newHarness(t))
		requireNoExhaustion(t, exhaustions, conformanceRoute, "no Job exhausted")
		if _, _, err := exhaustions.NextExhaustion(ctx, conformanceUnknown, time.Now()); !errors.Is(err, turnexecution.ErrResultRouteUnregistered) {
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
			if exhausted, found, err = exhaustions.NextExhaustion(ctx, conformanceRoute, time.Now()); err != nil {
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
		if again, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute, time.Now()); err != nil || !found || again.ID != exhausted.ID {
			t.Fatalf("NextExhaustion() before the acknowledgment = (%#v, %t, %v), want the notice again", again, found, err)
		}

		if err := exhaustions.AcknowledgeExhaustion(ctx, conformanceOtherRoute, exhausted.ID); err != nil {
			t.Fatalf("AcknowledgeExhaustion() of another route error = %v", err)
		}
		if again, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute, time.Now()); err != nil || !found || again.ID != exhausted.ID {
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
			if exhausted, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute, time.Now()); err != nil {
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

// retryingExhaustions are exhaustion notices with a publication retry
// budget (fix round 1, correctness finding 1): NextExhaustion returns the
// oldest notice that is neither acknowledged nor waiting for its retry
// after now, so a notice waiting for its retry never holds up a later one;
// RetryExhaustion records the consumer's tries-th failed try to report a
// notice and returns it again from notBefore on, and a stale retry, of a
// notice whose tries changed meanwhile, changes nothing.
type retryingExhaustions interface {
	NextExhaustion(ctx context.Context, route turnexecution.ResultRoute, now time.Time) (turnexecution.ExhaustedJob, bool, error)
	RetryExhaustion(ctx context.Context, route turnexecution.ResultRoute, jobID string, tries int, notBefore time.Time) error
	AcknowledgeExhaustion(ctx context.Context, route turnexecution.ResultRoute, jobID string) error
}

// runExhaustionRetryConformance exhausts the result deliveries of two Turn
// requests of the route and walks their notices through publication
// retries: the notice waiting for its retry holds up neither the other nor
// its own return once due.
func runExhaustionRetryConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	harness := newHarness(t)
	exhaustions, ok := harness.Deliveries().(retryingExhaustions)
	if !ok {
		t.Fatalf("result delivery %T records no exhaustion notices with publication retries", harness.Deliveries())
	}
	// Each request's delivery fails ten times, past its exhaustion, while
	// it is the only one; the first is then consumed, which leaves its
	// notice unacknowledged.
	requests := map[string]bool{}
	for index, name := range []string{"first", "second"} {
		session := harness.NewSession(t)
		request := platformRequest(session, "request-"+uuid.NewString(), name)
		submitPlatform(t, session, request)
		publishPlatform(t, claimPlatform(t, harness, "worker-"+uuid.NewString()[:8], 8))
		requests[request.ID] = true
		for range 10 {
			if err := awaitDelivery(t, harness, conformanceRoute, "failing-consumer").Release(ctx, errors.New("the consumer's database is unavailable"), 0); err != nil {
				t.Fatalf("Release() error = %v", err)
			}
		}
		if index == 0 {
			consumeDelivery(t, awaitDelivery(t, harness, conformanceRoute, "healed-consumer"))
		}
	}
	now := time.Now()
	next := func(at time.Time, why string) turnexecution.ExhaustedJob {
		t.Helper()
		exhausted, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute, at)
		if err != nil || !found {
			t.Fatalf("NextExhaustion() %s = (%#v, %t, %v), want a notice", why, exhausted, found, err)
		}
		return exhausted
	}

	oldest := next(now, "after both deliveries exhausted")
	if !requests[oldest.RequestID] {
		t.Fatalf("oldest notice = %#v, want one of the exhausted requests", oldest)
	}
	if err := exhaustions.RetryExhaustion(ctx, conformanceRoute, oldest.ID, 1, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("RetryExhaustion() error = %v", err)
	}
	other := next(now, "while the oldest waits for its retry")
	if other.ID == oldest.ID || !requests[other.RequestID] || other.RequestID == oldest.RequestID {
		t.Fatalf("notice while the oldest waits = %#v, want the other request's, not %#v", other, oldest)
	}
	if again := next(now.Add(5*time.Minute), "before the oldest's retry"); again.ID != other.ID {
		t.Fatalf("NextExhaustion() before the oldest's retry = %#v, want the other notice", again)
	}
	if err := exhaustions.RetryExhaustion(ctx, conformanceRoute, oldest.ID, 1, now.Add(time.Hour)); err != nil {
		t.Fatalf("RetryExhaustion() of a stale try error = %v", err)
	}
	retried := next(now.Add(10*time.Minute), "once the oldest's retry is due")
	if retried.ID != oldest.ID {
		t.Fatalf("NextExhaustion() once the retry is due = %#v, want the oldest notice, its retry unchanged by the stale one", retried)
	}

	if err := exhaustions.AcknowledgeExhaustion(ctx, conformanceRoute, oldest.ID); err != nil {
		t.Fatalf("AcknowledgeExhaustion() error = %v", err)
	}
	if last := next(now.Add(2*time.Hour), "after the oldest's acknowledgment"); last.ID != other.ID {
		t.Fatalf("NextExhaustion() after the acknowledgment = %#v, want the other notice", last)
	}
	if err := exhaustions.AcknowledgeExhaustion(ctx, conformanceRoute, other.ID); err != nil {
		t.Fatalf("AcknowledgeExhaustion() error = %v", err)
	}
	if exhausted, found, err := exhaustions.NextExhaustion(ctx, conformanceRoute, now.Add(3*time.Hour)); err != nil || found {
		t.Fatalf("NextExhaustion() after both acknowledgments = (%#v, %t, %v), want none", exhausted, found, err)
	}
}

func TestMemoryExhaustionConformance(t *testing.T) {
	t.Parallel()
	runExhaustionConformance(t, newMemoryPlatformHarness)
	t.Run("publication retries", func(t *testing.T) { runExhaustionRetryConformance(t, newMemoryPlatformHarness) })
}
