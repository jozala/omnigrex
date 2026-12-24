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

// startMirroringTx starts the lanes that item, whose entries tx recorded, does
// not have yet, those to its Linked Issue once it is mirrored.
func startMirroringTx(ctx context.Context, tx pgx.Tx, item repository.WorkItem) error {
	if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_mirroring (work_item_id, lane, handled)
SELECT $1, lane, handled
FROM (VALUES ($3, 0), ($4, (SELECT COALESCE(max("position"), 0) FROM work_item_conversation WHERE work_item_id = $1)), ($5, 0)) AS started (lane, handled)
WHERE lane = $3 OR $2
ON CONFLICT (work_item_id, lane) DO NOTHING`,
		item.ID, item.Mirrored(), string(repository.MirrorReviews), string(repository.MirrorConversation), string(repository.MirrorIssue)); err != nil {
		return fmt.Errorf("start the mirroring of Work Item %s: %w", item.ID, err)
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

// Due spells out Entry.ReviewsInOmnigrex as the partial index does that finds
// such entries.
func (mirroring coordinatorMirroring) Due(ctx context.Context, now time.Time, limit int) ([]repository.MirrorJob, error) {
	return mirroring.lanes(ctx, `
JOIN coordinator_work_items AS item ON item.id = lane.work_item_id
WHERE (lane.not_before IS NULL OR lane.not_before <= $1) AND (lane.claimed_until IS NULL OR lane.claimed_until <= $1)
  AND CASE lane.lane
      WHEN $2 THEN EXISTS (SELECT 1 FROM work_item_conversation AS entry WHERE entry.work_item_id = item.id AND entry."position" > lane.handled)
       AND EXISTS (SELECT 1 FROM work_item_linked_issues AS linked WHERE linked.work_item_id = item.id)
      WHEN $3 THEN EXISTS (SELECT 1 FROM work_item_conversation AS entry WHERE entry.work_item_id = item.id AND entry."position" > lane.handled
       AND entry.kind = 'REVIEW' AND entry.author_kind = 'OMNIGREX_USER' AND entry.change_proposal <> 0)
      ELSE item.mirror_changes > lane.handled END
ORDER BY lane.not_before NULLS FIRST, item.number, lane.lane
LIMIT $4`, now, string(repository.MirrorConversation), string(repository.MirrorReviews), limit)
}

func (mirroring coordinatorMirroring) Lanes(ctx context.Context, workItem string) ([]repository.MirrorJob, error) {
	return mirroring.lanes(ctx, `WHERE lane.work_item_id = $1 ORDER BY lane.lane`, workItem)
}

func (mirroring coordinatorMirroring) Retire(ctx context.Context) error {
	if _, err := mirroring.store.pool.Exec(ctx, `
UPDATE coordinator_mirroring AS lane
SET handled = CASE lane.lane WHEN $1 THEN waiting.entries ELSE waiting.changes END, tries = 0, not_before = NULL, claimed_until = NULL
FROM (
    SELECT item.id, item.mirror_changes AS changes,
        (SELECT COALESCE(max("position"), 0) FROM work_item_conversation WHERE work_item_id = item.id) AS entries
    FROM coordinator_work_items AS item
) AS waiting
WHERE lane.work_item_id = waiting.id AND lane.lane IN ($1, $2)
  AND lane.handled < CASE lane.lane WHEN $1 THEN waiting.entries ELSE waiting.changes END`,
		string(repository.MirrorConversation), string(repository.MirrorIssue)); err != nil {
		return fmt.Errorf("retire what waits to be mirrored to the Linked Issues: %w", err)
	}
	if _, err := mirroring.store.pool.Exec(ctx, `
UPDATE coordinator_work_items SET mirror_state_waits = false, mirror_left_apart = true, revision = revision + 1, updated_at = clock_timestamp()
WHERE mirror_state_waits`); err != nil {
		return fmt.Errorf("leave the states that wait to be mirrored to the Linked Issues apart: %w", err)
	}
	return nil
}

func (mirroring coordinatorMirroring) Save(ctx context.Context, stored, next repository.MirrorJob) error {
	saved, err := mirroring.store.pool.Exec(ctx, `
UPDATE coordinator_mirroring SET handled = $6, tries = $7, not_before = $8, claimed_until = $9, failure = $10, failed_at = $11
WHERE work_item_id = $1 AND lane = $2 AND handled = $3 AND tries = $4 AND claimed_until IS NOT DISTINCT FROM $5`,
		stored.WorkItem, string(stored.Lane), stored.Handled, stored.Tries, optionalTime(stored.ClaimedUntil),
		next.Handled, next.Tries, optionalTime(next.NotBefore), optionalTime(next.ClaimedUntil), next.Failure, optionalTime(next.FailedAt))
	if err != nil {
		return fmt.Errorf("store the mirroring lane %s of Work Item %s: %w", stored.Lane, stored.WorkItem, err)
	}
	if saved.RowsAffected() == 0 {
		return fmt.Errorf("the mirroring lane %s of Work Item %s: %w", stored.Lane, stored.WorkItem, repository.ErrStale)
	}
	return nil
}
