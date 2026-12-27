package coordinator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// listingProvider lists the installed repositories as the test says, and reads any of
// them unless fail says otherwise.
type listingProvider struct {
	*mirroringProvider
	found integration.InstalledRepositories
	err   error
	// lists counts the listings.
	lists int
}

func (provider *listingProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return withoutCommit{}, provider.failure("open")
}

// withoutCommit are the reads of a repository that has no commit yet.
type withoutCommit struct{ integration.Reads }

var errNoCommit = errors.New("the repository is empty")

func (withoutCommit) DefaultBranchCommit(context.Context) (string, error) { return "", errNoCommit }

// listing makes the run list its installed repositories as the provider that it returns
// says.
func (run *mirroringRun) listing() *listingProvider {
	provider := &listingProvider{mirroringProvider: run.provider}
	run.config.Provider = provider
	return provider
}

var (
	// home is the repository of the Work Item, and other another one of its owner.
	home  = repository.CodeRepository{ID: 3, Owner: "fake", Name: "home"}
	other = repository.CodeRepository{ID: 4, Owner: "fake", Name: "other"}
)

func (provider *listingProvider) InstalledRepositories(ctx context.Context, _ []repository.CodeRepository) (integration.InstalledRepositories, error) {
	provider.lists++
	return provider.found, cmp.Or(provider.err, ctx.Err())
}

// transient is a failure of an outage (integration.Unreachable).
type transient struct{ error }

func (transient) Transient() bool { return true }

// The list of the installed repositories is unknown until it was read whole or has
// any repository (UI-Q4). When a part of it cannot be read, the rest is stored: an
// outage is a failure, so that the list is soon read again, and a lasting failure is
// logged and holds up nothing. An empty list with an owner whose repositories were never
// read tells nothing.
func TestTheInstalledRepositoriesAreKnownOnceTheyWereListed(t *testing.T) {
	run := mirroringOf(t, false)
	provider := run.listing()
	widgets := repository.CodeRepository{ID: 7, Owner: "acme", Name: "widgets"}
	refused, outage := errors.New("GitHub refused it"), transient{errors.New("GitHub is down")}
	unread := func(errs ...error) (parts []integration.UnreadRepositories) {
		for index, err := range errs {
			parts = append(parts, integration.UnreadRepositories{Owner: []string{"zebra", "yak"}[index], Err: err})
		}
		return parts
	}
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
		{when: "when all of it is unread", found: integration.InstalledRepositories{Unread: unread(refused)}, logged: true},
		{when: "with a list that is empty", known: true},
		{when: "with a part that is refused", found: integration.InstalledRepositories{Repositories: []repository.CodeRepository{widgets}, Unread: unread(refused)}, logged: true, names: []string{"acme/widgets"}, known: true},
		{when: "with a part that is down", found: integration.InstalledRepositories{Unread: unread(outage)}, fails: true},
		{when: "with a part that is down and one that is refused", found: integration.InstalledRepositories{Unread: unread(outage, refused)}, fails: true, logged: true},
		{when: "after the parts can be read", known: true},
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
		"in an installed repository": {refused, []repository.CodeRepository{home}},
		"without any list":           {refused, nil},
		"during an outage":           {outage, []repository.CodeRepository{other}},
	} {
		run := mirroringOf(t, false)
		_, err := run.config.Repositories.Installed.Replace(t.Context(), test.installed)
		run.must(err)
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

// That the stored list lacks a repository is no reason by itself (UI-Q4). Who asks for
// an Issue there has Omnigrex ask the Code Host: the write goes on when that answers,
// and is refused when that says that Omnigrex is not installed, or fails while the list
// was read whole. A list with a gap tells nothing, so the failure is then what it is,
// and a new Issue is created later.
func TestARepositoryThatTheListLacksIsAskedFor(t *testing.T) {
	refused, outage := errors.New("GitHub refused it"), transient{errors.New("GitHub is down")}
	gone := fmt.Errorf("get a token: %w", integration.ErrNotInstalled)
	whole := []integration.InstalledRepositories{{Repositories: []repository.CodeRepository{other}}}
	gap := []integration.InstalledRepositories{{Repositories: []repository.CodeRepository{other}, Unread: []integration.UnreadRepositories{{Owner: "Fake", Err: refused}}}}
	const reason = "Omnigrex is not installed on fake/home."
	for name, test := range map[string]struct {
		lists           []integration.InstalledRepositories
		failure         error
		page            string
		created, linked ActionResult
		fails           error
	}{
		"a whole list, and it is there":         {lists: whole, page: reason, created: ActionResult{Accepted: true}, linked: ActionResult{Accepted: true}},
		"a whole list during an outage":         {lists: whole, failure: outage, page: reason, created: ActionResult{Reason: reason}, linked: ActionResult{Reason: reason}},
		"a whole list, and it is refused":       {lists: whole, failure: refused, page: reason, created: ActionResult{Reason: reason}, linked: ActionResult{Reason: reason}},
		"a gap, and it is there":                {lists: gap, created: ActionResult{Accepted: true}, linked: ActionResult{Accepted: true}},
		"a gap during an outage":                {lists: gap, failure: outage, created: ActionResult{Accepted: true}, fails: outage},
		"a gap, and it is refused":              {lists: gap, failure: refused, created: ActionResult{Accepted: true}, fails: refused},
		"a gap that stays, and it is refused":   {lists: append(slices.Clone(gap), gap...), failure: refused, created: ActionResult{Accepted: true}, fails: refused},
		"a gap, and it is not installed":        {lists: gap, failure: gone, created: ActionResult{Reason: reason}, linked: ActionResult{Reason: reason}},
		"a gap since a whole list, and refused": {lists: append(slices.Clone(whole), gap...), failure: refused, page: reason, created: ActionResult{Reason: reason}, linked: ActionResult{Reason: reason}},
	} {
		t.Run(name, func(t *testing.T) {
			for what, act := range map[string]func(run *mirroringRun) (ActionResult, error){
				"CreateIssue": func(run *mirroringRun) (ActionResult, error) {
					return run.CreateIssue(t.Context(), run.reference.ID, byAnn("1"))
				},
				"LinkIssue": func(run *mirroringRun) (ActionResult, error) {
					return run.LinkIssue(t.Context(), run.reference.ID, 9, byAnn("1"))
				},
			} {
				run := mirroringOf(t, false)
				provider := run.listing()
				run.provider.existing = integration.ExistingIssue{Issue: repository.LinkedIssue{ID: 90, Number: 9}}
				for _, list := range test.lists {
					provider.found = list
					run.must(run.FindRepositories(t.Context()))
				}
				page, _, err := run.mirroringOf(t.Context(), run.item())
				if err != nil || page.Reason != test.page || (page.Key == "") != (test.page != "") {
					t.Errorf("before %s the page has %+v, %v, want the reason %q", what, page, err, test.page)
				}
				run.provider.fail = func(string) error { return test.failure }
				// The list has it once it is read again, whatever was missed.
				provider.found = integration.InstalledRepositories{Repositories: []repository.CodeRepository{home, other}}
				want, fails := test.created, error(nil)
				if what == "LinkIssue" {
					want, fails = test.linked, test.fails
				}
				if want.Accepted {
					want.By = ann
				}
				if result, err := act(run); result != want || !errors.Is(err, fails) || fails != nil && NeedsAccess(err) != (fails == refused) {
					t.Errorf("%s() = %+v, %v, want %+v, %v", what, result, err, want, fails)
				}
				names, _, err := run.InstalledRepositories(t.Context())
				// A list that claims nothing wrong is not read for that.
				if again := test.failure == nil && test.page != ""; err != nil || slices.Contains(names, "fake/home") != again {
					t.Errorf("after %s the list is %q, %v, want it read again: %t", what, names, err, again)
				}
			}
		})
	}
}

// A page stops saying that Omnigrex is not installed once any read for it found the
// repository, also when the list cannot be read again (UI-Q4).
func TestAReadThatFindsTheRepositoryCorrectsThePage(t *testing.T) {
	run := mirroringOf(t, false)
	provider := run.listing()
	provider.found.Repositories = []repository.CodeRepository{other}
	run.must(run.FindRepositories(t.Context()))
	provider.err = errOutage
	reason := func() string {
		t.Helper()
		page, _, err := run.mirroringOf(t.Context(), run.item())
		run.must(err)
		return page.Reason
	}
	if got := reason(); got != "Omnigrex is not installed on fake/home." {
		t.Fatalf("before the read the page says %q, want that Omnigrex is not installed", got)
	}
	listener := run.Listen()
	defer listener.Leave()
	if _, err := run.readsForPerson(t.Context(), run.reference).DefaultBranchCommit(t.Context()); !errors.Is(err, errNoCommit) {
		t.Fatalf("the read = %v, want that the repository has no commit", err)
	}
	if got := reason(); got != "" {
		t.Errorf("after the read the page says %q, want nothing against an Issue", got)
	}
	// The stored list stays, so nothing else tells the open page.
	if changed, _, err := listener.Take(t.Context()); err != nil || len(changed) != 1 {
		t.Errorf("after the read the open pages are told of %q, %v, want the Work Item", changed, err)
	}

	provider.err = nil
	run.must(run.FindRepositories(t.Context()))
	provider.found.Repositories = []repository.CodeRepository{home, other}
	left, leave := context.WithCancel(t.Context())
	leave()
	run.reached(left, run.reference)
	if names, _, err := run.InstalledRepositories(t.Context()); err != nil || !slices.Contains(names, "fake/home") {
		t.Errorf("after a read of a person who left the list is %q, %v, want it read again", names, err)
	}
}

// GitHub gives a credential for a repository only where Omnigrex is installed, so with
// one a stale list is wrong, whatever fails afterwards (UI-Q4): an Issue is asked for in
// a repository without a commit, and an Issue that cannot be read is that failure.
func TestAFailureAfterTheCredentialIsNotThatOmnigrexIsNotInstalled(t *testing.T) {
	run := mirroringOf(t, false)
	provider := run.listing()
	provider.found.Repositories = []repository.CodeRepository{other}
	run.must(run.FindRepositories(t.Context()))
	provider.err = errOutage
	refused := errors.New("GitHub refused it")
	run.provider.fail = func(what string) error {
		if what == "read" {
			return refused
		}
		return nil
	}
	if result, err := run.LinkIssue(t.Context(), run.reference.ID, 9, byAnn("1")); result != (ActionResult{}) || !errors.Is(err, refused) {
		t.Errorf("LinkIssue() = %+v, %v, want the failure to read the Issue", result, err)
	}

	provider.err = nil
	run.must(run.FindRepositories(t.Context()))
	provider.found.Repositories = []repository.CodeRepository{home, other}
	if result, err := run.CreateIssue(t.Context(), run.reference.ID, byAnn("2")); err != nil || !result.Accepted {
		t.Errorf("CreateIssue() = %+v, %v, want it accepted", result, err)
	}
	if names, _, err := run.InstalledRepositories(t.Context()); err != nil || !slices.Contains(names, "fake/home") {
		t.Errorf("after the credential the list is %q, %v, want it read again", names, err)
	}
}

// A repository for a new Work Item is found by its name in a list that is read again
// when the last one lacks it (UI-Q4).
func TestANewWorkItemFindsARepositoryThatTheListLacks(t *testing.T) {
	refused, outage := errors.New("GitHub refused it"), transient{errors.New("GitHub is down")}
	without := integration.InstalledRepositories{Repositories: []repository.CodeRepository{other}}
	with := integration.InstalledRepositories{Repositories: []repository.CodeRepository{home, other}}
	gapOf := func(owner string, err error) integration.InstalledRepositories {
		return integration.InstalledRepositories{Unread: []integration.UnreadRepositories{{Owner: owner, Err: err}}}
	}
	for name, test := range map[string]struct {
		first, then integration.InstalledRepositories
		err, fails  error
	}{
		"which is there now":                 {first: without, then: with},
		"which is not there":                 {first: without, then: without, fails: ErrNoRepository},
		"which is not there, by another gap": {first: gapOf("zebra", refused), then: gapOf("zebra", refused), fails: ErrNoRepository},
		"during an outage after a whole one": {first: without, err: outage, fails: ErrNoRepository},
		"during an outage after a gap":       {first: gapOf("fake", refused), err: outage, fails: outage},
		"with a gap that lasts":              {first: gapOf("fake", refused), then: gapOf("fake", refused), fails: refused},
	} {
		run := mirroringOf(t, false)
		provider := run.listing()
		provider.found = test.first
		run.must(run.FindRepositories(t.Context()))
		provider.found, provider.err = test.then, test.err
		in, err := run.installedRepository(t.Context(), "fake/home")
		if !errors.Is(err, test.fails) || (in == home) != (test.fails == nil) {
			t.Errorf("%s installedRepository() = %+v, %v, want the failure %v", name, in, err, test.fails)
		}
		if NeedsAccess(err) != (test.fails == refused) || integration.Unreachable(err) != (test.fails == outage) {
			t.Errorf("%s the failure %v is not told as the one that it is", name, err)
		}
	}
}

// overtakenList runs overtake between a reading of the stored list and its use, once
// skip readings are over.
type overtakenList struct {
	repository.InstalledRepositories
	skip     int
	overtake func()
}

func (list *overtakenList) List(ctx context.Context) ([]repository.CodeRepository, error) {
	stored, err := list.InstalledRepositories.List(ctx)
	if overtake := list.overtake; overtake != nil && list.skip == 0 {
		list.overtake = nil
		overtake()
	}
	list.skip--
	return stored, err
}

// A list with a gap that somebody reads while Omnigrex reads all of it again still tells
// nothing: that the new list is whole says nothing about the old one (UI-Q4).
func TestAnOldListIsNotJudgedByWhatANewerReadingKnows(t *testing.T) {
	refused := errors.New("GitHub refused it")
	for name, test := range map[string]struct {
		skip  int
		tells func(run *mirroringRun) (bool, error)
	}{
		"the page of a Work Item": {0, func(run *mirroringRun) (bool, error) { return run.uninstalled(t.Context(), home) }},
		"the list for a new one": {0, func(run *mirroringRun) (bool, error) {
			_, known, err := run.InstalledRepositories(t.Context())
			return known, err
		}},
		// It reads the list itself before, in vain.
		"the creation of one": {2, func(run *mirroringRun) (bool, error) {
			_, err := run.installedRepository(t.Context(), "fake/home")
			if errors.Is(err, refused) {
				err = nil
			}
			return errors.Is(err, ErrNoRepository), err
		}},
	} {
		run := mirroringOf(t, false)
		provider := run.listing()
		provider.found.Unread = []integration.UnreadRepositories{{Owner: "fake", Err: refused}}
		run.must(run.FindRepositories(t.Context()))
		run.config.Repositories.Installed = &overtakenList{InstalledRepositories: run.config.Repositories.Installed, skip: test.skip, overtake: func() {
			provider.found = integration.InstalledRepositories{Repositories: []repository.CodeRepository{home}}
			run.must(run.FindRepositories(t.Context()))
		}}
		if told, err := test.tells(run); err != nil || told {
			t.Errorf("%s = %t, %v, want that the old list tells nothing", name, told, err)
		}
	}
}

// Of several requests that find the same repository missing in the list, one reads it
// again, and those that waited meanwhile take what it found (UI-Q4).
func TestAWrongListIsReadAgainOnce(t *testing.T) {
	run := mirroringOf(t, false)
	provider := run.listing()
	provider.found.Repositories = []repository.CodeRepository{other}
	run.must(run.FindRepositories(t.Context()))
	provider.found.Repositories = []repository.CodeRepository{home, other}
	run.config.Repositories.Installed = &overtakenList{InstalledRepositories: run.config.Repositories.Installed, overtake: func() { run.reached(t.Context(), run.reference) }}
	provider.lists = 0
	run.reached(t.Context(), run.reference)
	if provider.lists != 1 {
		t.Errorf("two requests at once read the list %d times, want once", provider.lists)
	}
}

// The worker reads the list again every hour, and within a minute after any reading
// failed, also one that a page caused (decision 0106).
func TestTheListIsReadAgainSoonAfterAnyReadingFailed(t *testing.T) {
	run := mirroringOf(t, false)
	provider := run.listing()
	provider.found.Repositories = []repository.CodeRepository{other}
	// The worker asks each minute, and reports whether that read the list.
	reads := func() bool {
		provider.lists = 0
		run.now = run.now.Add(time.Minute)
		if err := run.FindRepositoriesAgain(t.Context(), time.Hour); !errors.Is(err, provider.err) {
			t.Fatalf("FindRepositoriesAgain() = %v, want the failure %v", err, provider.err)
		}
		return provider.lists != 0
	}
	if !reads() || reads() {
		t.Error("the list is not read exactly once at the start")
	}
	provider.err = errOutage
	run.reached(t.Context(), run.reference)
	if !reads() || !reads() {
		t.Error("the list is not read each minute after a page could not read it")
	}
	provider.err = nil
	if !reads() || reads() {
		t.Error("the list is not left alone once it was read")
	}
	run.now = run.now.Add(58 * time.Minute)
	if !reads() {
		t.Error("the list is not read again after an hour")
	}
}
