package doctor

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/config"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// developerAppEvents is the Developer App's required webhook event policy
// with V5's human triggers: a github_push trigger fires on the Push event,
// so the App that receives the webhooks subscribes to it (V5 round-1
// decision D2).
var developerAppEvents = []string{"issues", "issue_comment", "pull_request", "pull_request_review", "push", "repository"}

// preV5DeveloperAppEvents is the Developer App's event policy before V5,
// without the Push event.
var preV5DeveloperAppEvents = []string{"issues", "issue_comment", "pull_request", "pull_request_review", "repository"}

const eventSubscriptionMismatch = "GitHub App event subscriptions do not match the required policy"

// developerPreflight is a production state whose GitHub API serves the
// authenticated Developer App with events and its required permissions.
func developerPreflight(t *testing.T, events []string) *productionState {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/app" {
			http.NotFound(response, request)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(githubapi.AuthenticatedApp{ID: 101, Slug: "omnigrex-developer", Events: events, Permissions: githubapi.DeveloperAppPermissions()})
	}))
	t.Cleanup(server.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := githubapi.NewAppJWTSigner(101, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), wallClock{})
	if err != nil {
		t.Fatal(err)
	}
	return &productionState{
		settings:  config.Config{GitHubAPIURL: server.URL, GitHubDeveloperAppID: 101, ReadinessTimeout: 5 * time.Second},
		developer: signer,
	}
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// Preflight requires the Push event of the Developer App, which receives
// the webhooks, now that a github_push trigger fires on it (D2): the
// subscription set before V5 fails the event check, and the set with Push
// passes it (the checks after it, such as the webhook configuration, are
// outside this test).
func TestDeveloperPreflightRequiresThePushEvent(t *testing.T) {
	err := developerPreflight(t, preV5DeveloperAppEvents).checkDeveloperInstallation(context.Background())
	if err == nil || err.Error() != eventSubscriptionMismatch {
		t.Errorf("preflight of a Developer App without the Push event: error = %v, want %q", err, eventSubscriptionMismatch)
	}
	err = developerPreflight(t, developerAppEvents).checkDeveloperInstallation(context.Background())
	if err != nil && err.Error() == eventSubscriptionMismatch {
		t.Errorf("preflight of a Developer App subscribed to %q: error = %v, want the event check to pass", developerAppEvents, err)
	}
}

// Doctor says that the setting leaves out the account of the repository.
func TestDeveloperPreflightRequiresAnAllowedAccount(t *testing.T) {
	state := developerPreflight(t, developerAppEvents)
	state.repo = Repository{Owner: "acme", Name: "app"}
	const want = "OMNIGREX_GITHUB_ACCOUNTS does not name acme, so Omnigrex ignores its repositories"
	state.settings.GitHubAccounts = []string{"zebra"}
	if err := state.checkDeveloperInstallation(t.Context()); err == nil || err.Error() != want {
		t.Errorf("preflight of a repository of another account: error = %v, want %q", err, want)
	}
	state.settings.GitHubAccounts = []string{"zebra", "Acme"}
	if err := state.checkDeveloperInstallation(t.Context()); err != nil && err.Error() == want {
		t.Errorf("preflight of a repository of an allowed account: error = %v, want the account check to pass", err)
	}
}

// githubEventNames maps the GitHub App settings' display names of webhook
// events to their event names.
var githubEventNames = map[string]string{
	"Issues": "issues", "Issue comment": "issue_comment", "Pull request": "pull_request",
	"Pull request review": "pull_request_review", "Push": "push", "Repository": "repository",
}

// The operator guide lists the Developer App's webhook subscriptions as the
// preflight requires them, Push included (D2).
func TestTheOperatorGuideListsTheDeveloperAppEvents(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "operators", "github-apps.md"))
	if err != nil {
		t.Fatal(err)
	}
	var subscription string
	for line := range strings.SplitSeq(string(guide), "\n") {
		if strings.HasPrefix(line, "Subscribe to exactly ") {
			if subscription != "" {
				t.Fatalf("the guide has more than one subscription list: %q and %q", subscription, line)
			}
			subscription = line
		}
	}
	if subscription == "" {
		t.Fatal("the guide has no Developer App subscription list starting \"Subscribe to exactly \"")
	}
	var listed []string
	for _, match := range regexp.MustCompile(`\*\*([^*]+)\*\*`).FindAllStringSubmatch(subscription, -1) {
		name, known := githubEventNames[match[1]]
		if !known {
			t.Errorf("the subscription list names the unknown event %q", match[1])
			continue
		}
		listed = append(listed, name)
	}
	slices.Sort(listed)
	want := slices.Sorted(slices.Values(developerAppEvents))
	if !slices.Equal(listed, want) {
		t.Errorf("the guide's subscription list %q names %q, want %q", subscription, listed, want)
	}
}
