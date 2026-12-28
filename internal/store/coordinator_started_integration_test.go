//go:build integration

package store_test

// The link of a Started Work Item is stored with its Work Item (UI-Q31) and
// never changes: no key, content, dependency, or pin moves, and none is deleted.
// The CHECK constraints pin the shape of every row.

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestPostgresStartedWorkItemLinksNeverChange(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	source := coordinatorWorkItem(t, repositories)
	pins := []repository.PlanPin{{WorkItem: source.ID, Revision: 2}, {WorkItem: "root-1", Revision: 1}}
	for _, id := range []string{"started-1", "unlinked-1"} {
		creation := repository.Creation{
			Source: source.ID, Item: repository.WorkItem{ID: id, Repository: storedRepository, Texts: storedTexts(), Workflow: "slice"},
			Entry: func(number int64) repository.Entry {
				return repository.Entry{Kind: repository.EntryMessage, Author: repository.OmnigrexPerson, At: storedTexts()[0].At, Text: repository.WorkItemName(number), Operation: id}
			},
		}
		if id == "started-1" {
			creation.Limit = 5
			creation.Item.Mirror = repository.Mirror{Changes: 1, Asked: storedTexts()[0].At, Parent: repository.LinkedIssue{ID: 80, Number: 8}, NestWaits: true}
			creation.Item.IssueLabels = []string{"slice"}
			creation.Link = &repository.StartedWorkItem{
				Source: source.ID, Key: "S1", Workflow: "slice", Content: strings.Repeat("a", 64), DependsOn: []string{"S0"}, WorkItem: id, Pins: pins,
			}
		}
		if _, created, err := repositories.WorkItems.CreateFrom(t.Context(), creation); err != nil || !created {
			t.Fatalf("CreateFrom(%s) = (%t, %v), want it created", id, created, err)
		}
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT plan_pins::text FROM coordinator_started_work_items WHERE key = 'S1'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := `[{"revision": 2, "work_item": "` + source.ID + `"}, {"revision": 1, "work_item": "root-1"}]`; stored != want {
		t.Errorf("stored plan_pins = %s, want %s, nearest source first", stored, want)
	}
	insert := func(columns, values string) string {
		return `INSERT INTO coordinator_started_work_items (source_work_item_id, key, workflow, content_sha256, work_item_id` + columns + `)
VALUES ('` + source.ID + `', 'S9', 'slice', repeat('a', 64), 'unlinked-1'` + values + `)`
	}
	const immutable = "coordinator_started_work_items records are immutable"
	for change, test := range map[string]struct{ statement, reason string }{
		"moving a pin":               {`UPDATE coordinator_started_work_items SET plan_pins = jsonb_set(plan_pins, '{0,revision}', '3')`, immutable},
		"changing depends_on":        {`UPDATE coordinator_started_work_items SET depends_on = '{}'`, immutable},
		"changing the Work Item":     {`UPDATE coordinator_started_work_items SET work_item_id = 'unlinked-1'`, immutable},
		"changing the content":       {`UPDATE coordinator_started_work_items SET content_sha256 = repeat('b', 64)`, immutable},
		"changing the labels":        {`UPDATE work_item_issue_parents SET labels = '{}'`, "work_item_issue_parents records are immutable"},
		"deleting the parent":        {`DELETE FROM work_item_issue_parents`, "work_item_issue_parents records are immutable"},
		"deleting a link":            {`DELETE FROM coordinator_started_work_items`, immutable},
		"a link without a Work Item": {strings.Replace(insert("", ""), "'unlinked-1'", "NULL", 1), "work_item_id"},
		"a link of no Work Item":     {strings.Replace(insert("", ""), "'unlinked-1'", "'started-9'", 1), "coordinator_started_work_items_work_item_fkey"},
		"a second source":            {strings.Replace(insert("", ""), "'unlinked-1'", "'started-1'", 1), "coordinator_started_work_items_work_item_key"},
		"its source as its own":      {strings.Replace(insert("", ""), "'unlinked-1'", "'"+source.ID+"'", 1), "coordinator_started_work_items_started_check"},
		"content that is no digest":  {strings.Replace(insert("", ""), "repeat('a', 64)", "'a'", 1), "coordinator_started_work_items_content_check"},
		"depending on its own key":   {insert(", depends_on", ", '{S1,S9}'"), "coordinator_started_work_items_depends_on_check"},
		"depending on an empty key":  {insert(", depends_on", `, '{""}'`), "coordinator_started_work_items_depends_on_check"},
		"depending on too many keys": {insert(", depends_on", ", array_fill('K'::text, ARRAY[101])"), "coordinator_started_work_items_depends_on_check"},
		"a NULL depends_on":          {insert(", depends_on", ", NULL"), "depends_on"},
		"pins that are no array":     {insert(", plan_pins", ", '{}'"), "coordinator_started_work_items_plan_pins_check"},
	} {
		if _, err := pool.Exec(t.Context(), test.statement); err == nil || !strings.Contains(err.Error(), test.reason) {
			t.Errorf("%s error = %v, want the table to reject it with %q", change, err, test.reason)
		}
	}
	got, err := repositories.StartedWorkItems.Get(t.Context(), source.ID, "S1")
	if err != nil || !reflect.DeepEqual(got.Pins, pins) {
		t.Errorf("Get() = (%+v, %v), want the pins %+v unchanged", got, err, pins)
	}
}
