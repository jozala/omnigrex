package coordinator_test

// Phase-two V3 review fix round 1, T2 (J2) and the C1 row of T1. Every
// technical ending of a Turn whose activation declared no outcome moves its
// Attempt to Human Handoff with a cause classified from the Turn's published
// technical result (Q12; decision 8 of the V3 tests):
//
//   - a Turn that completed without an accepted declaration is NO_OUTCOME;
//   - a Turn that failed in the runtime is TURN_FAILED: a prompt error, a
//     missing prompt response, a launch prerequisite conflict, and a Turn
//     that fenced recovery stopped, after an out-of-memory kill or not
//     (C1), the cause before which V7 inserts the infrastructure retry;
//   - a recovery that could not reconcile the Turn's mutations is
//     MUTATIONS_UNRECONCILED, whatever else the result records;
//   - a completed prompt whose complete and valid step budget observation
//     shows the budget stopped it is STEP_BUDGET_EXHAUSTED, never retried;
//   - a prompt that did not complete, or completed at its output limit, is
//     PROMPT_FAILED.
//
// The table drives each ending through ConsumeResult with a fake result
// delivery and reads the recorded Handoff, so it pins the classification
// as the coordinator applies it. Every row is green before the fix round
// except "a plain recovery" (and its variant with a response), which C1
// makes TURN_FAILED.

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// oneResult delivers one published result once.
type oneResult struct {
	mutex        sync.Mutex
	result       turnexecution.PublishedResult
	ready        bool
	acknowledged bool
}

func (results *oneResult) publish(result turnexecution.PublishedResult) {
	results.mutex.Lock()
	defer results.mutex.Unlock()
	results.result, results.ready = result, true
}

func (results *oneResult) ClaimResult(context.Context, turnexecution.ResultRoute, string, time.Duration) (turnexecution.ResultDelivery, bool, error) {
	results.mutex.Lock()
	defer results.mutex.Unlock()
	if !results.ready || results.acknowledged {
		return nil, false, nil
	}
	return resultDelivery{results: results}, true, nil
}

type resultDelivery struct{ results *oneResult }

func (delivery resultDelivery) Result() turnexecution.PublishedResult {
	delivery.results.mutex.Lock()
	defer delivery.results.mutex.Unlock()
	return delivery.results.result
}

func (resultDelivery) Heartbeat(context.Context, time.Duration) error { return nil }

func (resultDelivery) Release(context.Context, error, time.Duration) error { return nil }

func (delivery resultDelivery) Acknowledge(context.Context, turnexecution.ConsumptionReceipt) error {
	delivery.results.mutex.Lock()
	defer delivery.results.mutex.Unlock()
	delivery.results.acknowledged = true
	return nil
}

// endedHarness is a harness whose coordinator consumes the results the test
// publishes and records the Work Item it creates.
type endedHarness struct {
	*harness
	items   *createdWorkItems
	results *oneResult
}

func newEndedHarness(t *testing.T) *endedHarness {
	t.Helper()
	h := &endedHarness{harness: newHarness(t), results: &oneResult{}}
	h.items = &createdWorkItems{WorkItems: h.config.Repositories.WorkItems}
	config := h.config
	config.Repositories.WorkItems, config.Results = h.items, h.results
	var err error
	if h.coordinator, err = coordinator.New(config); err != nil {
		t.Fatal(err)
	}
	return h
}

// end binds a new Issue, publishes the technical result of its Turn, has
// the coordinator consume it, and returns the Work Item.
func (h *endedHarness) end(technical turnexecution.TechnicalResult) repository.WorkItem {
	h.t.Helper()
	request := h.bind(h.openIssue())
	h.results.publish(turnexecution.PublishedResult{
		RequestID: request.ID, AgentTurnID: "turn-" + request.ID, ExecutionEpoch: 1, Route: route, Technical: technical,
	})
	consumed, err := h.coordinator.ConsumeResult(context.Background())
	if err != nil || !consumed {
		h.t.Fatalf("ConsumeResult() = %t, %v, want the result consumed", consumed, err)
	}
	item, err := h.items.Get(context.Background(), h.items.only())
	if err != nil {
		h.t.Fatal(err)
	}
	return item
}

// observation is a step budget observation of limit steps, used steps of
// which were model responses.
func observation(t *testing.T, limit uint32, used uint64, stopped, complete bool) *stepbudget.Observation {
	t.Helper()
	parsed, err := stepbudget.Parse(strconv.FormatUint(uint64(limit), 10))
	if err != nil {
		t.Fatal(err)
	}
	return &stepbudget.Observation{
		Limit: parsed, Used: used, Responses: used, Summary: uint64(limit) == used, Stopped: stopped, Complete: complete,
	}
}

func TestATurnWithoutAnOutcomeHandsOffForItsClassifiedCause(t *testing.T) {
	completed := func(budget *stepbudget.Observation) *agent.Outcome {
		return &agent.Outcome{Admitted: true, Status: agent.Completed, StepBudget: budget}
	}
	for name, tc := range map[string]struct {
		technical func(t *testing.T) turnexecution.TechnicalResult
		cause     repository.HandoffCause
		detail    string
	}{
		"a completed prompt without an accepted declaration": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: completed(nil)}
			},
			cause: repository.HandoffNoOutcome,
		},
		"a completed prompt whose step budget did not stop it": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: completed(observation(t, 5, 2, false, true))}
			},
			cause: repository.HandoffNoOutcome,
		},
		"a step budget that stopped a completed prompt": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: completed(observation(t, 3, 3, true, true))}
			},
			cause: repository.HandoffStepBudgetExhausted, detail: "3",
		},
		"a stopping step budget with an incomplete observation": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: completed(observation(t, 3, 3, true, false))}
			},
			cause: repository.HandoffNoOutcome,
		},
		"a stopping step budget with an invalid observation": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				budget := observation(t, 3, 3, true, true)
				budget.Used, budget.Responses = 4, 4
				return turnexecution.TechnicalResult{PromptResponse: completed(budget)}
			},
			cause: repository.HandoffNoOutcome,
		},
		"a stopping step budget of a prompt that was not admitted": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				response := completed(observation(t, 3, 3, true, true))
				response.Admitted = false
				return turnexecution.TechnicalResult{PromptResponse: response}
			},
			cause: repository.HandoffNoOutcome,
		},
		"a stopping step budget of a prompt at its output limit": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				response := completed(observation(t, 3, 3, true, true))
				response.LimitReached = true
				return turnexecution.TechnicalResult{PromptResponse: response}
			},
			cause: repository.HandoffPromptFailed,
		},
		"a completed prompt at its output limit": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				response := completed(nil)
				response.LimitReached = true
				return turnexecution.TechnicalResult{PromptResponse: response}
			},
			cause: repository.HandoffPromptFailed,
		},
		"a failed prompt": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "provider_error"}}
			},
			cause: repository.HandoffPromptFailed,
		},
		"an aborted prompt": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Aborted}}
			},
			cause: repository.HandoffPromptFailed,
		},
		// F2b (audit 39c): a stopping step budget observation decides only
		// for a completed prompt; a prompt that failed or was aborted is
		// PROMPT_FAILED whatever its budget observation says.
		"a failed prompt with a stopping step budget": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{
					Admitted: true, Status: agent.Failed, FailureClass: "provider_error", StepBudget: observation(t, 3, 3, true, true),
				}}
			},
			cause: repository.HandoffPromptFailed,
		},
		"an aborted prompt with a stopping step budget": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{
					Admitted: true, Status: agent.Aborted, StepBudget: observation(t, 3, 3, true, true),
				}}
			},
			cause: repository.HandoffPromptFailed,
		},
		"a prompt error": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure, PromptDiagnostic: "the Runtime Process exited"}
			},
			cause: repository.HandoffTurnFailed, detail: "the Runtime Process exited",
		},
		"a prompt error with a stopping step budget": {
			technical: func(t *testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorDeadline, PromptResponse: completed(observation(t, 3, 3, true, true))}
			},
			cause: repository.HandoffTurnFailed,
		},
		"no prompt response": {
			technical: func(*testing.T) turnexecution.TechnicalResult { return turnexecution.TechnicalResult{} },
			cause:     repository.HandoffTurnFailed,
		},
		"a launch prerequisite conflict": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PrerequisiteConflict: true}
			},
			cause: repository.HandoffTurnFailed,
		},
		"a launch prerequisite conflict with a completed prompt": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PrerequisiteConflict: true, PromptResponse: completed(nil)}
			},
			cause: repository.HandoffTurnFailed,
		},
		"a recovery after an out-of-memory kill": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{Recovery: &turnexecution.RecoveryEnding{RuntimeOOM: true}}
			},
			cause: repository.HandoffTurnFailed, detail: "recover",
		},
		"a plain recovery": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{Recovery: &turnexecution.RecoveryEnding{}}
			},
			cause: repository.HandoffTurnFailed, detail: "recover",
		},
		"a plain recovery with a completed prompt": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{Recovery: &turnexecution.RecoveryEnding{}, PromptResponse: completed(nil)}
			},
			cause: repository.HandoffTurnFailed, detail: "recover",
		},
		"an exhausted mutation reconciliation": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{Recovery: &turnexecution.RecoveryEnding{
					MutationReconciliationExhausted: true, MutationReconciliationDiagnostic: "open_pr stayed unknown",
				}}
			},
			cause: repository.HandoffMutationsUnreconciled, detail: "open_pr stayed unknown",
		},
		"an exhausted mutation reconciliation after an out-of-memory kill": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{Recovery: &turnexecution.RecoveryEnding{
					RuntimeOOM: true, MutationReconciliationExhausted: true, MutationReconciliationDiagnostic: "open_pr stayed unknown",
				}}
			},
			cause: repository.HandoffMutationsUnreconciled, detail: "open_pr stayed unknown",
		},
		"an exhausted mutation reconciliation with a prompt error": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure, Recovery: &turnexecution.RecoveryEnding{
					MutationReconciliationExhausted: true, MutationReconciliationDiagnostic: "open_pr stayed unknown",
				}}
			},
			cause: repository.HandoffMutationsUnreconciled, detail: "open_pr stayed unknown",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newEndedHarness(t)
			item := h.end(tc.technical(t))
			if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 {
				t.Fatalf("Attempts = %+v, want one Attempt with its one activation", item.Attempts)
			}
			attempt := item.Attempts[0]
			if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil {
				t.Fatalf("Attempt = %+v, want it in Human Handoff", attempt)
			}
			handoff := *attempt.Handoff
			if handoff.Cause != tc.cause {
				t.Errorf("Handoff cause = %s (%q), want %s", handoff.Cause, handoff.Detail, tc.cause)
			}
			if activation := attempt.Activations[0]; handoff.Activation != activation.ID || activation.Outcome != "" || activation.State != repository.ActivationEnded {
				t.Errorf("Handoff %+v of activation %+v, want it to name the ENDED activation without an outcome", handoff, activation)
			}
			if handoff.Event != "" || handoff.Effect != "" || handoff.Detail == "" {
				t.Errorf("Handoff = %+v, want a detail and no event or effect", handoff)
			}
			if !strings.Contains(strings.ToLower(handoff.Detail), strings.ToLower(tc.detail)) {
				t.Errorf("Handoff detail %q, want it to contain %q", handoff.Detail, tc.detail)
			}
		})
	}
}
