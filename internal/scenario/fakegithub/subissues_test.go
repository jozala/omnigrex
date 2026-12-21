package fakegithub_test

// M7 slice S2 test support: an App adds an Issue as a sub-issue of another
// and lists the sub-issues as GitHub's REST API does, so a scenario can
// prove that create_work_item mirrors a Started Work Item as a sub-issue of
// its Source Issue (M7-Q64).

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// An App adds Issues by id as sub-issues of an Issue: they are listed and
// projected in the order they were added, each with the target as its
// parent, and each addition is one mutation that names the sub-issue.
func TestAppAddsSubIssues(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	parent, err := fixture.fake.CreateIssue(alice, "Parent", "The milestone.")
	fixture.must(err)
	var first, second listedIssue
	fixture.call(http.MethodPost, path("/issues"), map[string]any{"title": "First", "body": "One."}, &first)
	fixture.call(http.MethodPost, path("/issues"), map[string]any{"title": "Second", "body": "Two."}, &second)
	for _, child := range []int{second.Number, first.Number} {
		read, err := fixture.client.GetIssue(t.Context(), fixture.token, owner, repository, child)
		fixture.must(err)
		var answer listedIssue
		if status, _ := fixture.call(http.MethodPost, path(fmt.Sprintf("/issues/%d/sub_issues", parent)), map[string]any{"sub_issue_id": read.ID}, &answer); status != http.StatusCreated || answer.Number != parent {
			t.Fatalf("POST sub_issues of #%d with #%d = %d %+v, want 201 with the parent", parent, child, status, answer)
		}
	}
	if got, want := fixture.fake.SubIssues(parent), []int{second.Number, first.Number}; !slices.Equal(got, want) {
		t.Errorf("SubIssues(#%d) = %v, want %v", parent, got, want)
	}
	var listed []listedIssue
	if status, _ := fixture.call(http.MethodGet, path(fmt.Sprintf("/issues/%d/sub_issues", parent)), nil, &listed); status != http.StatusOK || !slices.Equal(numbersOf(listed), []int{second.Number, first.Number}) {
		t.Errorf("GET sub_issues of #%d = %d %v, want %d, %d", parent, status, numbersOf(listed), second.Number, first.Number)
	}
	var found listedIssue
	if status, _ := fixture.call(http.MethodGet, path(fmt.Sprintf("/issues/%d/parent", first.Number)), nil, &found); status != http.StatusOK || found.Number != parent {
		t.Errorf("GET parent of #%d = %d %+v, want #%d", first.Number, status, found, parent)
	}
	if status, _ := fixture.call(http.MethodGet, path(fmt.Sprintf("/issues/%d/parent", parent)), nil, nil); status != http.StatusNotFound {
		t.Errorf("GET parent of #%d without one = %d, want 404", parent, status)
	}
	var additions []string
	for _, mutation := range fixture.fake.Mutations() {
		if mutation.Path == path(fmt.Sprintf("/issues/%d/sub_issues", parent)) {
			additions = append(additions, mutation.Details["sub_issue"])
		}
	}
	if want := []string{fmt.Sprint(second.Number), fmt.Sprint(first.Number)}; !slices.Equal(additions, want) {
		t.Errorf("sub-issue mutations = %q, want %q", additions, want)
	}
}

// GitHub refuses a sub-issue that is unknown, the Issue itself, already a
// sub-issue of the target, or a sub-issue of another Issue unless
// replace_parent moves it.
func TestSubIssueAdditionIsValidated(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	parent, err := fixture.fake.CreateIssue(alice, "Parent", "The milestone.")
	fixture.must(err)
	other, err := fixture.fake.CreateIssue(alice, "Other", "Another milestone.")
	fixture.must(err)
	child, err := fixture.fake.CreateIssue(alice, "Child", "A slice.")
	fixture.must(err)
	idOf := func(number int) int64 {
		read, err := fixture.client.GetIssue(t.Context(), fixture.token, owner, repository, number)
		fixture.must(err)
		return read.ID
	}
	add := func(target int, body map[string]any) int {
		status, _ := fixture.call(http.MethodPost, path(fmt.Sprintf("/issues/%d/sub_issues", target)), body, nil)
		return status
	}
	if status := add(parent, map[string]any{"sub_issue_id": idOf(child)}); status != http.StatusCreated {
		t.Fatalf("adding #%d to #%d = %d, want 201", child, parent, status)
	}
	for name, tc := range map[string]struct {
		target int
		body   map[string]any
		status int
	}{
		"an unknown id":          {parent, map[string]any{"sub_issue_id": 1}, http.StatusNotFound},
		"the Issue itself":       {parent, map[string]any{"sub_issue_id": idOf(parent)}, http.StatusUnprocessableEntity},
		"a duplicate":            {parent, map[string]any{"sub_issue_id": idOf(child)}, http.StatusUnprocessableEntity},
		"another parent":         {other, map[string]any{"sub_issue_id": idOf(child)}, http.StatusUnprocessableEntity},
		"a number instead of id": {parent, map[string]any{"sub_issue_number": child}, http.StatusUnprocessableEntity},
	} {
		if status := add(tc.target, tc.body); status != tc.status {
			t.Errorf("%s: status %d, want %d", name, status, tc.status)
		}
	}
	if got := fixture.fake.SubIssues(parent); !slices.Equal(got, []int{child}) {
		t.Errorf("SubIssues(#%d) after the refusals = %v, want only #%d", parent, got, child)
	}
	if status := add(other, map[string]any{"sub_issue_id": idOf(child), "replace_parent": true}); status != http.StatusCreated {
		t.Fatalf("moving #%d to #%d = %d, want 201", child, other, status)
	}
	if got, moved := fixture.fake.SubIssues(parent), fixture.fake.SubIssues(other); len(got) != 0 || !slices.Equal(moved, []int{child}) {
		t.Errorf("after replace_parent: SubIssues(#%d) = %v and SubIssues(#%d) = %v, want none and #%d", parent, got, other, moved, child)
	}
}
