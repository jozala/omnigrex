package postgrestarget

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jozala/omnigrex/internal/store"
)

// databaseClock advances the PostgreSQL platform's clock for the scenario
// driver. The platform decides leases, job availability, and retries by
// comparing persisted times with PostgreSQL's now() and clock_timestamp()
// and with the Go clocks of its workers, which all read the real time. Instead of moving that clock, which neither
// PostgreSQL nor the production workers can do, advance moves every
// persisted time back by d: every time-of-day value of every table of the
// application schema, in one transaction. All durable times keep their
// order and distances, and each is d further in the past, which is exactly
// what d passing is to a coordinator that only ever compares times. No
// worker sleeps or waits for real time to pass. Times recorded inside JSON
// documents, such as CI evidence, are not shifted: they are evidence that
// the coordinator reports, not times it schedules by. The one exception is
// the retention deadline that a Participant collection job's payload
// names, which the collector checks against its retention generation's
// deadline: it moves with that deadline.
//
// The shift is test-only and runs with session_replication_role set to
// replica for its transaction, so the immutability triggers of append-only
// tables, which guard domain changes, do not reject a change of time
// reference. Setting session_replication_role needs a superuser, which the
// integration PostgreSQL's POSTGRES_USER is (package postgrestest); a
// database role without it cannot run this clock. The scenario driver
// advances the clock only between steps, when the target is quiescent and
// holds no lease.
//
// The shift stands in for a clock the platform cannot inject. A future
// target whose workers and database queries read an injected Go
// clock advances that clock instead and must not also shift the database
// times, or every persisted time would move twice as far as d.
type databaseClock struct {
	pool *pgxpool.Pool
}

// advance moves every persisted time back by d.
func (clock *databaseClock) advance(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, clock.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return fmt.Errorf("postgrestarget: suspend triggers for the clock shift: %w", err)
		}
		rows, err := tx.Query(ctx, `
SELECT column_info.table_name, column_info.column_name
FROM information_schema.columns AS column_info
JOIN information_schema.tables AS table_info
  ON table_info.table_schema = column_info.table_schema AND table_info.table_name = column_info.table_name
WHERE column_info.table_schema = current_schema() AND table_info.table_type = 'BASE TABLE'
  AND column_info.data_type IN ('timestamp with time zone', 'timestamp without time zone')
  AND column_info.is_generated = 'NEVER'
ORDER BY column_info.table_name, column_info.column_name`)
		if err != nil {
			return fmt.Errorf("postgrestarget: list persisted times: %w", err)
		}
		var tables []string
		columns := map[string][]string{}
		for rows.Next() {
			var table, column string
			if err := rows.Scan(&table, &column); err != nil {
				rows.Close()
				return err
			}
			if len(columns[table]) == 0 {
				tables = append(tables, table)
			}
			columns[table] = append(columns[table], column)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, table := range tables {
			assignments := make([]string, 0, len(columns[table]))
			for _, column := range columns[table] {
				name := pgx.Identifier{column}.Sanitize()
				assignments = append(assignments, name+" = "+name+" - $1 * interval '1 microsecond'")
			}
			statement := "UPDATE " + pgx.Identifier{table}.Sanitize() + " SET " + strings.Join(assignments, ", ")
			if _, err := tx.Exec(ctx, statement, d.Microseconds()); err != nil {
				return fmt.Errorf("postgrestarget: shift the persisted times of %s: %w", table, err)
			}
		}
		if _, err := tx.Exec(ctx, `
UPDATE jobs
SET payload = jsonb_set(payload, '{retain_until}', to_jsonb((payload->>'retain_until')::timestamptz - $1 * interval '1 microsecond'))
WHERE kind = $2 AND payload ? 'retain_until'`, d.Microseconds(), store.CollectParticipantsJobKind); err != nil {
			return fmt.Errorf("postgrestarget: shift the retention deadlines of the Participant collection jobs: %w", err)
		}
		return nil
	})
}
