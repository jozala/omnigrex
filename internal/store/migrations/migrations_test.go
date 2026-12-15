package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"testing/fstest"
)

func TestDiscoverOrdersMigrationsByVersion(t *testing.T) {
	files := fstest.MapFS{"000010_tenth.sql": {Data: []byte("SELECT 10;")}, "000002_second.sql": {Data: []byte("SELECT 2;")}, "README.md": {Data: []byte("not a migration")}}
	got, err := discover(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].version != 2 || got[0].name != "second" || got[1].version != 10 || got[1].name != "tenth" {
		t.Fatalf("migration order = %#v", got)
	}
}

func TestDiscoverHashesExactMigrationContents(t *testing.T) {
	for _, content := range []string{"SELECT 2;", "SELECT 2;\n"} {
		got, err := discover(fstest.MapFS{"000001_first.sql": {Data: []byte(content)}})
		if err != nil {
			t.Fatal(err)
		}
		if got[0].checksum != sha256.Sum256([]byte(content)) {
			t.Fatalf("incorrect checksum for %q", content)
		}
	}
}

func TestDiscoverRejectsInvalidMigrationNamesAndDuplicateVersions(t *testing.T) {
	for name, files := range map[string]fstest.MapFS{
		"invalid":   {"migration.sql": {Data: []byte("SELECT 1;")}},
		"zero":      {"000000_zero.sql": {Data: []byte("SELECT 1;")}},
		"duplicate": {"000001_first.sql": {Data: []byte("SELECT 1;")}, "000001_duplicate.sql": {Data: []byte("SELECT 2;")}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := discover(files); err == nil {
				t.Fatal("invalid migration set was accepted")
			}
		})
	}
}

func TestEmbeddedMigrationsCanBeDiscovered(t *testing.T) {
	if _, err := discover(Files); err != nil {
		t.Fatalf("embedded migrations prevent orchestrator startup: %v", err)
	}
}

// Any recorded migration with a legacy version and name is legacy history,
// whatever its checksum, including a legacy build that never shipped; only the
// exact embedded migration of that version is not. Version 1 shares its name
// with the clean baseline: an unshipped version-1 baseline is legacy beside the
// legacy schema and a changed clean baseline otherwise.
func TestLegacyHistoryIsRecognizedWhateverItsChecksum(t *testing.T) {
	expected, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	clean := expected[0]
	unshipped := sha256.Sum256([]byte("an unshipped legacy build"))
	shippedBaseline, err := hex.DecodeString(legacyBaselineChecksum)
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		history      []recordedMigration
		legacySchema bool
	}{
		"shipped legacy baseline":                        {history: []recordedMigration{{version: 1, name: "baseline", checksum: shippedBaseline}}},
		"unshipped legacy baseline beside legacy schema": {history: []recordedMigration{{version: 1, name: "baseline", checksum: unshipped[:]}}, legacySchema: true},
		"clean baseline then unshipped legacy":           {history: []recordedMigration{{version: clean.version, name: clean.name, checksum: clean.checksum[:]}, {version: 6, name: "planning", checksum: unshipped[:]}}},
		"unshipped last legacy migration":                {history: []recordedMigration{{version: 13, name: "turn_requests_and_result_receipts", checksum: unshipped[:]}}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, allowPending := range []bool{true, false} {
				if err := compareHistory(test.history, expected, test.legacySchema, allowPending); !errors.Is(err, ErrLegacyMigrationHistory) {
					t.Fatalf("compareHistory(allowPending=%v) error = %v, want ErrLegacyMigrationHistory", allowPending, err)
				}
			}
		})
	}
	var applied []recordedMigration
	for _, migration := range expected {
		applied = append(applied, recordedMigration{version: migration.version, name: migration.name, checksum: migration.checksum[:]})
	}
	if err := compareHistory(applied, expected, false, false); err != nil {
		t.Fatalf("compareHistory(clean baseline and the forward migrations) error = %v", err)
	}
	for name, history := range map[string][]recordedMigration{
		"changed clean baseline":       {{version: 1, name: "baseline", checksum: unshipped[:]}},
		"unknown non-legacy migration": {{version: clean.version, name: clean.name, checksum: clean.checksum[:]}, {version: 2, name: "coordinator", checksum: unshipped[:]}},
	} {
		if err := compareHistory(history, expected, false, true); err == nil || errors.Is(err, ErrLegacyMigrationHistory) {
			t.Fatalf("compareHistory(%s) error = %v, want a history mismatch that is not legacy", name, err)
		}
	}
}

// A legacy schema makes any recorded history legacy, not only the
// post-squash chain: a database migrated before the legacy chain was squashed
// records 000001_bootstrap.sql and later versions with other names beside
// the Workflow schema, and gets the fresh-install error rather than an
// unknown-migration or changed-baseline report.
func TestLegacySchemaMakesAnyRecordedHistoryLegacy(t *testing.T) {
	expected, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	checksum := func(name string) []byte {
		sum := sha256.Sum256([]byte(name))
		return sum[:]
	}
	preSquash := []recordedMigration{
		{version: 1, name: "bootstrap", checksum: checksum("bootstrap")},
		{version: 2, name: "normalized_events", checksum: checksum("normalized_events")},
		{version: 23, name: "runtime_oom_evidence", checksum: checksum("runtime_oom_evidence")},
	}
	for name, history := range map[string][]recordedMigration{
		"pre-squash bootstrap only":  preSquash[:1],
		"pre-squash partial history": preSquash,
	} {
		t.Run(name, func(t *testing.T) {
			for _, allowPending := range []bool{true, false} {
				if err := compareHistory(history, expected, true, allowPending); !errors.Is(err, ErrLegacyMigrationHistory) {
					t.Fatalf("compareHistory(allowPending=%v) beside the legacy schema error = %v, want ErrLegacyMigrationHistory", allowPending, err)
				}
			}
		})
	}
}

// The legacy schema is legacy even with an empty recorded history; an empty
// database without it is a fresh install with every migration pending.
func TestLegacySchemaWithEmptyHistoryIsLegacy(t *testing.T) {
	expected, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	for _, allowPending := range []bool{true, false} {
		if err := compareHistory(nil, expected, true, allowPending); !errors.Is(err, ErrLegacyMigrationHistory) {
			t.Fatalf("compareHistory(empty history beside the legacy schema, allowPending=%v) error = %v, want ErrLegacyMigrationHistory", allowPending, err)
		}
	}
	if err := compareHistory(nil, expected, false, true); err != nil {
		t.Fatalf("compareHistory(fresh database) error = %v, want every migration pending", err)
	}
}
