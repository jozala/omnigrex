//go:build integration

package migrations

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// M7 slice S3 (M7-Q78): migration 000011 records the closure of every
// Started Work Item that the earlier migrations already settled CLOSED as reported, since
// no report of those closures can follow, and leaves a BOUND link
// unreported; neither is unfinished afterwards.
func TestEventsToSourceMigrationRecordsExistingClosuresAsReported(t *testing.T) {
	pool, _ := migrationPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() >= "000011" {
			continue
		}
		data, err := fs.ReadFile(Files, entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		before[entry.Name()] = &fstest.MapFile{Data: data}
	}
	if err := run(ctx, pool, before); err != nil {
		t.Fatalf("migrate to 000010: %v", err)
	}
	digest := strings.Repeat("a", 64)
	if _, err := pool.Exec(ctx, `
INSERT INTO coordinator_work_items (id, subject, workflow, revision) VALUES ('source', '{}'::jsonb, 'milestone', 1);
INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, reserved_at, called_at,
    work_item_id, subject, settled, settled_at, linked)
VALUES ('source', 'S1', 'slice', 'S1', '`+digest+`', now(), now(), 'closed', '{}'::jsonb, 'CLOSED', now(), 'POSTED'),
       ('source', 'S2', 'slice', 'S2', '`+digest+`', now(), now(), 'bound', '{}'::jsonb, 'BOUND', now(), 'POSTED');`); err != nil {
		t.Fatalf("insert the links of 000010: %v", err)
	}
	if err := Run(ctx, pool); err != nil {
		t.Fatalf("apply 000011: %v", err)
	}

	var closed, bound bool
	if err := pool.QueryRow(ctx, `SELECT
    (SELECT reported FROM coordinator_started_work_items WHERE key = 'S1'),
    (SELECT reported FROM coordinator_started_work_items WHERE key = 'S2')`).Scan(&closed, &bound); err != nil {
		t.Fatal(err)
	}
	if !closed || bound {
		t.Errorf("reported: CLOSED link %t, BOUND link %t; want the CLOSED link reported and the BOUND one not", closed, bound)
	}
	// The predicate of store.StartedWorkItems.Unfinished, which the
	// partial index coordinator_started_work_items_unfinished_idx keeps.
	var unfinished int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM coordinator_started_work_items
WHERE settled IS NULL OR (settled = 'CLOSED' AND NOT reported) OR (work_item_id IS NOT NULL AND linked IS NULL)`).Scan(&unfinished); err != nil {
		t.Fatal(err)
	}
	if unfinished != 0 {
		t.Errorf("unfinished links after 000011 = %d, want none", unfinished)
	}
}
