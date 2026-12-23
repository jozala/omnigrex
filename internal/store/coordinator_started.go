package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// coordinatorStarted binds the links of Started Work Items to their Source
// Work Items (repository.StartedWorkItems, M7-Q22).
type coordinatorStarted struct{ store *Store }

// startedColumns are the columns of a link, with the Linked Issue that the
// row of work_item_linked_issues of its Started Work Item records.
const startedColumns = `source_work_item_id, key, workflow, title, content_sha256, depends_on, reserved_at, called_at, work_item_id,
    COALESCE((SELECT issue_id FROM work_item_linked_issues AS issue WHERE issue.work_item_id = coordinator_started_work_items.work_item_id), 0),
    COALESCE((SELECT issue_number FROM work_item_linked_issues AS issue WHERE issue.work_item_id = coordinator_started_work_items.work_item_id), 0),
    settled, settled_at, linked, plan_pins, reported`

// storedPin is the stored form of a Pinned plan in plan_pins.
type storedPin struct {
	WorkItem string `json:"work_item"`
	Revision int    `json:"revision"`
}

// encodePins is the plan_pins of pins, nearest source first.
func encodePins(pins []repository.PlanPin) ([]byte, error) {
	stored := make([]storedPin, 0, len(pins))
	for _, pin := range pins {
		stored = append(stored, storedPin(pin))
	}
	return json.Marshal(stored)
}

// decodePins reads plan_pins, nil for none.
func decodePins(raw []byte) ([]repository.PlanPin, error) {
	var stored []storedPin
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("decode the plan pins: %w", err)
	}
	var pins []repository.PlanPin
	for _, pin := range stored {
		pins = append(pins, repository.PlanPin(pin))
	}
	return pins, nil
}

func scanStarted(row pgx.Row) (repository.StartedWorkItem, error) {
	var link repository.StartedWorkItem
	var workItem, settled, linked *string
	var pins []byte
	var settledAt *time.Time
	if err := row.Scan(&link.Source, &link.Key, &link.Workflow, &link.Title, &link.Content, &link.DependsOn, &link.Reserved, &link.Called,
		&workItem, &link.Issue.ID, &link.Issue.Number, &settled, &settledAt, &linked, &pins, &link.Reported); err != nil {
		return repository.StartedWorkItem{}, err
	}
	if len(link.DependsOn) == 0 {
		link.DependsOn = nil
	}
	decoded, err := decodePins(pins)
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	link.Pins = decoded
	link.Reserved, link.Called = link.Reserved.UTC(), link.Called.UTC()
	if linked != nil {
		link.Linked = repository.StartLink(*linked)
	}
	if workItem != nil {
		link.WorkItem = *workItem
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
	if link.Called.IsZero() {
		link.Called = link.Reserved
	}
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, false, err
	}
	if link.Started() || link.Settled != "" || link.Linked != "" || !link.Called.Equal(link.Reserved) || limit <= 0 {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a reservation records no Started Work Item, settlement, or linking comment, is called when reserved, and has a positive limit", repository.ErrInvalid)
	}
	pins, err := encodePins(link.Pins)
	if err != nil {
		return repository.StartedWorkItem{}, false, err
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
INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, depends_on, reserved_at, called_at, plan_pins)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8)`, link.Source, link.Key, link.Workflow, link.Title, link.Content, dependsOn(link.DependsOn), link.Reserved, pins); err != nil {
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
	link.Called = link.Reserved
	link.Pins = slices.Clone(link.Pins)
	if len(link.Pins) == 0 {
		link.Pins = nil
	}
	return link, true, nil
}

func (links coordinatorStarted) Start(ctx context.Context, source, key, workItem string, issue repository.LinkedIssue) (repository.StartedWorkItem, error) {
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
		if link.Issue != issue {
			return repository.StartedWorkItem{}, fmt.Errorf("%w: the Started Work Item %s of Work Item %s is recorded and never changes", repository.ErrInvalid, key, source)
		}
		return link, nil
	}
	link.WorkItem, link.Issue = workItem, issue
	link.Settled, link.SettledAt = "", time.Time{}
	if err := repository.ValidateStartedWorkItem(link); err != nil {
		return repository.StartedWorkItem{}, err
	}
	if link.WorkItem, err = linkIssueTx(ctx, tx, workItem, issue); err != nil {
		return repository.StartedWorkItem{}, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE coordinator_started_work_items SET work_item_id = $3, settled = NULL, settled_at = NULL
WHERE source_work_item_id = $1 AND key = $2`,
		source, key, link.WorkItem); err != nil {
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) && postgresError.Code == "23505" {
			return repository.StartedWorkItem{}, fmt.Errorf("%w: Work Item %s already has a source", repository.ErrInvalid, link.WorkItem)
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

// List reads the source's links in reverse order of their reservations,
// which the source's lock in Reserve serializes.
func (links coordinatorStarted) List(ctx context.Context, source string) ([]repository.StartedWorkItem, error) {
	rows, err := links.store.pool.Query(ctx, `
SELECT `+startedColumns+`
FROM coordinator_started_work_items
WHERE source_work_item_id = $1
ORDER BY reservation_order DESC`, source)
	if err != nil {
		return nil, fmt.Errorf("read the Started Work Items of Work Item %s: %w", source, err)
	}
	defer rows.Close()
	var listed []repository.StartedWorkItem
	for rows.Next() {
		link, err := scanStarted(rows)
		if err != nil {
			return nil, fmt.Errorf("read a Started Work Item of Work Item %s: %w", source, err)
		}
		listed = append(listed, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the Started Work Items of Work Item %s: %w", source, err)
	}
	return listed, nil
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

// Call moves the latest call forward, replaces the pins unless the call is
// earlier than the latest one, and ends a retirement in one statement on a
// link that records no Started Work Item, and otherwise returns the stored
// link.
func (links coordinatorStarted) Call(ctx context.Context, source, key string, at time.Time, pins []repository.PlanPin) (repository.StartedWorkItem, error) {
	if err := repository.ValidatePlanPins(pins); err != nil {
		return repository.StartedWorkItem{}, err
	}
	encoded, err := encodePins(pins)
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `
UPDATE coordinator_started_work_items
SET called_at = GREATEST(called_at, $3),
    plan_pins = CASE WHEN $3 >= called_at THEN $4 ELSE plan_pins END,
    settled = CASE WHEN settled = 'RETIRED' THEN NULL ELSE settled END,
    settled_at = CASE WHEN settled = 'RETIRED' THEN NULL ELSE settled_at END
WHERE source_work_item_id = $1 AND key = $2 AND work_item_id IS NULL
RETURNING `+startedColumns, source, key, at.UTC().Truncate(time.Microsecond), encoded))
	if errors.Is(err, pgx.ErrNoRows) {
		return links.Get(ctx, source, key)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("record the call of the Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	return link, nil
}

// Settle writes the settlement only to a link that is not settled and that
// it fits, and RETIRED only while the link's latest call is the one the
// caller read, in one statement, so a concurrent change wins, and
// otherwise returns the stored link.
func (links coordinatorStarted) Settle(ctx context.Context, read repository.StartedWorkItem, settlement repository.StartSettlement, at time.Time) (repository.StartedWorkItem, error) {
	if settlement != repository.StartBound && settlement != repository.StartClosed && settlement != repository.StartRetired || at.IsZero() {
		return repository.StartedWorkItem{}, fmt.Errorf("%w: a settlement of a Started Work Item is BOUND, CLOSED, or RETIRED at a time", repository.ErrInvalid)
	}
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `
UPDATE coordinator_started_work_items SET settled = $3, settled_at = $4
WHERE source_work_item_id = $1 AND key = $2 AND settled IS NULL AND (work_item_id IS NOT NULL) = ($3 <> 'RETIRED')
  AND ($3 <> 'RETIRED' OR called_at = $5)
RETURNING `+startedColumns, read.Source, read.Key, string(settlement), at, read.Called))
	if errors.Is(err, pgx.ErrNoRows) {
		return links.Get(ctx, read.Source, read.Key)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("settle the Started Work Item %s of Work Item %s: %w", read.Key, read.Source, err)
	}
	return link, nil
}

// Link writes the linking comment's state once, in one statement, and
// otherwise returns the stored link, which it did not record.
func (links coordinatorStarted) Link(ctx context.Context, source, key string, linked repository.StartLink) (repository.StartedWorkItem, bool, error) {
	if linked != repository.StartLinked && linked != repository.StartUnlinkable {
		return repository.StartedWorkItem{}, false, fmt.Errorf("%w: a linking comment of a Started Work Item is POSTED or ABANDONED", repository.ErrInvalid)
	}
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `
UPDATE coordinator_started_work_items SET linked = $3
WHERE source_work_item_id = $1 AND key = $2 AND work_item_id IS NOT NULL AND linked IS NULL
RETURNING `+startedColumns, source, key, string(linked)))
	if errors.Is(err, pgx.ErrNoRows) {
		stored, err := links.Get(ctx, source, key)
		return stored, false, err
	}
	if err != nil {
		return repository.StartedWorkItem{}, false, fmt.Errorf("record the linking comment of the Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	return link, true, nil
}

// Report records the report of a CLOSED link once, in one statement, and
// otherwise returns the stored link.
func (links coordinatorStarted) Report(ctx context.Context, source, key string) (repository.StartedWorkItem, error) {
	link, err := scanStarted(links.store.pool.QueryRow(ctx, `
UPDATE coordinator_started_work_items SET reported = true
WHERE source_work_item_id = $1 AND key = $2 AND settled = 'CLOSED' AND NOT reported
RETURNING `+startedColumns, source, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return links.Get(ctx, source, key)
	}
	if err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("record the report of the closed Started Work Item %s of Work Item %s: %w", key, source, err)
	}
	return link, nil
}

// Unfinished reads the partial index of the links the coordinator has yet
// to finish, whose predicate its first condition repeats, so its cost does
// not grow with the finished links.
func (links coordinatorStarted) Unfinished(ctx context.Context, calledBefore time.Time, limit int) ([]repository.StartedWorkItem, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: a positive limit of unfinished Started Work Items", repository.ErrInvalid)
	}
	rows, err := links.store.pool.Query(ctx, `
SELECT `+startedColumns+`
FROM coordinator_started_work_items
WHERE (settled IS NULL OR (settled = 'CLOSED' AND NOT reported) OR (work_item_id IS NOT NULL AND linked IS NULL))
  AND (work_item_id IS NOT NULL OR called_at <= $1)
ORDER BY reserved_at, source_work_item_id, key
LIMIT $2`, calledBefore, limit)
	if err != nil {
		return nil, fmt.Errorf("read the unfinished Started Work Items: %w", err)
	}
	defer rows.Close()
	var unbound []repository.StartedWorkItem
	for rows.Next() {
		link, err := scanStarted(rows)
		if err != nil {
			return nil, fmt.Errorf("read an unfinished Started Work Item: %w", err)
		}
		unbound = append(unbound, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the unfinished Started Work Items: %w", err)
	}
	return unbound, nil
}

// dependsOn is the depends_on column of keys: an empty array for none, as
// the column is NOT NULL.
func dependsOn(keys []string) []string {
	if keys == nil {
		return []string{}
	}
	return keys
}
