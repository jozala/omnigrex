package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// coordinatorMirroring binds the mirroring lanes of the Work Items.
type coordinatorMirroring struct{ store *Store }

var _ repository.Mirroring = coordinatorMirroring{}

// startMirroringTx starts the lanes of the Work Item id, whose entries tx
// recorded, unless it has them.
func startMirroringTx(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_mirroring (work_item_id, lane, handled)
SELECT $1, $2, COALESCE(max("position"), 0) FROM work_item_conversation WHERE work_item_id = $1
UNION ALL SELECT $1, $3, 0
ON CONFLICT (work_item_id, lane) DO NOTHING`, id, string(repository.MirrorConversation), string(repository.MirrorIssue)); err != nil {
		return fmt.Errorf("start the mirroring of Work Item %s: %w", id, err)
	}
	return nil
}

const laneColumns = `lane.work_item_id, lane.lane, lane.handled, lane.tries, lane.not_before, lane.claimed_until, lane.failure, lane.failed_at`

func (mirroring coordinatorMirroring) lanes(ctx context.Context, query string, arguments ...any) ([]repository.MirrorJob, error) {
	rows, err := mirroring.store.pool.Query(ctx, `SELECT `+laneColumns+` FROM coordinator_mirroring AS lane `+query, arguments...)
	if err != nil {
		return nil, fmt.Errorf("read the mirroring of the Work Items: %w", err)
	}
	lanes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.MirrorJob, error) {
		var lane repository.MirrorJob
		var notBefore, claimedUntil, failedAt *time.Time
		err := row.Scan(&lane.WorkItem, &lane.Lane, &lane.Handled, &lane.Tries, &notBefore, &claimedUntil, &lane.Failure, &failedAt)
		lane.NotBefore, lane.ClaimedUntil, lane.FailedAt = timeOrZero(notBefore).UTC(), timeOrZero(claimedUntil).UTC(), timeOrZero(failedAt).UTC()
		return lane, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the mirroring of the Work Items: %w", err)
	}
	return lanes, nil
}

func (mirroring coordinatorMirroring) Due(ctx context.Context, now time.Time, limit int) ([]repository.MirrorJob, error) {
	return mirroring.lanes(ctx, `
JOIN coordinator_work_items AS item ON item.id = lane.work_item_id
WHERE (lane.not_before IS NULL OR lane.not_before <= $1) AND (lane.claimed_until IS NULL OR lane.claimed_until <= $1)
  AND CASE WHEN lane.lane = $2
      THEN EXISTS (SELECT 1 FROM work_item_conversation AS entry WHERE entry.work_item_id = item.id AND entry."position" > lane.handled)
       AND EXISTS (SELECT 1 FROM work_item_linked_issues AS linked WHERE linked.work_item_id = item.id)
      ELSE item.mirror_changes > lane.handled END
ORDER BY lane.not_before NULLS FIRST, lane.work_item_id, lane.lane
LIMIT $3`, now, string(repository.MirrorConversation), limit)
}

func (mirroring coordinatorMirroring) Lanes(ctx context.Context, workItem string) ([]repository.MirrorJob, error) {
	return mirroring.lanes(ctx, `WHERE lane.work_item_id = $1 ORDER BY lane.lane`, workItem)
}

func (mirroring coordinatorMirroring) Save(ctx context.Context, stored, next repository.MirrorJob) error {
	saved, err := mirroring.store.pool.Exec(ctx, `
UPDATE coordinator_mirroring SET handled = $6, tries = $7, not_before = $8, claimed_until = $9, failure = $10, failed_at = $11
WHERE work_item_id = $1 AND lane = $2 AND handled = $3 AND tries = $4 AND claimed_until IS NOT DISTINCT FROM $5`,
		stored.WorkItem, string(stored.Lane), stored.Handled, stored.Tries, optionalTime(stored.ClaimedUntil.Truncate(time.Microsecond)),
		next.Handled, next.Tries, optionalTime(next.NotBefore), optionalTime(next.ClaimedUntil.Truncate(time.Microsecond)), next.Failure, optionalTime(next.FailedAt))
	if err != nil {
		return fmt.Errorf("store the mirroring lane %s of Work Item %s: %w", stored.Lane, stored.WorkItem, err)
	}
	if saved.RowsAffected() == 0 {
		return fmt.Errorf("the mirroring lane %s of Work Item %s: %w", stored.Lane, stored.WorkItem, repository.ErrStale)
	}
	return nil
}
