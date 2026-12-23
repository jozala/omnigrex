package store_test

// Phase-two slice F2e-3a (plan section 3.13: coordinator tables are
// provider-neutral; approved F2e-3 split, decisions 2 and 3, and decision 3
// of the F2e split: no GitHub-shaped field may remain in a coordinator table
// after V12): the coordinator's activations record no GitHub commit, check,
// review, or Pull Request of the provider's evaluation and evidence, only
// the provider's opaque state, checks_state and evidence_state. Plan 6.5
// edited the baseline in place, since no installation existed before M5;
// later releases add forward migrations, which these checks read too.

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/store/migrations"
)

func TestTheCoordinatorActivationsHoldOnlyTheProvidersOpaqueState(t *testing.T) {
	columns := tableColumns(t, embeddedMigrations(t), "coordinator_activations")
	for _, githubShaped := range []string{"checks_base_sha", "checks_test_merge", "checks_required", "review_watermark", "review_watermark_proposal"} {
		if slices.Contains(columns, githubShaped) {
			t.Errorf("coordinator_activations has the column %s, which the GitHub provider keeps in its opaque state", githubShaped)
		}
	}
	// A forward migration's columns are read too, such as M6's Stage output.
	for _, added := range []string{"outcome_output", "plan_revision", "investigated_commit"} {
		if !slices.Contains(columns, added) {
			t.Errorf("coordinator_activations has no column %s of the forward migrations; columns %q", added, columns)
		}
	}
	for _, opaque := range []string{"checks_state", "evidence_state"} {
		if !slices.Contains(columns, opaque) {
			t.Errorf("coordinator_activations has no column %s for the provider's opaque state; columns %q", opaque, columns)
		}
	}
}

// V12 (plan sections 3.11 and 3.13; decision 3 of the F2e split: no
// GitHub-shaped field may remain in a coordinator table after V12): an
// Attempt presents its states through its own Definition snapshot's
// indicators, so it records no presentation labels, and no coordinator
// table has a column of a GitHub label, Issue, Pull Request, review,
// installation, or check run, nor a constraint on one. A Work Item's
// repository is the core's own (M8 slice S1, UI-Q3), and its Linked Issue is
// a row of work_item_linked_issues (UI-Q15).
func TestNoCoordinatorTableHoldsAGitHubShapedColumn(t *testing.T) {
	schema := embeddedMigrations(t)
	tables := regexp.MustCompile(`(?m)^CREATE TABLE public\.(coordinator_[a-z_]+) \(`).FindAllStringSubmatch(schema, -1)
	if len(tables) < 8 {
		t.Fatalf("the migrations create %d coordinator tables, want every one of them read", len(tables))
	}
	githubShaped := regexp.MustCompile(`label|github|issue|pull_request|review|installation|check_run|ruleset|repository`)
	for _, table := range tables {
		for _, column := range tableColumns(t, schema, table[1]) {
			if githubShaped.MatchString(column) && table[1]+"."+column != "coordinator_work_items.repository_id" {
				t.Errorf("%s has the GitHub-shaped column %s", table[1], column)
			}
		}
	}
	for _, removed := range []string{"completed_label", "handoff_label", "coordinator_attempts_labels_check"} {
		if strings.Contains(schema, removed) {
			t.Errorf("the migrations still name %s, which V12 removes with the Attempt's presentation labels", removed)
		}
	}
}

// embeddedMigrations returns the SQL of every embedded migration, in
// version order: the baseline and the forward migrations after it.
func embeddedMigrations(t *testing.T) string {
	t.Helper()
	names, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil || len(names) == 0 {
		t.Fatalf("read the embedded migrations: %v", err)
	}
	slices.Sort(names)
	var schema strings.Builder
	for _, name := range names {
		content, err := fs.ReadFile(migrations.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		schema.Write(content)
		schema.WriteString("\n")
	}
	return schema.String()
}

// tableColumns returns the column names of table in schema: those of its
// CREATE TABLE and those that an ALTER TABLE adds.
func tableColumns(t *testing.T, schema, table string) []string {
	t.Helper()
	start := strings.Index(schema, "CREATE TABLE public."+table+" (")
	if start < 0 {
		t.Fatalf("the migrations create no table %s", table)
	}
	body := schema[start:]
	body = body[:strings.Index(body, "\n);")]
	column := regexp.MustCompile(`^    ("?[a-z_]+"?) `)
	var columns []string
	for _, line := range strings.Split(body, "\n")[1:] {
		if strings.HasPrefix(line, "    CONSTRAINT ") || strings.HasPrefix(line, "    --") {
			continue
		}
		if match := column.FindStringSubmatch(line); match != nil {
			columns = append(columns, strings.Trim(match[1], `"`))
		}
	}
	if len(columns) == 0 {
		t.Fatalf("no column of %s was read", table)
	}
	alter := regexp.MustCompile(`(?s)ALTER TABLE public\.` + table + `\s([^;]*);`)
	added := regexp.MustCompile(`ADD COLUMN ("?[a-z_]+"?) `)
	for _, statement := range alter.FindAllStringSubmatch(schema, -1) {
		for _, match := range added.FindAllStringSubmatch(statement[1], -1) {
			columns = append(columns, strings.Trim(match[1], `"`))
		}
	}
	return columns
}
