//go:build integration

package store_test

// M7 S1 fix rounds 3 and 4: the table of Started Work Item links accepts
// only the changes the repository makes, and its CHECK constraints pin
// every row's shape. A link records its Started Work Item once, its latest
// call only moves forward until then, it settles once, BOUND or CLOSED
// with its Started Work Item and RETIRED without it, except that a call
// again or the record of its Started Work Item ends a retirement, and it
// records its linking comment once; no link is deleted. The effect worker
// reads the links it has yet to finish through a partial index.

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
	update := func(key, assignments string) error {
		_, err := pool.Exec(t.Context(), `UPDATE coordinator_started_work_items SET `+assignments+` WHERE source_work_item_id = $1 AND key = $2`, source.ID, key)
		return err
	}
	// wantRejected checks that the change failed for the reason named, the
	// name of the CHECK constraint or the trigger's message.
	const changeTrigger = "change only when they are called again"
	wantRejected := func(change, reason string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s error = %v, want the table to reject it with %q", change, err, reason)
		}
	}
	get := func(key string) repository.StartedWorkItem {
		t.Helper()
		link, err := links.Get(t.Context(), source.ID, key)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}

	_, err := pool.Exec(t.Context(), `INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, reserved_at, called_at)
VALUES ($1, 'S9', 'slice', 'Slice S9', repeat('a', 64), $2, $3)`, source.ID, reserved, reserved.Add(-time.Second))
	wantRejected("a call before the reservation", "coordinator_started_work_items_called_check", err)
	wantRejected("settling a reserved key CLOSED", "coordinator_started_work_items_settled_check", update("S1", `settled = 'CLOSED', settled_at = now()`))
	wantRejected("settling a reserved key without its time", "coordinator_started_work_items_settled_check", update("S1", `settled = 'RETIRED'`))
	wantRejected("the time of a settlement without one", "coordinator_started_work_items_settled_check", update("S1", `settled_at = now()`))
	wantRejected("a Started Work Item that is its own source", "coordinator_started_work_items_started_check", update("S2", `work_item_id = source_work_item_id, subject = '{}'`))
	wantRejected("a Started Work Item without its subject", "coordinator_started_work_items_started_check", update("S2", `work_item_id = 'started-2'`))
	wantRejected("a subject without its Started Work Item", "coordinator_started_work_items_started_check", update("S2", `subject = '{}'`))
	wantRejected("a linking comment of a reserved key", "coordinator_started_work_items_linked_check", update("S2", `linked = 'POSTED'`))

	if got, err := links.Settle(t.Context(), get("S1"), repository.StartRetired, reserved.Add(3*time.Hour)); err != nil || got.Settled != repository.StartRetired {
		t.Fatalf("Settle(RETIRED) = (%+v, %v)", got, err)
	}
	if got, err := links.Settle(t.Context(), get("S2"), repository.StartRetired, reserved.Add(3*time.Hour)); err != nil || got.Settled != repository.StartRetired {
		t.Fatalf("Settle(RETIRED) of S2 = (%+v, %v)", got, err)
	}
	if got, err := links.Start(t.Context(), source.ID, "S2", "started-2", json.RawMessage(`{"issue":3}`)); err != nil || got.Settled != "" || !got.SettledAt.IsZero() {
		t.Fatalf("Start() of a retired key = (%+v, %v), want its record to end the retirement", got, err)
	}
	var settled *string
	if err := pool.QueryRow(t.Context(), `SELECT settled FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = 'S2'`, source.ID).Scan(&settled); err != nil || settled != nil {
		t.Errorf("the stored settlement of S2 after Start() = (%v, %v), want NULL", settled, err)
	}
	wantRejected("moving a retirement", changeTrigger, update("S1", `settled_at = now()`))
	calledAgain := reserved.Add(4 * time.Hour)
	if got, err := links.Call(t.Context(), source.ID, "S1", calledAgain); err != nil || got.Settled != "" || !got.Called.Equal(calledAgain) {
		t.Fatalf("Call() of a retired key = (%+v, %v), want its call to end the retirement", got, err)
	}
	wantRejected("moving a call back", changeTrigger, update("S1", `called_at = called_at - interval '1 second'`))
	if _, err := links.Start(t.Context(), source.ID, "S1", "started-1", json.RawMessage(`{"issue":2}`)); err != nil {
		t.Fatal(err)
	}
	wantRejected("moving the call of a link that records its Started Work Item", changeTrigger, update("S1", `called_at = called_at + interval '1 second'`))
	wantRejected("an unknown settlement", "coordinator_started_work_items_settled_check", update("S1", `settled = 'DONE', settled_at = now()`))
	wantRejected("retiring a link that records its Started Work Item", "coordinator_started_work_items_settled_check", update("S1", `settled = 'RETIRED', settled_at = now()`))
	wantRejected("settling BOUND without its time", "coordinator_started_work_items_settled_check", update("S1", `settled = 'BOUND'`))
	wantRejected("an unknown linking comment state", "coordinator_started_work_items_linked_check", update("S1", `linked = 'LOST'`))

	if _, err := links.Settle(t.Context(), get("S1"), repository.StartBound, reserved.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := links.Link(t.Context(), source.ID, "S1", repository.StartLinked); err != nil || got.Linked != repository.StartLinked {
		t.Fatalf("Link() = (%+v, %v)", got, err)
	}
	wantRejected("changing the linking comment state", changeTrigger, update("S1", `linked = 'ABANDONED'`))
	wantRejected("unsettling a BOUND link", changeTrigger, update("S1", `settled = NULL, settled_at = NULL`))
	wantRejected("settling a BOUND link CLOSED", changeTrigger, update("S1", `settled = 'CLOSED'`))
	wantRejected("changing the Started Work Item of a link", changeTrigger, update("S1", `work_item_id = 'started-9'`))
	wantRejected("reporting the closure of a BOUND link", "coordinator_started_work_items_reported_check", update("S1", `reported = true`))
	if got, err := links.Settle(t.Context(), get("S2"), repository.StartClosed, reserved.Add(5*time.Hour)); err != nil || got.Settled != repository.StartClosed {
		t.Fatalf("Settle(CLOSED) of S2 = (%+v, %v)", got, err)
	}
	if got, err := links.Report(t.Context(), source.ID, "S2"); err != nil || !got.Reported {
		t.Fatalf("Report() of S2 = (%+v, %v)", got, err)
	}
	wantRejected("taking a report back", changeTrigger, update("S2", `reported = false`))
	_, err = pool.Exec(t.Context(), `DELETE FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = 'S1'`, source.ID)
	wantRejected("deleting a link", changeTrigger, err)

	var index string
	if err := pool.QueryRow(t.Context(), `SELECT indexdef FROM pg_indexes WHERE indexname = 'coordinator_started_work_items_unfinished_idx'`).Scan(&index); err != nil {
		t.Fatalf("read the index of the links to finish: %v", err)
	}
	if !strings.Contains(index, "WHERE ((settled IS NULL) OR ((settled = 'CLOSED'::text) AND (NOT reported)) OR ((work_item_id IS NOT NULL) AND (linked IS NULL)))") {
		t.Errorf("the index of the links to finish = %q, want it partial on the unsettled, the unreported closed, and the unlinked links", index)
	}
}
