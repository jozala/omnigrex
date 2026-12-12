package scenario_test

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
)

// Golden transcripts live in <dir>/<scenario>.golden; F0b records them under
// testdata/baseline/ with AssertGolden and the -scenario.update flag. The
// flag is namespaced: the scenario package registers no generic -update.

func TestGoldenMismatchFailsWithAReadableDiff(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "activation-to-pr.golden")
	if err := os.WriteFile(path, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := scenario.CheckGolden(directory, "activation-to-pr", []byte("alpha\nBETA\ngamma\n"), false)
	if err == nil {
		t.Fatal("CheckGolden() accepted a transcript that differs from the golden")
	}
	message := err.Error()
	for _, want := range []string{path, "-beta", "+BETA", "-scenario.update"} {
		if !strings.Contains(message, want) {
			t.Errorf("mismatch error does not contain %q:\n%s", want, message)
		}
	}
	if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "alpha\nbeta\ngamma\n" {
		t.Fatalf("golden after a failed comparison = %q (%v), want it unchanged", got, readErr)
	}

	if err := scenario.CheckGolden(directory, "activation-to-pr", []byte("alpha\nbeta\ngamma\n"), false); err != nil {
		t.Fatalf("CheckGolden() of an equal transcript error = %v", err)
	}
}

func TestGoldenUpdateRewritesTheBaseline(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "testdata", "baseline")

	err := scenario.CheckGolden(directory, "duplicate-binding-delivery", []byte("first\n"), false)
	if err == nil || !strings.Contains(err.Error(), "-scenario.update") {
		t.Fatalf("CheckGolden() without a golden error = %v, want a failure naming -scenario.update", err)
	}
	if _, statErr := os.Stat(filepath.Join(directory, "duplicate-binding-delivery.golden")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("a comparison without -scenario.update created the golden: %v", statErr)
	}

	for _, transcript := range []string{"first\n", "second\n"} {
		if err := scenario.CheckGolden(directory, "duplicate-binding-delivery", []byte(transcript), true); err != nil {
			t.Fatalf("CheckGolden(update) error = %v", err)
		}
		got, err := os.ReadFile(filepath.Join(directory, "duplicate-binding-delivery.golden"))
		if err != nil || string(got) != transcript {
			t.Fatalf("golden after update = %q (%v), want %q", got, err, transcript)
		}
		if err := scenario.CheckGolden(directory, "duplicate-binding-delivery", []byte(transcript), false); err != nil {
			t.Fatalf("CheckGolden() after update error = %v", err)
		}
	}
}

func TestAssertGoldenIsControlledByTheUpdateFlag(t *testing.T) {
	if generic := flag.Lookup("update"); generic != nil {
		t.Fatalf("a generic -update flag is registered (%q); the scenario update flag must be namespaced", generic.Usage)
	}
	update := flag.Lookup("scenario.update")
	if update == nil {
		t.Fatal("the scenario package registers no -scenario.update flag")
	}
	if update.DefValue != "false" {
		t.Fatalf("-scenario.update defaults to %q, want false", update.DefValue)
	}
	previous := update.Value.String()
	t.Cleanup(func() { _ = flag.Set("scenario.update", previous) })

	// AssertGolden resolves testdata/baseline from the test's working
	// directory, which is the package directory under go test.
	t.Chdir(t.TempDir())
	if err := flag.Set("scenario.update", "true"); err != nil {
		t.Fatal(err)
	}
	scenario.AssertGolden(t, "review-approve", []byte("recorded\n"))
	got, err := os.ReadFile(filepath.Join("testdata", "baseline", "review-approve.golden"))
	if err != nil || string(got) != "recorded\n" {
		t.Fatalf("golden written under -scenario.update = %q (%v), want the transcript", got, err)
	}
	if err := flag.Set("scenario.update", "false"); err != nil {
		t.Fatal(err)
	}
	scenario.AssertGolden(t, "review-approve", []byte("recorded\n"))
}
