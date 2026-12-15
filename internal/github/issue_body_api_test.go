package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// UpdateIssueBody replaces an Issue's body with the description and its
// Omnigrex marker in one PATCH, without reading the body first (M6-Q4), and
// refuses a response that does not carry the body it wrote.
func TestUpdateIssueBodyReplacesTheBodyWithItsMarker(t *testing.T) {
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow", OperationID: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	want := githubapi.JoinBodyParts("## Plan", marker)
	for _, tc := range []struct {
		name    string
		echo    func(string) string
		success bool
	}{
		{"the written body", func(body string) string { return body }, true},
		{"another body", func(string) string { return "something else" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPatch || r.URL.Path != "/repos/acme/widgets/issues/17" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 1 || payload["body"] != want {
					t.Errorf("update payload = %v (%v), want only the body %q", payload, err, want)
				}
				_ = json.NewEncoder(w).Encode(githubapi.Issue{ID: 1, Number: 17, Body: tc.echo(want), State: "open"})
			}))
			defer done()
			issue, err := client.UpdateIssueBody(context.Background(), "token", "acme", "widgets", 17, githubapi.CommentRequest{Body: "## Plan", Marker: marker})
			if calls != 1 {
				t.Errorf("requests = %d, want the one PATCH", calls)
			}
			if tc.success && (err != nil || issue.Body != want) {
				t.Fatalf("UpdateIssueBody() = %+v, %v; want the Issue with the written body", issue, err)
			}
			if !tc.success && !errors.Is(err, githubapi.ErrInvalidAPIResponse) {
				t.Fatalf("UpdateIssueBody() error = %v, want ErrInvalidAPIResponse", err)
			}
		})
	}
}

func TestUpdateIssueBodyRefusesAnEmptyBodyOrAMissingMarker(t *testing.T) {
	client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer done()
	marker, _ := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow", OperationID: "plan"})
	for name, request := range map[string]githubapi.CommentRequest{
		"an empty body":    {Body: " \n", Marker: marker},
		"a missing marker": {Body: "## Plan"},
	} {
		if _, err := client.UpdateIssueBody(context.Background(), "token", "acme", "widgets", 17, request); err == nil {
			t.Errorf("UpdateIssueBody() with %s succeeded, want a configuration error", name)
		}
	}
}
