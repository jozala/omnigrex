package fakegithub_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// A blob holds its content by its Git blob SHA, from base64 or utf-8, and
// an unknown encoding is refused.
func TestAnAppCreatesABlob(t *testing.T) {
	fixture := newFixture(t)
	var blob struct {
		SHA string `json:"sha"`
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/blobs"), map[string]string{"content": "UGxhbi4K", "encoding": "base64"}, &blob); status != http.StatusCreated ||
		blob.SHA != githubapi.BlobSHA([]byte("Plan.\n")) {
		t.Errorf("base64 blob = HTTP %d, %s, want 201 with the blob SHA of the content", status, blob.SHA)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/blobs"), map[string]string{"content": "Plan.\n"}, &blob); status != http.StatusCreated ||
		blob.SHA != githubapi.BlobSHA([]byte("Plan.\n")) {
		t.Errorf("utf-8 blob = HTTP %d, %s, want the same blob", status, blob.SHA)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/blobs"), map[string]string{"content": "x", "encoding": "rot13"}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("blob of an unknown encoding = HTTP %d, want 422", status)
	}
}

// A tree is its base tree with the blob entries the request sets; an
// unknown base tree or blob is refused, and so is a file that would share
// its name with a directory.
func TestAnAppCreatesATreeOnABaseTree(t *testing.T) {
	fixture := newFixture(t)
	var parent struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	fixture.call(http.MethodGet, path("/git/commits/"+fixture.fake.DefaultBranchHead()), nil, &parent)
	var blob, tree struct {
		SHA string `json:"sha"`
	}
	fixture.call(http.MethodPost, path("/git/blobs"), map[string]string{"content": "Plan.\n"}, &blob)
	entry := func(sha string) []map[string]string {
		return []map[string]string{{"path": "docs/plan.md", "mode": "100644", "type": "blob", "sha": sha}}
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/trees"), map[string]any{"base_tree": parent.Tree.SHA, "tree": entry(blob.SHA)}, &tree); status != http.StatusCreated || tree.SHA == "" || tree.SHA == parent.Tree.SHA {
		t.Fatalf("tree = HTTP %d, %q, want 201 with a new tree", status, tree.SHA)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/trees"), map[string]any{"base_tree": blob.SHA, "tree": entry(blob.SHA)}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("tree on an unknown base tree = HTTP %d, want 422", status)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/trees"), map[string]any{"base_tree": parent.Tree.SHA, "tree": entry(parent.Tree.SHA)}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("tree with an unknown blob = HTTP %d, want 422", status)
	}
	// git holds no file and directory of one name: README.md is a file of
	// the base tree, and .omnigrex/team a directory.
	for _, conflicting := range []string{"README.md/plan.md", ".omnigrex/team"} {
		_, err := fixture.client.CreateFileCommit(context.Background(), fixture.token, owner, repository, githubapi.CommitFileRequest{
			Parent: fixture.fake.DefaultBranchHead(), Path: conflicting, Message: "Add the plan", Content: []byte("Plan.\n"),
		})
		var refused *githubapi.APIError
		if !errors.As(err, &refused) || refused.StatusCode != http.StatusUnprocessableEntity || !strings.HasPrefix(refused.Message, "GitError") {
			t.Errorf("commit of %s: error = %v, want 422 GitError", conflicting, err)
		}
	}
}

// A commit created through the git data API holds its parent's files with
// the written file, carries its message, and reaches no branch, so no push
// is recorded until a branch points at it.
func TestAnAppCreatesACommitThatNoBranchReaches(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	base := fixture.fake.DefaultBranchHead()
	before := len(fixture.fake.Mutations())
	commit, err := fixture.client.CreateFileCommit(ctx, fixture.token, owner, repository, githubapi.CommitFileRequest{
		Parent: base, Path: "docs/plan.md", Message: "Add the plan for #1", Content: []byte("Plan.\n"),
	})
	fixture.must(err)
	read := readCommit(fixture, commit)
	if read.Message != "Add the plan for #1" || len(read.Parents) != 1 || read.Parents[0] != base ||
		len(read.Files) != 1 || read.Files[0].Filename != "docs/plan.md" || read.Files[0].Status != "added" {
		t.Errorf("the created commit = %+v, want the plan added on %s with its message", read, base)
	}
	if message, found := fixture.fake.CommitMessage(commit); !found || message != "Add the plan for #1" {
		t.Errorf("CommitMessage() = %q, %t, want the App's message", message, found)
	}
	for _, mutation := range fixture.fake.Mutations()[before:] {
		if mutation.Method == "PUSH" {
			t.Errorf("mutation %+v, want no push before a branch points at the commit", mutation)
		}
	}
	if head := fixture.fake.DefaultBranchHead(); head != base {
		t.Errorf("default branch = %s, want it unmoved at %s", head, base)
	}
	if status, _ := fixture.call(http.MethodPost, path("/git/commits"), map[string]any{"message": "m", "tree": base, "parents": []string{base}}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("commit of an unknown tree = HTTP %d, want 422", status)
	}
}

// A branch update without force moves the branch only as a fast-forward
// and records the push; a commit that does not contain the branch's head
// is refused as not a fast forward, and so is an update of the default
// branch or of a missing branch.
func TestAnAppUpdatesABranchOnlyAsAFastForward(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	base := fixture.fake.DefaultBranchHead()
	const branch = "omnigrex/publish/issue-1/publish_plan"
	create := func(parent, content string) string {
		commit, err := fixture.client.CreateFileCommit(ctx, fixture.token, owner, repository, githubapi.CommitFileRequest{
			Parent: parent, Path: "docs/plan.md", Message: "Add the plan", Content: []byte(content),
		})
		fixture.must(err)
		return commit
	}
	first := create(base, "Plan one.\n")
	fixture.must(fixture.client.CreateBranch(ctx, fixture.token, owner, repository, branch, first))
	second := create(first, "Plan two.\n")
	fixture.must(fixture.client.UpdateBranch(ctx, fixture.token, owner, repository, branch, second))
	if head, _ := fixture.fake.Branch(branch); head != second {
		t.Errorf("branch = %s, want the fast-forward to %s", head, second)
	}
	fixture.must(fixture.client.UpdateBranch(ctx, fixture.token, owner, repository, branch, second))
	human, err := fixture.fake.PushBranch(bob, branch, map[string]string{"NOTES.md": "Notes.\n"})
	fixture.must(err)
	stale := create(second, "Plan three.\n")
	if err := fixture.client.UpdateBranch(ctx, fixture.token, owner, repository, branch, stale); !githubapi.NotFastForward(err) {
		t.Errorf("update past a human's push: error = %v, want not a fast forward", err)
	}
	if head, _ := fixture.fake.Branch(branch); head != human {
		t.Errorf("branch = %s, want it left at the human's %s", head, human)
	}
	if err := fixture.client.UpdateBranch(ctx, fixture.token, owner, repository, "main", create(base, "Plan.\n")); err == nil || githubapi.NotFastForward(err) {
		t.Errorf("update of the default branch: error = %v, want a refusal", err)
	}
	if err := fixture.client.UpdateBranch(ctx, fixture.token, owner, repository, "missing", second); !githubapi.BranchMissing(err) {
		t.Errorf("update of a missing branch: error = %v, want Reference does not exist", err)
	}
	pushes := 0
	for _, mutation := range fixture.fake.Mutations() {
		if mutation.Method == "PUSH" && mutation.Details["branch"] == branch && mutation.Actor == developerApp+"[bot]" {
			pushes++
		}
	}
	if pushes != 2 {
		t.Errorf("the App's pushes onto %s = %d, want 2: the creation and the one fast-forward", branch, pushes)
	}
}
