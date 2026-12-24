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

// The migration that ends the steps of a start keeps every link whose Work Item
// exists, with its dependencies and pins, and drops the ones that never got one,
// with their Issue, so that a binding label can start that Issue (UI-Q42).
func TestLinksWithoutAWorkItemGoAwayWithTheStepsOfAStart(t *testing.T) {
	pool, _ := migrationPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	names, err := fs.Glob(Files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	earlier := fstest.MapFS{}
	for _, name := range names {
		if name >= "000006" {
			continue
		}
		content, err := fs.ReadFile(Files, name)
		if err != nil {
			t.Fatal(err)
		}
		earlier[name] = &fstest.MapFile{Data: content}
	}
	if err := run(ctx, pool, earlier); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO code_repositories (id, owner, name) VALUES (3, 'acme', 'app');
INSERT INTO coordinator_work_items (id, repository_id, workflow, revision) VALUES ('source', 3, 'x', 1), ('bound', 3, 'x', 1);
INSERT INTO work_item_linked_issues (work_item_id, issue_id, issue_number) VALUES ('source', 70, 7), ('bound', 80, 8), ('unbound', 90, 9);
INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, depends_on, reserved_at, called_at, work_item_id, settled, settled_at, linked, reported, plan_pins)
VALUES ('source', 'S1', 'slice', 'One', repeat('a', 64), '{}', now(), now(), 'bound', 'BOUND', now(), 'POSTED', false, '[{"work_item": "source", "revision": 1}]'),
    ('source', 'S2', 'slice', 'Two', repeat('a', 64), '{S1}', now(), now(), 'unbound', NULL, NULL, NULL, false, '[]'),
    ('source', 'S3', 'slice', 'Three', repeat('a', 64), '{}', now(), now(), NULL, NULL, NULL, NULL, false, '[]');`); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var links, issues, items string
	if err := pool.QueryRow(ctx, `
SELECT (SELECT string_agg(concat_ws(' ', key, workflow, work_item_id, plan_pins), ', ' ORDER BY key) FROM coordinator_started_work_items),
    (SELECT string_agg(work_item_id, ' ' ORDER BY work_item_id) FROM work_item_linked_issues),
    (SELECT string_agg(concat_ws(' ', id, mirror_nest_waits), ', ' ORDER BY id) FROM coordinator_work_items)`).Scan(&links, &issues, &items); err != nil {
		t.Fatal(err)
	}
	if want := `S1 slice bound [{"revision": 1, "work_item": "source"}]`; links != want {
		t.Errorf("links = %q, want %q", links, want)
	}
	if want := "bound source"; issues != want {
		t.Errorf("Linked Issues = %q, want %q", issues, want)
	}
	if want := "bound f, source f"; items != want {
		t.Errorf("Work Items = %q, want %q", items, want)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM work_item_linked_issues`); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Errorf("deleting a Linked Issue after the migration error = %v, want it refused as before", err)
	}
}
