//go:build integration

package store_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresRetryLineageSkipsANeverAdmittedRetry(t *testing.T) {
	t.Parallel()
	runRetryLineageSkipsANeverAdmittedRetry(t, newPostgresLineagePlatform)
}

// The lineage root of a Turn is a Turn of its own Session: the database
// refuses an Agent Turn whose lineage_root_turn_id names a Turn of another
// Session, so no write path can join the operation lineages of two
// Sessions, which the retry admission's own-Session check guards only in
// Go.
func TestPostgresLineageRootIsATurnOfTheSameSession(t *testing.T) {
	t.Parallel()
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx := t.Context()
	turnOf := func(session platformSession) string {
		t.Helper()
		acceptance := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "lineage"))
		return acceptance.AgentTurnID
	}
	own, other := harness.NewSession(t), harness.NewSession(t)
	ownTurn, otherTurn := turnOf(own), turnOf(other)
	_, err := harness.pool.Exec(ctx, `UPDATE agent_turns SET lineage_root_turn_id = $1 WHERE id = $2`, otherTurn, ownTurn)
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || !strings.HasPrefix(violation.Code, "23") {
		t.Fatalf("UPDATE to a lineage root in another Session error = %v, want an integrity constraint violation", err)
	}
}
