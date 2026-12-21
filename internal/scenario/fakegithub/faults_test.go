package fakegithub_test

// Phase-two V2 (Q14): injected faults let scenarios prove that the
// coordinator's effect jobs retry and that their retries are idempotent. A
// fault before the call leaves GitHub unchanged; a fault after it applied
// the call is a lost response of a mutation that happened.

import (
	"context"
	"errors"
	"net/http"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func TestInjectedFaultsFailMatchingCallsBeforeOrAfterApplying(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Faults", "Body")
	fixture.must(err)
	labels := path("/issues/1/labels")

	before := fixture.fake.InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: labels, Body: "first", Status: http.StatusBadGateway, Times: 1})
	after := fixture.fake.InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: labels, Body: "second", Status: http.StatusBadGateway, AfterApply: true, Times: 1})
	always := fixture.fake.InjectFault(fakegithub.Fault{Method: http.MethodDelete, Path: path("/issues/1/labels/first"), Status: http.StatusServiceUnavailable, Times: -1})

	wantStatus := func(what string, err error, status int) {
		t.Helper()
		var apiErr *githubapi.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != status {
			t.Fatalf("%s error = %v, want HTTP %d", what, err, status)
		}
	}
	_, err = fixture.client.AddIssueLabels(ctx, fixture.token, owner, repository, issue, []string{"first"})
	wantStatus("the first label before its fault", err, http.StatusBadGateway)
	if _, err := fixture.client.AddIssueLabels(ctx, fixture.token, owner, repository, issue, []string{"first"}); err != nil {
		t.Fatalf("retried first label error = %v", err)
	}
	_, err = fixture.client.AddIssueLabels(ctx, fixture.token, owner, repository, issue, []string{"second"})
	wantStatus("the second label after its fault", err, http.StatusBadGateway)
	for range 3 {
		wantStatus("removing the first label", fixture.client.RemoveIssueLabel(ctx, fixture.token, owner, repository, issue, "first"), http.StatusServiceUnavailable)
	}

	requireMutations(t, fixture.fake.Mutations(), []semanticMutation{
		{actorRequest{"alice", http.MethodPost, path("/issues")}, nil},
		{actorRequest{developerBot, http.MethodPost, labels}, map[string]string{"labels": "first"}},
		{actorRequest{developerBot, http.MethodPost, labels}, map[string]string{"labels": "second"}},
	})
	if got := fixture.fake.Projection().Issues[0].Labels; len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Errorf("Issue labels = %q, want first and second: the fault after the call applied it, the one before did not", got)
	}
	if before() != 1 || after() != 1 || always() != 3 {
		t.Errorf("fault hits = %d, %d, %d, want 1, 1, 3", before(), after(), always())
	}
}

// V2 review fix round 1 (I4): a fault with an Actor fails only the calls of
// the App whose bot login it names, so a scenario can tell which App's
// credential a read used.
func TestInjectedFaultsWithAnActorFailOnlyThatAppsCalls(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Faults", "Body")
	fixture.must(err)
	labels := path("/issues/1/labels")

	other := fixture.fake.InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: labels, Actor: "omnigrex-reviewer[bot]", Status: http.StatusBadGateway, Times: -1})
	if _, err := fixture.client.ListIssueLabels(ctx, fixture.token, owner, repository, issue); err != nil {
		t.Fatalf("the Developer App's read under another App's fault error = %v", err)
	}
	own := fixture.fake.InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: labels, Actor: developerBot, Status: http.StatusBadGateway, Times: -1})
	_, err = fixture.client.ListIssueLabels(ctx, fixture.token, owner, repository, issue)
	var apiErr *githubapi.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("the Developer App's read under its own fault error = %v, want HTTP 502", err)
	}
	if other() != 0 || own() != 1 {
		t.Errorf("fault hits = %d, %d, want 0 and 1", other(), own())
	}
}

// A truncated fault answers 200 with a JSON body cut short, as a reset
// connection leaves it, so the client's read fails without a GitHub error
// status, and the next read succeeds.
func TestATruncatedFaultCutsTheResponseShort(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Faults", "Body")
	fixture.must(err)
	truncated := fixture.fake.InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: path("/issues/1"), Truncated: true, Times: 1})

	_, err = fixture.client.GetIssue(ctx, fixture.token, owner, repository, issue)
	var apiErr *githubapi.APIError
	if err == nil || errors.As(err, &apiErr) {
		t.Fatalf("GetIssue() of a truncated response error = %v, want a failure without a GitHub error status", err)
	}
	if _, err := fixture.client.GetIssue(ctx, fixture.token, owner, repository, issue); err != nil {
		t.Fatalf("GetIssue() after the truncated response error = %v", err)
	}
	if truncated() != 1 {
		t.Errorf("truncated fault hits = %d, want 1", truncated())
	}
}
