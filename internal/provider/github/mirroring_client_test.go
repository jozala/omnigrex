package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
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

// A person reads why an Issue cannot be linked and why an entry did not reach
// it, with the status that GitHub answered and nothing of what it said.
func TestAFailureTellsWhatGitHubAnswered(t *testing.T) {
	provider, widgets := clientGitHub(t)
	alice := widgets.AddUser("alice", fakegithub.Write)
	if _, err := widgets.CreateIssue(alice, "Greet", "Hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := widgets.PushBranch(alice, "greeting", map[string]string{"greeting.txt": "Hello\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := widgets.OpenPullRequest(alice, "greeting", "main", "Greet", "Hello"); err != nil {
		t.Fatal(err)
	}
	workItem := linkedWorkItem()
	workItem.Repository = Repository{ID: clientRepository, Owner: "acme", Name: "widgets"}
	read := func(number int64) func() error {
		return func() error {
			existing, err := provider.ReadIssue(t.Context(), workItem.Repository, number)
			if number == 1 && err == nil {
				workItem.Issue = existing.Issue
			}
			return err
		}
	}
	post := func() error {
		entry := said("Ann", "Greet in Polish.")
		entry.Key, entry.WorkItem = "entry-5", workItem
		return provider.PostEntry(t.Context(), entry)
	}
	if err := read(1)(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		fault     *fakegithub.Fault
		try       func() error
		want      string
		permanent bool
	}{
		{name: "a Pull Request", try: read(2), want: "#2 is a Pull Request"},
		{name: "a missing Issue", try: read(3), want: "read Issue #3: GitHub operation failed: GitHub answered 404 Not Found"},
		{name: "an outage", fault: &fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/issues/1", Status: http.StatusServiceUnavailable},
			try: read(1), want: "GitHub answered 503 Service Unavailable"},
		{name: "a locked Issue", fault: &fakegithub.Fault{Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Status: http.StatusForbidden},
			try: post, want: "GitHub answered 403 Forbidden", permanent: true},
		{name: "a refused token", try: func() error {
			_, err := provider.ReadIssue(t.Context(), Repository{ID: clientRepository + 1, Owner: "acme", Name: "widgets"}, 1)
			return err
		}, want: "GitHub answered 422 Unprocessable Entity"},
	} {
		end := func() {}
		if test.fault != nil {
			end = widgets.InjectOutage(*test.fault)
		}
		err := test.try()
		end()
		if err == nil || !strings.Contains(err.Error(), test.want) || errors.Is(err, integration.ErrPermanent) != test.permanent {
			t.Errorf("%s: %v, want %q, permanent: %t", test.name, err, test.want, test.permanent)
		}
	}
	widgets.Close()
	for name, try := range map[string]func() error{"a reading": read(1), "a comment": post} {
		if err := try(); err == nil || !strings.HasSuffix(err.Error(), "GitHub gave no answer") || errors.Is(err, integration.ErrPermanent) {
			t.Errorf("%s without a connection: %v, want that GitHub gave no answer, to be tried again", name, err)
		}
	}
}

// A credential of the Reviewer App is limited to the ID of its repository, as
// the Developer App's is (decision 0106).
func TestTheReviewerCredentialIsOfOneRepository(t *testing.T) {
	var asked int64
	provider := &Integration{config: Config{ReviewerCredential: func(_ context.Context, _, _ string, repositoryID int64) (string, error) {
		asked = repositoryID
		return "reviewer-token", nil
	}}}
	if _, err := provider.reviewerCredential(t.Context(), Repository{ID: 7, Owner: "acme", Name: "widgets"}); err != nil || asked != 7 {
		t.Errorf("the credential was asked for the repository %d, %v, want 7", asked, err)
	}
}
