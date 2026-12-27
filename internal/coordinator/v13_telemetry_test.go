package coordinator_test

// Phase-two slice V13 (plan section 3.15, LL4 and LL6; decision 0053):
// observability of the configurable coordinator, at its core. Metrics are
// a concern of the core, which records them through a neutral telemetry
// port that it defines, so it imports no telemetry provider (the dependency
// rule of provider_boundary_test.go still holds); internal/telemetry
// implements the port (telemetry.Coordinator), and the store supplies the
// durable counts. Written from the plan before the implementation.
//
// Expected API of package coordinator:
//
//	// Telemetry is the coordinator's neutral telemetry port.
//	type Telemetry interface {
//		// StartOperation starts one coordinator operation, named
//		// coordinator.submit_turn, coordinator.consume_result, or
//		// coordinator.process_effect, and returns the context the
//		// operation runs in and the function that ends it with its
//		// error, nil when it succeeded. Every started operation ends
//		// exactly once.
//		StartOperation(ctx context.Context, name string) (context.Context, func(error))
//		// RecordHandoff records one Human Handoff by its cause and the
//		// Role of its activation's Stage ("none" for an activation that
//		// runs no Turn), once the write that recorded it is durable.
//		RecordHandoff(ctx context.Context, cause, role string)
//	}
//
//	// Config gains Telemetry; nil records nothing.
//	Telemetry Telemetry
//
// The operations:
//
//   - coordinator.process_effect: one run of one claimed effect, whichever
//     worker runs it; a failed try ends with its error.
//   - coordinator.submit_turn: one run of a Turn submission.
//   - coordinator.consume_result: one consumption of one claimed Turn
//     result; a consumption whose write fails, so that the result is
//     released for a retry, ends with its error.
//
// An idle poll, which claims no result and finds no due effect, starts no
// operation.
//
// The Human Handoff counter counts each Human Handoff once: never before
// its write is durable, never again for a duplicate delivery of the same
// result, and once for a write that failed and was retried. A write whose
// commit outcome is unknown may lose the count (counters are best-effort,
// docs/observability/application.md), but never counts the Handoff twice.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// The telemetry package implements the core's port.
var _ coordinator.Telemetry = telemetry.Coordinator{}

const (
	operationSubmitTurn    = "coordinator.submit_turn"
	operationConsumeResult = "coordinator.consume_result"
	operationProcessEffect = "coordinator.process_effect"
)

// recordedOperation is one operation the core started.
type recordedOperation struct {
	name     string
	finished int
	err      error
}

// recordedHandoff is one Human Handoff the core counted.
type recordedHandoff struct{ cause, role string }

// recordingTelemetry is the core's telemetry port, recording what the core
// reports. durable, when set, checks that a counted Human Handoff is
// already durable.
type recordingTelemetry struct {
	mutex      sync.Mutex
	operations []*recordedOperation
	handoffs   []recordedHandoff
	durable    func(cause string) error
	violations []string
}

func (recorder *recordingTelemetry) StartOperation(ctx context.Context, name string) (context.Context, func(error)) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	operation := &recordedOperation{name: name}
	recorder.operations = append(recorder.operations, operation)
	return ctx, func(err error) {
		recorder.mutex.Lock()
		defer recorder.mutex.Unlock()
		operation.finished++
		operation.err = err
	}
}

func (recorder *recordingTelemetry) RecordHandoff(_ context.Context, cause, role string) {
	recorder.mutex.Lock()
	durable := recorder.durable
	recorder.mutex.Unlock()
	var violation error
	if durable != nil {
		violation = durable(cause)
	}
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.handoffs = append(recorder.handoffs, recordedHandoff{cause: cause, role: role})
	if violation != nil {
		recorder.violations = append(recorder.violations, violation.Error())
	}
}

func (recorder *recordingTelemetry) counted() []recordedHandoff {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	return slices.Clone(recorder.handoffs)
}

// started returns a copy of every operation started so far.
func (recorder *recordingTelemetry) started() []recordedOperation {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	operations := make([]recordedOperation, 0, len(recorder.operations))
	for _, operation := range recorder.operations {
		operations = append(operations, *operation)
	}
	return operations
}

// check fails the test for a Handoff counted before it was durable and for
// an operation that did not end exactly once, and returns the operations.
func (recorder *recordingTelemetry) check(t *testing.T) []recordedOperation {
	t.Helper()
	recorder.mutex.Lock()
	violations := slices.Clone(recorder.violations)
	recorder.mutex.Unlock()
	for _, violation := range violations {
		t.Error(violation)
	}
	operations := recorder.started()
	for _, operation := range operations {
		if operation.finished != 1 {
			t.Errorf("operation %s ended %d times, want exactly once", operation.name, operation.finished)
		}
		if !slices.Contains([]string{operationSubmitTurn, operationConsumeResult, operationProcessEffect}, operation.name) {
			t.Errorf("operation %q is not a coordinator operation", operation.name)
		}
	}
	return operations
}

func named(operations []recordedOperation, name string) []recordedOperation {
	var found []recordedOperation
	for _, operation := range operations {
		if operation.name == name {
			found = append(found, operation)
		}
	}
	return found
}

// faultyWorkItems fails the next writes of the Work Item: failing writes
// store nothing, and ambiguous writes store the change and report an
// unknown commit outcome.
type faultyWorkItems struct {
	*createdWorkItems

	mutex     sync.Mutex
	failing   int
	ambiguous int
}

func (items *faultyWorkItems) fault() (fail, ambiguous bool) {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	switch {
	case items.failing > 0:
		items.failing--
		return true, false
	case items.ambiguous > 0:
		items.ambiguous--
		return false, true
	}
	return false, false
}

func (items *faultyWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	fail, ambiguous := items.fault()
	if fail {
		return repository.WorkItem{}, errors.New("the Work Item store is unavailable")
	}
	saved, err := items.createdWorkItems.Save(ctx, item)
	if err == nil && ambiguous {
		return repository.WorkItem{}, fmt.Errorf("commit Work Item %s: connection lost: %w", item.ID, repository.ErrOutcomeUnknown)
	}
	return saved, err
}

func (items *faultyWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	fail, ambiguous := items.fault()
	if fail {
		return repository.WorkItem{}, errors.New("the Work Item store is unavailable")
	}
	saved, err := items.createdWorkItems.SaveFenced(ctx, item, fence)
	if err == nil && ambiguous {
		return repository.WorkItem{}, fmt.Errorf("commit Work Item %s: connection lost: %w", item.ID, repository.ErrOutcomeUnknown)
	}
	return saved, err
}

func (items *faultyWorkItems) failNext(writes int) {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.failing = writes
}

func (items *faultyWorkItems) ambiguousNext(writes int) {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.ambiguous = writes
}

// telemetryHarness is a harness whose coordinator reports to a recording
// telemetry port, consumes the results the test publishes, and runs on the
// test's clock.
type telemetryHarness struct {
	*harness
	items     *createdWorkItems
	faulty    *faultyWorkItems
	results   *oneResult
	telemetry *recordingTelemetry
	clock     *testClock
}

func newTelemetryHarness(t *testing.T) *telemetryHarness {
	t.Helper()
	h := &telemetryHarness{
		harness: newHarness(t), results: &oneResult{}, telemetry: &recordingTelemetry{},
		clock: &testClock{at: time.Now()},
	}
	h.items = &createdWorkItems{WorkItems: h.config.Core.Repositories.WorkItems}
	h.faulty = &faultyWorkItems{createdWorkItems: h.items}
	// A counted Human Handoff is already durable: the stored Work Item's
	// latest Attempt is in Human Handoff for the counted cause.
	h.telemetry.durable = func(cause string) error {
		item, err := h.items.Get(context.Background(), h.items.only())
		if err != nil {
			return fmt.Errorf("the Human Handoff %s was counted before its Work Item was stored: %v", cause, err)
		}
		latest := item.Attempts[len(item.Attempts)-1]
		if latest.State != repository.AttemptHumanHandoff || latest.Handoff == nil || string(latest.Handoff.Cause) != cause {
			return fmt.Errorf("the Human Handoff %s was counted while the stored Attempt is %s with Handoff %+v", cause, latest.State, latest.Handoff)
		}
		return nil
	}
	config := h.config
	config.Core.Repositories.WorkItems, config.Core.Results, config.Core.Now = h.faulty, h.results, h.clock.now
	config.Core.Telemetry = h.telemetry
	// The harness keeps the composition, so a recomposition, such as the
	// counted GitHub of h.counting, keeps these ports.
	h.config = config
	if err := h.recompose(config); err != nil {
		t.Fatal(err)
	}
	return h
}

// publish publishes the technical result of request's Turn.
func (h *telemetryHarness) publish(request turnexecution.TurnRequest, technical turnexecution.TechnicalResult) {
	h.results.publish(turnexecution.PublishedResult{
		RequestID: request.ID, AgentTurnID: "turn-" + request.ID, ExecutionEpoch: 1, Route: route, Technical: technical,
	})
}

// redeliver delivers the consumed result again, as a duplicate delivery.
func (h *telemetryHarness) redeliver() {
	h.results.mutex.Lock()
	defer h.results.mutex.Unlock()
	h.results.acknowledged = false
}

func (h *telemetryHarness) consume() {
	h.t.Helper()
	consumed, err := h.coordinator.ConsumeResult(context.Background())
	if err != nil || !consumed {
		h.t.Fatalf("ConsumeResult() = %t, %v, want the result consumed", consumed, err)
	}
}

// drain runs the effect worker until it finds nothing due.
func (h *telemetryHarness) drain() {
	h.t.Helper()
	for range 100 {
		found, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			h.t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !found {
			return
		}
	}
	h.t.Fatal("ProcessEffects never ran out of due work")
}

func (h *telemetryHarness) workItem() repository.WorkItem {
	h.t.Helper()
	item, err := h.items.Get(context.Background(), h.items.only())
	if err != nil {
		h.t.Fatal(err)
	}
	return item
}

func stepBudgetStopped(t *testing.T) turnexecution.TechnicalResult {
	return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{
		Admitted: true, Status: agent.Completed, StepBudget: observation(t, 3, 3, true, true),
	}}
}

// handoff-counter-by-cause-and-role: a Turn that ended without an outcome
// hands its Attempt off, and the core counts the Handoff once, by its
// cause and the Role of the activation's Stage, after the write that
// recorded it is durable. The step budget is one cause (LL6).
func TestAHumanHandoffIsCountedByCauseAndRole(t *testing.T) {
	for name, tc := range map[string]struct {
		technical func(t *testing.T) turnexecution.TechnicalResult
		cause     repository.HandoffCause
	}{
		"the step budget stopped the Turn": {technical: stepBudgetStopped, cause: repository.HandoffStepBudgetExhausted},
		"the Turn declared nothing": {
			technical: func(*testing.T) turnexecution.TechnicalResult {
				return turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}
			},
			cause: repository.HandoffNoOutcome,
		},
		"the Turn failed": {
			technical: func(*testing.T) turnexecution.TechnicalResult { return turnexecution.TechnicalResult{} },
			cause:     repository.HandoffTurnFailed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTelemetryHarness(t)
			request := h.bind(h.openIssue())
			if counted := h.telemetry.counted(); len(counted) != 0 {
				t.Fatalf("Human Handoffs counted before the Turn ended = %+v, want none", counted)
			}
			h.publish(request, tc.technical(t))
			h.consume()
			h.drain()
			if attempt := h.workItem().Attempts[0]; attempt.Handoff == nil || attempt.Handoff.Cause != tc.cause {
				t.Fatalf("Attempt = %s with Handoff %+v, want a Human Handoff for %s", attempt.State, attempt.Handoff, tc.cause)
			}
			want := []recordedHandoff{{cause: string(tc.cause), role: "DEVELOPER"}}
			if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
				t.Fatalf("Human Handoffs counted = %+v, want %+v", counted, want)
			}
			h.telemetry.check(t)
		})
	}
}

// A duplicate delivery of the result whose consumption handed the Attempt
// off changes nothing, and counts the Handoff no second time.
func TestAHumanHandoffIsNotCountedAgainForADuplicateDelivery(t *testing.T) {
	h := newTelemetryHarness(t)
	request := h.bind(h.openIssue())
	h.publish(request, stepBudgetStopped(t))
	h.consume()
	for range 2 {
		h.redeliver()
		h.consume()
	}
	h.drain()
	want := []recordedHandoff{{cause: string(repository.HandoffStepBudgetExhausted), role: "DEVELOPER"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted after duplicate deliveries = %+v, want %+v", counted, want)
	}
	h.telemetry.check(t)
}

// A consumption whose write fails records nothing and releases the result;
// its retry hands the Attempt off and counts the Handoff once. The failed
// consumption is an operation that ended with its error.
func TestAHumanHandoffIsCountedOnceWhenItsWriteIsRetried(t *testing.T) {
	h := newTelemetryHarness(t)
	request := h.bind(h.openIssue())
	h.publish(request, stepBudgetStopped(t))
	h.faulty.failNext(1)
	h.consume()
	if counted := h.telemetry.counted(); len(counted) != 0 {
		t.Fatalf("Human Handoffs counted for a write that failed = %+v, want none", counted)
	}
	if attempt := h.workItem().Attempts[0]; attempt.State != repository.AttemptActive {
		t.Fatalf("Attempt after the failed write = %s, want ACTIVE", attempt.State)
	}
	h.consume()
	h.drain()
	want := []recordedHandoff{{cause: string(repository.HandoffStepBudgetExhausted), role: "DEVELOPER"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted after the retry = %+v, want %+v", counted, want)
	}
	consumptions := named(h.telemetry.check(t), operationConsumeResult)
	if len(consumptions) != 2 || consumptions[0].err == nil || consumptions[1].err != nil {
		t.Fatalf("coordinator.consume_result operations = %+v, want the failed consumption with its error, then the retry without", consumptions)
	}
}

// A write whose commit outcome is unknown, but which stored the Handoff,
// is retried; the retry finds the Handoff and never counts it twice.
func TestAHumanHandoffIsNeverCountedTwiceAfterAnUnknownCommit(t *testing.T) {
	h := newTelemetryHarness(t)
	request := h.bind(h.openIssue())
	h.publish(request, stepBudgetStopped(t))
	h.faulty.ambiguousNext(1)
	h.consume()
	h.consume()
	h.drain()
	if attempt := h.workItem().Attempts[0]; attempt.State != repository.AttemptHumanHandoff {
		t.Fatalf("Attempt = %s, want HUMAN_HANDOFF", attempt.State)
	}
	if counted := h.telemetry.counted(); len(counted) > 1 {
		t.Fatalf("Human Handoffs counted after an unknown commit = %+v, want at most one", counted)
	}
	h.telemetry.check(t)
}

// An effect that keeps failing is retried until its tries are exhausted
// and then hands the Attempt off with EFFECT_FAILED, counted once, with the
// Role of the Stage whose hook queued it. Every try is one
// coordinator.process_effect operation that ended with its error.
func TestAnEffectThatFailedForGoodIsCountedOnce(t *testing.T) {
	h := newTelemetryHarness(t)
	onStart := strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: work:started\n", 1)
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": onStart}); err != nil {
		t.Fatal(err)
	}
	issue := h.openIssue()
	h.github.InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: fmt.Sprintf("/repos/acme/widgets/issues/%d/labels", issue), Body: "work:started",
		Status: http.StatusBadGateway, Times: 1000,
	})
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	for range 48 {
		h.clock.advance(time.Hour)
		h.drain()
	}
	if attempt := h.workItem().Attempts[0]; attempt.Handoff == nil || attempt.Handoff.Cause != repository.HandoffEffectFailed {
		t.Fatalf("Attempt = %s with Handoff %+v, want a Human Handoff for EFFECT_FAILED", attempt.State, attempt.Handoff)
	}
	want := []recordedHandoff{{cause: string(repository.HandoffEffectFailed), role: "DEVELOPER"}}
	if counted := h.telemetry.counted(); !slices.Equal(counted, want) {
		t.Fatalf("Human Handoffs counted = %+v, want %+v", counted, want)
	}
	failed := 0
	for _, operation := range named(h.telemetry.check(t), operationProcessEffect) {
		if operation.err != nil {
			failed++
		}
	}
	if failed < 2 {
		t.Fatalf("failed coordinator.process_effect operations = %d, want one per failed try", failed)
	}
}

// A Turn submission that submits nothing, because a trigger over the budget
// handed its Attempt off while it waited for its retry, is no failure: its
// second try ends both of its operations without an error.
func TestASubmissionThatSubmitsNothingIsNoFailure(t *testing.T) {
	h := newTelemetryHarness(t)
	h.commitWorkflow(strings.Replace(walkingSkeleton, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - github_label: again\n", 1))
	issue := h.openIssue()
	h.github.InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/contents/.omnigrex", Status: http.StatusBadGateway, Times: 1})
	h.label(issue, "omnigrex:workflow:x")
	h.label(issue, "again")
	h.settleClock()
	if handoff := h.handedOff(); handoff.Cause != repository.HandoffLimitExhausted || len(h.turns.submitted()) != 0 {
		t.Fatalf("Handoff = %+v with %d Turn requests, want LIMIT_EXHAUSTED without one", handoff, len(h.turns.submitted()))
	}
	operations := h.telemetry.check(t)
	if submissions := named(operations, operationSubmitTurn); len(submissions) != 2 || submissions[0].err == nil || submissions[1].err != nil {
		t.Errorf("coordinator.submit_turn operations = %+v, want a failed one and one that succeeded", submissions)
	}
	failed := 0
	for _, operation := range named(operations, operationProcessEffect) {
		if operation.err != nil {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("failed coordinator.process_effect operations = %d, want the first try alone", failed)
	}
}

// coordinator-operations-recorded: a Turn submission, the consumption of
// its result, and every effect run are coordinator operations, each ended
// exactly once; idle polls start none.
func TestCoordinatorOperationsAreRecorded(t *testing.T) {
	h := newTelemetryHarness(t)
	request := h.bind(h.openIssue())
	operations := h.telemetry.check(t)
	if submissions := named(operations, operationSubmitTurn); len(submissions) != 1 || submissions[0].err != nil {
		t.Fatalf("coordinator.submit_turn operations after the binding = %+v, want one that succeeded", submissions)
	}
	effects := named(operations, operationProcessEffect)
	if len(effects) == 0 {
		t.Fatal("no coordinator.process_effect operation ran the Turn submission")
	}
	for _, effect := range effects {
		if effect.err != nil {
			t.Errorf("coordinator.process_effect ended with %v, want success", effect.err)
		}
	}
	if consumptions := named(operations, operationConsumeResult); len(consumptions) != 0 {
		t.Fatalf("coordinator.consume_result operations before a result = %+v, want none", consumptions)
	}

	h.publish(request, turnexecution.TechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})
	h.consume()
	h.drain()
	operations = h.telemetry.check(t)
	if consumptions := named(operations, operationConsumeResult); len(consumptions) != 1 || consumptions[0].err != nil {
		t.Fatalf("coordinator.consume_result operations = %+v, want one that succeeded", consumptions)
	}

	// Idle polls claim nothing and start no operation.
	before := len(operations)
	for range 3 {
		if consumed, err := h.coordinator.ConsumeResult(context.Background()); err != nil || consumed {
			t.Fatalf("idle ConsumeResult() = %t, %v, want nothing claimed", consumed, err)
		}
		if found, err := h.coordinator.ProcessEffects(context.Background()); err != nil || found {
			t.Fatalf("idle ProcessEffects() = %t, %v, want nothing due", found, err)
		}
	}
	if after := h.telemetry.check(t); len(after) != before {
		t.Fatalf("idle polls started operations %+v", after[before:])
	}
}

// Without a telemetry port, the coordinator records nothing and works as
// before.
func TestTheCoordinatorWorksWithoutATelemetryPort(t *testing.T) {
	h := newEndedHarness(t)
	item := h.end(stepBudgetStopped(t))
	if attempt := item.Attempts[0]; attempt.Handoff == nil || attempt.Handoff.Cause != repository.HandoffStepBudgetExhausted {
		t.Fatalf("Attempt = %s with Handoff %+v, want a Human Handoff for STEP_BUDGET_EXHAUSTED", attempt.State, attempt.Handoff)
	}
}
