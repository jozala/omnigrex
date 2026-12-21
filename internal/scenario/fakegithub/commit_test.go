package fakegithub_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// commitChange and commitRead are what GitHub's single commit endpoint
// answers for a commit: its message, its parents, and the files it
// changes from its first parent.
type commitChange struct {
	Filename         string `json:"filename"`
	Status           string `json:"status"`
	PreviousFilename string `json:"previous_filename,omitempty"`
}

type commitRead struct {
	SHA     string
	Message string
	Parents []string
	Files   []commitChange
}

// readCommit reads the commit sha through the single commit endpoint.
func readCommit(fixture *fixture, sha string) commitRead {
	fixture.t.Helper()
	var answer struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
		Files []commitChange `json:"files"`
	}
	fixture.call(http.MethodGet, path("/commits/"+sha), nil, &answer)
	read := commitRead{SHA: answer.SHA, Message: answer.Commit.Message, Files: answer.Files}
	for _, parent := range answer.Parents {
		read.Parents = append(read.Parents, parent.SHA)
	}
	return read
}

// A commit reads with its message, its parent, and the files it changes
// from it, as GitHub's single commit endpoint answers: added, modified, removed, and a
// file moved unchanged as renamed, with the path it came from.
func TestACommitReadsWithItsParentAndChangedFiles(t *testing.T) {
	fixture := newFixture(t)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	base := fixture.fake.DefaultBranchHead()
	first, err := fixture.fake.PushBranch(bob, "notes", map[string]string{"README.md": "widgets!\n", "docs/notes.md": "Notes.\n"})
	fixture.must(err)
	read := readCommit(fixture, first)
	want := commitRead{SHA: first, Message: "Update notes", Parents: []string{base}, Files: []commitChange{
		{Filename: "README.md", Status: "modified"},
		{Filename: "docs/notes.md", Status: "added"},
	}}
	if fmt.Sprint(read) != fmt.Sprint(want) {
		t.Errorf("the commit endpoint = %+v, want %+v", read, want)
	}

	if _, err := fixture.fake.RenameFile(bob, "notes", "docs/notes.md", "docs/notes.md"); err == nil {
		t.Error("RenameFile() onto the same path succeeded")
	}
	moved, err := fixture.fake.RenameFile(bob, "notes", "docs/notes.md", "docs/plan.md")
	fixture.must(err)
	read = readCommit(fixture, moved)
	want = commitRead{SHA: moved, Parents: []string{first}, Files: []commitChange{
		{Filename: "docs/plan.md", Status: "renamed", PreviousFilename: "docs/notes.md"},
	}}
	if fmt.Sprint(read) != fmt.Sprint(want) {
		t.Errorf("the commit endpoint of the move = %+v, want %+v", read, want)
	}
	if head, _ := fixture.fake.Branch("notes"); head != moved {
		t.Errorf("branch notes = %s, want the move %s", head, moved)
	}
}

// A human pushes a commit with a message of their choosing, and merges
// one branch into another with a merge commit on two parents, the branch's
// head first, which changes from its first parent what the other branch
// brought; the comparison counts the commits of both parents.
func TestAHumanPushesACommitWithItsMessageAndMergesABranch(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	base := fixture.fake.DefaultBranchHead()
	topic, err := fixture.fake.PushCommit(bob, "topic", "Add the plan for #1", map[string]string{"docs/plan.md": "Plan.\n"})
	fixture.must(err)
	read := readCommit(fixture, topic)
	if read.Message != "Add the plan for #1" {
		t.Errorf("the commit endpoint.Message = %q, want the pushed message", read.Message)
	}
	if _, found := fixture.fake.CommitMessage(topic); found {
		t.Error("CommitMessage() found a message for a commit no App wrote through the contents API")
	}

	_, err = fixture.fake.PushBranch(bob, "side", map[string]string{"NOTES.md": "Notes.\n"})
	fixture.must(err)
	fixture.must(fixture.fake.ResetBranch(bob, "side", base))
	if _, err := fixture.fake.MergeBranch(bob, "side", "side", "Merge"); err == nil {
		t.Error("MergeBranch() of a branch into itself succeeded")
	}
	merge, err := fixture.fake.MergeBranch(bob, "side", "topic", "Merge topic")
	fixture.must(err)
	read = readCommit(fixture, merge)
	want := commitRead{SHA: merge, Message: "Merge topic", Parents: []string{base, topic}, Files: []commitChange{
		{Filename: "docs/plan.md", Status: "added"},
	}}
	if fmt.Sprint(read) != fmt.Sprint(want) {
		t.Errorf("the commit endpoint of the merge = %+v, want %+v", read, want)
	}
	behind, err := fixture.client.CommitsBehind(ctx, fixture.token, owner, repository, merge, base)
	fixture.must(err)
	if behind != 2 {
		t.Errorf("CommitsBehind(merge, main) = %d, want 2: the merge and the commit of topic", behind)
	}
}

// A human resets a branch to any commit, such as the default branch's head,
// and then pushes onto it from there.
func TestAHumanResetsABranchToAnotherCommit(t *testing.T) {
	fixture := newFixture(t)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	base := fixture.fake.DefaultBranchHead()
	_, err := fixture.fake.PushBranch(bob, "notes", map[string]string{"docs/notes.md": "Notes.\n"})
	fixture.must(err)
	if err := fixture.fake.ResetBranch(bob, "missing", base); err == nil {
		t.Error("ResetBranch() of a missing branch succeeded")
	}
	if err := fixture.fake.ResetBranch(bob, "notes", "0123456789abcdef0123456789abcdef01234567"); err == nil {
		t.Error("ResetBranch() to an unknown commit succeeded")
	}
	fixture.must(fixture.fake.ResetBranch(bob, "notes", base))
	if head, _ := fixture.fake.Branch("notes"); head != base {
		t.Errorf("branch notes = %s, want the reset to %s", head, base)
	}
	next, err := fixture.fake.PushBranch(bob, "notes", map[string]string{"docs/other.md": "Other.\n"})
	fixture.must(err)
	read := readCommit(fixture, next)
	if len(read.Parents) != 1 || read.Parents[0] != base || len(read.Files) != 1 || read.Files[0].Filename != "docs/other.md" {
		t.Errorf("the commit after the reset = %+v, want one file on %s", read, base)
	}
}
