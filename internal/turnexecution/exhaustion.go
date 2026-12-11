package turnexecution

import (
	"context"
	"time"
)

// ExhaustedJobKind names the irreversible platform Job of a Turn request
// that exhausted its attempts (decision 0074).
type ExhaustedJobKind string

const (
	// ExhaustedResultDelivery is the result-ready delivery of a published
	// result whose consumption keeps failing.
	ExhaustedResultDelivery ExhaustedJobKind = "result_delivery"
	// ExhaustedRuntimeStop is the stop of a recovered execution's stale
	// Runtime Process.
	ExhaustedRuntimeStop ExhaustedJobKind = "runtime_stop"
	// ExhaustedMutationReconciliation is the reconciliation of a recovered
	// execution's ambiguous mutations.
	ExhaustedMutationReconciliation ExhaustedJobKind = "mutation_reconciliation"
)

// ExhaustedJob is the exhaustion notice of an irreversible platform Job of
// a Turn request: the Job exhausted its attempts, by failures or by the
// expiry of its final attempt's lease, and keeps retrying with backoff
// (ExhaustedRetryDelay), since abandoning it would lose a barrier that only
// it closes. ID identifies the Job, so a consumer reports each exhaustion
// once however often the Job exhausts again. Diagnostic is the Job's latest
// failure. Tries counts the consumer's failed tries to report the notice
// (RetryExhaustion).
type ExhaustedJob struct {
	ID         string
	Kind       ExhaustedJobKind
	RequestID  string
	Diagnostic string
	Tries      int
}

// Exhaustions are the exhaustion notices of the Turn requests of a result
// route, which the platform records durably when a Job first exhausts its
// attempts. NextExhaustion returns the oldest notice of route that is
// neither acknowledged nor waiting for a retry after now, false when there
// is none, so a notice waiting for its retry never holds up a later one.
// RetryExhaustion records the consumer's failed try to report a notice,
// its tries-th, and returns it from NextExhaustion again from notBefore on;
// a notice whose tries changed meanwhile, or that was acknowledged, stays
// as it is. AcknowledgeExhaustion acknowledges a notice, idempotently. A
// notice that is never acknowledged is returned again.
type Exhaustions interface {
	NextExhaustion(ctx context.Context, route ResultRoute, now time.Time) (ExhaustedJob, bool, error)
	RetryExhaustion(ctx context.Context, route ResultRoute, jobID string, tries int, notBefore time.Time) error
	AcknowledgeExhaustion(ctx context.Context, route ResultRoute, jobID string) error
}

// MaximumExhaustedRetryDelay caps the backoff of an exhausted Job's retries
// (plan section 3.10, decision 0074).
const MaximumExhaustedRetryDelay = 15 * time.Minute

// ExhaustedRetryDelay is the delay before the next retry of an irreversible
// Job after its attempt that exhausted it, or a later one, failed: the
// requested delay doubled with every attempt, up to
// MaximumExhaustedRetryDelay. A requested delay of zero stays zero, and one
// beyond the maximum is kept.
func ExhaustedRetryDelay(attempt int, requested time.Duration) time.Duration {
	if requested >= MaximumExhaustedRetryDelay {
		return requested
	}
	delay := requested
	for range max(attempt, 0) {
		if delay >= MaximumExhaustedRetryDelay {
			break
		}
		delay *= 2
	}
	return min(delay, MaximumExhaustedRetryDelay)
}
