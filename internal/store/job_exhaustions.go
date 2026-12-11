package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

var _ turnexecution.Exhaustions = (*Store)(nil)

// Exhaustions returns the Store as the exhaustion notices of every
// registered route.
func (store *Store) Exhaustions() turnexecution.Exhaustions {
	return store
}

// NextExhaustion implements turnexecution.Exhaustions: the oldest
// unacknowledged exhaustion notice of route, which
// continueIrreversibleJobAfterExhaustionTx recorded, with its Job's latest
// failure.
func (store *Store) NextExhaustion(ctx context.Context, route turnexecution.ResultRoute) (turnexecution.ExhaustedJob, bool, error) {
	if !store.resultRoutes[AgentTurnResultRoute(route)] {
		return turnexecution.ExhaustedJob{}, false, fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	var exhausted turnexecution.ExhaustedJob
	var kind string
	err := store.pool.QueryRow(ctx, `
SELECT exhaustion.job_id::text, exhaustion.kind, exhaustion.request_id, COALESCE(job.last_error, '')
FROM agent_turn_job_exhaustions AS exhaustion
JOIN jobs AS job ON job.id = exhaustion.job_id
WHERE exhaustion.route = $1 AND exhaustion.acknowledged_at IS NULL
ORDER BY exhaustion.exhausted_at, exhaustion.job_id
LIMIT 1`, string(route)).Scan(&exhausted.ID, &kind, &exhausted.RequestID, &exhausted.Diagnostic)
	if errors.Is(err, pgx.ErrNoRows) {
		return turnexecution.ExhaustedJob{}, false, nil
	}
	if err != nil {
		return turnexecution.ExhaustedJob{}, false, fmt.Errorf("read the next Job exhaustion of route %s: %w", route, err)
	}
	exhausted.Kind = turnexecution.ExhaustedJobKind(kind)
	return exhausted, true, nil
}

// AcknowledgeExhaustion implements turnexecution.Exhaustions. An
// acknowledged notice, or one of another route, stays as it is.
func (store *Store) AcknowledgeExhaustion(ctx context.Context, route turnexecution.ResultRoute, jobID string) error {
	if !store.resultRoutes[AgentTurnResultRoute(route)] {
		return fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	if !validUUID(jobID) {
		return fmt.Errorf("acknowledge the exhaustion of job %q: the job identity is invalid", jobID)
	}
	if _, err := store.pool.Exec(ctx, `
UPDATE agent_turn_job_exhaustions SET acknowledged_at = clock_timestamp()
WHERE job_id = $1 AND route = $2 AND acknowledged_at IS NULL`, jobID, string(route)); err != nil {
		return fmt.Errorf("acknowledge the exhaustion of job %s: %w", jobID, err)
	}
	return nil
}
