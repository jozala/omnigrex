package scenario

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// update rewrites golden transcripts instead of comparing them. Its name is
// namespaced, so it never collides with another package's test flags.
var update = flag.Bool("scenario.update", false, "rewrite scenario golden transcripts instead of comparing them")

// baselineDirectory holds the golden transcripts, relative to the package
// directory that go test runs in.
var baselineDirectory = filepath.Join("testdata", "baseline")

// CheckGolden compares transcript with <dir>/<name>.golden and returns a
// readable line diff on mismatch. With update it writes the golden instead.
func CheckGolden(dir, name string, transcript []byte, update bool) error {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Clean(name) {
		return fmt.Errorf("scenario: invalid golden name %q", name)
	}
	path := filepath.Join(dir, name+".golden")
	if update {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("scenario: create golden directory: %w", err)
		}
		if err := os.WriteFile(path, transcript, 0o644); err != nil {
			return fmt.Errorf("scenario: write golden: %w", err)
		}
		return nil
	}
	golden, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("scenario: golden %s does not exist; run the test with -scenario.update to record it", path)
	}
	if err != nil {
		return fmt.Errorf("scenario: read golden: %w", err)
	}
	if bytes.Equal(golden, transcript) {
		return nil
	}
	return fmt.Errorf("scenario: transcript differs from golden %s (rerun with -scenario.update to accept it):\n--- golden\n+++ transcript\n%s",
		path, lineDiff(lines(golden), lines(transcript)))
}

// AssertGolden compares transcript with testdata/baseline/<name>.golden of
// the test's package, or rewrites it under -scenario.update.
func AssertGolden(t testing.TB, name string, transcript []byte) {
	t.Helper()
	if err := CheckGolden(baselineDirectory, name, transcript, *update); err != nil {
		t.Fatal(err)
	}
}

func lines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	return strings.SplitAfter(string(content), "\n")
}

// lineDiff renders the longest-common-subsequence diff of two line lists:
// unchanged lines start with a space, removed with -, and added with +.
func lineDiff(before, after []string) string {
	common := make([][]int, len(before)+1)
	for index := range common {
		common[index] = make([]int, len(after)+1)
	}
	for i := len(before) - 1; i >= 0; i-- {
		for j := len(after) - 1; j >= 0; j-- {
			if before[i] == after[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var out strings.Builder
	write := func(prefix, line string) {
		out.WriteString(prefix)
		out.WriteString(strings.TrimSuffix(line, "\n"))
		if !strings.HasSuffix(line, "\n") {
			out.WriteString(" (no newline at end)")
		}
		out.WriteString("\n")
	}
	i, j := 0, 0
	for i < len(before) || j < len(after) {
		switch {
		case i < len(before) && j < len(after) && before[i] == after[j]:
			write(" ", before[i])
			i, j = i+1, j+1
		case i < len(before) && (j == len(after) || common[i+1][j] >= common[i][j+1]):
			write("-", before[i])
			i++
		default:
			write("+", after[j])
			j++
		}
	}
	return out.String()
}
