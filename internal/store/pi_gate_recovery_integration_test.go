//go:build integration

package store_test

// Phase-two V7 (plan section 6.6, Q5, Q11): the configurable coordinator
// drives the rest of the Pi recovery matrix and the refresh gate, which ran
// on the test-only coordinator until V7.
//
//   - startup-timeout and the execution faults (restart-during-creation,
//     restart-during-prompt, lost-transport, runtime-exit-137,
//     resource-exhaustion, lease-expiry, mcp-expiry, cleanup-failure): the
//     Developer Turn of the walking skeleton is recovered by fenced
//     recovery, and its recovered result, which declares no outcome, is a
//     TURN_FAILED ending that the coordinator retries under its
//     deployment-owned infrastructure retry limit (coordinator.Config's
//     InfrastructureRetryLimit) before any Human Handoff. That retry is the
//     successor Turn of assertSuccessorAllowed: a new Turn request of the
//     same Work Item, Attempt, activation, and Stage, in the same
//     Participant and Agent Session, with a greater execution epoch, on
//     coordinator.ResultRoute, while the Attempt stays ACTIVE without a
//     Handoff. The retry consumes no Stage budget: the walking skeleton's
//     development Stage has the default budget of 1.
//   - concurrent-turns: two Issues bound to the walking skeleton are two
//     Work Items, so two owners, whose Developer Turns run side by side.
//   - post-publication-cleanup: on the review chain, the Developer's
//     recovered result keeps its recorded published declaration, which
//     activates the review Stage; its Reviewer launches only after the
//     cleanup recovery, and nothing is replayed.
//   - lost-terminal-mutation-response: on the review chain, the Reviewer's
//     lost submit_review response is reconciled as found; the coordinator
//     retries the recovered Reviewer Turn, which declares approved on the
//     reconciled native approval without a second review.
//   - default-branch-refresh: the long-idle source Developer Turn ends its
//     Stage with the done outcome (Q5), which needs no Change Proposal and
//     emits the event of the refresh Stage, a second activation of the
//     same Developer Participant and Session.
//
// Every platform assertion of these paths stays where
// testdata/pi-gate-assertion-map.md lists it; V7 removes none.

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	// piGateRefreshWorkflow is the V7 Workflow of the refresh gate.
	piGateRefreshWorkflow     = "refresh"
	piGateRefreshWorkflowPath = ".omnigrex/workflows/" + piGateRefreshWorkflow + ".yaml"

	// piGateRefreshDefinition starts with a development Stage whose only
	// outcome is of kind done (Q5): the Developer studies the Work Item and
	// ends its Stage without a Change Proposal, and the outcome's event
	// activates the refresh Stage on the same Developer Profile, so the
	// same Participant and Agent Session (Q22), which publishes on the
	// current default branch and hands the Change Proposal to review.
	piGateRefreshDefinition = `version: 1
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Study the controlled Issue at length; finish this Stage without a change.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      studied:
        kind: done
        actions:
          - omnigrex_event: work.studied
  refresh:
    profile: developer
    instructions: Implement the controlled Issue on the current default branch and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: work.studied
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the controlled Change Proposal against the current default branch and approve it when it is right.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`
)

// launchClaimed claims the configurable coordinator's requested Turn through
// the production TurnSource and launches it with the production Launcher,
// returning the Launcher's error, so that a fault can be placed inside its
// creation or prompt.
func (f *piWorkflowFixture) launchClaimed(t *testing.T, turn piGateTurn) (piLaunchedTurn, error) {
	t.Helper()
	claim, claimed, err := f.database.TurnSource(f.applications()).Claim(f.ctx, "failure-qualification", time.Minute, 2)
	if err != nil || !claimed || claim.Turn.Authority().Key.AgentTurnID != turn.turnID {
		t.Fatalf("claim Turn %s: %t %v", turn.turnID, claimed, err)
	}
	prerequisites, err := claim.Application.Prerequisites(f.ctx, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	launched := piLaunchedTurn{piGateTurn: turn, claim: claim}
	launched.handle, err = f.launcher.Launch(f.ctx, turnexecution.LaunchRequest{
		Turn: claim.Turn, Application: claim.Application, LeaseDuration: time.Minute, Repository: prerequisites,
		ProviderCredentialJSON: json.RawMessage(`{"controlled":{"type":"api_key","key":"` + piGateProviderKey + `"}}`),
	})
	return launched, err
}

// bindNeighbor binds a second Issue of the gate repository to the same
// Workflow, which is a second Work Item with its own owner, and returns the
// Developer Turn its binding requested.
func (f *piWorkflowFixture) bindNeighbor(t *testing.T, issueID, issueNumber int64) piGateTurn {
	t.Helper()
	if f.developer == nil {
		t.Fatal("the gate's own Issue is not bound yet")
	}
	f.postBinding(t, issueID, issueNumber)
	turn := f.requestedTurn(t, "developer")
	if turn.workItem == f.developer.workItem {
		t.Fatalf("the neighbor's Turn %s belongs to the gate Issue's Work Item %s", turn.turnID, turn.workItem)
	}
	return turn
}

// requireRetry requires that the configurable coordinator, once it consumed
// the recovered result of a Turn that declared no outcome, retried it under
// its infrastructure retry limit (V7, Q11) instead of handing off: exactly
// one new Turn request, of the same Work Item, Attempt, activation, and
// Stage, in the same Participant and Agent Session, whose Attempt is still
// ACTIVE without a Handoff and whose activation has not ended. It returns
// the retry.
func (f *piWorkflowFixture) requireRetry(t *testing.T, recovered piGateTurn) piGateTurn {
	t.Helper()
	f.settleConfigurable(t)
	retry := f.requestedTurn(t, recovered.participant.Profile)
	f.requireContinuation(t, recovered, retry)
	requested := f.coordinatorTurns(t)[retry.turnID]
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(item.Attempts, func(attempt repository.Attempt) bool { return attempt.Number == requested.Attempt })
	if index < 0 {
		t.Fatalf("Work Item %s has no Attempt %d", item.ID, requested.Attempt)
	}
	attempt := item.Attempts[index]
	if attempt.State != repository.AttemptActive || attempt.Handoff != nil {
		t.Fatalf("Attempt %d = %s with Handoff %+v after the infrastructure retry, want ACTIVE without a Handoff", attempt.Number, attempt.State, attempt.Handoff)
	}
	// The activation names its current Turn by the coordinator's Turn
	// request ID, which the platform's request row links to the retry's
	// Agent Turn.
	var retryRequest string
	if err := f.pool(t).QueryRow(f.ctx, `SELECT id FROM agent_turn_requests WHERE agent_turn_id=$1`, retry.turnID).Scan(&retryRequest); err != nil {
		t.Fatalf("read the Turn request of the retry %s: %v", retry.turnID, err)
	}
	activation := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == requested.Activation })
	if activation < 0 || attempt.Activations[activation].State == repository.ActivationEnded || attempt.Activations[activation].TurnRequestID != retryRequest {
		t.Fatalf("activations %+v, want activation %s still open with the retry's request %s (Agent Turn %s) as its current Turn request", attempt.Activations, requested.Activation, retryRequest, retry.turnID)
	}
	stages := 0
	for _, other := range attempt.Activations {
		if other.Stage == requested.Stage {
			stages++
		}
	}
	if stages != 1 {
		t.Fatalf("activations %+v, want the retry to use no new activation of Stage %s, so no Stage budget", attempt.Activations, requested.Stage)
	}
	return retry
}

// requireNewActivation requires that next is the first Turn of a new
// activation of stage in the Attempt of source, in source's Participant and
// Agent Session (Q22): the chained Stage, not a retry or a continuation.
func (f *piWorkflowFixture) requireNewActivation(t *testing.T, source, next piGateTurn, stage string) {
	t.Helper()
	turns := f.coordinatorTurns(t)
	first, chained := turns[source.turnID], turns[next.turnID]
	if chained.WorkItem != first.WorkItem || chained.Attempt != first.Attempt || chained.Activation == first.Activation || chained.Stage != stage {
		t.Fatalf("Turn %s %+v is no new %s activation after Turn %s %+v", next.turnID, chained, stage, source.turnID, first)
	}
	if next.participant != source.participant {
		t.Fatalf("the %s Turn's Participant %+v, want %+v", stage, next.participant, source.participant)
	}
}

// onlyBearer is the one MCP bearer token the gateway has seen, the
// registration of the gate's one launched Turn.
func (f *piWorkflowFixture) onlyBearer(t *testing.T) string {
	t.Helper()
	tokens := f.bearers.list()
	if len(tokens) != 1 {
		t.Fatalf("the gateway saw %d MCP authorities, want the one Turn's", len(tokens))
	}
	return tokens[0]
}
