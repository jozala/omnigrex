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
	logins := &appLogins{api: api, signers: []githubapi.AppJWTProvider{fixedJWT("developer"), fixedJWT("reviewer")}}
	if _, err := logins.resolve(t.Context()); err == nil {
		t.Fatal("resolve() succeeded while GitHub was unavailable")
	}
	api.err = nil
	api.apps = map[string]githubapi.AuthenticatedApp{"developer": {ID: 1, Slug: "acme-developer"}, "reviewer": {ID: 2}}
	if _, err := logins.resolve(t.Context()); err == nil {
		t.Fatal("resolve() succeeded for an App without a slug")
	}
	api.apps["reviewer"] = githubapi.AuthenticatedApp{ID: 2, Slug: "acme-reviewer"}
	api.calls = 0
	for range 2 {
		got, err := logins.resolve(t.Context())
		if err != nil || !slices.Equal(got, []string{"acme-developer[bot]", "acme-reviewer[bot]"}) {
			t.Fatalf("resolve() = %q, %v, want both bot logins", got, err)
		}
	}
	if api.calls != 2 {
		t.Errorf("GET /app calls = %d, want one per App: resolved logins are kept", api.calls)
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
