//go:build integration

package store_test

// M7 slice S6 (M7-Q34, Q42, decision 0100): the Pinned plans of a Started
// Work Item are those of the latest call that may create its Issue: the
// table lets them change while the link records no Started Work Item and
// refuses any change once it records one, so a later plan revision of a
// source never changes the pins of a Work Item that exists. The table
// holds them as a JSON array.

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestPostgresPlanPinsChangeOnlyBeforeTheStartedWorkItemIsRecorded(t *testing.T) {
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	source := coordinatorWorkItem(t, repositories)
	pins := []repository.PlanPin{{WorkItem: source.ID, Revision: 2}, {WorkItem: "root-1", Revision: 1}}
	reserved, _, err := repositories.StartedWorkItems.Reserve(t.Context(), repository.StartedWorkItem{
		Source: source.ID, Key: "S1", Workflow: "slice", Title: "Slice S1", Content: strings.Repeat("a", 64),
		Reserved: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), Pins: pins,
	}, 5)
	if err != nil || !reflect.DeepEqual(reserved.Pins, pins) {
		t.Fatalf("Reserve() = (%+v, %v), want the pins %+v", reserved, err, pins)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT plan_pins::text FROM coordinator_started_work_items WHERE source_work_item_id = $1 AND key = 'S1'`, source.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := `[{"revision": 2, "work_item": "` + source.ID + `"}, {"revision": 1, "work_item": "root-1"}]`; stored != want {
		t.Errorf("stored plan_pins = %s, want %s, nearest source first", stored, want)
	}
	update := func(assignment string) error {
		_, err := pool.Exec(t.Context(), `UPDATE coordinator_started_work_items SET `+assignment+` WHERE source_work_item_id = $1 AND key = 'S1'`, source.ID)
		return err
	}
	if err := update(`plan_pins = jsonb_set(plan_pins, '{0,revision}', '3')`); err != nil {
		t.Fatalf("moving a pin of a link without its Started Work Item error = %v, want the change allowed", err)
	}
	if _, err := repositories.StartedWorkItems.Start(t.Context(), source.ID, "S1", "started-1", json.RawMessage(`{"issue":2}`)); err != nil {
		t.Fatal(err)
	}
	pins[0].Revision = 3
	for change, assignment := range map[string]string{
		"moving a pin to a newer revision": `plan_pins = jsonb_set(plan_pins, '{0,revision}', '4')`,
		"dropping the pins":                `plan_pins = '[]'`,
	} {
		if err := update(assignment); err == nil || !strings.Contains(err.Error(), "their plan pins change only before they record their Started Work Item") {
			t.Errorf("%s once the Started Work Item is recorded error = %v, want the trigger to reject it", change, err)
		}
	}
	_, err = pool.Exec(t.Context(), `INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, title, content_sha256, reserved_at, called_at, plan_pins)
VALUES ($1, 'S2', 'slice', 'Slice S2', repeat('a', 64), now(), now(), '{}')`, source.ID)
	if err == nil || !strings.Contains(err.Error(), "coordinator_started_work_items_plan_pins_check") {
		t.Errorf("plan pins that are no array error = %v, want the CHECK constraint to reject them", err)
	}
	got, err := repositories.StartedWorkItems.Get(t.Context(), source.ID, "S1")
	if err != nil || !reflect.DeepEqual(got.Pins, pins) {
		t.Errorf("Get() = (%+v, %v), want the pins %+v unchanged", got, err, pins)
	}
}
