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
// failure.
type ExhaustedJob struct {
	ID         string
	Kind       ExhaustedJobKind
	RequestID  string
	Diagnostic string
}

// Exhaustions are the exhaustion notices of the Turn requests of a result
// route, which the platform records durably when a Job first exhausts its
// attempts. NextExhaustion returns the oldest notice of route that is not
// acknowledged, false when there is none; AcknowledgeExhaustion
// acknowledges one, idempotently. A notice that is never acknowledged is
// returned again.
type Exhaustions interface {
	NextExhaustion(ctx context.Context, route ResultRoute) (ExhaustedJob, bool, error)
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
