package github_test

import (
	"context"
	"encoding/base64"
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

const (
	contentsBase = "0123456789abcdef0123456789abcdef01234567"
	contentsNext = "89abcdef0123456789abcdef0123456789abcdef"
)

// contentsClient is an APIClient of a server that answers handle and
// records every request body it decoded.
func contentsClient(t *testing.T, handle func(http.ResponseWriter, *http.Request, map[string]any)) *githubapi.APIClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer installation-token" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		body := map[string]any{}
		if raw, _ := io.ReadAll(request.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		handle(writer, request, body)
	}))
	t.Cleanup(server.Close)
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatalf("NewAPIClient() error = %v", err)
	}
	return client
}

// The Git blob SHA is the one GitHub computes for a file's content, which
// the contents API expects back to replace the file (M7-Q54).
func TestBlobSHAIsGitsBlobHash(t *testing.T) {
	for content, want := range map[string]string{
		"":              "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391",
		"hello world\n": "3b18e512dba79e4c8300dd08aeb37f8e728b8dad",
	} {
		if got := githubapi.BlobSHA([]byte(content)); got != want {
			t.Errorf("BlobSHA(%q) = %s, want %s", content, got, want)
		}
	}
}

// A repository_publish Stage creates its own branch at the default
// branch's head (M7-Q54); a branch that exists already is a refusal that
// BranchExists reports.
func TestAPIClientCreatesABranch(t *testing.T) {
	var bodies []map[string]any
	client := contentsClient(t, func(writer http.ResponseWriter, request *http.Request, body map[string]any) {
		if request.Method != http.MethodPost || request.URL.Path != "/repos/acme/widgets/git/refs" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		bodies = append(bodies, body)
		switch body["ref"] {
		case "refs/heads/docs/plan-side-branch":
			_, _ = fmt.Fprintf(writer, `{"ref":"refs/heads/docs/plan-side-branch","object":{"sha":%q}}`, body["sha"])
		case "refs/heads/taken":
			writer.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = fmt.Fprint(writer, `{"message":"Reference already exists"}`)
		case "refs/heads/lying":
			_, _ = fmt.Fprintf(writer, `{"ref":"refs/heads/lying","object":{"sha":%q}}`, contentsNext)
		}
	})
	ctx := context.Background()
	if err := client.CreateBranch(ctx, "installation-token", "acme", "widgets", "docs/plan-side-branch", contentsBase); err != nil {
		t.Fatalf("CreateBranch() error = %v", err)
	}
	if len(bodies) != 1 || bodies[0]["sha"] != contentsBase || len(bodies[0]) != 2 {
		t.Errorf("CreateBranch() request bodies = %+v, want the ref and the sha only", bodies)
	}
	if err := client.CreateBranch(ctx, "installation-token", "acme", "widgets", "taken", contentsBase); !githubapi.BranchExists(err) {
		t.Errorf("CreateBranch() of an existing branch: error = %v, want BranchExists", err)
	}
	if err := client.CreateBranch(ctx, "installation-token", "acme", "widgets", "lying", contentsBase); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
		t.Errorf("CreateBranch() answered at another commit: error = %v, want ErrInvalidAPIResponse", err)
	}
	for name, call := range map[string]func() error{
		"an invalid branch": func() error {
			return client.CreateBranch(ctx, "installation-token", "acme", "widgets", "bad..branch", contentsBase)
		},
		"an invalid sha": func() error {
			return client.CreateBranch(ctx, "installation-token", "acme", "widgets", "branch", "main")
		},
	} {
		var configuration *githubapi.ConfigurationError
		if err := call(); !errors.As(err, &configuration) {
			t.Errorf("CreateBranch() of %s: error = %v, want a ConfigurationError", name, err)
		}
	}
	if len(bodies) != 3 {
		t.Errorf("CreateBranch() sent %d requests, want none for an invalid input", len(bodies))
	}
}

// A repository_publish Stage creates its commit through the git data API
// without moving a branch, so it can record the commit before any branch
// points at it (M7-Q54): it reads the parent's tree, creates the blob, a
// tree on the parent's tree with the file, and the commit on the parent. A
// response that does not match the request is invalid.
func TestAPIClientCreatesAFileCommitWithoutMovingABranch(t *testing.T) {
	const (
		parentTree = "1111111111111111111111111111111111111111"
		newTree    = "2222222222222222222222222222222222222222"
	)
	plan := []byte("# Plan\n\nRevision 2 & <more>.\n")
	var requests []string
	var bodies []map[string]any
	lying := ""
	client := contentsClient(t, func(writer http.ResponseWriter, request *http.Request, body map[string]any) {
		requests = append(requests, request.Method+" "+request.URL.EscapedPath())
		bodies = append(bodies, body)
		switch request.Method + " " + request.URL.EscapedPath() {
		case "GET /repos/acme/widgets/git/commits/" + contentsBase:
			_, _ = fmt.Fprintf(writer, `{"sha":%q,"tree":{"sha":%q}}`, contentsBase, parentTree)
		case "POST /repos/acme/widgets/git/blobs":
			content, _ := base64.StdEncoding.DecodeString(body["content"].(string))
			sha := githubapi.BlobSHA(content)
			if lying == "blob" {
				sha = contentsBase
			}
			writer.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(writer, `{"sha":%q}`, sha)
		case "POST /repos/acme/widgets/git/trees":
			writer.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(writer, `{"sha":%q}`, newTree)
		case "POST /repos/acme/widgets/git/commits":
			parent := contentsBase
			if lying == "commit" {
				parent = newTree
			}
			writer.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(writer, `{"sha":%q,"tree":{"sha":%q},"parents":[{"sha":%q}]}`, contentsNext, newTree, parent)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	})
	ctx := context.Background()
	request := githubapi.CommitFileRequest{Parent: contentsBase, Path: "docs/plans/milestone 1.md", Message: "Add revision 2 of the plan for #1", Content: plan}
	commit, err := client.CreateFileCommit(ctx, "installation-token", "acme", "widgets", request)
	if err != nil || commit != contentsNext {
		t.Fatalf("CreateFileCommit() = %q, %v, want the new commit", commit, err)
	}
	wantRequests := []string{"GET /repos/acme/widgets/git/commits/" + contentsBase, "POST /repos/acme/widgets/git/blobs",
		"POST /repos/acme/widgets/git/trees", "POST /repos/acme/widgets/git/commits"}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Errorf("CreateFileCommit() requests = %q, want %q: no branch moves", requests, wantRequests)
	}
	if bodies[1]["content"] != base64.StdEncoding.EncodeToString(plan) || bodies[1]["encoding"] != "base64" {
		t.Errorf("blob body = %+v, want the plan in base64", bodies[1])
	}
	if fmt.Sprint(bodies[2]) != fmt.Sprint(map[string]any{"base_tree": parentTree, "tree": []any{map[string]any{
		"path": "docs/plans/milestone 1.md", "mode": "100644", "type": "blob", "sha": githubapi.BlobSHA(plan)}}}) {
		t.Errorf("tree body = %+v, want the file on the parent's tree", bodies[2])
	}
	if fmt.Sprint(bodies[3]) != fmt.Sprint(map[string]any{"message": "Add revision 2 of the plan for #1", "tree": newTree, "parents": []any{contentsBase}}) {
		t.Errorf("commit body = %+v, want the message, the new tree, and the one parent", bodies[3])
	}
	for _, lie := range []string{"blob", "commit"} {
		lying = lie
		if _, err := client.CreateFileCommit(ctx, "installation-token", "acme", "widgets", request); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
			t.Errorf("CreateFileCommit() with a lying %s response: error = %v, want ErrInvalidAPIResponse", lie, err)
		}
	}
	sent := len(requests)
	for name, invalid := range map[string]githubapi.CommitFileRequest{
		"an absolute path":   {Parent: contentsBase, Path: "/etc/passwd", Message: "m"},
		"a parent segment":   {Parent: contentsBase, Path: "docs/../x.md", Message: "m"},
		"an invalid parent":  {Parent: "abc", Path: "x.md", Message: "m"},
		"a blank message":    {Parent: contentsBase, Path: "x.md", Message: " \n"},
		"a backslashed path": {Parent: contentsBase, Path: `docs\x.md`, Message: "m"},
	} {
		var configuration *githubapi.ConfigurationError
		if _, err := client.CreateFileCommit(ctx, "installation-token", "acme", "widgets", invalid); !errors.As(err, &configuration) {
			t.Errorf("CreateFileCommit() of %s: error = %v, want a ConfigurationError", name, err)
		}
	}
	if len(requests) != sent {
		t.Errorf("CreateFileCommit() sent %d requests for invalid inputs, want none", len(requests)-sent)
	}
}

// A branch update never forces: GitHub refuses a commit that does not
// contain the branch's head as not a fast forward, which NotFastForward
// tells from a policy's refusal.
func TestAPIClientUpdatesABranchOnlyAsAFastForward(t *testing.T) {
	var bodies []map[string]any
	client := contentsClient(t, func(writer http.ResponseWriter, request *http.Request, body map[string]any) {
		bodies = append(bodies, body)
		switch request.Method + " " + request.URL.EscapedPath() {
		case "PATCH /repos/acme/widgets/git/refs/heads/omnigrex/publish/issue-1/publish_plan":
			if body["sha"] == contentsBase {
				writer.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = fmt.Fprint(writer, `{"message":"Update is not a fast forward"}`)
				return
			}
			_, _ = fmt.Fprintf(writer, `{"ref":"refs/heads/omnigrex/publish/issue-1/publish_plan","object":{"sha":%q}}`, body["sha"])
		case "PATCH /repos/acme/widgets/git/refs/heads/ruled":
			writer.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprint(writer, `{"message":"Repository rule violations found"}`)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	})
	ctx := context.Background()
	branch := "omnigrex/publish/issue-1/publish_plan"
	if err := client.UpdateBranch(ctx, "installation-token", "acme", "widgets", branch, contentsNext); err != nil {
		t.Fatalf("UpdateBranch() error = %v", err)
	}
	if fmt.Sprint(bodies[0]) != fmt.Sprint(map[string]any{"sha": contentsNext, "force": false}) {
		t.Errorf("UpdateBranch() body = %+v, want the commit without force", bodies[0])
	}
	if err := client.UpdateBranch(ctx, "installation-token", "acme", "widgets", branch, contentsBase); !githubapi.NotFastForward(err) {
		t.Errorf("UpdateBranch() of a commit behind the branch: error = %v, want NotFastForward", err)
	}
	if err := client.UpdateBranch(ctx, "installation-token", "acme", "widgets", "ruled", contentsNext); err == nil || githubapi.NotFastForward(err) {
		t.Errorf("UpdateBranch() that a ruleset refuses: error = %v, want a refusal that is no NotFastForward", err)
	}
	var configuration *githubapi.ConfigurationError
	if err := client.UpdateBranch(ctx, "installation-token", "acme", "widgets", "a..b", contentsNext); !errors.As(err, &configuration) {
		t.Errorf("UpdateBranch() of an invalid branch: error = %v, want a ConfigurationError", err)
	}
}

// A Side Pull Request carries the Stage's own marker and no closing
// reference, so merging it never closes the Work Item's Issue (M7-Q54).
func TestAPIClientOpensASidePullRequestWithoutAClosingReference(t *testing.T) {
	var bodies []map[string]any
	client := contentsClient(t, func(writer http.ResponseWriter, request *http.Request, body map[string]any) {
		if request.Method != http.MethodPost || request.URL.Path != "/repos/acme/widgets/pulls" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		bodies = append(bodies, body)
		_, _ = fmt.Fprintf(writer, `{"id":70,"node_id":"PR_7","number":7,"title":%q,"state":"open","html_url":"https://github.com/acme/widgets/pull/7","body":%q,"head":{"ref":%q,"sha":%q},"base":{"ref":"main","sha":%q}}`,
			body["title"], body["body"], body["head"], contentsNext, contentsBase)
	})
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "work-item-1", OperationID: "side-pull-request"})
	if err != nil {
		t.Fatal(err)
	}
	opened, err := client.OpenSidePullRequest(context.Background(), "installation-token", "acme", "widgets", githubapi.SidePullRequestRequest{
		Title: "Add revision 1 of the plan for #1", Body: "Publishes the plan.", Head: "docs/plan-side-branch", Base: "main", Marker: marker,
	})
	if err != nil || opened.Number != 7 {
		t.Fatalf("OpenSidePullRequest() = %+v, %v, want #7", opened, err)
	}
	body, _ := bodies[0]["body"].(string)
	if strings.Contains(strings.ToLower(body), "closes") || !strings.Contains(body, "Publishes the plan.") || !strings.Contains(body, marker) {
		t.Errorf("OpenSidePullRequest() body = %q, want the body and the marker without a closing reference", body)
	}
	if bodies[0]["head"] != "docs/plan-side-branch" || bodies[0]["base"] != "main" || bodies[0]["title"] != "Add revision 1 of the plan for #1" {
		t.Errorf("OpenSidePullRequest() request = %+v, want the head, base, and title", bodies[0])
	}
	if _, err := client.OpenSidePullRequest(context.Background(), "installation-token", "acme", "widgets", githubapi.SidePullRequestRequest{
		Title: "t", Head: "h", Base: "main",
	}); err == nil || len(bodies) != 1 {
		t.Errorf("OpenSidePullRequest() without a marker: error = %v after %d requests, want a refusal before any request", err, len(bodies))
	}
}
