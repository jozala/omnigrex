package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
)

// countedReads count what is read, and fail each thing the first time.
type countedReads struct {
	integration.Reads
	times map[string]int
}

func (reads countedReads) read(what string) error {
	if reads.times[what]++; reads.times[what] == 1 {
		return errors.New("GitHub is down")
	}
	return nil
}

func (reads countedReads) DefaultBranchCommit(context.Context) (string, error) {
	return "c1", reads.read("commit")
}

func (reads countedReads) ListDirectoryFiles(_ context.Context, directory, commit string) ([]string, error) {
	return []string{directory}, reads.read("directory " + directory + commit)
}

func (reads countedReads) FetchFile(_ context.Context, path, commit string) ([]byte, error) {
	return []byte(path), reads.read("file " + path + commit)
}

func (reads countedReads) ChangeProposal(_ context.Context, reference json.RawMessage) (integration.ChangeProposal, error) {
	return integration.ChangeProposal{Head: string(reference)}, reads.read("Change Proposal " + string(reference))
}

func (reads countedReads) Branch(context.Context) (integration.Branch, error) {
	return integration.Branch{Head: "c2"}, reads.read("branch")
}

// Each thing is read until it was read once, and is another one than its like.
func TestReadingOnceReadsAgainOnlyWhatFailed(t *testing.T) {
	counted := countedReads{times: map[string]int{}}
	reads := readingOnce(counted)
	check := func(what, got, want string, err error, round int) {
		t.Helper()
		if (err != nil) != (round == 0) || err == nil && got != want {
			t.Errorf("round %d of %s = %q, %v, want %q after the first failure", round, what, got, err, want)
		}
	}
	for round := range 4 {
		commit, err := reads.DefaultBranchCommit(t.Context())
		check("the default branch", commit, "c1", err, round)
		branch, err := reads.Branch(t.Context())
		check("the branch", branch.Head, "c2", err, round)
		for _, name := range []string{"a", "b"} {
			files, err := reads.ListDirectoryFiles(t.Context(), name, "c1")
			check("a directory", append(files, "")[0], name, err, round)
			file, err := reads.FetchFile(t.Context(), name, "c1")
			check("a file", string(file), name, err, round)
			proposal, err := reads.ChangeProposal(t.Context(), json.RawMessage(name))
			check("a Change Proposal", proposal.Head, name, err, round)
		}
	}
	for what, times := range counted.times {
		if times != 2 {
			t.Errorf("%s was read %d times, want once after its failure", what, times)
		}
	}
	if len(counted.times) != 8 {
		t.Errorf("read %v, want 8 things", counted.times)
	}
}
