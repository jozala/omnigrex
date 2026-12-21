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

// A repository_publish Stage writes the plan, byte for byte, through the
// contents API (M7-Q43): base64 content, the branch, the message, and the
// blob it replaces, and checks GitHub's answer against what it wrote.
func TestAPIClientWritesARepositoryFile(t *testing.T) {
	plan := []byte("# Plan\n\nRevision 2 & <more>.\n")
	var bodies []map[string]any
	client := contentsClient(t, func(writer http.ResponseWriter, request *http.Request, body map[string]any) {
		if request.Method != http.MethodPut {
			writer.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		bodies = append(bodies, body)
		content, _ := base64.StdEncoding.DecodeString(body["content"].(string))
		switch request.URL.EscapedPath() {
		case "/repos/acme/widgets/contents/docs/plans/milestone%201.md":
			_, _ = fmt.Fprintf(writer, `{"content":{"path":"docs/plans/milestone 1.md","sha":%q},"commit":{"sha":%q,"parents":[{"sha":%q}]}}`,
				githubapi.BlobSHA(content), contentsNext, contentsBase)
		case "/repos/acme/widgets/contents/stale.md":
			writer.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprint(writer, `{"message":"stale.md does not match 0123"}`)
		case "/repos/acme/widgets/contents/lying.md":
			_, _ = fmt.Fprintf(writer, `{"content":{"path":"lying.md","sha":%q},"commit":{"sha":%q,"parents":[{"sha":%q}]}}`,
				contentsBase, contentsNext, contentsBase)
		case "/repos/acme/widgets/contents/merge.md":
			_, _ = fmt.Fprintf(writer, `{"content":{"path":"merge.md","sha":%q},"commit":{"sha":%q,"parents":[{"sha":%q},{"sha":%q}]}}`,
				githubapi.BlobSHA(content), contentsNext, contentsBase, contentsBase)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	})
	ctx := context.Background()
	written, err := client.WriteRepositoryFile(ctx, "installation-token", "acme", "widgets", githubapi.WriteFileRequest{
		Path: "docs/plans/milestone 1.md", Branch: "docs/plan-side-branch", Message: "Add revision 2 of the plan for #1",
		Content: plan, BlobSHA: contentsNext,
	})
	if err != nil || written != (githubapi.WrittenFile{Commit: contentsNext, Parent: contentsBase}) {
		t.Fatalf("WriteRepositoryFile() = %+v, %v, want the commit and its parent", written, err)
	}
	if len(bodies) != 1 || bodies[0]["content"] != base64.StdEncoding.EncodeToString(plan) || bodies[0]["branch"] != "docs/plan-side-branch" ||
		bodies[0]["message"] != "Add revision 2 of the plan for #1" || bodies[0]["sha"] != contentsNext || len(bodies[0]) != 4 {
		t.Errorf("WriteRepositoryFile() request bodies = %+v, want the content, branch, message, and replaced blob", bodies)
	}
	if _, err := client.WriteRepositoryFile(ctx, "installation-token", "acme", "widgets", githubapi.WriteFileRequest{
		Path: "docs/plans/milestone 1.md", Branch: "b", Message: "m", Content: plan,
	}); err != nil || len(bodies) != 2 || bodies[1]["sha"] != nil {
		t.Errorf("WriteRepositoryFile() of a new file: error = %v, bodies %+v, want no sha", err, bodies)
	}
	var apiError *githubapi.APIError
	if _, err := client.WriteRepositoryFile(ctx, "installation-token", "acme", "widgets", githubapi.WriteFileRequest{
		Path: "stale.md", Branch: "b", Message: "m", Content: plan, BlobSHA: contentsBase,
	}); !errors.As(err, &apiError) || apiError.StatusCode != http.StatusConflict {
		t.Errorf("WriteRepositoryFile() of a stale blob: error = %v, want a 409 APIError", err)
	}
	for _, path := range []string{"lying.md", "merge.md"} {
		if _, err := client.WriteRepositoryFile(ctx, "installation-token", "acme", "widgets", githubapi.WriteFileRequest{
			Path: path, Branch: "b", Message: "m", Content: plan,
		}); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
			t.Errorf("WriteRepositoryFile(%s): error = %v, want ErrInvalidAPIResponse", path, err)
		}
	}
	sent := len(bodies)
	for name, request := range map[string]githubapi.WriteFileRequest{
		"an absolute path":   {Path: "/etc/passwd", Branch: "b", Message: "m"},
		"a parent segment":   {Path: "docs/../x.md", Branch: "b", Message: "m"},
		"an invalid branch":  {Path: "x.md", Branch: "a..b", Message: "m"},
		"a blank message":    {Path: "x.md", Branch: "b", Message: " \n"},
		"an invalid blob":    {Path: "x.md", Branch: "b", Message: "m", BlobSHA: "abc"},
		"an empty path":      {Branch: "b", Message: "m"},
		"a backslashed path": {Path: `docs\x.md`, Branch: "b", Message: "m"},
	} {
		var configuration *githubapi.ConfigurationError
		if _, err := client.WriteRepositoryFile(ctx, "installation-token", "acme", "widgets", request); !errors.As(err, &configuration) {
			t.Errorf("WriteRepositoryFile() of %s: error = %v, want a ConfigurationError", name, err)
		}
	}
	if len(bodies) != sent {
		t.Errorf("WriteRepositoryFile() sent %d requests for invalid inputs, want none", len(bodies)-sent)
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

// A repository_publish Stage reads a commit's message, its parents, and
// the files it changes, renames with the path they came from, to tell its own lost
// write from someone else's commit (M7-Q54); a response that is not the
// commit asked for, or that names a rename without its source, is invalid.
func TestAPIClientReadsACommitWithItsParentsAndChangedFiles(t *testing.T) {
	answer := fmt.Sprintf(`{"sha":%q,"commit":{"message":"Add the plan\n\nfor #7"},"parents":[{"sha":%q}],"files":[{"filename":"docs/plan.md","status":"modified"},{"filename":"docs/new.md","status":"renamed","previous_filename":"docs/old.md"}]}`, contentsNext, contentsBase)
	client := contentsClient(t, func(writer http.ResponseWriter, request *http.Request, _ map[string]any) {
		if request.Method != http.MethodGet || request.URL.Path != "/repos/acme/widgets/commits/"+contentsNext {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(writer, answer)
	})
	ctx := context.Background()
	commit, err := client.GetCommit(ctx, "installation-token", "acme", "widgets", contentsNext)
	if err != nil {
		t.Fatalf("GetCommit() error = %v", err)
	}
	want := githubapi.Commit{SHA: contentsNext, Message: "Add the plan\n\nfor #7", Parents: []string{contentsBase}, Files: []githubapi.CommitChange{
		{Filename: "docs/plan.md", Status: githubapi.PullRequestFileModified},
		{Filename: "docs/new.md", Status: githubapi.PullRequestFileRenamed, PreviousFilename: "docs/old.md"},
	}}
	if fmt.Sprint(commit) != fmt.Sprint(want) {
		t.Errorf("GetCommit() = %+v, want %+v", commit, want)
	}
	if _, err := client.GetCommit(ctx, "installation-token", "acme", "widgets", "not-a-sha"); err == nil {
		t.Error("GetCommit() of an invalid SHA succeeded")
	}
	for _, invalid := range []string{
		fmt.Sprintf(`{"sha":%q,"parents":[],"files":[]}`, contentsBase),
		fmt.Sprintf(`{"sha":%q,"parents":[],"files":[{"filename":"docs/new.md","status":"renamed"}]}`, contentsNext),
		fmt.Sprintf(`{"sha":%q,"parents":[],"files":[{"filename":"docs/new.md","status":"moved"}]}`, contentsNext),
	} {
		answer = invalid
		if _, err := client.GetCommit(ctx, "installation-token", "acme", "widgets", contentsNext); !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
			t.Errorf("GetCommit() of %s error = %v, want ErrInvalidAPIResponse", invalid, err)
		}
	}
}
