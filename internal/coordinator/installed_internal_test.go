package coordinator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// listingProvider lists the installed repositories as the test says.
type listingProvider struct {
	*mirroringProvider
	found integration.InstalledRepositories
	err   error
}

func (provider *listingProvider) InstalledRepositories(context.Context, []repository.CodeRepository) (integration.InstalledRepositories, error) {
	return provider.found, provider.err
}

// transient is a failure of an outage (integration.Unreachable).
type transient struct{ error }

func (transient) Transient() bool { return true }

// The list of the installed repositories is unknown until it was read whole or has
// any repository (UI-Q4). When a part of it cannot be read, the rest is stored: an
// outage is a failure, so that the list is soon read again, and a lasting failure is
// logged and holds up nothing.
func TestTheInstalledRepositoriesAreKnownOnceTheyWereListed(t *testing.T) {
	run := mirroringOf(t, false)
	provider := &listingProvider{mirroringProvider: run.provider}
	run.config.Provider = provider
	widgets := repository.CodeRepository{ID: 7, Owner: "acme", Name: "widgets"}
	refused, outage := errors.New("GitHub refused it"), transient{errors.New("GitHub is down")}
	for _, list := range []struct {
		when   string
		found  integration.InstalledRepositories
		err    error
		fails  bool
		logged bool
		names  []string
		known  bool
	}{
		{when: "without any list", err: refused, fails: true},
		{when: "when all of it is unread", found: integration.InstalledRepositories{Unread: refused}, logged: true},
		{when: "with a list that is empty", known: true},
		{when: "with a part that is refused", found: integration.InstalledRepositories{Repositories: []repository.CodeRepository{widgets}, Unread: refused}, logged: true, names: []string{"acme/widgets"}, known: true},
		{when: "with a part that is down", found: integration.InstalledRepositories{Unread: outage}, fails: true, known: true},
	} {
		run.log.Reset()
		provider.found, provider.err = list.found, list.err
		if err := run.FindRepositories(t.Context()); (err != nil) != list.fails {
			t.Errorf("%s: FindRepositories() = %v, want a failure: %t", list.when, err, list.fails)
		}
		if logged := strings.Contains(run.log.String(), "GitHub refused it"); logged != list.logged {
			t.Errorf("%s the log is %q, want why it is unread in it: %t", list.when, run.log.String(), list.logged)
		}
		if names, known, err := run.InstalledRepositories(t.Context()); err != nil || !slices.Equal(names, list.names) || known != list.known {
			t.Errorf("%s: InstalledRepositories() = %q, %t, %v, want %q, %t", list.when, names, known, err, list.names, list.known)
		}
	}
}

// A failure to read an Issue is no refusal while Omnigrex is installed on the
// repository, or does not know. It lasts until somebody acts, unless the Code Host is
// down (UI-Q41).
func TestAFailureToReadAnIssueIsNoRefusal(t *testing.T) {
	refused, outage := errors.New("GitHub refused it"), transient{errors.New("GitHub is down")}
	for name, test := range map[string]struct {
		failure   error
		installed []repository.CodeRepository
	}{
		"in an installed repository": {refused, []repository.CodeRepository{{ID: 3, Owner: "fake", Name: "home"}}},
		"without any list":           {refused, nil},
		"during an outage":           {outage, []repository.CodeRepository{{ID: 3, Owner: "fake", Name: "home"}}},
	} {
		run := mirroringOf(t, false)
		run.must(run.config.Repositories.Installed.Replace(t.Context(), test.installed))
		run.provider.fail = func(string) error { return test.failure }
		result, err := run.LinkIssue(t.Context(), run.reference.ID, 9, byAnn("1"))
		if !errors.Is(err, test.failure) || result != (ActionResult{}) {
			t.Errorf("%s LinkIssue() = %+v, %v, want the failure", name, result, err)
		}
		if NeedsAccess(err) != (test.failure == refused) {
			t.Errorf("%s NeedsAccess(%v) = %t, want it exactly for what lasts until somebody acts", name, err, NeedsAccess(err))
		}
	}
}
