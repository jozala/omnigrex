package github

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

const (
	clientApp          = "omnigrex-developer"
	clientInstallation = 501
	clientRepository   = 9123
)

// clientGitHub is a provider over the real GitHub client and the real
// credentials of the Developer App, and the fake GitHub with acme/widgets that
// they reach.
func clientGitHub(t *testing.T) (*Integration, *fakegithub.Server) {
	t.Helper()
	fake, err := fakegithub.New(fakegithub.Config{
		Owner: "acme", Repository: "widgets", RepositoryID: clientRepository, DefaultBranch: "main",
		Files: map[string]string{"README.md": "widgets\n"}, WebhookSecret: []byte("secret"), Now: time.Now,
		Apps: []fakegithub.App{{Slug: clientApp, ID: 101, InstallationID: clientInstallation, Permissions: githubapi.DeveloperAppPermissions()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fake.Close)
	client, err := githubapi.NewAPIClient(nil, fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := githubapi.NewRepositoryInstallationCredentialProvider(appJWT(fake.AppJWT(clientApp)), client, githubapi.DeveloperAppPermissions(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Integration{config: Config{
		GitHub: client, Credential: credentials.RepositoryCredential,
		Apps:           func(context.Context) ([]string, error) { return []string{clientApp + "[bot]"}, nil },
		DeveloperLogin: func(context.Context) (string, error) { return clientApp + "[bot]", nil },
	}}, fake
}

type appJWT string

func (jwt appJWT) AppJWT(context.Context) (string, error) { return string(jwt), nil }

// A repository was renamed, another one took its old name, and Omnigrex does
// not know that yet. GitHub answers for the other repository then, without a
// redirect, and nothing of the Work Item may get there. Once Omnigrex knows the
// new name, mirroring goes on.
func TestNothingReachesTheRepositoryThatTookTheNameOver(t *testing.T) {
	provider, widgets := clientGitHub(t)
	alice := widgets.AddUser("alice", fakegithub.Write)
	other, err := widgets.AddRepository("gadgets", clientRepository+1, map[string]string{"README.md": "gadgets\n"})
	if err != nil {
		t.Fatal(err)
	}
	for _, repository := range []*fakegithub.Server{widgets, other} {
		if _, err := repository.CreateIssue(alice, "Greet", "Hello"); err != nil {
			t.Fatal(err)
		}
	}
	linked, err := provider.ReadIssue(t.Context(), Repository{ID: clientRepository, Owner: "acme", Name: "widgets"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	workItem := linkedWorkItem()
	workItem.Issue = linked.Issue
	mirror := func(name string) map[string]error {
		workItem.Repository = Repository{ID: clientRepository, Owner: "acme", Name: name}
		entry := said("Ann", "For the people of this repository.")
		entry.Key, entry.WorkItem = "entry-5", workItem
		_, written := provider.WriteIssue(t.Context(), integration.IssueWrite{WorkItem: workItem, Titles: textsOf("Greet", "Greet all"), Descriptions: textsOf("Hello")})
		unlinked := workItem
		unlinked.Issue = Issue{}
		_, created := provider.CreateIssue(t.Context(), integration.IssueCreation{WorkItem: unlinked, Titles: textsOf("Greet"), Descriptions: textsOf("Hello")})
		return map[string]error{"PostEntry": provider.PostEntry(t.Context(), entry), "WriteIssue": written, "CreateIssue": created}
	}
	for what, err := range mirror("gadgets") {
		if !errors.Is(err, integration.ErrPermanent) {
			t.Errorf("%s under the name that another repository has = %v, want a permanent failure", what, err)
		}
	}
	for _, mutation := range other.Mutations() {
		if mutation.Actor == clientApp+"[bot]" {
			t.Errorf("the other repository got %+v, want nothing of the Work Item", mutation)
		}
	}
	for what, err := range mirror("widgets") {
		if err != nil {
			t.Errorf("%s under the new name = %v, want it done", what, err)
		}
	}
}
