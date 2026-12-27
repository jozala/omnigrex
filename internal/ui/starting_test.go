package ui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

// A creation is checked as the writes to a Work Item are, though it names none, and
// a failed one is logged without its key and what the person wrote.
func TestACreationIsCheckedAndLoggedWithoutItsTexts(t *testing.T) {
	repositories := memory.New()
	repositories.WorkItems = failingWorkItems{repositories.WorkItems}
	handler, log := handlerOf(t, repositories, nil)
	const title = `"title": "Greet Olga"`
	for body, want := range map[string]struct {
		status int
		reason string
	}{
		`{"repository": "acme/widgets", ` + title + `}`: {http.StatusInternalServerError, "Omnigrex could not do this. Try again."},
		`{` + title + `}`:                   {http.StatusBadRequest, "The request is not the JSON that the API describes: it has no repository."},
		`{"repository": "", ` + title + `}`: {http.StatusBadRequest, "The request names no repository."},
		`{"repository": "acme/widgets", ` + title + `, "workflow": null}`:                                      {http.StatusBadRequest, "The request is not the JSON that the API describes: it has a null."},
		`{"repository": "acme/widgets", ` + title + `, "mirror": 1}`:                                           {http.StatusBadRequest, "The request is not the JSON that the API describes: mirror cannot be a number."},
		`{"repository": "acme/widgets", ` + title + `, "description": "` + strings.Repeat("a", maxBody) + `"}`: {http.StatusBadRequest, "The request is larger than 256 KiB."},
	} {
		log.Reset()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://omnigrex.example/api/work-items", strings.NewReader(body))
		request.Header.Set("Remote-User", "ann")
		request.Header.Set("Idempotency-Key", "ask-jan-kowalski")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want.status || !strings.Contains(response.Body.String(), `"`+want.reason+`"`) {
			t.Errorf("a creation with %.90s = %d %s, want %d with %q", body, response.Code, response.Body, want.status, want.reason)
		}
		if want.status == http.StatusInternalServerError && !strings.Contains(log.String(), "the store is away") {
			t.Errorf("the log is %q, want why the creation failed", log)
		}
		if strings.Contains(log.String(), "kowalski") || strings.Contains(log.String(), "Olga") {
			t.Errorf("the log is %q, want neither the key nor the title", log)
		}
	}
}

// oneWorkflow is a provider of a default branch with the Workflow of its name.
type oneWorkflow struct {
	noProvider
	reads workflowReads
}

type workflowReads struct {
	integration.Reads
	name string
}

func (oneWorkflow) DefinitionProvider() definition.Provider {
	return definition.Provider{Name: "one", Evidence: definition.Registered().OutcomeKinds}
}

func (provider oneWorkflow) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return provider.reads, nil
}

func (workflowReads) DefaultBranchCommit(context.Context) (string, error) {
	return strings.Repeat("a", 40), nil
}

func (reads workflowReads) ListDirectoryFiles(_ context.Context, directory, _ string) ([]string, error) {
	if directory == ".omnigrex/team" {
		return []string{directory + "/developer.md"}, nil
	}
	return []string{directory + "/" + reads.name + ".yaml"}, nil
}

func (workflowReads) FetchFile(_ context.Context, path, _ string) ([]byte, error) {
	if strings.HasSuffix(path, ".md") {
		return []byte("---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions: {read: allow}\n---\nWrite code.\n"), nil
	}
	return []byte(`version: 1
stages:
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [work_item]
    triggers: [{omnigrex_event: workflow.started}]
    outcomes: {looked: {kind: done}}
`), nil
}

// The reason why a Workflow cannot start now has no credential of the deployment,
// even if the repository gave a Workflow the name of one.
func TestTheReasonAgainstAStartHasNoCredential(t *testing.T) {
	const credential = "key-7hq2v9lw"
	repositories, snapshot := memory.New(), repository.DefinitionSnapshot{Canonical: []byte("{}")}
	snapshot.Hash = fmt.Sprintf("%x", sha256.Sum256(snapshot.Canonical))
	if err := repositories.Snapshots.Put(t.Context(), snapshot); err != nil {
		t.Fatal(err)
	}
	item, err := repositories.WorkItems.Create(t.Context(), repository.WorkItem{
		ID: "work-item-1", Repository: repository.CodeRepository{ID: 1, Owner: "acme", Name: "widgets"}, Workflow: credential,
		Texts: []repository.TextRevision{{Title: "Greet", Author: repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann", ExternalID: "ann"}, At: time.Now()}},
		Attempts: []repository.Attempt{{
			Number: 1, Definition: snapshot.Hash, SourceCommit: "c1", State: repository.AttemptActive,
			Activations: []repository.Activation{{ID: "a1", Stage: "look", Trigger: definition.EventWorkflowStarted, State: repository.ActivationPending}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := handlerOf(t, repositories, nil, func(config *coordinator.Config) {
		config.Provider = oneWorkflow{reads: workflowReads{name: credential}}
		config.Redact = func(text string) string { return strings.ReplaceAll(text, credential, "[REDACTED]") }
	})
	response := get(t, handler, "/api/work-items/"+repository.WorkItemName(item.Number)+"/workflows", map[string]string{"Remote-User": "ann"})
	var list workflowStartList
	if err := json.NewDecoder(response.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Workflows) != 1 || list.Workflows[0].Admissible || !strings.Contains(list.Workflows[0].Reason, "Attempt 1 of the Workflow `[REDACTED]` is active") {
		t.Errorf("GET = %d %+v, want one Workflow that cannot start, for a reason without its name", response.StatusCode, list)
	}
}

// uninstalledProvider is a Code Host that has no installation of Omnigrex.
type uninstalledProvider struct{ noProvider }

func (uninstalledProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return nil, integration.ErrNotInstalled
}

// The Workflows of a repository that is listed, but from which Omnigrex was removed,
// are refused as those of one that was never listed (UI-Q4).
func TestTheWorkflowsOfARepositoryWithoutOmnigrexAreRefused(t *testing.T) {
	repositories := memory.New()
	if _, err := repositories.Installed.Replace(t.Context(), []repository.CodeRepository{{ID: 1, Owner: "acme", Name: "widgets"}}); err != nil {
		t.Fatal(err)
	}
	handler, log := handlerOf(t, repositories, nil, func(config *coordinator.Config) { config.Provider = uninstalledProvider{} })
	response := get(t, handler, "/api/workflows?repository=acme/widgets", map[string]string{"Remote-User": "ann"})
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "Omnigrex is not installed on the repository acme/widgets.") {
		t.Errorf("GET = %d %s, want 404 that says that Omnigrex is not installed there", response.StatusCode, body)
	}
	if strings.Contains(log.String(), "level=ERROR") {
		t.Errorf("the log is %q, want no failure of Omnigrex", log)
	}
}
