package coordinator_test

// F2e-2 r1 correctness finding 1 (the V5 r1 nit, kept across the provider
// boundary): the GitHub provider reads GitHub for a human's occurrence only
// once the core says it matters. An occurrence on an Issue without a Work
// Item costs no GitHub request at all, and one that matches no trigger of
// the Work Item's Workflow no read of the actor's role.

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// countedRequests records every request the provider sends GitHub.
type countedRequests struct {
	mutex sync.Mutex
	paths []string
}

func (counted *countedRequests) Do(request *http.Request) (*http.Response, error) {
	counted.mutex.Lock()
	counted.paths = append(counted.paths, request.Method+" "+request.URL.Path)
	counted.mutex.Unlock()
	return http.DefaultClient.Do(request)
}

func (counted *countedRequests) reset() {
	counted.mutex.Lock()
	defer counted.mutex.Unlock()
	counted.paths = nil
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
	h.config.Provider.Credential = func(ctx context.Context, owner, repository string) (string, error) {
		counted.mutex.Lock()
		counted.paths = append(counted.paths, "credential "+owner+"/"+repository)
		counted.mutex.Unlock()
		return credential(ctx, owner, repository)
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
