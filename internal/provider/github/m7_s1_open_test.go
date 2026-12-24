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
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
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
			config.Credential = func(context.Context, string, string, int64) (string, error) { return "installation-token", nil }
			provider, err := githubprovider.New(config)
			if err != nil {
				t.Fatal(err)
			}
			reference := integration.WorkItemReference{ID: "work-item-1", Number: 1, Repository: githubprovider.Repository{ID: 9123, Owner: "acme", Name: "widgets"}, Issue: githubprovider.Issue{ID: 7001, Number: 1}}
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

// The first revision of a Work Item's title and description is the Issue's
// texts by whoever opened it, with that account's login and numeric ID (M8
// slice S1; UI-Q5, Q18): an Issue that an Omnigrex App opened is by
// Omnigrex. A closed Issue has no texts to read. NUL characters, which
// PostgreSQL cannot store, are removed.
func TestTextsNameWhoOpenedTheIssue(t *testing.T) {
	t.Parallel()
	opened := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	for _, read := range []struct {
		name, state string
		user        githubapi.User
		open        bool
		author      repository.Person
	}{
		{"a User", "open", githubapi.User{ID: 11, Login: "alice", Type: "User"}, true, repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "11"}},
		{"an Omnigrex App", "open", githubapi.User{ID: 12, Login: "omnigrex-developer[bot]", Type: "Bot"}, true, repository.Person{Kind: repository.PersonOmnigrex, Name: "omnigrex-developer[bot]", ExternalID: "12"}},
		{"another App", "open", githubapi.User{ID: 13, Login: "renovate[bot]", Type: "Bot"}, true, repository.Person{Kind: repository.PersonBot, Name: "renovate[bot]", ExternalID: "13"}},
		{"a deleted account", "open", githubapi.User{}, true, repository.Person{Kind: repository.PersonGitHubUser, Name: "ghost"}},
		{"a closed Issue", "closed", githubapi.User{ID: 11, Login: "alice", Type: "User"}, false, repository.Person{}},
	} {
		t.Run(read.name, func(t *testing.T) {
			t.Parallel()
			config := completeConfig(t)
			config.GitHub = issueGitHub{issue: githubapi.Issue{ID: 7001, Number: 1, State: read.state, Title: "Gr\x00eet", Body: "Say \x00hello.\n", User: read.user, CreatedAt: opened}}
			config.Credential = func(context.Context, string, string, int64) (string, error) { return "installation-token", nil }
			config.Apps = func(context.Context) ([]string, error) {
				return []string{"omnigrex-developer[bot]", "omnigrex-reviewer[bot]"}, nil
			}
			provider, err := githubprovider.New(config)
			if err != nil {
				t.Fatal(err)
			}
			reads, err := provider.Reads(context.Background(), "", integration.WorkItemReference{
				ID: "work-item-1", Repository: githubprovider.Repository{ID: 9123, Owner: "acme", Name: "widgets"}, Issue: githubprovider.Issue{ID: 7001, Number: 1},
			})
			if err != nil {
				t.Fatal(err)
			}
			want := repository.TextRevision{}
			if read.open {
				want = repository.TextRevision{Title: "Greet", Description: "Say hello.\n", Author: read.author, At: opened}
			}
			if open, texts, err := reads.Texts(context.Background()); err != nil || open != read.open || texts != want {
				t.Errorf("Texts() = (%t, %+v, %v), want (%t, %+v)", open, texts, err, read.open, want)
			}
		})
	}
}
