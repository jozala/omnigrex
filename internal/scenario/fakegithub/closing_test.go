package fakegithub_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// issueState is the state of Issue number in the projection.
func issueState(fake *fakegithub.Server, number int) string {
	for _, issue := range fake.Projection().Issues {
		if issue.Number == number {
			return issue.State
		}
	}
	return ""
}

// closedDeliveries counts the issues closed webhook deliveries.
func closedDeliveries(fake *fakegithub.Server) int {
	return len(slices.DeleteFunc(fake.Deliveries(), func(delivery fakegithub.Delivery) bool {
		return delivery.Event != "issues" || delivery.Action != "closed"
	}))
}

// An App's merge of a Pull Request into the default branch closes the
// Issue that its body references with a closing keyword, as GitHub does,
// and delivers the Issue's closure.
func TestAnAppsMergeIntoTheDefaultBranchClosesTheReferencedIssue(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	if issueState(fixture.fake, 1) != "open" {
		t.Fatalf("Issue #1 is %s before the merge, want open", issueState(fixture.fake, 1))
	}
	if status, _ := fixture.call(http.MethodPut, path("/pulls/2/merge"), map[string]string{"sha": head, "merge_method": "squash"}, nil); status != http.StatusOK {
		t.Fatalf("merge = HTTP %d, want 200", status)
	}
	if state := issueState(fixture.fake, 1); state != "closed" {
		t.Errorf("Issue #1 after the merge of #%d, whose body says Closes #1, is %s, want closed", opened.Number, state)
	}
	if got := closedDeliveries(fixture.fake); got != 1 {
		t.Errorf("issues closed deliveries = %d, want 1", got)
	}
}

// A human merge closes the referenced Issue as an App's does, unless the
// scenario keeps referenced Issues open.
func TestAHumanMergeClosesTheReferencedIssue(t *testing.T) {
	for want, keep := range map[string]bool{"closed": false, "open": true} {
		fixture := newFixture(t)
		opened, _ := openPullRequest(fixture)
		if keep {
			fixture.fake.KeepReferencedIssuesOpen()
		}
		bob := fixture.fake.AddUser("bob", fakegithub.Write)
		fixture.must(fixture.fake.MergePullRequest(bob, opened.Number))
		if state := issueState(fixture.fake, 1); state != want {
			t.Errorf("Issue #1 after a human merge is %s, want %s", state, want)
		}
	}
}

// A hook that a scenario sets runs once, before the matching call is
// served.
func TestAHookRunsOnceBeforeTheMatchingCall(t *testing.T) {
	fixture := newFixture(t)
	openPullRequest(fixture)
	branch := path("/git/refs/heads/omnigrex/w-1")
	runs := 0
	fixture.fake.BeforeCall(http.MethodDelete, branch, func() {
		runs++
		if _, found := fixture.fake.Branch("omnigrex/w-1"); !found {
			t.Error("the branch was deleted before the hook ran")
		}
	})
	fixture.call(http.MethodGet, path("/pulls/2"), nil, nil)
	if runs != 0 {
		t.Errorf("hook runs after another call = %d, want 0", runs)
	}
	fixture.call(http.MethodDelete, branch, nil, nil)
	fixture.call(http.MethodDelete, branch, nil, nil)
	if runs != 1 {
		t.Errorf("hook runs = %d, want 1", runs)
	}
}

// With ReportBlockedOverBehind, a head behind a base that requires
// up-to-date branches reads as blocked, and its merge is still refused as
// out of date.
func TestABehindHeadCanReadAsBlocked(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	fixture.must(fixture.fake.ProtectBranch("main", fakegithub.RequiredCheck{Context: "ci"}))
	fixture.must(fixture.fake.RequireUpToDateBranches("main"))
	fixture.must(fixture.fake.SetMergeability(opened.Number, "behind"))
	fixture.fake.ReportBlockedOverBehind()
	var state mergeState
	fixture.call(http.MethodGet, path("/pulls/2"), nil, &state)
	if state.MergeableState != "blocked" || state.Mergeable == nil || !*state.Mergeable {
		t.Errorf("mergeability of a behind head = %+v, want blocked and mergeable", state)
	}
	if status, _ := fixture.call(http.MethodPut, path("/pulls/2/merge"), map[string]string{"sha": head}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("merge of a behind head read as blocked = HTTP %d, want 405", status)
	}
	if pulls := fixture.fake.Projection().PullRequests; len(pulls) != 1 || pulls[0].Merged {
		t.Errorf("projected Pull Requests = %+v, want #2 not merged", pulls)
	}
}

// An App compares a branch with a commit from the commit history: a Pull
// Request head that the default branch moved past is behind it, and so is
// one whose mergeable_state is set behind.
func TestAnAppComparesABranchWithACommit(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	var comparison struct {
		Status   string `json:"status"`
		AheadBy  int    `json:"ahead_by"`
		BehindBy int    `json:"behind_by"`
	}
	fixture.call(http.MethodGet, path("/compare/main..."+head), nil, &comparison)
	if comparison.Status != "ahead" || comparison.AheadBy != 1 || comparison.BehindBy != 0 {
		t.Errorf("comparison of main with the Pull Request head = %+v, want ahead by 1", comparison)
	}
	fixture.must(fixture.fake.SetMergeability(opened.Number, "behind"))
	fixture.call(http.MethodGet, path("/compare/main..."+head), nil, &comparison)
	if comparison.BehindBy != 1 {
		t.Errorf("comparison of a head set behind = %+v, want behind by 1", comparison)
	}
	fixture.must(fixture.fake.SetMergeability(opened.Number, "clean"))
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	_, err := fixture.fake.CommitDefaultBranch(bob, map[string]string{"NEWS.md": "news\n"})
	fixture.must(err)
	fixture.call(http.MethodGet, path("/compare/main..."+head), nil, &comparison)
	if comparison.Status != "diverged" || comparison.AheadBy != 1 || comparison.BehindBy != 1 {
		t.Errorf("comparison after main moved = %+v, want diverged, ahead by 1 and behind by 1", comparison)
	}
	if status, _ := fixture.call(http.MethodGet, path("/compare/main...unknown"), nil, nil); status != http.StatusNotFound {
		t.Errorf("comparison with an unknown commit = HTTP %d, want 404", status)
	}
}
