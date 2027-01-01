//go:build integration

package migrations

import "testing"

func TestModelCallTimingMigrationPreservesUnknownHistoricalTiming(t *testing.T) {
	pool, _ := migrationPostgres(t)
	// The additive migration has no dependency on the other call columns.
	if _, err := pool.Exec(t.Context(), `CREATE TABLE coordinator_model_calls (call_id text PRIMARY KEY); INSERT INTO coordinator_model_calls VALUES ('historical')`); err != nil {
		t.Fatal(err)
	}
	sql, err := Files.ReadFile("000013_model_call_timing.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err != nil {
		t.Fatal(err)
	}
	var unknown bool
	if err := pool.QueryRow(t.Context(), `SELECT started_at IS NULL AND duration_ms IS NULL FROM coordinator_model_calls WHERE call_id = 'historical'`).Scan(&unknown); err != nil {
		t.Fatal(err)
	}
	if !unknown {
		t.Fatal("historical timing must remain unknown")
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO coordinator_model_calls (call_id) VALUES ('older-image'); INSERT INTO coordinator_model_calls VALUES ('zero', '2027-01-01Z', 0)`); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`UPDATE coordinator_model_calls SET duration_ms = -1`,
		`UPDATE coordinator_model_calls SET duration_ms = 9007199254740992`,
		`UPDATE coordinator_model_calls SET started_at = '-infinity'`,
		`UPDATE coordinator_model_calls SET started_at = 'infinity'`,
	} {
		if _, err := pool.Exec(t.Context(), statement); err == nil {
			t.Fatalf("invalid timing accepted: %s", statement)
		}
	}
}
