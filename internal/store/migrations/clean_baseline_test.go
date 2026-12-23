package migrations

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

// Decisions 0084 and 0106 (UI-Q1): the release starts from one clean
// schema baseline with a fresh-install cutover, and later releases add
// forward-only migrations after it. Run and Check classify a database whose
// recorded history starts from another baseline with
// ErrLegacyMigrationHistory, before they apply or accept anything. Its
// message tells the operator that the cutover is a fresh install: there is
// no migration path from the earlier data.

func TestEmbeddedMigrationsStartFromTheCleanBaseline(t *testing.T) {
	embedded, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(embedded))
	for _, migration := range embedded {
		names = append(names, migration.name)
	}
	if len(embedded) == 0 || embedded[0].version != 1 || embedded[0].name != "baseline" {
		t.Fatalf("embedded migrations = %v, want 000001_baseline.sql first", names)
	}
	for index, migration := range embedded {
		if migration.version != int64(index+1) {
			t.Fatalf("embedded migrations = %v, want them numbered 1, 2, ... in order", names)
		}
	}
}

func TestLegacyMigrationHistoryErrorNamesTheFreshInstallCutover(t *testing.T) {
	if message := strings.ToLower(ErrLegacyMigrationHistory.Error()); !strings.Contains(message, "fresh install") {
		t.Fatalf("ErrLegacyMigrationHistory = %q, want it to name the fresh-install cutover", ErrLegacyMigrationHistory)
	}
}

// earlierBaselines are the migrations of earlier releases, cut down to the
// Work Item table of each and its versions and names: the legacy coordinator
// before its chain was squashed and after it, and the configurable
// coordinator, whose baseline has the name of the clean one.
var earlierBaselines = map[string]fs.FS{
	"unsquashed legacy coordinator": fstest.MapFS{
		"000001_bootstrap.sql": {Data: []byte(`CREATE TABLE workflows (id uuid PRIMARY KEY);`)},
	},
	"legacy coordinator": fstest.MapFS{
		"000001_baseline.sql":                     {Data: []byte(`CREATE TABLE workflows (id uuid PRIMARY KEY, status text);`)},
		"000002_subscription_prompt_evidence.sql": {Data: []byte(`ALTER TABLE workflows ADD COLUMN evidence text;`)},
	},
	"legacy coordinator, baseline only": fstest.MapFS{
		"000001_baseline.sql": {Data: []byte(`CREATE TABLE workflows (id uuid PRIMARY KEY, status text);`)},
	},
	"configurable coordinator with opaque subjects": fstest.MapFS{
		"000001_baseline.sql":     {Data: []byte(`CREATE TABLE coordinator_work_items (id text PRIMARY KEY, subject jsonb NOT NULL);`)},
		"000002_stage_output.sql": {Data: []byte(`ALTER TABLE coordinator_work_items ADD COLUMN output text;`)},
	},
}
