//go:build integration

package store_test

// Phase-two slice V5, review fix round 3 (J8): the PostgreSQL schema of an
// Attempt requires the labels its completion and its Human Handoff add, as
// the repository's own validation does, whatever writes the row.

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

func TestPostgresAttemptLabelsConstraint(t *testing.T) {
	database, pool := openCleanStore(t, conformanceRoute)
	item := repositorytest.StoreChecksActivation(t, database.CoordinatorRepositories())
	for _, tc := range []struct{ set, code string }{
		{`completed_label = NULL`, "23502"},
		{`handoff_label = NULL`, "23502"},
		{`completed_label = ''`, "23514"},
		{`handoff_label = ''`, "23514"},
	} {
		t.Run(tc.set, func(t *testing.T) {
			_, err := pool.Exec(t.Context(), `UPDATE coordinator_attempts SET `+tc.set+` WHERE work_item_id = $1 AND number = 1`, item.ID)
			var postgresError *pgconn.PgError
			if !errors.As(err, &postgresError) || postgresError.Code != tc.code {
				t.Fatalf("UPDATE of Attempt 1 with %s: error = %v, want SQLSTATE %s", tc.set, err, tc.code)
			}
		})
	}
	if _, err := pool.Exec(t.Context(), `UPDATE coordinator_attempts SET completed_label = 'done', handoff_label = 'help' WHERE work_item_id = $1 AND number = 1`,
		item.ID); err != nil {
		t.Fatalf("UPDATE of Attempt 1 with both labels: %v, want it to satisfy every constraint", err)
	}
}
