package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// coordinatorStarted binds the links of Started Work Items to their Source
// Work Items (repository.StartedWorkItems, M7-Q22).
type coordinatorStarted struct{ store *Store }

const startedColumns = `link.source_work_item_id, link.key, link.workflow, link.content_sha256, link.depends_on, link.work_item_id, link.plan_pins`

// storedPin is the stored form of a Pinned plan in plan_pins.
type storedPin struct {
	WorkItem string `json:"work_item"`
	Revision int    `json:"revision"`
}

// CreateFrom locks the source first, so its creations come one after another:
// one of the same key or ID finds the first, and max_per_source counts all that
// were stored before.
func (items coordinatorWorkItems) CreateFrom(ctx context.Context, creation repository.Creation) (repository.WorkItem, bool, error) {
	if err := repository.ValidateCreation(creation); err != nil {
		return repository.WorkItem{}, false, err
	}
	var item repository.WorkItem
	created := false
	err := coordinatorConversation(items).locked(ctx, creation.Source, "the creation of a Work Item", func(tx pgx.Tx) error {
		var err error
		if creation.Link != nil {
			first, err := startedTx(ctx, tx, *creation.Link)
			if err != nil {
				return err
			}
			if first != "" {
				item, _, err = loadWorkItemTx(ctx, tx, first, false)
				return err
			}
		}
		if creation.Admit != nil {
			source, _, err := loadWorkItemTx(ctx, tx, creation.Source, false)
			if err != nil {
				return err
			}
			if err := creation.Admit(source); err != nil {
				return err
			}
		}
		if creation.Link != nil {
			if err := startableTx(ctx, tx, *creation.Link, creation.Limit); err != nil {
				return err
			}
		}
		if item, err = createWorkItemTx(ctx, tx, creation.Item); errors.Is(err, repository.ErrExists) {
			return nil
		} else if err != nil {
			return err
		}
		if creation.Link != nil {
			if err := linkStartedTx(ctx, tx, *creation.Link); err != nil {
				return err
			}
		}
		created = true
		_, err = recordEntryTx(ctx, tx, creation.Source, creation.Entry(item.Number))
		return err
	})
	if err != nil {
		return repository.WorkItem{}, false, err
	}
	return item, created, nil
}

// startedTx returns the Work Item that the source of link started under its key,
// or "" for none.
func startedTx(ctx context.Context, tx pgx.Tx, link repository.StartedWorkItem) (string, error) {
	var first string
	err := tx.QueryRow(ctx, `SELECT work_item_id FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = $2`, link.Source, link.Key).Scan(&first)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("read the Started Work Item %s of Work Item %s: %w", link.Key, link.Source, err)
	}
	return first, nil
}

// startableTx checks that the source of link may start another Work Item into
// the link's Workflow.
func startableTx(ctx context.Context, tx pgx.Tx, link repository.StartedWorkItem, limit int) error {
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND workflow = $2`, link.Source, link.Workflow).Scan(&count); err != nil {
		return fmt.Errorf("count the Started Work Items of Work Item %s: %w", link.Source, err)
	}
	if count >= limit {
		return fmt.Errorf("Work Item %s into Workflow %s: %w", link.Source, link.Workflow, repository.ErrStartLimit)
	}
	return nil
}

func linkStartedTx(ctx context.Context, tx pgx.Tx, link repository.StartedWorkItem) error {
	stored := make([]storedPin, 0, len(link.Pins))
	for _, pin := range link.Pins {
		stored = append(stored, storedPin(pin))
	}
	pins, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, content_sha256, depends_on, work_item_id, plan_pins)
VALUES ($1, $2, $3, $4, COALESCE($5, '{}'::text[]), $6, $7)`, link.Source, link.Key, link.Workflow, link.Content, link.DependsOn, link.WorkItem, pins); err != nil {
		return fmt.Errorf("link the Started Work Item %s to Work Item %s: %w", link.Key, link.Source, err)
	}
	return nil
}

func scanStarted(row pgx.CollectableRow) (repository.StartedWorkItem, error) {
	var link repository.StartedWorkItem
	var pins []byte
	if err := row.Scan(&link.Source, &link.Key, &link.Workflow, &link.Content, &link.DependsOn, &link.WorkItem, &pins); err != nil {
		return repository.StartedWorkItem{}, err
	}
	if len(link.DependsOn) == 0 {
		link.DependsOn = nil
	}
	var stored []storedPin
	if err := json.Unmarshal(pins, &stored); err != nil {
		return repository.StartedWorkItem{}, fmt.Errorf("decode the plan pins: %w", err)
	}
	for _, pin := range stored {
		link.Pins = append(link.Pins, repository.PlanPin(pin))
	}
	return link, nil
}

// links reads the links that condition selects, the one of the newest Work Item
// first.
func (links coordinatorStarted) links(ctx context.Context, condition string, arguments ...any) ([]repository.StartedWorkItem, error) {
	rows, err := links.store.pool.Query(ctx, `
SELECT `+startedColumns+`
FROM coordinator_started_work_items AS link JOIN coordinator_work_items AS item ON item.id = link.work_item_id
WHERE `+condition+`
ORDER BY item.number DESC`, arguments...)
	if err != nil {
		return nil, fmt.Errorf("read the Started Work Items: %w", err)
	}
	listed, err := pgx.CollectRows(rows, scanStarted)
	if err != nil {
		return nil, fmt.Errorf("read the Started Work Items: %w", err)
	}
	return listed, nil
}

func (links coordinatorStarted) Get(ctx context.Context, source, key string) (repository.StartedWorkItem, error) {
	found, err := links.links(ctx, `link.source_work_item_id = $1 AND link.key = $2`, source, key)
	if err == nil && len(found) == 0 {
		err = fmt.Errorf("Started Work Item %s of Work Item %s: %w", key, source, repository.ErrNotFound)
	}
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	return found[0], nil
}

func (links coordinatorStarted) List(ctx context.Context, source string) ([]repository.StartedWorkItem, error) {
	return links.links(ctx, `link.source_work_item_id = $1`, source)
}

func (links coordinatorStarted) Source(ctx context.Context, workItem string) (repository.StartedWorkItem, error) {
	found, err := links.links(ctx, `link.work_item_id = $1`, workItem)
	if err == nil && len(found) == 0 {
		err = fmt.Errorf("the source of Work Item %s: %w", workItem, repository.ErrNotFound)
	}
	if err != nil {
		return repository.StartedWorkItem{}, err
	}
	return found[0], nil
}
