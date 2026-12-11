package memory

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

var _ turnexecution.Exhaustions = (*Platform)(nil)

// jobAttempts is the attempt budget of the platform's irreversible Jobs, as
// the PostgreSQL binding's: past it, a Job is exhausted and keeps retrying
// with backoff (turnexecution.ExhaustedRetryDelay).
const jobAttempts = 3

// expiredLeaseRetryDelay is the requested delay of the retry after an
// exhausted Job's lease expired, as the PostgreSQL binding's.
const expiredLeaseRetryDelay = time.Second

// jobState is the identity and attempt count of one irreversible Job.
type jobState struct {
	id       string
	attempts int
}

// exhaustionState is one exhaustion notice, the time before which it waits
// for its consumer's retry, and its acknowledgment.
type exhaustionState struct {
	job          turnexecution.ExhaustedJob
	route        turnexecution.ResultRoute
	notBefore    time.Time
	acknowledged bool
}

// newJob returns the identity of a new Job. Callers hold the mutex.
func (platform *Platform) newJob() jobState {
	return jobState{id: fmt.Sprintf("memory-job-%d", platform.next())}
}

// failedLocked records the failure of the latest attempt of job, of kind,
// for turn's request, and returns the delay before its next attempt:
// retryDelay, or once the job exhausted its attempts the backoff, with its
// exhaustion notice recorded on its first exhaustion. Callers hold the
// mutex.
func (platform *Platform) failedLocked(job *jobState, kind turnexecution.ExhaustedJobKind, turn *turnState, diagnostic string, retryDelay time.Duration) time.Duration {
	if job.attempts < jobAttempts {
		return retryDelay
	}
	index := slices.IndexFunc(platform.exhaustions, func(exhaustion *exhaustionState) bool { return exhaustion.job.ID == job.id })
	if index < 0 {
		request := turn.request.request
		platform.exhaustions = append(platform.exhaustions, &exhaustionState{
			job:   turnexecution.ExhaustedJob{ID: job.id, Kind: kind, RequestID: request.ID},
			route: request.Route,
		})
		index = len(platform.exhaustions) - 1
	}
	platform.exhaustions[index].job.Diagnostic = diagnostic
	return turnexecution.ExhaustedRetryDelay(job.attempts, retryDelay)
}

// expiredLocked records that the lease of job's latest attempt expired and
// returns the delay before its next attempt: none before the job exhausted
// its attempts, as for any failure. Callers hold the mutex.
func (platform *Platform) expiredLocked(job *jobState, kind turnexecution.ExhaustedJobKind, turn *turnState) time.Duration {
	if job.attempts < jobAttempts {
		return 0
	}
	return platform.failedLocked(job, kind, turn, "lease expired", expiredLeaseRetryDelay)
}

// NextExhaustion implements turnexecution.Exhaustions: the oldest notice
// that waits for no retry after now.
func (platform *Platform) NextExhaustion(_ context.Context, route turnexecution.ResultRoute, now time.Time) (turnexecution.ExhaustedJob, bool, error) {
	if !platform.routes[route] {
		return turnexecution.ExhaustedJob{}, false, fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	for _, exhaustion := range platform.exhaustions {
		if !exhaustion.acknowledged && exhaustion.route == route && !exhaustion.notBefore.After(now) {
			return exhaustion.job, true, nil
		}
	}
	return turnexecution.ExhaustedJob{}, false, nil
}

// RetryExhaustion implements turnexecution.Exhaustions.
func (platform *Platform) RetryExhaustion(_ context.Context, route turnexecution.ResultRoute, jobID string, tries int, notBefore time.Time) error {
	if !platform.routes[route] {
		return fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	if tries < 1 {
		return fmt.Errorf("retry the exhaustion of job %s: tries must be positive", jobID)
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	for _, exhaustion := range platform.exhaustions {
		if exhaustion.job.ID == jobID && exhaustion.route == route && !exhaustion.acknowledged && exhaustion.job.Tries == tries-1 {
			exhaustion.job.Tries, exhaustion.notBefore = tries, notBefore
		}
	}
	return nil
}

// AcknowledgeExhaustion implements turnexecution.Exhaustions.
func (platform *Platform) AcknowledgeExhaustion(_ context.Context, route turnexecution.ResultRoute, jobID string) error {
	if !platform.routes[route] {
		return fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	platform.mutex.Lock()
	defer platform.mutex.Unlock()
	for _, exhaustion := range platform.exhaustions {
		if exhaustion.job.ID == jobID && exhaustion.route == route {
			exhaustion.acknowledged = true
		}
	}
	return nil
}
