package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

type fixedJWT string

func (jwt fixedJWT) AppJWT(context.Context) (string, error) { return string(jwt), nil }

// authenticatedApps answers GET /app for each App JWT and counts the calls.
type authenticatedApps struct {
	apps  map[string]githubapi.AuthenticatedApp
	err   error
	calls int
}

func (apps *authenticatedApps) GetAuthenticatedApp(_ context.Context, jwt string) (githubapi.AuthenticatedApp, error) {
	apps.calls++
	if apps.err != nil {
		return githubapi.AuthenticatedApp{}, apps.err
	}
	return apps.apps[jwt], nil
}

func TestAppLoginsResolveOnceFromTheAuthenticatedApps(t *testing.T) {
	api := &authenticatedApps{err: errors.New("GitHub is unavailable")}
	developer, reviewer := &appLogin{api: api, signer: fixedJWT("developer")}, &appLogin{api: api, signer: fixedJWT("reviewer")}
	logins := appLogins{developer, reviewer}
	if _, err := logins.resolve(t.Context()); err == nil {
		t.Fatal("resolve() succeeded while GitHub was unavailable")
	}
	api.err = nil
	api.apps = map[string]githubapi.AuthenticatedApp{"developer": {ID: 1, Slug: "acme-developer"}, "reviewer": {ID: 2}}
	if _, err := logins.resolve(t.Context()); err == nil {
		t.Fatal("resolve() succeeded for an App without a slug")
	}
	if _, err := reviewer.resolve(t.Context()); err == nil {
		t.Fatal("the Reviewer App's login resolved without a slug")
	}
	api.apps["reviewer"] = githubapi.AuthenticatedApp{ID: 2, Slug: "acme-reviewer"}
	api.calls = 0
	for range 2 {
		got, err := logins.resolve(t.Context())
		if err != nil || !slices.Equal(got, []string{"acme-developer[bot]", "acme-reviewer[bot]"}) {
			t.Fatalf("resolve() = %q, %v, want both bot logins", got, err)
		}
		if login, err := developer.resolve(t.Context()); err != nil || login != "acme-developer[bot]" {
			t.Fatalf("the Developer App's login = %q, %v", login, err)
		}
		if login, err := reviewer.resolve(t.Context()); err != nil || login != "acme-reviewer[bot]" {
			t.Fatalf("the Reviewer App's login = %q, %v", login, err)
		}
	}
	if api.calls != 1 {
		t.Errorf("GET /app calls = %d after the Developer App resolved, want one for the Reviewer App: resolved logins are kept", api.calls)
	}
}

// Each App's login comes from that App's own identity: the Reviewer App's
// login is the Reviewer signer's App, whatever the order of the Apps.
func TestEachAppLoginIsItsOwnAppsIdentity(t *testing.T) {
	api := &authenticatedApps{apps: map[string]githubapi.AuthenticatedApp{
		"developer": {ID: 1, Slug: "acme-developer"}, "reviewer": {ID: 2, Slug: "acme-reviewer"},
	}}
	developer, reviewer := &appLogin{api: api, signer: fixedJWT("developer")}, &appLogin{api: api, signer: fixedJWT("reviewer")}
	if got, err := (appLogins{reviewer, developer}).resolve(t.Context()); err != nil || !slices.Equal(got, []string{"acme-reviewer[bot]", "acme-developer[bot]"}) {
		t.Fatalf("resolve() = %q, %v", got, err)
	}
	if login, err := reviewer.resolve(t.Context()); err != nil || login != "acme-reviewer[bot]" {
		t.Errorf("the Reviewer App's login = %q, %v, want its own App's", login, err)
	}
	if login, err := developer.resolve(t.Context()); err != nil || login != "acme-developer[bot]" {
		t.Errorf("the Developer App's login = %q, %v, want its own App's", login, err)
	}
}

func TestConsumeResultsRetriesAFailureAndStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls int
	var reported []error
	failure := errors.New("result store unavailable")
	consume := func(context.Context) (bool, error) {
		calls++
		switch calls {
		case 1:
			return false, failure
		case 2:
			return true, nil
		default:
			cancel()
			return false, nil
		}
	}
	err := consumeResults(consume, time.Millisecond, time.Millisecond, func(err error) { reported = append(reported, err) })(ctx)
	if !errors.Is(err, context.Canceled) || calls != 3 || len(reported) != 1 || !errors.Is(reported[0], failure) {
		t.Fatalf("consumeResults() = %v after %d calls with reported %v, want the failure reported, the retry consumed, and cancellation", err, calls, reported)
	}
}
