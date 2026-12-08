//go:build integration

package legacytarget

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// TestAdvanceMovesEveryPersistedTimeBackAndKeepsTriggersOutsideTheShift
// checks the clock shift on a schema with the shapes of the legacy one: an
// append-only table guarded by an immutability trigger, nullable and
// zone-less times, a generated time column, and a view.
func TestAdvanceMovesEveryPersistedTimeBackAndKeepsTriggersOutsideTheShift(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, shared.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	clock := &databaseClock{pool: pool}
	for _, statement := range []string{
		`CREATE TABLE events (id int PRIMARY KEY, at timestamptz NOT NULL, local_at timestamp, settled_at timestamptz,
			day_after timestamptz GENERATED ALWAYS AS (local_at + interval '1 day') STORED)`,
		`CREATE FUNCTION reject_change() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'events are append-only'; END $$`,
		`CREATE TRIGGER events_append_only BEFORE UPDATE OR DELETE ON events FOR EACH ROW EXECUTE FUNCTION reject_change()`,
		`CREATE VIEW event_times AS SELECT id, at FROM events`,
		`INSERT INTO events (id, at, local_at, settled_at) VALUES (1, '2026-12-07 10:00:00+00', '2026-12-07 10:00:00', NULL)`,
	} {
		if _, err := clock.pool.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := clock.advance(ctx, 90*time.Minute+time.Microsecond); err != nil {
		t.Fatalf("advance() error = %v", err)
	}
	var at, viewed time.Time
	var local, dayAfter time.Time
	var settled *time.Time
	if err := clock.pool.QueryRow(ctx, `SELECT events.at, local_at, settled_at, day_after, event_times.at FROM events JOIN event_times USING (id)`).
		Scan(&at, &local, &settled, &dayAfter, &viewed); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, time.December, 7, 8, 29, 59, 999999000, time.UTC)
	if !at.Equal(want) || !viewed.Equal(want) || !local.Equal(want) || settled != nil || !dayAfter.Equal(want.Add(24*time.Hour)) {
		t.Fatalf("shifted times = at %s, local %s, settled %v, day after %s, viewed %s; want %s", at, local, settled, dayAfter, viewed, want)
	}
	if _, err := clock.pool.Exec(ctx, `UPDATE events SET at = now()`); err == nil {
		t.Fatal("the immutability trigger stayed suspended after the shift")
	}
}
