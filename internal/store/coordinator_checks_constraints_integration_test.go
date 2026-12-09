//go:build integration

package store_test

// Phase-two slice V4, review fix round 2 (integrity review round 2 nits):
// the PostgreSQL CHECKs of a github_checks activation's evaluation state
// hold whatever writes the row, beside the repository's own validation:
// both refs or neither, each non-empty (checks_refs_check), frozen required
// checks only as a JSON array (checks_required_check), and no evaluation
// state at all on an activation of an agent Stage (the agent-NULL clause of
// checks_check).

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
		{"required checks as an object", checksActivationID, `checks_required = '{"context":"ci"}'::jsonb`, "coordinator_activations_checks_required_check"},
		{"required checks as a string", checksActivationID, `checks_required = '"ci"'::jsonb`, "coordinator_activations_checks_required_check"},
		{"a base commit on an agent activation", developmentActivationID, `checks_base_sha = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'`, "coordinator_activations_checks_check"},
		{"a test merge on an agent activation", developmentActivationID, `checks_test_merge = 'eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee'`, "coordinator_activations_checks_check"},
		{"required checks on an agent activation", developmentActivationID, `checks_required = '[]'::jsonb`, "coordinator_activations_checks_check"},
	}, `checks_required = '[]'::jsonb`)
}

// The per-activation refs of a checks evaluation, which decision D2 may
// drop with their columns; this test goes with them.
func TestPostgresChecksRefsConstraints(t *testing.T) {
	wantViolations(t, []constraintCase{
		{"a head ref without a base ref", checksActivationID, `checks_head_ref = 'omnigrex/issue-1', checks_base_ref = NULL`, "coordinator_activations_checks_refs_check"},
		{"a base ref without a head ref", checksActivationID, `checks_head_ref = NULL, checks_base_ref = 'main'`, "coordinator_activations_checks_refs_check"},
		{"empty refs", checksActivationID, `checks_head_ref = '', checks_base_ref = ''`, "coordinator_activations_checks_refs_check"},
		{"refs on an agent activation", developmentActivationID, `checks_head_ref = 'omnigrex/issue-1', checks_base_ref = 'main'`, "coordinator_activations_checks_check"},
	}, `checks_head_ref = 'omnigrex/issue-1', checks_base_ref = 'main'`)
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
