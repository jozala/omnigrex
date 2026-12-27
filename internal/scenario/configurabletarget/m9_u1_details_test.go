package configurabletarget_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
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

// endingDelivery publishes a Change Proposal and ends with its CI. Like the
// shipped Workflows, it declares no outcome for a CI that times out.
const endingDelivery = `version: 1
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
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 2h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

// The last CI outcome is that of the Work Item's current Change Proposal
// (UI-Q23): it stays while the next CI of the same one runs, also in another
// Attempt, and a Change Proposal that replaces it has none before its own CI
// ended.
func TestOverviewTellsTheChecksOfTheCurrentChangeProposal(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": endingDelivery}
	uiScenario(t, "overview-tells-the-checks-of-the-current-change-proposal", files, func(t *testing.T, run *uiRun) {
		again := func(publish scriptedagent.Intent) {
			run.Script(baseline.Developer, publish, scriptedagent.Finish(baseline.OutcomePublished, "Tried again."))
			run.AddLabel(run.alice, int(run.item(1).Issue.Number), legacyStartLabel)
			run.Step()
			settle(run.Run)
		}
		want := func(when, state, outcome string, pull githubapi.PullRequest) {
			t.Helper()
			query := ""
			if state == "completed" {
				query = "?state=completed"
			}
			if row := run.listed(query)["W-1"]; row.State != state || row.CIOutcome != outcome || row.ChangeProposal.URL != pull.HTMLURL {
				t.Errorf("%s the overview lists %+v, want it %s with the CI outcome %q of %s", when, row, state, outcome, pull.HTMLURL)
			}
		}
		latest := func(count int) githubapi.PullRequest {
			t.Helper()
			pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
			if len(pulls) != count {
				t.Fatalf("there are %d Pull Requests, want %d", len(pulls), count)
			}
			return pulls[count-1]
		}

		first := run.deliver(run.GitHub(), scenario.Repository, "Add a greeting")
		want("while the first CI runs", "running", "", first)
		run.decideCI(first, "failure")
		want("after the CI failed", "completed", "failed", first)

		again(scriptedagent.PublishChanges("Fixed the greeting."))
		first = latest(1)
		want("while the CI of the same Change Proposal runs again", "running", "failed", first)
		run.decideCI(first, "success")
		want("after it passed", "completed", "passed", first)

		run.ClosePullRequest(run.bob, first.Number)
		run.Step()
		again(scriptedagent.OpenChangeProposal("Add another greeting", "Another try."))
		second := latest(2)
		want("while the first CI of another Change Proposal runs", "running", "", second)
		run.decideCI(second, "failure")
		want("after that one failed", "completed", "failed", second)
	})
}

// A CI that does not end within the Stage's deadline timed out, also when the
// Workflow declares no timed_out outcome and so stops in Human Handoff.
func TestOverviewTellsThatTheChecksTimedOut(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": endingDelivery}
	uiScenario(t, "overview-tells-that-the-checks-timed-out", files, func(t *testing.T, run *uiRun) {
		pull := run.deliver(run.GitHub(), scenario.Repository, "Add a greeting")
		run.SetCheckRun(pull.Head.SHA, baseline.CheckName, "in_progress", "")
		run.AdvanceClock(3 * time.Hour)
		run.Step()
		run.inState(1, repository.AttemptHumanHandoff)
		if row := run.listed("?state=human_handoff")["W-1"]; row.CIOutcome != "timed_out" {
			t.Errorf("the overview lists %+v, want the CI outcome timed_out", row)
		}
	})
}

// A Work Item that a Dispatcher creates and starts at once has the start of its
// Attempt.
func TestOverviewTellsWhenACreatedWorkItemStarted(t *testing.T) {
	t.Parallel()
	uiScenario(t, "overview-tells-when-a-created-work-item-started", m7Files(startedBy(byMilestone), nil), func(t *testing.T, run *uiRun) {
		run.Script(dispatcher, createWorkItem("S1", "slice", sliceTitle, sliceBody), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 0, "The milestone", "Start the slices."), milestoneLabel)
		settle(run.Run)
		source, created := run.listed("")["W-1"], run.listed("?state=completed")["W-2"]
		if source.StartedAt.IsZero() || created.Title != sliceTitle {
			t.Fatalf("the overview lists %+v and %+v, want the started milestone and its created Work Item", source, created)
		}
		if after := created.StartedAt.Sub(source.StartedAt); after < 0 || after > slack {
			t.Errorf("W-2 started at %s, want a moment after W-1, which started at %s", created.StartedAt, source.StartedAt)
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

// Omnigrex also links a Change Proposal that it adopts, because the Turn that
// opened it ended without an outcome.
func TestOverviewLinksAnAdoptedChangeProposal(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": endingDelivery}
	uiScenario(t, "overview-links-an-adopted-change-proposal", files, func(t *testing.T, run *uiRun) {
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add a greeting", "Implements what was asked."), scriptedagent.Finish(baseline.OutcomeBlocked, "The Workflow has no such outcome."))
		run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Please."), bindingLabelOf("delivery"))
		run.inState(1, repository.AttemptHumanHandoff)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The Workflow has no such outcome."))
		run.AddLabel(run.alice, int(run.item(1).Issue.Number), legacyStartLabel)
		run.Step()
		settle(run.Run)
		pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
		if len(pulls) != 1 || len(run.item(1).Attempts) != 2 {
			t.Fatalf("there are %d Pull Requests and the Attempts %s, want one and two", len(pulls), described(run.item(1).Attempts))
		}
		if row := run.listed("?state=human_handoff")["W-1"]; row.ChangeProposal.URL != pulls[0].HTMLURL {
			t.Errorf("the overview lists %+v, want the link %s of the adopted Change Proposal", row, pulls[0].HTMLURL)
		}
	})
}

// A request that fails has the answer that the contract names. No proxy can send
// this user, whom the record of a person refuses.
func TestAPIFailuresFollowTheContract(t *testing.T) {
	t.Parallel()
	uiScenario(t, "api-failures-follow-the-contract", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		for _, path := range []string{personPath, workItemsPath} {
			response := run.request(proxied, nil, http.MethodGet, path, map[string]string{"Remote-User": "ann\x00"})
			if response.Code != http.StatusInternalServerError {
				t.Errorf("GET %s = %d %q, want 500", path, response.Code, response.Body)
				continue
			}
			run.wantContract(path, response)
		}
	})
}
