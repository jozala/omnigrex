//go:build integration

package migrations

import (
	"context"
	"fmt"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"
)

// A Work Item that is linked when mirroring arrives is in step with its Issue:
// nothing of its conversation so far, its texts, or its state is mirrored
// (UI-Q42). One without an Issue has only the lane of its Reviews, which starts
// after its entries too.
func TestMirroringStartsAfterWhatALinkedWorkItemHolds(t *testing.T) {
	pool, _ := migrationPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	earlier := fstest.MapFS{}
	for _, name := range []string{"000001_baseline.sql", "000002_work_item_conversation.sql"} {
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
INSERT INTO coordinator_work_items (id, repository_id, workflow, revision, closed) VALUES ('linked', 3, 'x', 1, false), ('ended', 3, 'x', 1, true), ('silent', 3, 'x', 1, false), ('native', 3, 'x', 1, false);
INSERT INTO work_item_linked_issues (work_item_id, issue_id, issue_number) VALUES ('linked', 70, 7), ('ended', 80, 8), ('silent', 90, 9);
INSERT INTO work_item_revisions (work_item_id, "position", title, description, author_kind, author_name, author_external_id, written_at, source_updated_at)
SELECT item, "position", 'Greet', 'Hello', 'GITHUB_USER', 'alice', '1', '2026-09-02T12:00:00Z', updated::timestamptz
FROM (VALUES ('linked', 0, '2026-09-02T12:00:00Z'), ('linked', 1, '2026-09-02T13:00:00Z'), ('linked', 2, NULL), ('ended', 0, '2026-09-02T12:00:00Z'), ('silent', 0, '2026-09-02T12:00:00Z'), ('native', 0, NULL)) AS revision (item, "position", updated);
INSERT INTO work_item_conversation (work_item_id, "position", kind, author_kind, author_name, author_external_id, written_at, text, operation, activation_id, attempt_number, round_id, input_id, comment_id, url, change_proposal, backfilled, edited, deleted)
SELECT item, "position", 'MESSAGE', 'AGENT', 'developer', '', '2026-09-02T12:00:00Z', 'Done.', 'message-' || "position", '', 0, '', '', 0, '', 0, false, false, false
FROM (VALUES ('linked', 1), ('linked', 2), ('ended', 1), ('native', 1)) AS entry (item, "position");`); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, pool); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `
SELECT item.id, mirror_changes, concat_ws(' ', mirrored_title, to_char(mirrored_title_at AT TIME ZONE 'UTC', 'HH24:MI')),
    concat_ws(' ', mirrored_description, to_char(mirrored_description_at AT TIME ZONE 'UTC', 'HH24:MI')), mirror_state_waits, mirror_asked_at IS NULL,
    COALESCE((SELECT string_agg(lane || ' ' || handled, ', ' ORDER BY lane) FROM coordinator_mirroring AS lane WHERE lane.work_item_id = item.id), 'no lanes')
FROM coordinator_work_items AS item ORDER BY item.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]string{
		"linked": "0, 3 13:00, 3 13:00, false true CONVERSATION 2, ISSUE 0, REVIEWS 2",
		"ended":  "0, 1 12:00, 1 12:00, false true CONVERSATION 1, ISSUE 0, REVIEWS 1",
		"silent": "0, 1 12:00, 1 12:00, false true CONVERSATION 0, ISSUE 0, REVIEWS 0",
		"native": "0, 0, 0, false true REVIEWS 1",
	}
	seen := 0
	for rows.Next() {
		var id, title, description, lanes string
		var changes int
		var waits, unasked bool
		if err := rows.Scan(&id, &changes, &title, &description, &waits, &unasked, &lanes); err != nil {
			t.Fatal(err)
		}
		seen++
		if got := fmt.Sprintf("%d, %s, %s, %t %t %s", changes, title, description, waits, unasked, lanes); got != want[id] {
			t.Errorf("%s = %q, want %q", id, got, want[id])
		}
	}
	if rows.Err() != nil || seen != len(want) {
		t.Errorf("Work Items = %d, %v, want %d", seen, rows.Err(), len(want))
	}
}
