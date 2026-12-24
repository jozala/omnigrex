package coordinator_test

// F2e-2 r1 correctness finding 1 (the V5 r1 nit, kept across the provider
// boundary): the GitHub provider reads GitHub for a human's occurrence only
// once the core says it matters. An occurrence on an Issue without a Work
// Item costs no GitHub request at all, and one that matches no trigger of
// the Work Item's Workflow no read of the actor's role.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// countedRequests records every request the provider sends GitHub. A
// request under the path prefix renamed, if set, is served by the fake under
// its old prefix, as GitHub serves a renamed repository under both names.
// lookups records the provider's resolutions of the Omnigrex Apps' bot
// logins, the Developer and Reviewer Apps' logins, and the Reviewer App's
// credential (F2e-3a: F2e-2 r3 integrity nit 2).
type countedRequests struct {
	mutex   sync.Mutex
	paths   []string
	lookups []string
	renamed struct{ from, to string }
	// observe, if set, sees each request before it is sent.
	observe func(*http.Request)
}

func (counted *countedRequests) lookup(name string) {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	counted.lookups = append(counted.lookups, name)
}

func (counted *countedRequests) allLookups() []string {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	return append([]string(nil), counted.lookups...)
}

func (counted *countedRequests) Do(request *http.Request) (*http.Response, error) {
	counted.mutex.Lock()
	counted.paths = append(counted.paths, request.Method+" "+request.URL.Path)
	renamed := counted.renamed
	if counted.observe != nil {
		counted.observe(request)
	}
	counted.mutex.Unlock()
	if renamed.from != "" && strings.HasPrefix(request.URL.Path, renamed.from) {
		request = request.Clone(request.Context())
		request.URL.Path = renamed.to + strings.TrimPrefix(request.URL.Path, renamed.from)
		request.URL.RawPath = ""
	}
	return http.DefaultClient.Do(request)
}

func (counted *countedRequests) reset() {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	counted.paths, counted.lookups = nil, nil
}

func (counted *countedRequests) all() []string {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	return append([]string(nil), counted.paths...)
}

// counting composes the harness's provider over a GitHub client and a
// Developer App credential that record every request, and returns them.
func (h *harness) counting() *countedRequests {
	h.t.Helper()
	counted := &countedRequests{}
	client, err := githubapi.NewAPIClient(counted, h.github.URL())
	if err != nil {
		h.t.Fatal(err)
	}
	h.permissions.APIClient = client
	credential := h.config.Provider.Credential
	h.config.Provider.Credential = func(ctx context.Context, owner, repository string, id int64) (string, error) {
		counted.mutex.Lock()
		counted.paths = append(counted.paths, "credential "+owner+"/"+repository)
		counted.mutex.Unlock()
		return credential(ctx, owner, repository, id)
	}
	apps, developer, reviewer := h.config.Provider.Apps, h.config.Provider.DeveloperLogin, h.config.Provider.ReviewerLogin
	h.config.Provider.Apps = func(ctx context.Context) ([]string, error) {
		counted.lookup("apps")
		return apps(ctx)
	}
	h.config.Provider.DeveloperLogin = func(ctx context.Context) (string, error) {
		counted.lookup("developer login")
		return developer(ctx)
	}
	h.config.Provider.ReviewerLogin = func(ctx context.Context) (string, error) {
		counted.lookup("reviewer login")
		return reviewer(ctx)
	}
	if reviewerCredential := h.config.Provider.ReviewerCredential; reviewerCredential != nil {
		h.config.Provider.ReviewerCredential = func(ctx context.Context, owner, repository string, id int64) (string, error) {
			counted.lookup("reviewer credential " + owner + "/" + repository)
			return reviewerCredential(ctx, owner, repository, id)
		}
	}
	if err := h.recompose(h.config); err != nil {
		h.t.Fatalf("compose the coordinator over the counted GitHub: %v", err)
	}
	return counted
}

func TestAnOccurrenceOnAnIssueWithoutAWorkItemCostsNoGitHubRequest(t *testing.T) {
	h := newHarness(t)
	counted := h.counting()
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "work:notes")
	counted.reset()
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if requests := counted.all(); len(requests) != 0 {
		t.Errorf("a label on an Issue without a Work Item sent GitHub %q, want no request", requests)
	}
}

func TestAnOccurrenceThatMatchesNoTriggerReadsNoRole(t *testing.T) {
	h := newHarness(t)
	counted := h.counting()
	issue := h.openIssue()
	h.bind(issue)
	delivery := h.labelAsUser(h.maintainer, issue, "work:unsubscribed")
	counted.reset()
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	for _, request := range counted.all() {
		if strings.Contains(request, "/collaborators/") {
			t.Errorf("a label that matches no trigger read the actor's role: %s", request)
		}
	}
}

// Q16 behind the Work Item gate (F2e-2 r2 integrity nit 1): the provider
// asks the core whether an occurrence concerns a Work Item before it
// resolves anything, the Omnigrex Apps' bot logins included, which in
// production is a GitHub read that may fail.
func TestAnOccurrenceOnAnIssueWithoutAWorkItemResolvesNoAppLogin(t *testing.T) {
	h := newHarness(t)
	var mutex sync.Mutex
	resolutions := 0
	apps := h.config.Provider.Apps
	h.config.Provider.Apps = func(ctx context.Context) ([]string, error) {
		mutex.Lock()
		resolutions++
		mutex.Unlock()
		return apps(ctx)
	}
	if err := h.recompose(h.config); err != nil {
		t.Fatal(err)
	}
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "work:notes")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if resolutions != 0 {
		t.Errorf("a label on an Issue without a Work Item resolved the Omnigrex Apps' logins %d times, want none", resolutions)
	}
}

// Q4 after a rename (F2e-2 r2 integrity nit 2): a firing consumes its label
// on the Issue as the trigger names it now, not as the Work Item stored it
// when it was bound, so a renamed repository's label is removed under its
// new name.
func TestALabelIsConsumedUnderTheRepositorysCurrentName(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(baseReadsWorkflow)
	issue := h.openIssue()
	h.bind(issue)
	counted := h.counting()
	counted.mutex.Lock()
	counted.renamed.from, counted.renamed.to = "/repos/acme/gadgets/", "/repos/acme/widgets/"
	counted.mutex.Unlock()
	delivery := h.labelAsUser(h.maintainer, issue, "work:notes")
	event := h.normalized(delivery)
	event.Repository.Name = "gadgets"
	counted.reset()
	if err := h.complete(h.claim(delivery), event, 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	var removals []string
	for _, request := range counted.all() {
		if strings.HasPrefix(request, http.MethodDelete+" ") && strings.HasSuffix(request, "/labels/work:notes") {
			removals = append(removals, request)
		}
	}
	if want := "DELETE /repos/acme/gadgets/issues/1/labels/work:notes"; len(removals) != 1 || removals[0] != want {
		t.Errorf("label removals = %q, want only %s, under the repository's current name", removals, want)
	}
	if labels := h.issueLabelsOf(issue); slices.Contains(labels, "work:notes") {
		t.Errorf("Issue labels = %q, want work:notes consumed", labels)
	}
}
