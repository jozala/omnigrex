package github_test

// M7 S1 fix round 6: Open reports a subject that no longer exists as the
// one referenced as integration.ErrPermanent, with the failure's message:
// an Issue that GitHub answers 404 or 410 for, deleted, transferred, or in a
// repository whose Issues are disabled, and an Issue whose number now names
// another Issue. Any other failure is not permanent.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// issueGitHub answers every read of an Issue with issue and err.
type issueGitHub struct {
	githubprovider.GitHub
	issue githubapi.Issue
	err   error
}

func (github issueGitHub) GetIssue(context.Context, string, string, string, int) (githubapi.Issue, error) {
	return github.issue, github.err
}

func TestOpenReportsAGoneIssueAsPermanent(t *testing.T) {
	t.Parallel()
	for _, read := range []struct {
		name      string
		issue     githubapi.Issue
		err       error
		open      bool
		permanent bool
		message   string
	}{
		{name: "open", issue: githubapi.Issue{ID: 7001, Number: 1, State: "open"}, open: true},
		{name: "closed", issue: githubapi.Issue{ID: 7001, Number: 1, State: "closed"}},
		{name: "deleted or transferred", err: &githubapi.APIError{StatusCode: http.StatusNotFound, Message: "Not Found"}, permanent: true, message: "read the state of Issue #1"},
		{name: "issues disabled", err: &githubapi.APIError{StatusCode: http.StatusGone, Message: "Issues are disabled for this repo"}, permanent: true, message: "read the state of Issue #1"},
		{name: "replaced", issue: githubapi.Issue{ID: 7002, Number: 1, State: "open"}, permanent: true, message: "issue #1 is no longer the Issue 7001"},
		{name: "unavailable", err: &githubapi.APIError{StatusCode: http.StatusBadGateway, Message: "Bad Gateway"}, message: "read the state of Issue #1"},
	} {
		t.Run(read.name, func(t *testing.T) {
			t.Parallel()
			config := completeConfig(t)
			config.GitHub = issueGitHub{issue: read.issue, err: read.err}
			config.Credential = func(context.Context, string, string) (string, error) { return "installation-token", nil }
			provider, err := githubprovider.New(config)
			if err != nil {
				t.Fatal(err)
			}
			reference, err := githubprovider.NewSubject(githubprovider.Repository{ID: 9123, Owner: "acme", Name: "widgets"}, githubprovider.Issue{ID: 7001, Number: 1}).Reference()
			if err != nil {
				t.Fatal(err)
			}
			reads, err := provider.Reads(context.Background(), "", reference)
			if err != nil {
				t.Fatal(err)
			}
			open, err := reads.Open(context.Background())
			if read.message == "" {
				if err != nil || open != read.open {
					t.Fatalf("Open() = (%t, %v), want (%t, nil)", open, err, read.open)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), read.message) {
				t.Fatalf("Open() error = %v, want one that starts with %q", err, read.message)
			}
			if permanent := errors.Is(err, integration.ErrPermanent); permanent != read.permanent {
				t.Errorf("Open() error %v is ErrPermanent = %t, want %t", err, permanent, read.permanent)
			}
		})
	}
}
