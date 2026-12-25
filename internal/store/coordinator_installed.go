package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type coordinatorInstalled struct{ store *Store }

func (installed coordinatorInstalled) Replace(ctx context.Context, repositories []repository.CodeRepository) ([]string, error) {
	if err := repository.ValidateInstalled(repositories); err != nil {
		return nil, err
	}
	ids, owners, names := make([]int64, 0, len(repositories)), make([]string, 0, len(repositories)), make([]string, 0, len(repositories))
	for _, listed := range repositories {
		ids, owners, names = append(ids, listed.ID), append(owners, listed.Owner), append(names, listed.Name)
	}
	tx, err := installed.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("begin the write of the installed repositories: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	removed, err := idsOf(tx.Query(ctx, `UPDATE code_repositories SET installed = false WHERE installed AND id <> ALL($1) RETURNING id`, ids))
	if err != nil {
		return nil, fmt.Errorf("store which repositories are not installed any more: %w", err)
	}
	changed, err := idsOf(tx.Query(ctx, `
INSERT INTO code_repositories (id, owner, name, installed)
SELECT listed.id, listed.owner, listed.name, true FROM unnest($1::bigint[], $2::text[], $3::text[]) AS listed (id, owner, name)
ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, name = EXCLUDED.name, installed = true
WHERE (code_repositories.owner, code_repositories.name, code_repositories.installed) IS DISTINCT FROM (EXCLUDED.owner, EXCLUDED.name, true)
RETURNING id`,
		ids, owners, names))
	if err != nil {
		return nil, fmt.Errorf("store the installed repositories: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT id FROM coordinator_work_items WHERE repository_id = ANY($1) ORDER BY id COLLATE "C"`, append(removed, changed...))
	if err != nil {
		return nil, fmt.Errorf("list the Work Items of the changed repositories: %w", err)
	}
	affected, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list the Work Items of the changed repositories: %w", err)
	}
	return affected, commitCoordinatorTx(ctx, tx, "the installed repositories")
}

// idsOf collects the repository IDs of rows, the result of a query that returned err.
func idsOf(rows pgx.Rows, err error) ([]int64, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (installed coordinatorInstalled) List(ctx context.Context) ([]repository.CodeRepository, error) {
	rows, err := installed.store.pool.Query(ctx, `SELECT id, owner, name FROM code_repositories WHERE installed ORDER BY owner COLLATE "C", name COLLATE "C", id`)
	if err != nil {
		return nil, fmt.Errorf("list the installed repositories: %w", err)
	}
	repositories, err := pgx.CollectRows(rows, pgx.RowToStructByPos[repository.CodeRepository])
	if err != nil {
		return nil, fmt.Errorf("list the installed repositories: %w", err)
	}
	return repositories, nil
}
