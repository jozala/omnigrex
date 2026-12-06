//go:build integration

package migrations

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRecoveryResultPublicationUpgradeKeepsHistoricalRecoverySettlements(t *testing.T) {
	pool, _ := migrationPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Minimal pre-upgrade ledger isolates the settlement constraints from
	// unrelated schema. The production migration is executed unchanged.
	if _, err := pool.Exec(ctx, `
CREATE TABLE job_attempts (job_id uuid, attempt_number integer, PRIMARY KEY (job_id, attempt_number));
CREATE TABLE agent_turn_results (agent_turn_id uuid PRIMARY KEY);
CREATE TABLE agent_turn_settlements (
    id uuid PRIMARY KEY, authority text NOT NULL, recovery_job_kind text, result_job_id uuid,
    result_job_attempt_number integer, result_job_lease_owner text, result_job_lease_token uuid,
    CONSTRAINT agent_turn_settlements_result_delivery_shape_check CHECK (
        (result_job_id IS NULL AND result_job_attempt_number IS NULL
            AND result_job_lease_owner IS NULL AND result_job_lease_token IS NULL)
        OR (authority = 'LIVE' AND result_job_id IS NOT NULL)));
INSERT INTO agent_turn_settlements (id, authority, recovery_job_kind) VALUES
 ('10000000-0000-4000-8000-000000000001', 'RECOVERY', 'STOP_STALE_RUNTIME'),
 ('10000000-0000-4000-8000-000000000002', 'LIVE', NULL);
`); err != nil {
		t.Fatal(err)
	}
	sql, err := Files.ReadFile("000012_recovery_result_publication.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("upgrade with a historical recovery settlement: %v", err)
	}
	var historical int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_turn_settlements WHERE result_job_id IS NULL`).Scan(&historical); err != nil {
		t.Fatal(err)
	}
	if historical != 2 {
		t.Fatalf("historical settlements without delivery provenance = %d, want 2 kept", historical)
	}

	for index, kind := range []string{"STOP_STALE_RUNTIME", "RECONCILE_AGENT_TURN_MUTATIONS"} {
		_, err = pool.Exec(ctx, `INSERT INTO agent_turn_settlements (id, authority, recovery_job_kind) VALUES ($1, 'RECOVERY', $2)`,
			fmt.Sprintf("10000000-0000-4000-8000-00000000010%d", index), kind)
		var violation *pgconn.PgError
		if !errors.As(err, &violation) || violation.Code != "23514" || violation.ConstraintName != "agent_turn_settlements_recovery_result_job_check" {
			t.Fatalf("new %s recovery settlement without a result-ready job error = %v, want the recovery result-job check", kind, err)
		}
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_turn_settlements (id, authority, recovery_job_kind, result_job_id, result_job_attempt_number, result_job_lease_owner, result_job_lease_token)
VALUES ('10000000-0000-4000-8000-000000000004', 'RECOVERY', 'STOP_STALE_RUNTIME', '20000000-0000-4000-8000-000000000001', 1, 'consumer', '30000000-0000-4000-8000-000000000001')`); err != nil {
		t.Fatalf("recovery settlement bound to its result-ready job: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_turn_settlements (id, authority, recovery_job_kind) VALUES ('10000000-0000-4000-8000-000000000006', 'RECOVERY', 'VERIFY_TERMINAL_INTENT')`); err != nil {
		t.Fatalf("terminal corroboration settlement under its verification job: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_turn_settlements (id, authority) VALUES ('10000000-0000-4000-8000-000000000005', 'LIVE')`); err != nil {
		t.Fatalf("live settlement without delivery provenance: %v", err)
	}
}
