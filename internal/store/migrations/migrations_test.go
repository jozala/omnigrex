package migrations

import (
	"crypto/sha256"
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

// A recorded history is accepted only when it starts with exactly the
// embedded baseline: any other first migration, whatever its version, name,
// or checksum, is the history of an earlier baseline.
func TestOnlyTheEmbeddedBaselineStartsAnAcceptedHistory(t *testing.T) {
	expected, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	other := sha256.Sum256([]byte("another baseline"))
	for name, history := range map[string][]recordedMigration{
		"another baseline":                   {{version: 1, name: "baseline", checksum: other[:]}},
		"another baseline and its followers": {{version: 1, name: "baseline", checksum: other[:]}, {version: 2, name: "stage_output", checksum: other[:]}},
		"unsquashed history":                 {{version: 1, name: "bootstrap", checksum: other[:]}, {version: 23, name: "runtime_oom_evidence", checksum: other[:]}},
		"history without its baseline":       {{version: 13, name: "state_times", checksum: other[:]}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, allowPending := range []bool{true, false} {
				if err := compareHistory(history, expected, true, allowPending); !errors.Is(err, ErrLegacyMigrationHistory) {
					t.Fatalf("compareHistory(allowPending=%v) error = %v, want ErrLegacyMigrationHistory", allowPending, err)
				}
			}
		})
	}
	var applied []recordedMigration
	for _, migration := range expected {
		applied = append(applied, recordedMigration{version: migration.version, name: migration.name, checksum: migration.checksum[:]})
	}
	if err := compareHistory(applied, expected, true, false); err != nil {
		t.Fatalf("compareHistory(clean baseline and the forward migrations) error = %v", err)
	}
	unknown := append(applied, recordedMigration{version: int64(len(applied) + 1), name: "unknown", checksum: other[:]})
	if err := compareHistory(unknown, expected, true, true); err == nil || errors.Is(err, ErrLegacyMigrationHistory) {
		t.Fatalf("compareHistory(unknown migration after the clean baseline) error = %v, want a history mismatch that is not legacy", err)
	}
}

// A forward migration that changed after it was applied is refused, and it is
// no earlier baseline, whose remedy is a fresh installation.
func TestAChangedForwardMigrationIsAMismatch(t *testing.T) {
	expected := []migration{
		{version: 1, name: "baseline", checksum: sha256.Sum256([]byte("baseline"))},
		{version: 2, name: "forward", checksum: sha256.Sum256([]byte("forward"))},
	}
	changed := sha256.Sum256([]byte("changed"))
	applied := recordedMigration{version: 1, name: "baseline", checksum: expected[0].checksum[:]}
	for name, recorded := range map[string]recordedMigration{
		"checksum": {version: 2, name: "forward", checksum: changed[:]},
		"name":     {version: 2, name: "renamed", checksum: expected[1].checksum[:]},
		"version":  {version: 3, name: "forward", checksum: expected[1].checksum[:]},
	} {
		t.Run(name, func(t *testing.T) {
			for _, allowPending := range []bool{true, false} {
				err := compareHistory([]recordedMigration{applied, recorded}, expected, true, allowPending)
				if err == nil || errors.Is(err, ErrLegacyMigrationHistory) {
					t.Fatalf("compareHistory(allowPending=%v) error = %v, want a history mismatch that is not legacy", allowPending, err)
				}
			}
		})
	}
}

// An existing schema with an empty recorded history is an earlier database;
// an empty database is a fresh install with every migration pending.
func TestExistingSchemaWithEmptyHistoryIsLegacy(t *testing.T) {
	expected, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	for _, allowPending := range []bool{true, false} {
		if err := compareHistory(nil, expected, true, allowPending); !errors.Is(err, ErrLegacyMigrationHistory) {
			t.Fatalf("compareHistory(empty history beside a schema, allowPending=%v) error = %v, want ErrLegacyMigrationHistory", allowPending, err)
		}
	}
	if err := compareHistory(nil, expected, false, true); err != nil {
		t.Fatalf("compareHistory(fresh database) error = %v, want every migration pending", err)
	}
}
