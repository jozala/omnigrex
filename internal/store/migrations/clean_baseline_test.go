package migrations

import (
	"io/fs"
	"os"
	"strings"
	"testing"
)

// Phase-two plan sections 3.13 and 6.4 (F1b), decision Q21: phase two starts
// from one clean schema baseline with a fresh-install cutover. The embedded
// migrations start with that baseline, which also holds the configurable
// coordinator's tables, and later releases add forward-only migrations
// after it.
//
// Assumed API, written before it exists:
//
//	var ErrLegacyMigrationHistory error
//
// Run and Check classify a database whose recorded migration history
// contains any pre-F1b (legacy) migration with ErrLegacyMigrationHistory,
// before they apply or accept anything. Its message tells the operator that
// the cutover is a fresh install: there is no migration path from legacy
// data (Q1, Q21). The operator procedure itself is written in F2.
//
// testdata/legacy holds a byte-exact copy of the 13 migrations that the
// legacy coordinator shipped (tag phase2-legacy-baseline), so that a real
// legacy database can be produced after F1b deletes them.

// The embedded migrations start from that baseline; later releases add
// forward-only migrations after it, such as M6's Stage output (decision
// 0092), numbered in order.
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
	legacy, err := discover(legacyHistoryFixture(t))
	if err != nil || len(legacy) != 13 {
		t.Fatalf("legacy history fixture = %d migrations, %v; want the 13 pre-F1b migrations", len(legacy), err)
	}
	if embedded[0].checksum == legacy[0].checksum {
		t.Fatal("the clean baseline is byte-identical to the legacy baseline")
	}
}

func TestLegacyMigrationHistoryErrorNamesTheFreshInstallCutover(t *testing.T) {
	if ErrLegacyMigrationHistory == nil {
		t.Fatal("ErrLegacyMigrationHistory is nil")
	}
	if message := strings.ToLower(ErrLegacyMigrationHistory.Error()); !strings.Contains(message, "fresh install") {
		t.Fatalf("ErrLegacyMigrationHistory = %q, want it to name the fresh-install cutover", ErrLegacyMigrationHistory)
	}
}

// legacyHistoryFixture is the legacy migration set as the legacy migrator
// discovered it.
func legacyHistoryFixture(t testing.TB) fs.FS {
	t.Helper()
	files, err := fs.Sub(os.DirFS("testdata"), "legacy")
	if err != nil {
		t.Fatal(err)
	}
	return files
}
