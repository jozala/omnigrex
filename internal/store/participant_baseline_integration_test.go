//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/store/migrations"
)

func TestParticipantBaselineHasOneCanonicalIdentity(t *testing.T) {
	t.Parallel()
	postgres := startPostgres(t)
	pool := openPool(t, postgres.databaseURL(true))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := migrations.Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var canonicalTable, legacyRelation, obsoleteColumns bool
	if err := pool.QueryRow(ctx, `SELECT
    EXISTS (SELECT 1 FROM pg_class WHERE oid = to_regclass('public.agent_participants') AND relkind = 'r'),
    to_regclass('public.agent_assignments') IS NOT NULL,
    EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public'
            AND column_name IN ('agent_assignment_id', 'github_app_installation_id'))`).Scan(&canonicalTable, &legacyRelation, &obsoleteColumns); err != nil {
		t.Fatal(err)
	}
	if !canonicalTable || legacyRelation || obsoleteColumns {
		t.Fatalf("Participant schema has duplicate/obsolete identity: table=%t legacy=%t columns=%t", canonicalTable, legacyRelation, obsoleteColumns)
	}
}
