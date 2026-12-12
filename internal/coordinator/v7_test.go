package coordinator_test

// Phase-two slice V7 (plan section 3.9, Q11): the deployment-owned
// infrastructure retry limit precedes the Human Handoff of TURN_FAILED. The
// tests are written from the plan before the implementation.
//
//   - Config.InfrastructureRetryLimit is how many times the coordinator
//     retries a Turn whose ending V3 classifies TURN_FAILED (a prompt error,
//     a missing prompt response, a Turn that fenced recovery stopped, with
//     or without an out-of-memory kill) before it moves the Work Item to
//     Human Handoff with cause TURN_FAILED. Zero, the zero value, retries
//     nothing, as V3 does.
//   - A retry is a new Turn request of the same activation, in the same
//     Participant and Agent Session, with the same Turn intent and the grant
//     frozen on the activation. It is no new activation, so it consumes no
//     Stage budget.
//   - A launch prerequisite conflict is TURN_FAILED but never retried: the
//     conflict is with existing external state, so a retry would fail the
//     same way (V3 review round 2). So is a frozen-grant Launch mismatch.
//   - NO_OUTCOME, STEP_BUDGET_EXHAUSTED, PROMPT_FAILED, and
//     MUTATIONS_UNRECONCILED are never retried: they are no infrastructure
//     failure. PROMPT_FAILED covers a prompt that the provider failed or
//     aborted, and one at its output limit (V7 decision: legacy retried a
//     provider-aborted prompt as infrastructure; the configurable
//     coordinator hands it off, see TestAFailedPromptIsNotRetried).
//
// Expected API of package internal/coordinator:
//
//	// Config gains the deployment's infrastructure retry limit.
//	InfrastructureRetryLimit int

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// queuedResults delivers the published results in order, each once.
type queuedResults struct {
	mutex   sync.Mutex
	pending []turnexecution.PublishedResult
}

func (results *queuedResults) publish(result turnexecution.PublishedResult) {
	results.mutex.Lock()
	defer results.mutex.Unlock()
	results.pending = append(results.pending, result)
}

func (results *queuedResults) ClaimResult(context.Context, turnexecution.ResultRoute, string, time.Duration) (turnexecution.ResultDelivery, bool, error) {
	results.mutex.Lock()
	defer results.mutex.Unlock()
	if len(results.pending) == 0 {
		return nil, false, nil
	}
	return queuedDelivery{results: results, result: results.pending[0]}, true, nil
}

type queuedDelivery struct {
	results *queuedResults
	result  turnexecution.PublishedResult
}

func (delivery queuedDelivery) Result() turnexecution.PublishedResult { return delivery.result }

func (queuedDelivery) Heartbeat(context.Context, time.Duration) error { return nil }

func (queuedDelivery) Release(context.Context, error, time.Duration) error { return nil }

func (delivery queuedDelivery) Acknowledge(context.Context, turnexecution.ConsumptionReceipt) error {
	delivery.results.mutex.Lock()
	defer delivery.results.mutex.Unlock()
	delivery.results.pending = slices.DeleteFunc(delivery.results.pending, func(result turnexecution.PublishedResult) bool {
		return result.RequestID == delivery.result.RequestID
	})
	return nil
}

// retryHarness is a harness whose coordinator has an infrastructure retry
// limit and consumes the results the test publishes for each submitted Turn
// request.
type retryHarness struct {
	*harness
	items   *createdWorkItems
	results *queuedResults
}

func newRetryHarness(t *testing.T, limit int) *retryHarness {
	t.Helper()
	h := &retryHarness{harness: newHarness(t), results: &queuedResults{}}
	h.items = &createdWorkItems{WorkItems: h.config.Core.Repositories.WorkItems}
	config := h.config
	config.Core.Repositories.WorkItems, config.Core.Results = h.items, h.results
	config.Core.InfrastructureRetryLimit = limit
	var err error
	if err = h.recompose(config); err != nil {
		t.Fatal(err)
	}
	return h
}

// end publishes technical as the result of request, has the coordinator
// consume it and run its due effects, and returns the Work Item.
func (h *retryHarness) end(request turnexecution.TurnRequest, epoch int64, technical turnexecution.TechnicalResult) repository.WorkItem {
	h.t.Helper()
	ctx := context.Background()
	h.results.publish(turnexecution.PublishedResult{
		RequestID: request.ID, AgentTurnID: "turn-" + request.ID, ExecutionEpoch: epoch, Route: route, Technical: technical,
	})
	consumed, err := h.coordinator.ConsumeResult(ctx)
	if err != nil || !consumed {
		h.t.Fatalf("ConsumeResult() = %t, %v, want the result consumed", consumed, err)
	}
	for range 20 {
		progressed, err := h.coordinator.ProcessEffects(ctx)
		if err != nil {
			h.t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !progressed {
			break
		}
	}
	item, err := h.items.Get(ctx, h.items.only())
	if err != nil {
		h.t.Fatal(err)
	}
	return item
}

// infrastructureEndings are the endings V3 classifies TURN_FAILED that the
// infrastructure retry limit retries.
var infrastructureEndings = map[string]turnexecution.TechnicalResult{
	"a prompt error":                         {PromptError: turnexecution.PromptErrorFailure, PromptDiagnostic: "the Runtime Process exited"},
	"a prompt deadline":                      {PromptError: turnexecution.PromptErrorDeadline},
	"no prompt response":                     {},
	"a plain recovery":                       {Recovery: &turnexecution.RecoveryEnding{}},
	"a recovery after an out-of-memory kill": {Recovery: &turnexecution.RecoveryEnding{RuntimeOOM: true}},
}

// wantRetried checks that the Work Item's one activation is still ACTIVE in
// its ACTIVE Attempt, with its current Turn request the latest of requests,
// which is a new request of the same activation, Session, intent, and
// grant as the first.
func wantRetried(t *testing.T, item repository.WorkItem, requests []turnexecution.TurnRequest, want int) {
	t.Helper()
	if len(requests) != want {
		t.Fatalf("submitted Turn requests = %d, want %d", len(requests), want)
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive || item.Attempts[0].Handoff != nil {
		t.Fatalf("Attempts = %+v, want the one Attempt ACTIVE without a Handoff", item.Attempts)
	}
	if activations := item.Attempts[0].Activations; len(activations) != 1 || activations[0].State != repository.ActivationActive || activations[0].TurnRequestID != requests[want-1].ID {
		t.Fatalf("activations = %+v, want the one activation ACTIVE on the latest Turn request %s", activations, requests[want-1].ID)
	}
	first, latest := requests[0], requests[want-1]
	if latest.ID == first.ID || latest.SessionID != first.SessionID || !slices.Equal(latest.Capabilities, first.Capabilities) || latest.Route != first.Route {
		t.Errorf("retry request %+v, want a new request in the first's Session %s with its grant and route", latest, first.SessionID)
	}
	firstTurn, err := coordinator.DecodeTurn(first.Intent)
	if err != nil {
		t.Fatal(err)
	}
	latestTurn, err := coordinator.DecodeTurn(latest.Intent)
	if err != nil {
		t.Fatal(err)
	}
	if latestTurn.Activation != firstTurn.Activation || latestTurn.Stage != firstTurn.Stage || latestTurn.Attempt != firstTurn.Attempt ||
		latestTurn.Profile != firstTurn.Profile || latestTurn.Role != firstTurn.Role || !slices.Equal(latestTurn.Inputs, firstTurn.Inputs) {
		t.Errorf("retry Turn %+v, want the first Turn's %+v", latestTurn, firstTurn)
	}
}

// wantHandedOff checks that the Work Item's one Attempt is in Human Handoff
// for cause, naming its one ENDED activation without an outcome.
func wantHandedOff(t *testing.T, item repository.WorkItem, cause repository.HandoffCause) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil {
		t.Fatalf("Attempts = %+v, want the one Attempt in Human Handoff", item.Attempts)
	}
	attempt := item.Attempts[0]
	if attempt.Handoff.Cause != cause {
		t.Errorf("Handoff cause = %s (%q), want %s", attempt.Handoff.Cause, attempt.Handoff.Detail, cause)
	}
	if len(attempt.Activations) != 1 || attempt.Activations[0].State != repository.ActivationEnded || attempt.Activations[0].Outcome != "" || attempt.Handoff.Activation != attempt.Activations[0].ID {
		t.Errorf("activations %+v, Handoff %+v, want the one ENDED activation without an outcome, named by the Handoff", attempt.Activations, attempt.Handoff)
	}
}

// With a limit of 1, an infrastructure failure is retried once in the same
// activation and Session, and the second failure hands off TURN_FAILED;
// no third Turn is requested.
func TestTheInfrastructureRetryLimitPrecedesTurnFailed(t *testing.T) {
	for name, technical := range infrastructureEndings {
		t.Run(name, func(t *testing.T) {
			h := newRetryHarness(t, 1)
			first := h.bind(h.openIssue())
			item := h.end(first, 1, technical)
			requests := h.turns.submitted()
			wantRetried(t, item, requests, 2)

			item = h.end(requests[1], 2, technical)
			wantHandedOff(t, item, repository.HandoffTurnFailed)
			if requests := h.turns.submitted(); len(requests) != 2 {
				t.Errorf("submitted Turn requests = %d after the retry failed, want no third", len(requests))
			}
		})
	}
}

// The limit is the number of retries: 0 retries nothing, as V3 does, and 2
// retries twice before the handoff.
func TestTheInfrastructureRetryLimitIsTheNumberOfRetries(t *testing.T) {
	technical := infrastructureEndings["a prompt error"]
	t.Run("zero", func(t *testing.T) {
		h := newRetryHarness(t, 0)
		item := h.end(h.bind(h.openIssue()), 1, technical)
		wantHandedOff(t, item, repository.HandoffTurnFailed)
		if requests := h.turns.submitted(); len(requests) != 1 {
			t.Errorf("submitted Turn requests = %d, want the one, never retried", len(requests))
		}
	})
	t.Run("two", func(t *testing.T) {
		h := newRetryHarness(t, 2)
		item := h.end(h.bind(h.openIssue()), 1, technical)
		wantRetried(t, item, h.turns.submitted(), 2)
		item = h.end(h.turns.submitted()[1], 2, technical)
		wantRetried(t, item, h.turns.submitted(), 3)
		item = h.end(h.turns.submitted()[2], 3, technical)
		wantHandedOff(t, item, repository.HandoffTurnFailed)
		if requests := h.turns.submitted(); len(requests) != 3 {
			t.Errorf("submitted Turn requests = %d, want three, no fourth", len(requests))
		}
	})
}

// A launch prerequisite conflict, the other endings that are no
// infrastructure failure, and an exhausted mutation reconciliation hand off
// at once for their own cause, whatever retries the limit allows.
func TestEndingsThatWouldFailAgainAreNotRetried(t *testing.T) {
	for name, tc := range map[string]struct {
		technical turnexecution.TechnicalResult
		cause     repository.HandoffCause
	}{
		"a launch prerequisite conflict": {turnexecution.TechnicalResult{PrerequisiteConflict: true}, repository.HandoffTurnFailed},
		"a completed prompt without an accepted declaration": {
			turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}, repository.HandoffNoOutcome,
		},
		"a step budget that stopped a completed prompt": {
			turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed, StepBudget: observation(t, 3, 3, true, true)}},
			repository.HandoffStepBudgetExhausted,
		},
		"an exhausted mutation reconciliation": {
			turnexecution.TechnicalResult{Recovery: &turnexecution.RecoveryEnding{MutationReconciliationExhausted: true, MutationReconciliationDiagnostic: "open_pr stayed unknown"}},
			repository.HandoffMutationsUnreconciled,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRetryHarness(t, 3)
			item := h.end(h.bind(h.openIssue()), 1, tc.technical)
			wantHandedOff(t, item, tc.cause)
			if requests := h.turns.submitted(); len(requests) != 1 {
				t.Errorf("submitted Turn requests = %d, want the one, never retried", len(requests))
			}
		})
	}
}

// V7 decision (open question of the V7 tests): a prompt that the provider
// failed or aborted, or that reached its output limit, is PROMPT_FAILED and
// handed off at once, not retried as infrastructure.
func TestAFailedPromptIsNotRetried(t *testing.T) {
	for name, response := range map[string]*agent.Outcome{
		"a provider failure":           {Admitted: true, Status: agent.Failed, FailureClass: "provider_failure"},
		"an aborted prompt":            {Admitted: true, Status: agent.Aborted},
		"a prompt at its output limit": {Admitted: true, Status: agent.Completed, LimitReached: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRetryHarness(t, 3)
			item := h.end(h.bind(h.openIssue()), 1, turnexecution.TechnicalResult{PromptResponse: response})
			wantHandedOff(t, item, repository.HandoffPromptFailed)
			if requests := h.turns.submitted(); len(requests) != 1 {
				t.Errorf("submitted Turn requests = %d, want the one, never retried", len(requests))
			}
		})
	}
}
