package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// coordinatorStarted binds the links of Started Work Items to their Source
// Work Items (repository.StartedWorkItems, M7-Q22).
type coordinatorStarted struct{ store *Store }

const startedColumns = `source_work_item_id, key, workflow, title, content_sha256, reserved_at, work_item_id, subject, settled, settled_at`

func scanStarted(row pgx.Row) (repository.StartedWorkItem, error) {
	var link repository.StartedWorkItem
	var workItem, settled *string
	var subject []byte
	var settledAt *time.Time
	if err := row.Scan(&link.Source, &link.Key, &link.Workflow, &link.Title, &link.Content, &link.Reserved, &workItem, &subject, &settled, &settledAt); err != nil {
		return repository.StartedWorkItem{}, err
	}
	link.Reserved = link.Reserved.UTC()
	if workItem != nil {
		link.WorkItem, link.Subject = *workItem, subject
	}
	if settled != nil && settledAt != nil {
		link.Settled, link.SettledAt = repository.StartSettlement(*settled), settledAt.UTC()
	}
	return link, nil
}

// Reserve serializes the reservations of one Source Work Item under its
// lock, so max_per_source counts every link that the source's earlier
// reservations committed.
func (links coordinatorStarted) Reserve(ctx context.Context, link repository.StartedWorkItem, limit int) (repository.StartedWorkItem, bool, error) {
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, false, err
	}
	if link.Started() || link.Settled != "" || limit <= 0 {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a reservation records no Started Work Item and no settlement and has a positive limit", repository.ErrInvalid)
	}
	tx, err := links.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return repository.StartedWorkItem{}, false, fmt.Errorf("begin the Started Work Item reservation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('coordinator-started-work-items:' || $1, 0))`, link.Source); err != nil {
		return repository.StartedWorkItem{}, false, fmt.Errorf("lock the Started Work Items of Work Item %s: %w", link.Source, err)
	}
	stored, err := scanStarted(tx.QueryRow(ctx, `SELECT `+startedColumns+` FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = $2`, link.Source, link.Key))
	if err == nil {
		return stored, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return repository.StartedWorkItem{}, false, fmt.Errorf("read the Started Work Item %s of Work Item %s: %w", link.Key, link.Source, err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND workflow = $2`, link.Source, link.Workflow).Scan(&count); err != nil {
		return repository.StartedWorkItem{}, false, fmt.Errorf("count the Started Work Items of Work Item %s: %w", link.Source, err)
	}
	if count >= limit {
		return repository.StartedWorkItem{}, false, fmt.Errorf("Work Item %s into Workflow %s: %w", link.Source, link.Workflow, repository.ErrStartLimit)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, reserved_at)
VALUES ($1, $2, $3, $4, $5, $6)`, link.Source, link.Key, link.Workflow, link.Title, link.Content, link.Reserved); err != nil {
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) && postgresError.Code == "23503" {
			return repository.StartedWorkItem{}, false, fmt.Errorf("Work Item %s: %w", link.Source, repository.ErrNotFound)
		}
		return repository.StartedWorkItem{}, false, fmt.Errorf("reserve the Started Work Item %s of Work Item %s: %w", link.Key, link.Source, err)
	}
	if err := commitCoordinatorTx(ctx, tx, "Started Work Item reservation"); err != nil {
		return repository.StartedWorkItem{}, false, err
	}
	link.Reserved = link.Reserved.UTC().Truncate(time.Microsecond)
	return link, true, nil
}

func (links coordinatorStarted) Start(ctx context.Context, source, key, workItem string, subject json.RawMessage) (repository.StartedWorkItem, error) {
	tx, err := links.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("begin the Started Work Item record: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	link, err := scanStarted(tx.QueryRow(ctx, `SELECT `+startedColumns+` FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = $2 FOR UPDATE`, source, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("read the Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	if link.Started() {
		if link.WorkItem != workItem || !sameSubject(link.Subject, subject) {
			return repository.StartedWorkItem{}, fmt.Errorf("%w: the Started Work Item %s of Work Item %s is recorded and never changes", repository.ErrInvalid, key, source)
		}
		return link, nil
	}
	link.WorkItem, link.Subject = workItem, subject
	link.Settled, link.SettledAt = "", time.Time{}
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE coordinator_started_work_items SET work_item_id = $3, subject = $4, settled = NULL, settled_at = NULL
WHERE source_work_item_id = $1 AND key = $2`,
		source, key, workItem, subject); err != nil {
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) && postgresError.Code == "23505" {
			return repository.StartedWorkItem{}, fmt.Errorf("%w: Work Item %s already has a source", repository.ErrInvalid, workItem)
		}
		return repository.StartedWorkItem{}, fmt.Errorf("record the Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	if err := commitCoordinatorTx(ctx, tx, "Started Work Item record"); err != nil {
		return repository.StartedWorkItem{}, err
	}
	return link, nil
}

func (links coordinatorStarted) Get(ctx context.Context, source, key string) (repository.StartedWorkItem, error) {
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `SELECT `+startedColumns+` FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = $2`, source, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.StartedWorkItem{}, fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("read the Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	return link, nil
}

func (links coordinatorStarted) Source(ctx context.Context, workItem string) (repository.StartedWorkItem, error) {
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `SELECT `+startedColumns+` FROM coordinator_started_work_items WHERE work_item_id = $1`, workItem))
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.StartedWorkItem{}, fmt.Errorf("the source of Work Item %s: %w", workItem, repository.ErrNotFound)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("read the source of Work Item %s: %w", workItem, err)
	}
	return link, nil
}

// Settle writes the settlement only to a link that is not settled and that
// it fits, in one statement, so a concurrent change wins, and otherwise
// returns the stored link.
func (links coordinatorStarted) Settle(ctx context.Context, source, key string, settlement repository.StartSettlement, at time.Time) (repository.StartedWorkItem, error) {
	if settlement != repository.StartBound && settlement != repository.StartClosed && settlement != repository.StartRetired || at.IsZero() {
		return repository.StartedWorkItem{}, fmt.Errorf("%w: a settlement of a Started Work Item is BOUND, CLOSED, or RETIRED at a time", repository.ErrInvalid)
	}
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `
UPDATE coordinator_started_work_items SET settled = $3, settled_at = $4
WHERE source_work_item_id = $1 AND key = $2 AND settled IS NULL AND (work_item_id IS NOT NULL) = ($3 <> 'RETIRED')
RETURNING `+startedColumns, source, key, string(settlement), at))
	if errors.Is(err, pgx.ErrNoRows) {
		return links.Get(ctx, source, key)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("settle the Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	return link, nil
}

// Unbound reads the partial index of the links that are not settled, so
// its cost does not grow with the settled links.
func (links coordinatorStarted) Unbound(ctx context.Context, reservedBefore time.Time, limit int) ([]repository.StartedWorkItem, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: a positive limit of unbound Started Work Items", repository.ErrInvalid)
	}
	rows, err := links.store.pool.Query(ctx, `
SELECT `+startedColumns+`
FROM coordinator_started_work_items
WHERE settled IS NULL AND (work_item_id IS NOT NULL OR reserved_at <= $1)
ORDER BY reserved_at, source_work_item_id, key
LIMIT $2`, reservedBefore, limit)
	if err != nil {
		return nil, fmt.Errorf("read the unbound Started Work Items: %w", err)
	}
	defer rows.Close()
	var unbound []repository.StartedWorkItem
	for rows.Next() {
		link, err := scanStarted(rows)
		if err != nil {
			return nil, fmt.Errorf("read an unbound Started Work Item: %w", err)
		}
		unbound = append(unbound, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the unbound Started Work Items: %w", err)
	}
	return unbound, nil
}

// sameSubject reports whether two subjects are the same JSON value, since
// PostgreSQL stores a subject as jsonb, which keeps neither member order nor
// spacing.
func sameSubject(stored, subject []byte) bool {
	var left, right any
	return json.Unmarshal(stored, &left) == nil && json.Unmarshal(subject, &right) == nil && reflect.DeepEqual(left, right)
}
