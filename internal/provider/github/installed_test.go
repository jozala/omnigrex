package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// findingCore counts how often it finds the installed repositories.
type findingCore struct {
	integration.Core
	found int
	fails error
}

func (core *findingCore) FindRepositories(context.Context) error {
	core.found++
	return core.fails
}

// completions counts the deliveries that are completed.
type completions struct{ completed int }

func (inbox *completions) CompleteDelivery(context.Context, string, string) error {
	inbox.completed++
	return nil
}

// A change of the App's installations has the core list the repositories again
// (UI-Q4), and a list that failed leaves its delivery to be tried again.
func TestAChangeOfTheInstallationsListsTheRepositoriesAgain(t *testing.T) {
	inbox, core := &completions{}, &findingCore{fails: errors.New("GitHub is down")}
	config := completeConfig(t)
	config.Deliveries = inbox
	provider, err := githubprovider.New(config)
	if err != nil {
		t.Fatal(err)
	}
	complete := func() error {
		return provider.Intake(core).Complete(t.Context(), webhook.Claim{}, webhook.NormalizedEvent{EventName: "installation", Action: "created", InstallationsChanged: true}, nil)
	}
	if err := complete(); err == nil || errors.Is(err, webhook.ErrPermanent) || inbox.completed != 0 {
		t.Errorf("Complete() with a list that failed = %v with %d completed deliveries, want a failure to try again", err, inbox.completed)
	}
	core.fails = nil
	if err := complete(); err != nil || inbox.completed != 1 || core.found != 2 {
		t.Errorf("Complete() = %v after %d lists with %d completed deliveries, want one after the second list", err, core.found, inbox.completed)
	}
}

// The repositories of an account whose installation fails are those of the last
// list, and the others those of now (UI-Q4).
func TestAnInstallationThatFailsKeepsItsRepositories(t *testing.T) {
	refused, config := errors.New("GitHub refused it"), completeConfig(t)
	config.Installed = func(context.Context) (githubapi.InstalledRepositories, error) {
		return githubapi.InstalledRepositories{
			Repositories: []githubapi.InstallationRepository{{ID: 7, Owner: "acme", Name: "gizmos"}, {ID: 11, Owner: "acme", Name: "from-zebra"}},
			Unread:       []githubapi.UnreadInstallation{{Account: "Zebra", Err: refused}},
		}, nil
	}
	provider, err := githubprovider.New(config)
	if err != nil {
		t.Fatal(err)
	}
	last := []repository.CodeRepository{
		{ID: 7, Owner: "acme", Name: "widgets"}, {ID: 8, Owner: "acme", Name: "gone"},
		{ID: 10, Owner: "zebra", Name: "app"}, {ID: 11, Owner: "zebra", Name: "from-zebra"},
	}
	want := []repository.CodeRepository{{ID: 7, Owner: "acme", Name: "gizmos"}, {ID: 11, Owner: "acme", Name: "from-zebra"}, {ID: 10, Owner: "zebra", Name: "app"}}
	if found, err := provider.InstalledRepositories(t.Context(), last); err != nil || !slices.Equal(found.Repositories, want) || len(found.Unread) != 1 || found.Unread[0].Owner != "Zebra" || !errors.Is(found.Unread[0].Err, refused) {
		t.Errorf("InstalledRepositories() = %+v, %v, want %+v and why a part is not read", found, err, want)
	}
}

// A person learns that Omnigrex is not installed on a repository when GitHub gives the
// Developer App no access to it, and only then (UI-Q4).
func TestGitHubTellsThatTheAppIsNotInstalled(t *testing.T) {
	for status, want := range map[int]bool{http.StatusNotFound: true, http.StatusUnprocessableEntity: true, http.StatusForbidden: false, http.StatusServiceUnavailable: false} {
		config := completeConfig(t)
		config.Credential = func(context.Context, string, string, int64) (string, error) {
			return "", fmt.Errorf("resolve it: %w", &githubapi.APIError{StatusCode: status})
		}
		provider, err := githubprovider.New(config)
		if err != nil {
			t.Fatal(err)
		}
		_, err = provider.ReadIssue(t.Context(), repository.CodeRepository{ID: 7, Owner: "acme", Name: "widgets"}, 4)
		if errors.Is(err, integration.ErrNotInstalled) != want || err == nil {
			t.Errorf("after the answer %d the failure is %v, want that Omnigrex is not installed: %t", status, err, want)
		}
	}
}

// The link to a Linked Issue is on the GitHub whose repositories Omnigrex clones,
// also when that is a GitHub Enterprise Server.
func TestTheLinkOfAnIssueIsOnTheConfiguredGitHub(t *testing.T) {
	config := completeConfig(t)
	remote, err := gitremote.ParseBaseURL("https://github.corp.example")
	if err != nil {
		t.Fatal(err)
	}
	config.RemoteBase = remote
	provider, err := githubprovider.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := provider.SubjectURL(repository.CodeRepository{ID: 7, Owner: "acme", Name: "widgets"}, repository.LinkedIssue{ID: 40, Number: 4}), "https://github.corp.example/acme/widgets/issues/4"; got != want {
		t.Errorf("SubjectURL() = %q, want %q", got, want)
	}
}
