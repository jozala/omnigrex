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

// Any recorded migration with a legacy version and name is legacy history,
// whatever its checksum, including a legacy build that never shipped; only the
// exact embedded migration of that version is not.
func TestLegacyHistoryIsRecognizedWhateverItsChecksum(t *testing.T) {
	expected, err := discover(Files)
	if err != nil {
		t.Fatal(err)
	}
	clean := expected[0]
	unshipped := sha256.Sum256([]byte("an unshipped legacy build"))
	for name, history := range map[string][]recordedMigration{
		"unshipped legacy baseline":            {{version: 1, name: "baseline", checksum: unshipped[:]}},
		"clean baseline then unshipped legacy": {{version: clean.version, name: clean.name, checksum: clean.checksum[:]}, {version: 6, name: "planning", checksum: unshipped[:]}},
		"unshipped last legacy migration":      {{version: 13, name: "turn_requests_and_result_receipts", checksum: unshipped[:]}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, allowPending := range []bool{true, false} {
				if err := compareHistory(history, expected, allowPending); !errors.Is(err, ErrLegacyMigrationHistory) {
					t.Fatalf("compareHistory(allowPending=%v) error = %v, want ErrLegacyMigrationHistory", allowPending, err)
				}
			}
		})
	}
	if err := compareHistory([]recordedMigration{{version: clean.version, name: clean.name, checksum: clean.checksum[:]}}, expected, false); err != nil {
		t.Fatalf("compareHistory(clean baseline) error = %v", err)
	}
	other := sha256.Sum256([]byte("another release"))
	err = compareHistory([]recordedMigration{{version: 2, name: "coordinator", checksum: other[:]}}, expected, true)
	if err == nil || errors.Is(err, ErrLegacyMigrationHistory) {
		t.Fatalf("compareHistory(unknown non-legacy migration) error = %v, want a history mismatch that is not legacy", err)
	}
}
