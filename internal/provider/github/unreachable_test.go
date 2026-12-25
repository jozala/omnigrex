package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// Also when Omnigrex cannot get the credential that a read needs, the provider
// tells an outage of GitHub, after which the same request succeeds, from
// a failure that somebody has to end (UI-Q41).
func TestUnreachableTellsAnOutageFromOtherFailures(t *testing.T) {
	widgets := integration.WorkItemReference{ID: "w", Number: 1, Repository: Repository{ID: clientRepository, Owner: "acme", Name: "widgets"}}
	read := func(ctx context.Context, provider *Integration) error {
		reads, err := provider.Reads(ctx, "", widgets)
		if err == nil {
			_, err = reads.DefaultBranchCommit(ctx)
		}
		return err
	}
	for status, want := range map[int]bool{
		http.StatusServiceUnavailable: true, http.StatusBadGateway: true, http.StatusTooManyRequests: true,
		http.StatusUnauthorized: false, http.StatusForbidden: false, http.StatusNotFound: false,
	} {
		provider, github := clientGitHub(t)
		github.InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets", Status: status})
		if err := read(t.Context(), provider); err == nil || integration.Unreachable(err) != want {
			t.Errorf("while GitHub answers %d a read fails with %v, unreachable: %t, want %t", status, err, !want, want)
		}
	}

	provider, github := clientGitHub(t)
	if err := read(t.Context(), provider); err != nil || integration.Unreachable(err) {
		t.Fatalf("a read of GitHub = %v, want none", err)
	}
	github.Close()
	withoutCredential, gone := clientGitHub(t)
	gone.Close()
	for what, provider := range map[string]*Integration{"with": provider, "without": withoutCredential} {
		if err := read(t.Context(), provider); err == nil || !integration.Unreachable(err) {
			t.Errorf("when GitHub is gone, a read %s a credential fails with %v, want it to be unreachable", what, err)
		}
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { _, _ = response.Write([]byte("<html>")) }))
	defer proxy.Close()
	client, err := githubapi.NewAPIClient(nil, proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	provider.config.GitHub, provider.config.Credential = client, func(context.Context, string, string, int64) (string, error) { return "token", nil }
	if err := read(t.Context(), provider); err == nil || integration.Unreachable(err) {
		t.Errorf("an answer that is not GitHub's fails with %v, want it not to be an outage", err)
	}
}
