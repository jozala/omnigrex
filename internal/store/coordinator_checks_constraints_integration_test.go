//go:build integration

package store_test

// Phase-two slice V4, review fix round 2 (integrity review round 2 nits),
// made provider-neutral by F2e-3a (approved F2e-3 split, decisions 2 and
// 3): the PostgreSQL CHECKs of an activation's provider state hold whatever
// writes the row, beside the repository's own validation: no evaluation
// state at all on an activation of an agent Stage (the agent-NULL clause of
// checks_check), and no evidence state on an activation without a Turn
// grant (grant_check). The provider's state is opaque, so its shape is no
// CHECK's.

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// constraintCase is an UPDATE of one activation of the stored Work Item
// and the CHECK it violates.
type constraintCase struct{ name, activation, set, constraint string }

const checksActivationID, developmentActivationID = "activation-2", "activation-1"

func TestPostgresChecksEvaluationConstraints(t *testing.T) {
	wantViolations(t, []constraintCase{
		{"a provider evaluation state on an agent activation", developmentActivationID, `checks_state = '{}'`, "coordinator_activations_checks_check"},
		{"a provider evidence state without a Turn grant", checksActivationID, `evidence_state = '{}'`, "coordinator_activations_grant_check"},
	}, `checks_state = '{"required":[]}'`)
}

// wantViolations stores repositorytest.StoreChecksActivation and requires
// that each UPDATE violates its CHECK, and that valid, an UPDATE of the
// checks activation that satisfies them, succeeds.
func wantViolations(t *testing.T, cases []constraintCase, valid string) {
	t.Helper()
	database, pool := openCleanStore(t, conformanceRoute)
	item := repositorytest.StoreChecksActivation(t, database.CoordinatorRepositories())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pool.Exec(t.Context(), `UPDATE coordinator_activations SET `+tc.set+` WHERE work_item_id = $1 AND id = $2`, item.ID, tc.activation)
			var postgresError *pgconn.PgError
			if !errors.As(err, &postgresError) || postgresError.Code != "23514" || postgresError.ConstraintName != tc.constraint {
				t.Fatalf("UPDATE with %s: error = %v, want a violation of %s", tc.name, err, tc.constraint)
			}
		})
	}
	if _, err := pool.Exec(t.Context(), `UPDATE coordinator_activations SET `+valid+` WHERE work_item_id = $1 AND id = $2`, item.ID, checksActivationID); err != nil {
		t.Fatalf("UPDATE of the checks activation with %s: %v, want it to satisfy every CHECK", valid, err)
	}
}
