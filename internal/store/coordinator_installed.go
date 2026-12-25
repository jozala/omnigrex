package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type coordinatorInstalled struct{ store *Store }

func (installed coordinatorInstalled) Replace(ctx context.Context, repositories []repository.CodeRepository) error {
	if err := repository.ValidateInstalled(repositories); err != nil {
		return err
	}
	ids, owners, names := make([]int64, 0, len(repositories)), make([]string, 0, len(repositories)), make([]string, 0, len(repositories))
	for _, listed := range repositories {
		ids, owners, names = append(ids, listed.ID), append(owners, listed.Owner), append(names, listed.Name)
	}
	tx, err := installed.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin the write of the installed repositories: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE code_repositories SET installed = false WHERE installed AND id <> ALL($1)`, ids); err != nil {
		return fmt.Errorf("store which repositories are not installed any more: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO code_repositories (id, owner, name, installed)
SELECT listed.id, listed.owner, listed.name, true FROM unnest($1::bigint[], $2::text[], $3::text[]) AS listed (id, owner, name)
ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, name = EXCLUDED.name, installed = true
WHERE (code_repositories.owner, code_repositories.name, code_repositories.installed) IS DISTINCT FROM (EXCLUDED.owner, EXCLUDED.name, true)`,
		ids, owners, names); err != nil {
		return fmt.Errorf("store the installed repositories: %w", err)
	}
	return commitCoordinatorTx(ctx, tx, "the installed repositories")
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
