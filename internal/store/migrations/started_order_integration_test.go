//go:build integration

package migrations

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"
)

// M7 slice S2 review nit: migration 000009 numbers the links of Started
// Work Items that exist before it by reserved_at, then by source and key,
// not in heap order, and the identity numbers the links reserved after it
// from there on, so list_work_items lists the earlier links newest first
// too (M7-Q28).
func TestStartedWorkItemDependenciesNumberExistingLinksByReservation(t *testing.T) {
	pool, _ := migrationPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	prefix := fstest.MapFS{}
	entries, err := fs.Glob(Files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range entries {
		if name >= "000009" {
			continue
		}
		data, err := fs.ReadFile(Files, name)
		if err != nil {
			t.Fatal(err)
		}
		prefix[name] = &fstest.MapFile{Data: data}
	}
	if err := run(ctx, pool, prefix); err != nil {
		t.Fatal(err)
	}
	// The links are inserted out of their reservation order, without their
	// Work Items, which the replica role's skipped foreign keys allow.
	insert := func(source, key, reserved string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, reserved_at, called_at)
VALUES ($1, $2, 'slice', $2, repeat('a', 64), $3::timestamptz, $3::timestamptz)`, source, key, reserved); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	insert("source-a", "S3", "2026-12-21T10:02:00Z")
	insert("source-a", "S1", "2026-12-21T10:00:00Z")
	insert("source-b", "S1", "2026-12-21T10:00:00Z")
	insert("source-a", "S2", "2026-12-21T10:01:00Z")
	if err := run(ctx, pool, Files); err != nil {
		t.Fatal(err)
	}
	insert("source-a", "S4", "2026-12-21T09:00:00Z")
	want := map[string]int64{"source-a/S1": 1, "source-b/S1": 2, "source-a/S2": 3, "source-a/S3": 4, "source-a/S4": 5}
	rows, err := pool.Query(ctx, `SELECT source_work_item_id || '/' || key, reservation_order FROM coordinator_started_work_items`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int64{}
	for rows.Next() {
		var link string
		var order int64
		if err := rows.Scan(&link, &order); err != nil {
			t.Fatal(err)
		}
		got[link] = order
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("reservation_order = %v, want %v", got, want)
	}
	for link, order := range want {
		if got[link] != order {
			t.Errorf("reservation_order = %v, want %v: the earlier links by reserved_at, then source and key, and a later link after them", got, want)
			break
		}
	}
}
