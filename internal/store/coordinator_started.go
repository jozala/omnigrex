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

const startedColumns = `source_work_item_id, key, workflow, title, content_sha256, reserved_at, work_item_id, subject`

func scanStarted(row pgx.Row) (repository.StartedWorkItem, error) {
	var link repository.StartedWorkItem
	var workItem *string
	var subject []byte
	if err := row.Scan(&link.Source, &link.Key, &link.Workflow, &link.Title, &link.Content, &link.Reserved, &workItem, &subject); err != nil {
		return repository.StartedWorkItem{}, err
	}
	link.Reserved = link.Reserved.UTC()
	if workItem != nil {
		link.WorkItem, link.Subject = *workItem, subject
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
	if link.Started() || limit <= 0 {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a reservation records no Started Work Item and has a positive limit", repository.ErrInvalid)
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
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE coordinator_started_work_items SET work_item_id = $3, subject = $4 WHERE source_work_item_id = $1 AND key = $2`,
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

// sameSubject reports whether two subjects are the same JSON value, since
// PostgreSQL stores a subject as jsonb, which keeps neither member order nor
// spacing.
func sameSubject(stored, subject []byte) bool {
	var left, right any
	return json.Unmarshal(stored, &left) == nil && json.Unmarshal(subject, &right) == nil && reflect.DeepEqual(left, right)
}
