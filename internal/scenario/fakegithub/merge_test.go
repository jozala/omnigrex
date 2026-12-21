package fakegithub_test

import (
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// mergeState is the mergeability part of the single Pull Request answer.
type mergeState struct {
	Mergeable      *bool  `json:"mergeable"`
	MergeableState string `json:"mergeable_state"`
	MergeCommitSHA string `json:"merge_commit_sha"`
}

// An App merges a Pull Request through the REST API as GitHub lets it: only
// at the expected head, never while it conflicts or is behind a base that
// requires up-to-date branches, and with the method it names, which the
// mutation log records with the head. A mergeable state that a scenario set
// holds until the head moves.
func TestAnAppMergesAPullRequestAtItsExpectedHead(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	merge := path("/pulls/2/merge")

	var state mergeState
	fixture.call(http.MethodGet, path("/pulls/2"), nil, &state)
	if state.Mergeable == nil || !*state.Mergeable || state.MergeableState != "clean" || state.MergeCommitSHA == "" {
		t.Fatalf("an open Pull Request's mergeability = %+v, want clean with a test merge", state)
	}
	fixture.must(fixture.fake.SetMergeability(opened.Number, "unknown"))
	state = mergeState{}
	fixture.call(http.MethodGet, path("/pulls/2"), nil, &state)
	if state.Mergeable != nil || state.MergeableState != "unknown" || state.MergeCommitSHA != "" {
		t.Errorf("mergeability while GitHub computes it = %+v, want null and unknown", state)
	}
	if err := fixture.fake.SetMergeability(opened.Number, "mergeable"); err == nil {
		t.Error("SetMergeability() with an invalid state succeeded")
	}

	fixture.must(fixture.fake.SetMergeability(opened.Number, "dirty"))
	if status, _ := fixture.call(http.MethodPut, merge, map[string]string{"sha": head, "merge_method": "squash"}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("merge of a conflicting head = HTTP %d, want 405", status)
	}
	moved, err := fixture.fake.PushBranch(bob, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets // resolved\n"})
	fixture.must(err)
	state = mergeState{}
	fixture.call(http.MethodGet, path("/pulls/2"), nil, &state)
	if state.MergeableState != "clean" {
		t.Errorf("mergeability after the head moved = %+v, want clean again", state)
	}

	fixture.must(fixture.fake.ProtectBranch("main", fakegithub.RequiredCheck{Context: "ci"}))
	fixture.must(fixture.fake.RequireUpToDateBranches("main"))
	fixture.must(fixture.fake.SetMergeability(opened.Number, "behind"))
	if status, _ := fixture.call(http.MethodPut, merge, map[string]string{"sha": moved, "merge_method": "squash"}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("merge of a head behind a base that requires up-to-date branches = HTTP %d, want 405", status)
	}
	fixture.must(fixture.fake.SetMergeability(opened.Number, "clean"))

	if status, _ := fixture.call(http.MethodPut, merge, map[string]string{"sha": head, "merge_method": "squash"}, nil); status != http.StatusConflict {
		t.Errorf("merge at a head that moved = HTTP %d, want 409", status)
	}
	if status, _ := fixture.call(http.MethodPut, merge, map[string]string{"sha": moved, "merge_method": "fast-forward"}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("merge with an unknown method = HTTP %d, want 422", status)
	}
	base := fixture.fake.DefaultBranchHead()
	var merged struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	if status, _ := fixture.call(http.MethodPut, merge, map[string]string{"sha": moved, "merge_method": "rebase"}, &merged); status != http.StatusOK || !merged.Merged {
		t.Fatalf("merge at the head = HTTP %d %+v, want merged", status, merged)
	}
	if tip := fixture.fake.DefaultBranchHead(); tip != merged.SHA || tip == base {
		t.Errorf("default branch after the merge = %s, want the merge commit %s", tip, merged.SHA)
	}
	requireMutation(t, fixture.fake.Mutations(), semanticMutation{
		actorRequest: actorRequest{developerBot, http.MethodPut, merge}, details: map[string]string{"sha": moved, "merge_method": "rebase"},
	})
	if pulls := fixture.fake.Projection().PullRequests; len(pulls) != 1 || !pulls[0].Merged || pulls[0].State != "closed" {
		t.Errorf("projected Pull Requests = %+v, want #2 closed and merged", pulls)
	}
	if status, _ := fixture.call(http.MethodPut, merge, map[string]string{"sha": moved}, nil); status != http.StatusMethodNotAllowed {
		t.Errorf("merge of a merged Pull Request = HTTP %d, want 405", status)
	}
}

// An App deletes a branch through the REST API, never the default branch.
func TestAnAppDeletesABranch(t *testing.T) {
	fixture := newFixture(t)
	openPullRequest(fixture)
	if status, _ := fixture.call(http.MethodDelete, path("/git/refs/heads/omnigrex/issue-1"), nil, nil); status != http.StatusNoContent {
		t.Fatalf("branch deletion = HTTP %d, want 204", status)
	}
	if _, found := fixture.fake.Branch("omnigrex/issue-1"); found {
		t.Error("the deleted branch still exists")
	}
	requireMutation(t, fixture.fake.Mutations(), semanticMutation{
		actorRequest: actorRequest{developerBot, http.MethodDelete, path("/git/refs/heads/omnigrex/issue-1")}, details: map[string]string{"branch": "omnigrex/issue-1"},
	})
	if status, _ := fixture.call(http.MethodDelete, path("/git/refs/heads/omnigrex/issue-1"), nil, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("deletion of a missing branch = HTTP %d, want 422", status)
	}
	if status, _ := fixture.call(http.MethodDelete, path("/git/refs/heads/main"), nil, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("deletion of the default branch = HTTP %d, want 422", status)
	}
	if _, found := fixture.fake.Branch("main"); !found {
		t.Error("the default branch was deleted")
	}
}
