package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// The github_merge Stage merges a Pull Request with the Developer App only
// at the approved head, which it passes to GitHub with the merge method
// (M7-Q26); GitHub's refusals reach the caller as APIErrors.
func TestAPIClientMergesAPullRequestAtItsExpectedHead(t *testing.T) {
	const head = "0123456789abcdef0123456789abcdef01234567"
	const merged = "89abcdef0123456789abcdef0123456789abcdef"
	var bodies []map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPut || request.Header.Get("Authorization") != "Bearer installation-token" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		var body map[string]string
		raw, _ := io.ReadAll(request.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		bodies = append(bodies, body)
		switch request.URL.Path {
		case "/repos/acme/widgets/pulls/2/merge":
			_, _ = fmt.Fprintf(writer, `{"sha":%q,"merged":true,"message":"Pull Request successfully merged"}`, merged)
		case "/repos/acme/widgets/pulls/3/merge":
			writer.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprint(writer, `{"message":"Head branch was modified. Review and try the merge again."}`)
		case "/repos/acme/widgets/pulls/4/merge":
			writer.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = fmt.Fprint(writer, `{"message":"Pull Request is not mergeable"}`)
		case "/repos/acme/widgets/pulls/5/merge":
			writer.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(writer, `{"message":"Resource not accessible by integration"}`)
		case "/repos/acme/widgets/pulls/6/merge":
			_, _ = fmt.Fprint(writer, `{"merged":false}`)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	ctx := context.Background()

	got, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 2, head, githubapi.MergeMethodSquash)
	if err != nil || got != merged {
		t.Errorf("MergePullRequest(#2) = %q, %v, want the merge commit %s", got, err, merged)
	}
	if len(bodies) != 1 || bodies[0]["sha"] != head || bodies[0]["merge_method"] != "squash" || len(bodies[0]) != 2 {
		t.Errorf("merge request bodies = %+v, want the expected head sha and merge_method squash only", bodies)
	}
	var apiError *githubapi.APIError
	if _, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 3, head, githubapi.MergeMethodMerge); !errors.As(err, &apiError) || apiError.StatusCode != http.StatusConflict {
		t.Errorf("MergePullRequest of a moved head: error = %v, want a 409 APIError", err)
	}
	if _, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 4, head, githubapi.MergeMethodRebase); !errors.As(err, &apiError) || apiError.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("MergePullRequest of an unmergeable Pull Request: error = %v, want a 405 APIError", err)
	}
	var permission *githubapi.PermissionError
	if _, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 5, head, githubapi.MergeMethodMerge); !errors.As(err, &permission) {
		t.Errorf("MergePullRequest without permission: error = %v, want a PermissionError", err)
	}
	if _, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 6, head, githubapi.MergeMethodMerge); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
		t.Errorf("MergePullRequest answered without a merge: error = %v, want ErrInvalidAPIResponse", err)
	}

	requests := len(bodies)
	for name, call := range map[string]func() error{
		"an invalid method": func() error {
			_, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 2, head, "fast-forward")
			return err
		},
		"no head": func() error {
			_, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 2, "", githubapi.MergeMethodMerge)
			return err
		},
		"no Pull Request number": func() error {
			_, err := client.MergePullRequest(ctx, "installation-token", "acme", "widgets", 0, head, githubapi.MergeMethodMerge)
			return err
		},
	} {
		var configuration *githubapi.ConfigurationError
		if err := call(); !errors.As(err, &configuration) {
			t.Errorf("MergePullRequest with %s: error = %v, want a ConfigurationError", name, err)
		}
	}
	if len(bodies) != requests {
		t.Errorf("invalid merges reached GitHub: %+v", bodies[requests:])
	}
}

// After a merge, the github_merge Stage deletes the head branch (M7-Q26); a
// branch that is already gone is reported as such.
func TestAPIClientDeletesABranch(t *testing.T) {
	var deleted []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		deleted = append(deleted, request.URL.EscapedPath())
		switch request.URL.EscapedPath() {
		case "/repos/acme/widgets/git/refs/heads/omnigrex/issue-7":
			writer.WriteHeader(http.StatusNoContent)
		case "/repos/acme/widgets/git/refs/heads/omnigrex/issue-8":
			writer.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = fmt.Fprint(writer, `{"message":"Reference does not exist"}`)
		default:
			writer.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = fmt.Fprint(writer, `{"message":"Validation Failed"}`)
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	ctx := context.Background()

	if err := client.DeleteBranch(ctx, "installation-token", "acme", "widgets", "omnigrex/issue-7"); err != nil {
		t.Errorf("DeleteBranch(omnigrex/issue-7) error = %v", err)
	}
	if err := client.DeleteBranch(ctx, "installation-token", "acme", "widgets", "omnigrex/issue-8"); err == nil || !githubapi.BranchMissing(err) {
		t.Errorf("DeleteBranch of a missing branch: error = %v, want one BranchMissing reports", err)
	}
	if err := client.DeleteBranch(ctx, "installation-token", "acme", "widgets", "omnigrex/issue-9"); err == nil || githubapi.BranchMissing(err) {
		t.Errorf("DeleteBranch refused: error = %v, want one BranchMissing does not report", err)
	}
	if err := client.DeleteBranch(ctx, "installation-token", "acme", "widgets", "bad..ref"); !errors.Is(err, githubapi.ErrInvalidBranch) {
		t.Errorf("DeleteBranch of an invalid branch name: error = %v, want ErrInvalidBranch", err)
	}
	if strings.Join(deleted, ",") != "/repos/acme/widgets/git/refs/heads/omnigrex/issue-7,/repos/acme/widgets/git/refs/heads/omnigrex/issue-8,/repos/acme/widgets/git/refs/heads/omnigrex/issue-9" {
		t.Errorf("deletions = %q, want the three valid branches, each by its ref", deleted)
	}
}

// A Pull Request read carries GitHub's mergeable_state beside mergeable,
// from which the github_merge Stage tells a branch behind its base
// (M7-Q26).
func TestAPIClientReadsTheMergeableStateOfAPullRequest(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = fmt.Fprintf(writer, `{"id":9,"node_id":"PR_9","number":2,"title":"Add a greeting","state":"open","html_url":"https://github.com/acme/widgets/pull/2",
			"head":{"ref":"omnigrex/issue-1","sha":%q},"base":{"ref":"main","sha":%q},"mergeable":true,"mergeable_state":"behind"}`, sha, sha)
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	pullRequest, err := client.GetPullRequest(context.Background(), "installation-token", "acme", "widgets", 2)
	if err != nil || pullRequest.Mergeable == nil || !*pullRequest.Mergeable || pullRequest.MergeableState != "behind" {
		t.Errorf("GetPullRequest() = %+v, %v, want mergeable and behind", pullRequest, err)
	}
}

// The required checks of a branch report whether they require a head
// branch to be up to date before it merges, through classic protection or
// a ruleset, which makes a branch behind it conflicted (M7-Q26).
func TestRequiredCIInventoryReportsUpToDateBranches(t *testing.T) {
	for name, tc := range map[string]struct {
		classic, rules string
		want           bool
	}{
		"neither":            {`{"required_status_checks":{"strict":false,"contexts":["build"],"checks":[]}}`, `[]`, false},
		"classic protection": {`{"required_status_checks":{"strict":true,"contexts":["build"],"checks":[]}}`, `[]`, true},
		"ruleset": {`{"required_status_checks":null}`, `[{"type":"required_status_checks","ruleset_id":12,"ruleset_source_type":"Repository","ruleset_source":"acme/widgets",` +
			`"parameters":{"required_status_checks":[{"context":"build"}],"strict_required_status_checks_policy":true}}]`, true},
	} {
		t.Run(name, func(t *testing.T) {
			client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/acme/widgets/branches/main":
					fmt.Fprint(w, `{"name":"main","protected":true,"commit":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`)
				case "/repos/acme/widgets/branches/main/protection":
					fmt.Fprint(w, tc.classic)
				case "/repos/acme/widgets/rules/branches/main":
					fmt.Fprint(w, tc.rules)
				default:
					http.NotFound(w, r)
				}
			}))
			defer done()
			inventory := client.DiscoverRequiredCI(context.Background(), "token", "acme", "widgets", "main")
			if len(inventory.Failures) != 0 || inventory.UpToDate != tc.want {
				t.Errorf("inventory = %+v, want UpToDate %t without failures", inventory, tc.want)
			}
		})
	}
}

// An App reads how many commits of a base branch's head a commit lacks from
// GitHub's comparison of the two.
func TestAPIClientReadsHowFarACommitIsBehindABranch(t *testing.T) {
	const head = "0123456789abcdef0123456789abcdef01234567"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.EscapedPath() {
		case "/repos/acme/widgets/compare/main..." + head:
			_, _ = fmt.Fprint(writer, `{"status":"diverged","ahead_by":1,"behind_by":2}`)
		case "/repos/acme/widgets/compare/release/1.x..." + head:
			_, _ = fmt.Fprint(writer, `{"status":"ahead","ahead_by":1,"behind_by":0}`)
		case "/repos/acme/widgets/compare/broken..." + head:
			_, _ = fmt.Fprint(writer, `{"status":"ahead"}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	ctx := context.Background()
	if behind, err := client.CommitsBehind(ctx, "installation-token", "acme", "widgets", "main", head); err != nil || behind != 2 {
		t.Errorf("CommitsBehind(main) = %d, %v, want 2", behind, err)
	}
	if behind, err := client.CommitsBehind(ctx, "installation-token", "acme", "widgets", "release/1.x", head); err != nil || behind != 0 {
		t.Errorf("CommitsBehind(release/1.x) = %d, %v, want 0", behind, err)
	}
	if _, err := client.CommitsBehind(ctx, "installation-token", "acme", "widgets", "broken", head); err == nil {
		t.Error("CommitsBehind of an incomplete comparison succeeded")
	}
	if _, err := client.CommitsBehind(ctx, "installation-token", "acme", "widgets", "main", "HEAD"); err == nil {
		t.Error("CommitsBehind of a head that is no commit SHA succeeded")
	}
}
