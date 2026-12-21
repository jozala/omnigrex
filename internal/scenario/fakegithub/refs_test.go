package fakegithub_test

import (
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// git cannot hold a branch beside another whose name is a directory of it,
// such as omnigrex/issue-1 and omnigrex/issue-1/notes, so GitHub refuses
// either beside the other: an App's branch creation with 422 "Reference
// already exists", and a human's push of the new name.
func TestABranchThatConflictsWithAnotherAsADirectoryIsRefused(t *testing.T) {
	fixture := newFixture(t)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	base := fixture.fake.DefaultBranchHead()
	_, err := fixture.fake.PushBranch(bob, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)
	create := func(branch string) int {
		status, _ := fixture.call(http.MethodPost, path("/git/refs"), map[string]string{"ref": "refs/heads/" + branch, "sha": base}, nil)
		return status
	}
	if status := create("omnigrex/issue-1/notes"); status != http.StatusUnprocessableEntity {
		t.Errorf("creation of a branch under an existing one = HTTP %d, want 422", status)
	}
	if _, err := fixture.fake.PushBranch(bob, "omnigrex/issue-1/notes", map[string]string{"notes.md": "Notes.\n"}); err == nil {
		t.Error("a push of a branch under an existing one succeeded")
	}
	if status := create("omnigrex/publish/issue-1/notes"); status != http.StatusCreated {
		t.Errorf("creation of a branch beside the existing one = HTTP %d, want 201", status)
	}
	if status := create("omnigrex/publish"); status != http.StatusUnprocessableEntity {
		t.Errorf("creation of a branch that is a directory of an existing one = HTTP %d, want 422", status)
	}
	if _, found := fixture.fake.Branch("omnigrex/issue-1/notes"); found {
		t.Error("the conflicting branch exists, want it refused")
	}
}
