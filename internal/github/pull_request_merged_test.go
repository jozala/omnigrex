package github_test

import (
	"encoding/json"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// The list endpoint returns Pull Requests in the pull-request-simple shape,
// which has merged_at and no merged field, so a decoded merged_at reports
// the Pull Request merged (V5 r3 F2).
func TestAPullRequestDecodesItsMergedStateFromEitherShape(t *testing.T) {
	for _, test := range []struct {
		name, body string
		merged     bool
	}{
		{name: "simple merged", body: `{"state":"closed","merged_at":"2026-12-09T10:00:00Z"}`, merged: true},
		{name: "simple closed", body: `{"state":"closed","merged_at":null}`},
		{name: "simple open", body: `{"state":"open"}`},
		{name: "full merged", body: `{"state":"closed","merged":true,"merged_at":"2026-12-09T10:00:00Z"}`, merged: true},
		{name: "full closed", body: `{"state":"closed","merged":false,"merged_at":null}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var pullRequest githubapi.PullRequest
			if err := json.Unmarshal([]byte(test.body), &pullRequest); err != nil {
				t.Fatal(err)
			}
			if pullRequest.Merged != test.merged {
				t.Errorf("Merged = %t, want %t", pullRequest.Merged, test.merged)
			}
		})
	}
	pullRequest := githubapi.PullRequest{Number: 7, Title: "kept"}
	if err := json.Unmarshal([]byte(`{"state":"open"}`), &pullRequest); err != nil {
		t.Fatal(err)
	}
	if pullRequest.Number != 7 || pullRequest.Title != "kept" || pullRequest.State != "open" {
		t.Errorf("decoded into a Pull Request = %+v, want the fields the data omits kept", pullRequest)
	}
}
