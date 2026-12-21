//go:build integration

package store_test

// M7 S1 fix round 3: the table of Started Work Item links accepts only the
// changes the repository makes. A link records its Started Work Item once
// and settles once, BOUND or CLOSED with its Started Work Item and RETIRED
// without it, except that recording the Started Work Item of a retired key
// ends its retirement; no link is deleted. The effect worker reads the
// links that are not settled through a partial index.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestPostgresStartedWorkItemLinksChangeOnlyAsTheRepositoryChangesThem(t *testing.T) {
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	source := coordinatorWorkItem(t, repositories)
	links := repositories.StartedWorkItems
	reserved := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for _, key := range []string{"S1", "S2"} {
		if _, _, err := links.Reserve(t.Context(), repository.StartedWorkItem{
			Source: source.ID, Key: key, Workflow: "slice", Title: "Slice " + key, Content: strings.Repeat("a", 64), Reserved: reserved,
		}, 5); err != nil {
			t.Fatalf("Reserve(%s) error = %v", key, err)
		}
	}
	update := func(statement string, arguments ...any) error {
		_, err := pool.Exec(t.Context(), statement, append([]any{source.ID}, arguments...)...)
		return err
	}
	wantRejected := func(change string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s succeeded, want the table to reject it", change)
		}
	}

	wantRejected("settling a reserved key CLOSED", update(`UPDATE coordinator_started_work_items SET settled = 'CLOSED', settled_at = now() WHERE source_work_item_id = $1 AND key = 'S1'`))
	if _, err := links.Settle(t.Context(), source.ID, "S1", repository.StartRetired, reserved.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	wantRejected("moving a retirement", update(`UPDATE coordinator_started_work_items SET settled_at = now() WHERE source_work_item_id = $1 AND key = 'S1'`))
	wantRejected("ending a retirement without a Started Work Item", update(`UPDATE coordinator_started_work_items SET settled = NULL, settled_at = NULL WHERE source_work_item_id = $1 AND key = 'S1'`))
	if _, err := links.Start(t.Context(), source.ID, "S1", "started-1", json.RawMessage(`{"issue":2}`)); err != nil {
		t.Fatalf("Start() of a retired key error = %v, want its record to end the retirement", err)
	}
	if _, err := links.Settle(t.Context(), source.ID, "S1", repository.StartBound, reserved.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	wantRejected("unsettling a BOUND link", update(`UPDATE coordinator_started_work_items SET settled = NULL, settled_at = NULL WHERE source_work_item_id = $1 AND key = 'S1'`))
	wantRejected("settling a BOUND link CLOSED", update(`UPDATE coordinator_started_work_items SET settled = 'CLOSED' WHERE source_work_item_id = $1 AND key = 'S1'`))
	wantRejected("changing the Started Work Item of a link", update(`UPDATE coordinator_started_work_items SET work_item_id = 'started-9' WHERE source_work_item_id = $1 AND key = 'S1'`))
	wantRejected("deleting a link", update(`DELETE FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = 'S1'`))
	wantRejected("an unknown settlement", update(`UPDATE coordinator_started_work_items SET settled = 'DONE', settled_at = now() WHERE source_work_item_id = $1 AND key = 'S2'`))

	var index string
	if err := pool.QueryRow(t.Context(), `SELECT indexdef FROM pg_indexes WHERE indexname = 'coordinator_started_work_items_unsettled_idx'`).Scan(&index); err != nil {
		t.Fatalf("read the index of the links that are not settled: %v", err)
	}
	if !strings.Contains(index, "WHERE (settled IS NULL)") {
		t.Errorf("the index of the links that are not settled = %q, want it partial on settled IS NULL", index)
	}
}
