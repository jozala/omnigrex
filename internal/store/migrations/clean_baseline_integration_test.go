//go:build integration

package migrations

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A database whose migration history comes from an earlier baseline is
// rejected with an actionable fresh-install error, and nothing is applied to
// it; a fresh database migrates to the single clean baseline. See
// clean_baseline_test.go.

func TestRunRejectsTheHistoryOfAnEarlierBaseline(t *testing.T) {
	for name, files := range earlierBaselines {
		t.Run(name, func(t *testing.T) {
			pool, _ := migrationPostgres(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if err := run(ctx, pool, files); err != nil {
				t.Fatalf("produce the earlier database: %v", err)
			}
			applied, err := discover(files)
			if err != nil {
				t.Fatal(err)
			}
			requireLegacyHistoryRejected(t, ctx, pool, len(applied))
		})
	}
}

// An earlier database whose recorded history was emptied, for example by an
// operator who cleared schema_migrations to force a re-run, still holds its
// schema. It gets the fresh-install error too, rather than a baseline that
// fails part-way on relations that already exist.
func TestRunRejectsAnEarlierSchemaWithEmptyMigrationHistory(t *testing.T) {
	for _, name := range []string{"legacy coordinator", "configurable coordinator with opaque subjects"} {
		t.Run(name, func(t *testing.T) {
			pool, _ := migrationPostgres(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if err := run(ctx, pool, earlierBaselines[name]); err != nil {
				t.Fatalf("produce the earlier database: %v", err)
			}
			if _, err := pool.Exec(ctx, `DELETE FROM schema_migrations`); err != nil {
				t.Fatalf("empty the earlier migration history: %v", err)
			}
			requireLegacyHistoryRejected(t, ctx, pool, 0)
		})
	}
}

func TestFreshDatabaseMigratesToTheCleanBaseline(t *testing.T) {
	pool, _ := migrationPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := Run(ctx, pool); err != nil {
		t.Fatalf("Run(fresh database) error = %v", err)
	}
	if err := Run(ctx, pool); err != nil {
		t.Fatalf("Run(clean baseline) again error = %v, want an idempotent no-op", err)
	}
	if err := Check(ctx, pool); err != nil {
		t.Fatalf("Check(clean baseline) error = %v", err)
	}
	embedded, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	var version int64
	var name string
	var checksum []byte
	var count int
	if err := pool.QueryRow(ctx, `SELECT version, name, checksum, (SELECT count(*) FROM schema_migrations) FROM schema_migrations ORDER BY version LIMIT 1`).Scan(&version, &name, &checksum, &count); err != nil {
		t.Fatal(err)
	}
	if count != len(embedded) || version != 1 || name != "baseline" || string(checksum) != string(embedded[0].checksum[:]) {
		t.Fatalf("recorded history = %d rows, first %06d_%s, want the embedded 000001_baseline.sql and the forward migrations after it", count, version, name)
	}
	requireNoLegacyCoordinatorSchema(t, ctx, pool)
}

func requireLegacyHistoryRejected(t *testing.T, ctx context.Context, pool *pgxpool.Pool, legacyVersions int) {
	t.Helper()
	before := schemaFingerprint(t, ctx, pool)
	err := Run(ctx, pool)
	if !errors.Is(err, ErrLegacyMigrationHistory) {
		t.Fatalf("Run(legacy database) error = %v, want ErrLegacyMigrationHistory", err)
	}
	if message := strings.ToLower(err.Error()); !strings.Contains(message, "fresh install") {
		t.Fatalf("Run(legacy database) error = %q, want the actionable fresh-install cutover", err)
	}
	if err := Check(ctx, pool); !errors.Is(err, ErrLegacyMigrationHistory) {
		t.Fatalf("Check(legacy database) error = %v, want ErrLegacyMigrationHistory", err)
	}
	if after := schemaFingerprint(t, ctx, pool); after != before {
		t.Fatalf("rejected legacy database was changed:\nbefore %s\nafter  %s", before, after)
	}
	var recorded int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&recorded); err != nil || recorded != legacyVersions {
		t.Fatalf("legacy history = %d rows, %v; want the %d legacy rows untouched", recorded, err, legacyVersions)
	}
}

// schemaFingerprint summarizes every relation and column of the public
// schema and the recorded history, so that a rejected Run is proven inert.
func schemaFingerprint(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	var fingerprint string
	if err := pool.QueryRow(ctx, `
SELECT concat_ws(' | ',
  (SELECT string_agg(table_name || '.' || column_name || ':' || data_type, ',' ORDER BY table_name, column_name)
   FROM information_schema.columns WHERE table_schema = 'public'),
  (SELECT string_agg(version::text || ':' || name || ':' || encode(checksum, 'hex'), ',' ORDER BY version) FROM schema_migrations))`).Scan(&fingerprint); err != nil {
		t.Fatal(err)
	}
	return fingerprint
}

// requireNoLegacyCoordinatorSchema requires that the clean baseline holds no
// legacy coordinator table and that no platform table is keyed by Workflow
// (Q21: platform tables are keyed by an opaque owner). The configurable
// coordinator's tables are in the same baseline under their own names.
func requireNoLegacyCoordinatorSchema(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	legacyTables := []string{
		"workflows", "workflow_attempts", "stage_assignments", "workflow_internal_events", "workflow_action_failures",
		"workflow_closure_barriers", "workflow_github_effect_cleanups", "workflow_github_label_writes",
		"agent_turn_settlements", "agent_turn_corroborations",
		"review_admission_requests", "review_admission_jobs", "review_ci_decisions",
	}
	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_name = ANY($1) ORDER BY 1`, legacyTables)
	if err != nil {
		t.Fatal(err)
	}
	var present []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		present = append(present, table)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(present) != 0 {
		t.Errorf("clean baseline creates legacy coordinator tables %v", present)
	}
	rows, err = pool.Query(ctx, `
SELECT table_name || '.' || column_name FROM information_schema.columns
WHERE table_schema = 'public' AND column_name IN ('workflow_id', 'workflow_attempt_id', 'assignment_generation', 'stage_assignment_id')
ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var keyed []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		keyed = append(keyed, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(keyed) != 0 {
		t.Errorf("clean baseline keys tables by Workflow or Assignment: %v", keyed)
	}
}
