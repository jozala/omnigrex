package fakegithub_test

import (
	"context"
	"fmt"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// A commit reads with its parent and the files it changes from it, as
// GitHub's single commit endpoint answers: added, modified, removed, and a
// file moved unchanged as renamed, with the path it came from.
func TestACommitReadsWithItsParentAndChangedFiles(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	base := fixture.fake.DefaultBranchHead()
	first, err := fixture.fake.PushBranch(bob, "notes", map[string]string{"README.md": "widgets!\n", "docs/notes.md": "Notes.\n"})
	fixture.must(err)
	read, err := fixture.client.GetCommit(ctx, fixture.token, owner, repository, first)
	fixture.must(err)
	want := githubapi.Commit{SHA: first, Parents: []string{base}, Files: []githubapi.CommitChange{
		{Filename: "README.md", Status: githubapi.PullRequestFileModified},
		{Filename: "docs/notes.md", Status: githubapi.PullRequestFileAdded},
	}}
	if fmt.Sprint(read) != fmt.Sprint(want) {
		t.Errorf("GetCommit() = %+v, want %+v", read, want)
	}

	if _, err := fixture.fake.RenameFile(bob, "notes", "docs/notes.md", "docs/notes.md"); err == nil {
		t.Error("RenameFile() onto the same path succeeded")
	}
	moved, err := fixture.fake.RenameFile(bob, "notes", "docs/notes.md", "docs/plan.md")
	fixture.must(err)
	read, err = fixture.client.GetCommit(ctx, fixture.token, owner, repository, moved)
	fixture.must(err)
	want = githubapi.Commit{SHA: moved, Parents: []string{first}, Files: []githubapi.CommitChange{
		{Filename: "docs/plan.md", Status: githubapi.PullRequestFileRenamed, PreviousFilename: "docs/notes.md"},
	}}
	if fmt.Sprint(read) != fmt.Sprint(want) {
		t.Errorf("GetCommit() of the move = %+v, want %+v", read, want)
	}
	if head, _ := fixture.fake.Branch("notes"); head != moved {
		t.Errorf("branch notes = %s, want the move %s", head, moved)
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
	read, err := fixture.client.GetCommit(context.Background(), fixture.token, owner, repository, next)
	fixture.must(err)
	if len(read.Parents) != 1 || read.Parents[0] != base || len(read.Files) != 1 || read.Files[0].Filename != "docs/other.md" {
		t.Errorf("the commit after the reset = %+v, want one file on %s", read, base)
	}
}
