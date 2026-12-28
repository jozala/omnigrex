//go:build integration

package store_test

// Phase-two slice V5, review fix round 2 (round-2 nit): the PostgreSQL CHECK
// of an activation's stopping mark holds whatever writes the row, as the
// repository's own validation does: only an ENDED activation whose Turn
// grant was frozen, so that its Turn was submitted, is stopping.

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

func TestPostgresStoppingConstraint(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	item := repositorytest.StoreChecksActivation(t, database.CoordinatorRepositories())
	for _, tc := range []struct{ name, activation, set string }{
		{"an ACTIVE activation", checksActivationID, `stopping = true`},
		{"an ENDED activation without a Turn grant", developmentActivationID, `stopping = true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pool.Exec(t.Context(), `UPDATE coordinator_activations SET `+tc.set+` WHERE work_item_id = $1 AND id = $2`, item.ID, tc.activation)
			var postgresError *pgconn.PgError
			if !errors.As(err, &postgresError) || postgresError.Code != "23514" {
				t.Fatalf("UPDATE of %s with %s: error = %v, want a CHECK violation", tc.name, tc.set, err)
			}
		})
	}
	if _, err := pool.Exec(t.Context(), `UPDATE coordinator_activations SET stopping = true, capabilities = '{get_work_item}' WHERE work_item_id = $1 AND id = $2`,
		item.ID, developmentActivationID); err != nil {
		t.Fatalf("UPDATE of the ENDED activation with a Turn grant to stopping: %v, want it to satisfy every CHECK", err)
	}
}
