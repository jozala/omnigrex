package configurabletarget_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

// The details of M9 slice U1 that its acceptance tests (m9_u1_test.go) leave
// open, on every target.

// afterDeliveryChecks publishes a Change Proposal, waits for its CI, and then for
// that of the default branch.
const afterDeliveryChecks = `version: 1
stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
          - omnigrex_event: main.expected
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 2h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        ends_attempt: false
      failed:
        ends_attempt: false
  main_checks:
    kind: github_checks
    on: default_branch
    checks:
      - name: ci
    deadline: 2h
    triggers:
      - omnigrex_event: main.expected
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: false
`

// The last CI outcome is that of the Change Proposal (UI-Q23): a later checks
// Stage on the default branch says nothing about it.
func TestOverviewLeavesOutTheChecksOfTheDefaultBranch(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": afterDeliveryChecks}
	uiScenario(t, "overview-leaves-out-default-branch-checks", files, func(t *testing.T, run *uiRun) {
		pull := run.deliver(run.GitHub(), scenario.Repository, "Add a greeting")
		run.decideCI(pull, "success")
		run.SetCheckRun(run.GitHub().DefaultBranchHead(), baseline.CheckName, "completed", "failure")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		if checks := activationsOf(run.item(1).Attempts[0], "main_checks"); len(checks) != 1 || checks[0].Outcome != "failed" {
			t.Fatalf("the activations of main_checks are %+v, want one that failed", checks)
		}
		if row := run.listed("")["W-1"]; row.State != "idle" || row.CIOutcome != "passed" {
			t.Errorf("the overview lists %+v, want it idle with the CI outcome passed of its Change Proposal", row)
		}
	})
}

// The record of a person takes over another name and email address that the
// proxy sends, and keeps since when Omnigrex knows them (UI-Q19).
func TestPersonTakesOverWhatTheProxySends(t *testing.T) {
	t.Parallel()
	uiScenario(t, "person-takes-over-what-the-proxy-sends", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		type record struct {
			User  string `json:"user"`
			Name  string `json:"name"`
			Email string `json:"email"`
			First string `json:"first_seen_at"`
		}
		var first, renamed record
		if !run.read(proxied, personPath, annSigned, &first) {
			return
		}
		run.AdvanceClock(time.Hour)
		if !run.read(proxied, personPath, map[string]string{"Remote-User": "ann", "Remote-Name": "Ann Kowalska"}, &renamed) {
			return
		}
		if want := (record{User: "ann", Name: "Ann Kowalska", First: first.First}); renamed != want {
			t.Errorf("after the proxy sent another name GET %s = %+v, want %+v", personPath, renamed, want)
		}
	})
}

// A request that the API cannot serve gets a refusal that the contract names,
// and a page gets one that a person can read.
func TestAPIRefusals(t *testing.T) {
	t.Parallel()
	uiScenario(t, "api-refusals", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		for _, query := range []string{"?state=unknown", "?workflow=%00", "?repository=%ff", "?workflow=%zz"} {
			response := run.request(proxied, nil, http.MethodGet, workItemsPath+query, annSigned)
			if response.Code != http.StatusBadRequest {
				t.Errorf("GET %s%s = %d %q, want 400", workItemsPath, query, response.Code, response.Body)
				continue
			}
			run.wantContract(workItemsPath, response)
		}
		if response := run.request(proxied, nil, http.MethodGet, "/api/unknown", annSigned); response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "application/json" {
			t.Errorf("GET /api/unknown = %d %q, want 404 in JSON", response.Code, response.Header().Get("Content-Type"))
		}

		twice := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://omnigrex.example"+personPath, nil)
		twice.Header.Add("Remote-User", "mallory")
		twice.Header.Add("Remote-User", "ann")
		response := httptest.NewRecorder()
		run.core.UI(proxied, nil).ServeHTTP(response, twice)
		if response.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with two users = %d, want 401, because it does not tell which one the proxy set", personPath, response.Code)
		}
	})
}
