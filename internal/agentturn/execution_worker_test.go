package agentturn_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	rolepkg "github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

const (
	executionDeveloperRepositoryCredential = "developer-repository-secret"
	executionReviewerRepositoryCredential  = "reviewer-repository-secret"
	executionDeveloperProviderSecret       = "developer-provider-secret"
)

func TestExecutionWorkerSuccessSequenceAndDelegatedBlockedSettlement(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.outcomes.observation = executionObservation(workflow.TurnOutcomeBlocked, store.AgentTurnSucceeded)
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want processed success", processed, err)
	}
	want := []string{
		"claim", "heartbeat", "execution", "developer-credential", "default-branch",
		"developer-credential", "developer-credential", "launch",
		"execution", "open-admission", "prompt", "close-admission", "mcp-drain",
		"list-unsettled", "cleanup", "terminal-capture", "publish", "reconcile", "settle",
	}
	if got := fixture.operations.values(); !reflect.DeepEqual(got, want) {
		t.Fatalf("operations = %v, want %v", got, want)
	}
	if fixture.store.settled.Outcome != workflow.TurnOutcomeBlocked {
		t.Fatalf("settled observation = %#v", fixture.store.settled)
	}
	if fixture.outcomes.request.PromptResponse == nil || fixture.outcomes.request.PromptError != "" {
		t.Fatal("outcome reconciliation did not receive the prompt response")
	}
	execution := fixture.store.execution
	wantKey := executionKeyForTest(execution)
	if fixture.workspace.key != wantKey || fixture.outcomes.request.Capture.Request.Workspace.Key != wantKey {
		t.Fatalf("terminal evidence is not bound to the full execution key: %#v", fixture.outcomes.request.Capture)
	}
	content := fixture.prompter.request.Text
	if !json.Valid([]byte(content)) {
		t.Fatalf("prompt content = %#v, want a JSON event envelope", content)
	}
	// The launched connection admits prompts only under the Turn authority
	// bound at launch, so the launch carries the current fenced Turn.
	launched := fixture.launcher.request.Turn.Authority().Key
	if launched.AgentTurnID != fixture.store.lease.ID || launched.ExecutionEpoch != fixture.store.lease.ExecutionEpoch ||
		fixture.prompter.request.Session.ID != execution.Session.ID {
		t.Fatalf("prompt identity = %#v under launch %#v, want current fenced Turn and Session", fixture.prompter.request, launched)
	}
}

func TestExecutionWorkerDelegatesInfrastructureSettlementObservation(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	promptErr := errors.New("agent transport unavailable")
	fixture.prompter.err = promptErr
	fixture.outcomes.observation = executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, promptErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want settled prompt failure", processed, err)
	}
	if fixture.outcomes.request.PromptResponse != nil || fixture.outcomes.request.PromptError != turnexecution.PromptErrorFailure {
		t.Fatal("outcome reconciliation did not receive an infrastructure prompt failure")
	}
	if fixture.store.settled.Outcome != workflow.TurnOutcomeInfrastructureFailed || fixture.store.settled.Completion.Status != store.AgentTurnFailed {
		t.Fatalf("settled observation = %#v", fixture.store.settled)
	}
}

func TestExecutionWorkerHandsOffUnprovenPublicationBeforeLaunchingAgent(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	dependencies := fixture.dependencies()
	dependencies.PublicationRecovery = executionPublicationRecoveryFunc(func(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error {
		return agentturn.ErrPublicationConflict
	})
	worker, err := newLegacyExecutionWorker(dependencies, fixture.config)
	if err != nil {
		t.Fatal(err)
	}
	processed, err := fixture.pipeline(t, worker).ProcessNext(context.Background())
	if fixture.store.published == nil || !fixture.store.published.PublicationConflict || contains(fixture.operations.values(), "reconcile") {
		t.Fatalf("publication conflict technical result = %#v, operations %v", fixture.store.published, fixture.operations.values())
	}
	if !processed || err != nil || fixture.store.settled.Outcome != workflow.TurnOutcomeBlocked ||
		fixture.store.settled.Completion.Status != store.AgentTurnSucceeded || !strings.Contains(fixture.store.settled.Diagnostic, "publication_conflict") ||
		fixture.launcher.request.Repository.URL != "" {
		t.Fatalf("publication conflict = processed %t, error %v, settlement %#v, launcher %#v", processed, err, fixture.store.settled, fixture.launcher)
	}
}

func TestExecutionWorkerSettlesCorroboratedHandoffAfterPromptEOF(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	promptErr := errors.New("submit agent prompt: EOF")
	fixture.prompter.err = promptErr
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.PromptError != turnexecution.PromptErrorFailure || request.PromptResponse != nil {
			t.Fatalf("prompt outcome passed to reconciler = %#v", request)
		}
		return executionObservation(workflow.TurnOutcomeChangeProposalReady, store.AgentTurnSucceeded)
	}

	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, promptErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want settled prompt EOF", processed, err)
	}
	if fixture.store.settled.Outcome != workflow.TurnOutcomeChangeProposalReady || fixture.store.settled.Completion.Status != store.AgentTurnSucceeded ||
		!containsInOrder(fixture.operations.values(), "prompt", "close-admission", "mcp-drain", "list-unsettled", "cleanup", "reconcile", "settle") {
		t.Fatalf("settled observation = %#v, operations = %v", fixture.store.settled, fixture.operations.values())
	}
}

func TestExecutionWorkerHeartbeatLossCancelsPromptAndOnlyCleansRuntime(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.store.heartbeatErrAfterOperation = "prompt-ready"
	fixture.store.heartbeatErr = store.ErrAgentTurnFenceLost
	fixture.config.HeartbeatInterval = time.Millisecond
	fixture.prompter.prompt = func(ctx context.Context) (agent.Outcome, error) {
		// An agent can have many in-flight child operations. Cancellation wakes
		// the prompt before propagation through all children has completed, so
		// lease authority must already be revoked when the prompt wakes.
		for range 1024 {
			_, cancel := context.WithCancel(ctx)
			t.Cleanup(cancel)
		}
		fixture.operations.add("prompt-ready")
		<-ctx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, ctx.Err()
	}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want heartbeat fence loss", processed, err)
	}
	operations := fixture.operations.values()
	if !containsInOrder(operations, "prompt", "cleanup") {
		t.Fatalf("operations = %v, want prompt cancellation followed by cleanup", operations)
	}
	for _, forbidden := range []string{"close-admission", "list-unsettled", "reconcile", "settle", "recover"} {
		if contains(operations, forbidden) {
			t.Fatalf("operations = %v, fence loss must not perform %s", operations, forbidden)
		}
	}
	// Healthy heartbeats may renew MCP while the prompt prepares its child
	// operations. The final heartbeat fails and must not renew that authority.
	failedHeartbeat := len(operations) - 1
	for failedHeartbeat >= 0 && operations[failedHeartbeat] != "heartbeat" {
		failedHeartbeat--
	}
	if failedHeartbeat < 0 || contains(operations[failedHeartbeat+1:], "mcp-renew") {
		t.Fatalf("operations = %v, failed heartbeat must not renew MCP authority", operations)
	}
}

func TestExecutionWorkerRenewsMCPDuringLaunchOnlyAfterRegistrationAndBeforeReturn(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.HeartbeatInterval = time.Millisecond
	fixture.store.heartbeatExpiry = time.Now().Add(3 * time.Hour)
	fixture.store.heartbeatObserved = make(chan struct{}, 32)
	fixture.launcher.launchStarted = make(chan struct{})
	fixture.launcher.registrationRelease = make(chan struct{})
	fixture.launcher.registrationPublished = make(chan struct{})
	fixture.launcher.returnRelease = make(chan struct{})
	fixture.runtime.renewals = make(chan time.Time, 32)
	fixture.runtime.closeStarted = make(chan struct{})
	fixture.runtime.closeRelease = make(chan struct{})
	worker := fixture.worker(t)

	result := make(chan struct {
		processed bool
		err       error
	}, 1)
	go func() {
		processed, err := worker.ProcessNext(context.Background())
		result <- struct {
			processed bool
			err       error
		}{processed: processed, err: err}
	}()

	<-fixture.launcher.launchStarted
	drainSignals(fixture.store.heartbeatObserved)
	waitForSignals(t, fixture.store.heartbeatObserved, 3, "heartbeats before MCP registration")
	if contains(fixture.operations.values(), "mcp-renew") {
		t.Fatalf("operations before registration = %v, want no MCP renewal", fixture.operations.values())
	}

	close(fixture.launcher.registrationRelease)
	<-fixture.launcher.registrationPublished
	for range 3 {
		select {
		case expiry := <-fixture.runtime.renewals:
			if expiry != fixture.store.heartbeatExpiry {
				t.Fatalf("MCP renewal expiry = %s, want durable heartbeat expiry %s", expiry, fixture.store.heartbeatExpiry)
			}
		case <-time.After(time.Second):
			t.Fatal("MCP authority was not renewed while launch remained blocked")
		}
	}
	select {
	case completed := <-result:
		t.Fatalf("ProcessNext() returned before launch release: (%t, %v)", completed.processed, completed.err)
	default:
	}

	close(fixture.launcher.returnRelease)
	<-fixture.runtime.closeStarted
	drainSignals(fixture.store.heartbeatObserved)
	renewalsAtClose := countOperation(fixture.operations.values(), "mcp-renew")
	waitForSignals(t, fixture.store.heartbeatObserved, 3, "heartbeats after MCP close")
	if renewals := countOperation(fixture.operations.values(), "mcp-renew"); renewals != renewalsAtClose {
		t.Fatalf("MCP renewals after close = %d, want %d", renewals, renewalsAtClose)
	}
	close(fixture.runtime.closeRelease)

	completed := <-result
	processed, err := completed.processed, completed.err
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want renewed success", processed, err)
	}
	if !containsInOrder(fixture.operations.values(), "heartbeat", "mcp-renew") {
		t.Fatalf("operations = %v, want Store heartbeat before MCP renewal", fixture.operations.values())
	}
}

func drainSignals(signals <-chan struct{}) {
	for {
		select {
		case <-signals:
		default:
			return
		}
	}
}

func waitForSignals(t *testing.T, signals <-chan struct{}, count int, description string) {
	t.Helper()
	for range count {
		select {
		case <-signals:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func TestExecutionWorkerOperationFenceLossOnlyCleansRuntime(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.store.openErr = store.ErrAgentTurnFenceLost
	worker := fixture.worker(t)

	_, err := worker.ProcessNext(context.Background())
	if !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("ProcessNext() error = %v, want fence loss", err)
	}
	operations := fixture.operations.values()
	if !contains(operations, "cleanup") || contains(operations, "close-admission") || contains(operations, "settle") {
		t.Fatalf("operations after fence loss = %v", operations)
	}
}

func TestExecutionWorkerHandsAnyUnsettledMutationToRecovery(t *testing.T) {
	for _, state := range []store.MutationState{store.MutationUnknown, store.MutationReconciling} {
		t.Run(string(state), func(t *testing.T) {
			fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
			fixture.store.unsettled = []store.MutationReservation{{ID: "mutation", State: state}}
			worker := fixture.worker(t)

			processed, err := worker.ProcessNext(context.Background())
			if err != nil || !processed {
				t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
			}
			operations := fixture.operations.values()
			if !containsInOrder(operations, "list-unsettled", "cleanup", "recover") || contains(operations, "reconcile") || contains(operations, "settle") {
				t.Fatalf("recovery handoff operations = %v", operations)
			}
		})
	}
}

func TestExecutionWorkerDoesNotSettleOrHandoffResidualInFlightMutation(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.store.unsettledResults = [][]store.MutationReservation{
		{{ID: "mutation", State: store.MutationInFlight}},
		{{ID: "mutation", State: store.MutationReserved}},
		nil,
	}
	worker := fixture.worker(t)

	_, err := worker.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "list-unsettled") != 3 || countOperation(operations, "heartbeat") < 2 ||
		!containsInOrder(operations, "list-unsettled", "list-unsettled", "list-unsettled", "cleanup", "settle") {
		t.Fatalf("residual mutation wait operations = %v", operations)
	}
	if contains(operations, "recover") {
		t.Fatalf("terminally drained mutation unexpectedly entered recovery: %v", operations)
	}
}

func TestExecutionWorkerCleanupFailureHandsZeroMutationTurnToStopRecovery(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	cleanupErr := errors.New("Runtime Process removal unproven")
	fixture.runtime.cleanupResults = []error{cleanupErr, cleanupErr}
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 10 * time.Microsecond
	fixture.store.recoveryResults = []error{context.DeadlineExceeded, nil}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, cleanupErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want controlled cleanup recovery", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "cleanup") != 2 || countOperation(operations, "recover") != 2 || countOperation(operations, "heartbeat") < 2 ||
		!containsInOrder(operations, "list-unsettled", "cleanup", "cleanup", "recover", "recover") {
		t.Fatalf("cleanup recovery operations = %v", operations)
	}
	if contains(operations, "reconcile") || contains(operations, "settle") || contains(operations, "terminal-capture") {
		t.Fatalf("cleanup failure directly reconciled or settled: %v", operations)
	}
}

func TestExecutionWorkerMissingCaptureStillReconcilesOutcomesWithoutWorkspace(t *testing.T) {
	for _, test := range []struct {
		role    workflow.Role
		outcome workflow.TurnOutcome
	}{
		{workflow.RoleDeveloper, workflow.TurnOutcomeBlocked}, {workflow.RoleReviewer, workflow.TurnOutcomeApproved},
	} {
		t.Run(string(test.role), func(t *testing.T) {
			fixture := newExecutionWorkerFixture(t, test.role)
			fixture.workspace.err = errors.New("capture unavailable " + executionDeveloperRepositoryCredential)
			fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
				if request.Capture != (execution.CaptureRef{}) || request.PromptResponse == nil {
					t.Fatalf("missing capture changed prompt evidence")
				}
				return executionObservation(test.outcome, store.AgentTurnSucceeded)
			}
			processed, err := fixture.worker(t).ProcessNext(context.Background())
			if !processed || err != nil || fixture.store.settled.Outcome != test.outcome {
				t.Fatalf("missing capture outcome = %t, %v, %#v", processed, err, fixture.store.settled)
			}
			if !containsInOrder(fixture.operations.values(), "cleanup", "terminal-capture", "reconcile", "settle") {
				t.Fatalf("capture lookup before cleanup: %v", fixture.operations.values())
			}
		})
	}
}

func TestExecutionWorkerMissingCaptureCanDeferTerminalCorroboration(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.workspace.err = errors.New("capture unavailable " + executionDeveloperRepositoryCredential)
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.Capture != (execution.CaptureRef{}) {
			t.Fatal("failed lookup supplied capture evidence")
		}
		request.OnCorroborationFailure(agentturn.TerminalCorroborationFailure{SourceInvocationID: "request-review", Code: "workspace_observation_unavailable", Retryable: true})
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)
	}
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	handoff := fixture.store.handedOff
	if !processed || err != nil || handoff == nil || handoff.sourceID != "request-review" || handoff.code != "workspace_observation_unavailable" ||
		handoff.technical.PromptError != "" || handoff.technical.PromptResponse == nil || !handoff.technical.PromptResponse.Admitted ||
		handoff.technical.PromptResponse.Status != agent.Completed || handoff.technical.PromptResponse.LimitReached ||
		!reflect.DeepEqual(fixture.store.publishedLease, fixture.store.lease) {
		t.Fatalf("missing capture hand-off = processed %t, error %v, hand-off %#v", processed, err, handoff)
	}
	if contains(fixture.operations.values(), "settle") || contains(fixture.operations.values(), "recover") {
		t.Fatalf("deferred capture directly settled: %v", fixture.operations.values())
	}
}

func TestExecutionWorkerCaptureLookupFenceLossPreventsReconciliation(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.workspace.err = fmt.Errorf("terminal capture lookup: %w", execution.ErrAuthorityLost)
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("capture lookup fence loss = %t, %v", processed, err)
	}
	operations := fixture.operations.values()
	if !containsInOrder(operations, "cleanup", "terminal-capture") || contains(operations, "reconcile") || contains(operations, "settle") || contains(operations, "recover") {
		t.Fatalf("capture lookup ignored fence loss: %v", operations)
	}
}

func executionKeyForTest(context store.AgentTurnExecutionContext) execution.Key {
	return execution.Key{AssignmentID: context.Participant.ID, AgentSessionID: context.Session.ID,
		AgentTurnID: context.Turn.ID, ExecutionEpoch: context.Turn.ExecutionEpoch,
		RuntimeProfileName: context.Participant.RuntimeProfileName, RuntimeProfileVersion: context.Participant.RuntimeProfileVersion}
}

func TestExecutionWorkerCleanupRetryCanProveAbsenceAndSettle(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	cleanupErr := errors.New("temporary Runtime Process cleanup failure")
	fixture.runtime.cleanupResults = []error{cleanupErr, nil}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want normal settlement after cleanup retry", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "cleanup") != 2 || contains(operations, "recover") || !contains(operations, "settle") {
		t.Fatalf("cleanup retry operations = %v", operations)
	}
}

func TestExecutionWorkerHeartbeatLossDuringDrainFencesFinalization(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.CleanupTimeout = time.Second
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.store.heartbeatErrAfterOperation = "mcp-drain"
	fixture.store.heartbeatErr = store.ErrAgentTurnFenceLost
	fixture.runtime.drainWaits = 1
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want heartbeat fence loss", processed, err)
	}
	operations := fixture.operations.values()
	if !containsInOrder(operations, "close-admission", "mcp-drain", "heartbeat", "cleanup") {
		t.Fatalf("drain fence-loss operations = %v", operations)
	}
	for _, forbidden := range []string{"list-unsettled", "recover", "reconcile", "settle"} {
		if contains(operations, forbidden) {
			t.Fatalf("drain fence loss performed %s: %v", forbidden, operations)
		}
	}
}

func TestExecutionWorkerMapsPromptDeadlineAndCancellation(t *testing.T) {
	tests := []struct {
		name       string
		configure  func(*executionWorkerFixture)
		wantError  error
		wantClass  turnexecution.PromptErrorClassification
		wantStatus store.AgentTurnStatus
	}{
		{
			name: "deadline", wantError: context.DeadlineExceeded, wantClass: turnexecution.PromptErrorDeadline, wantStatus: store.AgentTurnTimedOut,
			configure: func(fixture *executionWorkerFixture) {
				fixture.config.TurnTimeout = time.Millisecond
				fixture.prompter.prompt = waitForPromptCancellation
			},
		},
		{
			name: "cancellation", wantError: context.Canceled, wantClass: turnexecution.PromptErrorCancellation, wantStatus: store.AgentTurnInterrupted,
			configure: func(fixture *executionWorkerFixture) {
				fixture.prompter.prompt = func(ctx context.Context) (agent.Outcome, error) {
					return agent.Outcome{Admitted: true, Status: agent.Unknown}, context.Canceled
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
			test.configure(fixture)
			fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
				return executionObservation(workflow.TurnOutcomeInfrastructureFailed, mapPromptClassToStatus(request.PromptError))
			}
			worker := fixture.worker(t)

			_, err := worker.ProcessNext(context.Background())
			if !errors.Is(err, test.wantError) {
				t.Fatalf("ProcessNext() error = %v, want %v", err, test.wantError)
			}
			if fixture.outcomes.request.PromptError != test.wantClass || fixture.store.settled.Completion.Status != test.wantStatus {
				t.Fatalf("prompt class = %s, settled status = %s", fixture.outcomes.request.PromptError, fixture.store.settled.Completion.Status)
			}
		})
	}
}

func TestExecutionWorkerTurnDeadlineIncludesLaunchAndDoesNotAdmitPrompt(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.TurnTimeout = 40 * time.Millisecond
	fixture.launcher.delay = 100 * time.Millisecond
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, mapPromptClassToStatus(request.PromptError))
	}
	processed, err := fixture.worker(t).ProcessNext(t.Context())
	if !processed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("launch exceeded Turn deadline: processed=%t err=%v", processed, err)
	}
	if contains(fixture.operations.values(), "prompt") || fixture.store.settled.Completion.Status != store.AgentTurnTimedOut {
		t.Fatalf("deadline admitted prompt or did not settle timeout: operations=%v settlement=%+v", fixture.operations.values(), fixture.store.settled)
	}
}

func TestExecutionWorkerTreatsAbortedOutcomeAfterTurnDeadlineAsDeadline(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.TurnTimeout = time.Millisecond
	fixture.prompter.prompt = func(ctx context.Context) (agent.Outcome, error) {
		<-ctx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Aborted}, nil
	}
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.PromptError != turnexecution.PromptErrorDeadline || request.PromptResponse != nil {
			t.Fatalf("deadline-induced agent abort = %#v, want deadline error", request)
		}
		return executionObservation(workflow.TurnOutcomeChangeProposalReady, store.AgentTurnSucceeded)
	}

	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ProcessNext() = (%t, %v), want settled deadline", processed, err)
	}
	if fixture.store.settled.Outcome != workflow.TurnOutcomeChangeProposalReady || fixture.store.settled.Completion.Status != store.AgentTurnSucceeded {
		t.Fatalf("deadline handoff settlement = %#v", fixture.store.settled)
	}
}

func TestExecutionWorkerKeepsExplicitAbortedOutcomeInterrupted(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	ctx, cancel := context.WithCancel(context.Background())
	fixture.prompter.prompt = func(promptCtx context.Context) (agent.Outcome, error) {
		cancel()
		<-promptCtx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Aborted}, nil
	}
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.PromptResponse == nil || *request.PromptResponse != (agent.Outcome{Admitted: true, Status: agent.Aborted}) || request.PromptError != "" {
			t.Fatalf("explicit agent abort = %#v, want admitted aborted outcome", request)
		}
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnInterrupted)
	}

	processed, err := fixture.worker(t).ProcessNext(ctx)
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want settled explicit cancellation", processed, err)
	}
	if fixture.store.settled.Outcome != workflow.TurnOutcomeInfrastructureFailed || fixture.store.settled.Completion.Status != store.AgentTurnInterrupted {
		t.Fatalf("explicit cancellation settlement = %#v", fixture.store.settled)
	}
}

func TestExecutionWorkerFailedAtomicPromptFenceDoesNotSettleKnownFailure(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.prompter.prompt = func(context.Context) (agent.Outcome, error) {
		return agent.Outcome{Admitted: true, Status: agent.Failed}, nil
	}
	fixture.store.promptEvidenceErr = errors.New("temporary PostgreSQL failure")
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		t.Fatalf("unfenced known failure reached reconciliation: %#v", request)
		return store.AgentTurnSettlementObservation{}
	}
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if err == nil || fixture.store.settled.Outcome != "" {
		t.Fatalf("known failure after failed checkpoint = processed %t, error %v, observation %#v",
			processed, err, fixture.store.settled)
	}
}

func TestExecutionWorkerOOMObservationDeadlineDoesNotReclassifyPromptCancellation(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.prompter.err = context.Canceled
	fixture.runtime.oomObserveErr = context.DeadlineExceeded
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.PromptError != turnexecution.PromptErrorCancellation || request.PromptResponse != nil {
			t.Fatalf("cancelled agent prompt was reclassified by Docker observation: %#v", request)
		}
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnInterrupted)
	}
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, context.Canceled) ||
		fixture.store.recordedPromptError != string(turnexecution.PromptErrorCancellation) ||
		fixture.store.settled.Outcome != workflow.TurnOutcomeInfrastructureFailed {
		t.Fatalf("cancelled prompt = processed %t, error %v, stored class %q, settlement %#v",
			processed, err, fixture.store.recordedPromptError, fixture.store.settled)
	}
}

func TestExecutionWorkerConfirmedOOMDoesNotAcceptExplicitPromptCancellation(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.prompter.err = context.Canceled
	fixture.runtime.oomKilled = true
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.PromptError != turnexecution.PromptErrorCancellation || request.PromptResponse != nil {
			t.Fatalf("confirmed OOM overrode explicit prompt cancellation: %#v", request)
		}
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnInterrupted)
	}
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) ||
		fixture.store.recordedPromptError != string(turnexecution.PromptErrorCancellation) ||
		fixture.store.settled.Outcome != workflow.TurnOutcomeInfrastructureFailed {
		t.Fatalf("cancelled prompt with OOM = processed %t, error %v, stored class %q, settlement %#v",
			processed, err, fixture.store.recordedPromptError, fixture.store.settled)
	}
}

func TestExecutionWorkerRejectsProtocolFailureAfterTerminalIntent(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.prompter.err = fmt.Errorf("submit agent prompt: %w", agent.ErrProtocol)
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		if request.PromptError != turnexecution.PromptErrorInvalidResponse || request.PromptResponse != nil {
			t.Fatalf("protocol failure = %#v, want invalid response", request)
		}
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)
	}

	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, agent.ErrProtocol) {
		t.Fatalf("ProcessNext() = (%t, %v), want rejected protocol response", processed, err)
	}
	if fixture.store.settled.Outcome != workflow.TurnOutcomeInfrastructureFailed || fixture.store.settled.Completion.Status != store.AgentTurnFailed {
		t.Fatalf("invalid response settlement = %#v", fixture.store.settled)
	}
}

func TestExecutionWorkerReportsConfirmedOOMWithoutChangingSettlementBarriers(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.runtime.oomKilled = true
	fixture.prompter.prompt = func(context.Context) (agent.Outcome, error) {
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, io.EOF
	}
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)
	}
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) {
		t.Fatalf("ProcessNext() = (%t, %v), want confirmed OOM", processed, err)
	}
	if fixture.outcomes.request.PromptDiagnostic != turnexecution.RuntimeOOMDiagnostic {
		t.Fatalf("prompt diagnostic = %q", fixture.outcomes.request.PromptDiagnostic)
	}
	if !containsInOrder(fixture.operations.values(), "prompt", "close-admission", "mcp-drain", "cleanup", "reconcile", "settle") {
		t.Fatalf("OOM finalization operations = %v", fixture.operations.values())
	}
}

func TestExecutionWorkerUsesOOMDiscoveredDuringCleanup(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.runtime.oomAfterCleanup = true
	fixture.prompter.prompt = func(context.Context) (agent.Outcome, error) {
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, io.EOF
	}
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)
	}
	processed, err := fixture.worker(t).ProcessNext(context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) ||
		fixture.outcomes.request.PromptDiagnostic != turnexecution.RuntimeOOMDiagnostic {
		t.Fatalf("cleanup-discovered OOM = (%t, %v), diagnostic %q", processed, err, fixture.outcomes.request.PromptDiagnostic)
	}
}

func TestExecutionWorkerSettlesParentCancellationWhileHeartbeatRemainsLive(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	ctx, cancel := context.WithCancel(context.Background())
	fixture.prompter.prompt = func(promptCtx context.Context) (agent.Outcome, error) {
		cancel()
		<-promptCtx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, promptCtx.Err()
	}
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, mapPromptClassToStatus(request.PromptError))
	}
	worker := fixture.worker(t)

	_, err := worker.ProcessNext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessNext() error = %v, want cancellation", err)
	}
	if fixture.outcomes.request.PromptError != turnexecution.PromptErrorCancellation || fixture.store.settled.Completion.Status != store.AgentTurnInterrupted {
		t.Fatalf("cancellation reconciliation = class %s, status %s", fixture.outcomes.request.PromptError, fixture.store.settled.Completion.Status)
	}
	if !containsInOrder(fixture.operations.values(), "prompt", "cleanup", "reconcile", "settle") {
		t.Fatalf("cancellation finalization operations = %v", fixture.operations.values())
	}
}

func TestExecutionWorkerParentCancellationStillDrainsBeforeSettlement(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	ctx, cancel := context.WithCancel(context.Background())
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.runtime.drainWaits = 1
	fixture.prompter.prompt = func(promptCtx context.Context) (agent.Outcome, error) {
		cancel()
		<-promptCtx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, promptCtx.Err()
	}
	fixture.outcomes.reconcile = func(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
		return executionObservation(workflow.TurnOutcomeInfrastructureFailed, mapPromptClassToStatus(request.PromptError))
	}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(ctx)
	if !processed || !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessNext() = (%t, %v), want settled parent cancellation", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "mcp-drain") != 2 || countOperation(operations, "heartbeat") < 2 ||
		!containsInOrder(operations, "prompt", "close-admission", "mcp-drain", "mcp-drain", "list-unsettled", "cleanup", "settle") {
		t.Fatalf("parent-canceled drain operations = %v", operations)
	}
}

func TestExecutionWorkerRetriesDrainTimeoutUntilAdmittedMutationCompletes(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.runtime.drainWaits = 1
	worker := fixture.worker(t)

	_, err := worker.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	operations := fixture.operations.values()
	if !containsInOrder(operations, "close-admission", "mcp-drain", "heartbeat", "mcp-drain", "list-unsettled", "cleanup", "reconcile", "settle") {
		t.Fatalf("finalization operations = %v", operations)
	}
	if fixture.runtime.drainCallCount() != 2 {
		t.Fatalf("CloseMCP() calls = %d, want 2", fixture.runtime.drainCallCount())
	}
}

func TestExecutionWorkerUnresolvedDrainImmediatelyEntersControlledRecovery(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want controlled recovery", processed, err)
	}
	operations := fixture.operations.values()
	if fixture.runtime.drainCallCount() != 1 || !containsInOrder(operations, "close-admission", "mcp-drain", "list-unsettled", "cleanup", "recover") {
		t.Fatalf("unresolved drain operations = %v", operations)
	}
	if contains(operations, "reconcile") || contains(operations, "settle") {
		t.Fatalf("unresolved drain bypassed recovery: %v", operations)
	}
}

func TestExecutionWorkerRepairsTransientResidualMutationsBeforeRecovery(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	transient := errors.New("temporary mutation finalization failure")
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	fixture.store.unsettledResults = [][]store.MutationReservation{
		{
			{ID: "reserved", State: store.MutationReserved},
			{ID: "in-flight", State: store.MutationInFlight},
		},
		{
			{ID: "reserved", State: store.MutationReserved},
			{ID: "in-flight", State: store.MutationUnknown},
		},
	}
	fixture.store.failMutationResults = []error{transient, nil}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want repaired recovery", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "fail-mutation") != 2 || countOperation(operations, "mark-unknown") != 1 ||
		!containsInOrder(operations, "mcp-drain", "list-unsettled", "fail-mutation", "mark-unknown", "list-unsettled", "fail-mutation", "cleanup", "recover") {
		t.Fatalf("residual mutation repair operations = %v", operations)
	}
	if contains(operations, "reconcile") || contains(operations, "settle") {
		t.Fatalf("UNKNOWN mutation bypassed mutation recovery: %v", operations)
	}
}

func TestResultConsumerRetriesTransientReconciliationThroughDelivery(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	transient := errors.New("temporary outcome observation failure")
	fixture.outcomes.results = []error{transient, nil}
	fixture.config.CleanupTimeout = time.Millisecond
	pipeline := fixture.worker(t)

	processed, err := pipeline.ProcessNext(context.Background())
	if !processed || !errors.Is(err, transient) {
		t.Fatalf("ProcessNext() = (%t, %v), want the transient reconciliation failure", processed, err)
	}
	if err := pipeline.deliverAgain(t); err != nil {
		t.Fatalf("redelivery error = %v", err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "publish") != 1 || countOperation(operations, "reconcile") != 2 ||
		countOperation(operations, "delivery-failed") != 1 || countOperation(operations, "settle") != 1 ||
		contains(operations, "recover") {
		t.Fatalf("transient reconciliation operations = %v", operations)
	}
	if len(fixture.store.deliveryRetryDelays) != 1 || fixture.store.deliveryRetryDelays[0] != executionResultRetryDelay ||
		!errors.Is(fixture.store.deliveryFailures[0], transient) {
		t.Fatalf("delivery failure acknowledgements = %v with delays %v", fixture.store.deliveryFailures, fixture.store.deliveryRetryDelays)
	}
}

func TestExecutionWorkerRetriesTransientPublicationWithoutDuplicateResult(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	transient := errors.New("temporary publication failure")
	fixture.store.publishResults = []error{transient, nil}
	fixture.config.CleanupTimeout = time.Millisecond
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want publication after retry", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "publish") != 2 || countOperation(operations, "settle") != 1 || contains(operations, "recover") {
		t.Fatalf("transient publication operations = %v", operations)
	}
	active, settlements, recoveries, successors, bounded := fixture.store.finalizationState()
	if active || settlements != 1 || recoveries != 0 || successors != 1 || bounded != 2 || fixture.store.publicationCommits != 1 {
		t.Fatalf("transient publication state = active %t, settlements %d, recoveries %d, successors %d, bounded calls %d, publications %d",
			active, settlements, recoveries, successors, bounded, fixture.store.publicationCommits)
	}
}

func TestResultConsumerExhaustedReconciliationKeepsResultPendingWithoutRecovery(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	persistent := errors.New("persistent outcome observation failure")
	fixture.outcomes.results = []error{persistent, persistent, persistent}
	fixture.config.CleanupTimeout = time.Millisecond
	pipeline := fixture.worker(t)

	processed, err := pipeline.ProcessNext(context.Background())
	if !processed || !errors.Is(err, persistent) {
		t.Fatalf("ProcessNext() = (%t, %v), want the reconciliation failure", processed, err)
	}
	for attempt := 2; attempt <= 3; attempt++ {
		if err := pipeline.deliverAgain(t); !errors.Is(err, persistent) {
			t.Fatalf("delivery attempt %d error = %v, want the reconciliation failure", attempt, err)
		}
	}
	operations := fixture.operations.values()
	if countOperation(operations, "reconcile") != 3 || countOperation(operations, "delivery-failed") != 3 ||
		contains(operations, "recover") || contains(operations, "settle") {
		t.Fatalf("exhausted reconciliation operations = %v", operations)
	}
	// The execution was released by publication; the result stays pending for
	// its delivery retries instead of entering execution recovery.
	active, settlements, recoveries, successors, _ := fixture.store.finalizationState()
	if active || settlements != 0 || recoveries != 0 || successors != 0 || !fixture.store.resultPending() || !fixture.store.heartbeatStopped() {
		t.Fatalf("reconciliation failure state = active %t, settlements %d, recoveries %d, successors %d, pending %t, heartbeat stopped %t",
			active, settlements, recoveries, successors, fixture.store.resultPending(), fixture.store.heartbeatStopped())
	}
}

func TestResultConsumerTreatsUnsettledLedgerReadAsDeliveryFailure(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.outcomes.results = []error{store.ErrAgentTurnMutationsUnsettled}
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, store.ErrAgentTurnMutationsUnsettled) {
		t.Fatalf("ProcessNext() = (%t, %v), want the unsettled ledger failure", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "reconcile") != 1 || countOperation(operations, "delivery-failed") != 1 ||
		contains(operations, "recover") || contains(operations, "settle") || !fixture.store.resultPending() {
		t.Fatalf("unsettled ledger delivery operations = %v", operations)
	}
}

func TestExecutionWorkerExhaustedPublicationEntersControlledRecovery(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	persistent := errors.New("persistent publication failure")
	fixture.store.publishResults = []error{persistent, persistent, persistent}
	fixture.config.CleanupTimeout = time.Millisecond
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, persistent) {
		t.Fatalf("ProcessNext() = (%t, %v), want controlled publication recovery", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "publish") != 3 || countOperation(operations, "recover") != 1 || contains(operations, "reconcile") {
		t.Fatalf("exhausted publication operations = %v", operations)
	}
	active, settlements, recoveries, successors, bounded := fixture.store.finalizationState()
	if active || settlements != 0 || recoveries != 1 || successors != 1 || bounded != 3 || !fixture.store.heartbeatStopped() {
		t.Fatalf("publication recovery state = active %t, settlements %d, recoveries %d, successors %d, bounded calls %d, heartbeat stopped %t",
			active, settlements, recoveries, successors, bounded, fixture.store.heartbeatStopped())
	}
}

func TestExecutionWorkerRecognizesReleaseAfterAmbiguousPublicationCommit(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	ambiguous := errors.New("publication response lost after commit")
	heartbeatAfterRelease := errors.New("heartbeat observed released authority")
	fixture.store.publishResults = []error{ambiguous, ambiguous, ambiguous}
	fixture.store.publishCommitOnError = true
	fixture.store.recoveryResults = []error{store.ErrAgentTurnFenceLost}
	fixture.store.heartbeatFailure = make(chan struct{})
	fixture.store.heartbeatErrAfterOperation = "recover"
	fixture.store.heartbeatErr = heartbeatAfterRelease
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, ambiguous) || errors.Is(err, heartbeatAfterRelease) {
		t.Fatalf("ProcessNext() = (%t, %v), want recognized ambiguous publication", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "publish") != 3 || countOperation(operations, "recover") != 1 {
		t.Fatalf("ambiguous publication operations = %v", operations)
	}
	active, settlements, recoveries, successors, _ := fixture.store.finalizationState()
	if active || settlements != 1 || recoveries != 0 || successors != 1 || !fixture.store.heartbeatStopped() {
		t.Fatalf("ambiguous publication state = active %t, settlements %d, recoveries %d, successors %d, heartbeat stopped %t",
			active, settlements, recoveries, successors, fixture.store.heartbeatStopped())
	}
}

func TestExecutionWorkerClassifiesHeartbeatFenceLossBeforePublicationRecoveryAsReleased(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	ambiguous := errors.New("publication response lost after commit")
	heartbeatAfterRelease := errors.New("heartbeat observed released authority")
	fixture.store.publishResults = []error{ambiguous}
	fixture.store.publishCommitOnError = true
	fixture.store.publishWaitForHeartbeat = true
	fixture.store.heartbeatFailure = make(chan struct{})
	fixture.store.heartbeatErrAfterOperation = "publish"
	fixture.store.heartbeatErr = heartbeatAfterRelease
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if !processed || !errors.Is(err, ambiguous) || errors.Is(err, heartbeatAfterRelease) {
		t.Fatalf("ProcessNext() = (%t, %v), want ambiguous publication without post-release heartbeat failure", processed, err)
	}
	operations := fixture.operations.values()
	if countOperation(operations, "publish") != 1 || countOperation(operations, "recover") != 0 {
		t.Fatalf("ambiguous publication race operations = %v", operations)
	}
	active, settlements, recoveries, successors, _ := fixture.store.finalizationState()
	if active || settlements != 1 || recoveries != 0 || successors != 1 || !fixture.store.heartbeatStopped() {
		t.Fatalf("ambiguous publication race state = active %t, settlements %d, recoveries %d, successors %d, heartbeat stopped %t",
			active, settlements, recoveries, successors, fixture.store.heartbeatStopped())
	}
}

func TestExecutionWorkerRepairsAmbiguousReservationAndReleasesConcurrencySlot(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	database := newExecutionRunStore(fixture.store.lease, fixture.store.execution, 2)
	database.unsettled = []store.MutationReservation{{ID: "ambiguous-reservation", State: store.MutationReserved}}
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	dependencies := fixture.dependencies()
	dependencies.Store = database
	fixture.config.ConcurrencyLimit = 1
	worker, err := newLegacyExecutionWorker(dependencies, fixture.config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("first ProcessNext() = (%t, %v), want recovery", processed, err)
	}
	if got := database.failedMutationsSnapshot(); !reflect.DeepEqual(got, []string{"ambiguous-reservation"}) {
		t.Fatalf("failed residual mutations = %v", got)
	}
	if active := database.activeTurns(); active != 0 {
		t.Fatalf("active turns after recovery = %d, want released slot", active)
	}

	processed, err = worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("second ProcessNext() = (%t, %v), want released slot to admit next turn", processed, err)
	}
}

func TestExecutionWorkerPersistentResidualRepairStopsOnlyAfterFenceLoss(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	parent, cancelParent := context.WithCancel(context.Background())
	fixture.prompter.prompt = func(context.Context) (agent.Outcome, error) {
		cancelParent()
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, context.Canceled
	}
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	fixture.store.unsettled = []store.MutationReservation{{ID: "in-flight", State: store.MutationInFlight}}
	fixture.store.markUnknownErr = errors.New("persistent mutation storage failure")
	fixture.store.heartbeatErrAfterOperation = "mark-unknown"
	fixture.store.heartbeatErr = store.ErrAgentTurnFenceLost
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	worker := fixture.worker(t)

	result := make(chan error, 1)
	go func() {
		_, err := worker.ProcessNext(parent)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || !errors.Is(err, store.ErrAgentTurnFenceLost) {
			t.Fatalf("ProcessNext() error = %v, want parent cancellation and fence loss", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("persistent mutation repair did not stop after fence loss")
	}
	operations := fixture.operations.values()
	if countOperation(operations, "mark-unknown") == 0 || contains(operations, "recover") || contains(operations, "settle") {
		t.Fatalf("persistent repair operations = %v", operations)
	}
}

func TestExecutionWorkerUsesPolicyCredentialsAndDeterministicRepositoryInputs(t *testing.T) {
	tests := []struct {
		name               string
		role               workflow.Role
		wantRepository     string
		wantProviderSecret string
		wantCurrentHead    string
		wantReviewerCalls  int
	}{
		{name: "Developer", role: workflow.RoleDeveloper, wantRepository: executionDeveloperRepositoryCredential, wantProviderSecret: executionDeveloperProviderSecret, wantCurrentHead: runtimeTestDefaultSHA},
		{name: "Reviewer", role: workflow.RoleReviewer, wantRepository: executionDeveloperRepositoryCredential, wantProviderSecret: executionDeveloperProviderSecret, wantCurrentHead: runtimeTestPRHeadSHA, wantReviewerCalls: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newExecutionWorkerFixture(t, test.role)
			worker := fixture.worker(t)
			if _, err := worker.ProcessNext(context.Background()); err != nil {
				t.Fatalf("ProcessNext() error = %v", err)
			}
			request := fixture.launcher.request
			if request.Repository.Credential != test.wantRepository || !strings.Contains(string(request.ProviderCredentialJSON), test.wantProviderSecret) {
				t.Fatal("launch credentials did not match the selected Role")
			}
			if request.Repository.URL != "https://git.example.test/source/acme/widgets.git" || request.Repository.InitialBranch != "omnigrex/issue-17" {
				t.Fatalf("launch repository inputs = URL %q, branch %q", request.Repository.URL, request.Repository.InitialBranch)
			}
			var envelope struct {
				CurrentHeadSHA string `json:"current_head_sha"`
			}
			if err := json.Unmarshal([]byte(fixture.prompter.request.Text), &envelope); err != nil || envelope.CurrentHeadSHA != test.wantCurrentHead {
				t.Fatalf("event envelope current head = %q, error = %v", envelope.CurrentHeadSHA, err)
			}
			// Each launch phase (default-branch resolution, publication
			// recovery, Runtime Process launch) re-acquires a current launch
			// credential, plus a validation-only Reviewer prerequisite check
			// that retains no token. Final reconciliation acquires current
			// credentials itself.
			if fixture.developerCredentials.calls != 3 || fixture.reviewerCredentials.calls != test.wantReviewerCalls {
				t.Fatalf("policy credential calls = Orchestrator %d, Reviewer %d, want 3 and %d", fixture.developerCredentials.calls, fixture.reviewerCredentials.calls, test.wantReviewerCalls)
			}
			// Launch credentials never cross the published result: the
			// consumer acquires current operation-scoped credentials itself.
			if fixture.outcomes.request.RepositoryCredential != "" {
				t.Fatalf("reconciliation received a launch-time credential: %q", fixture.outcomes.request.RepositoryCredential)
			}
			if fixture.outcomes.request.ReviewerRepositoryCredential != "" {
				t.Fatalf("reconciliation must not retain a pre-prompt Reviewer token: %q", fixture.outcomes.request.ReviewerRepositoryCredential)
			}
			if fixture.defaultBranch.credential != test.wantRepository {
				t.Fatal("default branch resolver did not receive the selected Role credential")
			}
		})
	}
}

func TestExecutionWorkerFailsReviewerTurnBeforeLaunchWithoutReviewerAccess(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleReviewer)
	fixture.reviewerCredentials.err = errors.New("GitHub App is not installed for repository acme/widgets")
	worker := fixture.worker(t)

	_, err := worker.ProcessNext(context.Background())
	if err == nil {
		t.Fatal("ProcessNext() error = nil, want Reviewer prerequisite failure")
	}
	if fixture.launcher.request.Repository.URL != "" {
		t.Fatalf("launch repository URL = %q, want no launch before Reviewer validation", fixture.launcher.request.Repository.URL)
	}
	if fixture.prompter.request.Text != "" {
		t.Fatal("prompt ran despite unavailable Reviewer credentials")
	}
	// The turn still finalizes so the prerequisite failure is settled, but it
	// must never launch a Runtime Process or prompt without Reviewer access.
	operations := fixture.operations.values()
	for _, forbidden := range []string{"launch", "prompt"} {
		if contains(operations, forbidden) {
			t.Fatalf("operations = %v, unavailable Reviewer access must not reach %s", operations, forbidden)
		}
	}
	if fixture.developerCredentials.calls != 1 || fixture.reviewerCredentials.calls != 1 {
		t.Fatalf("validation credential calls = Orchestrator %d, Reviewer %d, want 1 and 1",
			fixture.developerCredentials.calls, fixture.reviewerCredentials.calls)
	}
}

func TestExecutionWorkerDefaultsGitRemoteToGitHub(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.GitRemoteBaseURL = ""
	worker := fixture.worker(t)

	if _, err := worker.ProcessNext(context.Background()); err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	if got, want := fixture.launcher.request.Repository.URL, "https://github.com/acme/widgets.git"; got != want {
		t.Fatalf("launch repository URL = %q, want %q", got, want)
	}
}

func TestExecutionWorkerDeepCopiesAndRedactsProviderCredentials(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	providerConfig := fixture.config.ProviderCredentialJSON
	if rendered := fmt.Sprint(fixture.config.platform()); rendered != "Agent Turn execution Worker config" {
		t.Fatalf("formatted execution Worker config = %q", rendered)
	}
	if rendered := fmt.Sprintf("%#v", fixture.config.platform()); rendered != "turnexecution.ExecutionWorkerConfig{<credentials redacted>}" {
		t.Fatalf("Go-formatted execution Worker config = %q", rendered)
	}
	worker := fixture.worker(t)
	if rendered := fmt.Sprint(worker.worker); rendered != "Agent Turn execution Worker" {
		t.Fatalf("formatted execution Worker = %q", rendered)
	}
	if rendered := fmt.Sprintf("%#v", worker.worker); rendered != "turnexecution.ExecutionWorker{<credentials redacted>}" {
		t.Fatalf("Go-formatted execution Worker = %q", rendered)
	}
	for index := range providerConfig {
		providerConfig[index] = 'x'
	}
	fixture.launcher.err = errors.New("failed with " + executionDeveloperProviderSecret + " and " + executionDeveloperRepositoryCredential)
	fixture.outcomes.observation = executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)

	_, err := worker.ProcessNext(context.Background())
	if err == nil {
		t.Fatal("ProcessNext() error = nil")
	}
	for _, secret := range []string{executionDeveloperProviderSecret, executionDeveloperRepositoryCredential} {
		if strings.Contains(err.Error(), secret) || strings.Contains(fixture.outcomes.request.PromptDiagnostic, secret) {
			t.Fatalf("secret %q leaked in error %q or diagnostic %q", secret, err, fixture.outcomes.request.PromptDiagnostic)
		}
	}
	if !strings.Contains(fixture.outcomes.request.PromptDiagnostic, "[REDACTED]") {
		t.Fatalf("redacted diagnostic = %q", fixture.outcomes.request.PromptDiagnostic)
	}
	if !strings.Contains(string(fixture.launcher.request.ProviderCredentialJSON), executionDeveloperProviderSecret) {
		t.Fatal("launch provider credential did not use the constructor's private copy")
	}
}

func TestExecutionWorkerNoWorkDoesNothingElse(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.store.acquired = false
	worker := fixture.worker(t)

	processed, err := worker.ProcessNext(context.Background())
	if err != nil || processed {
		t.Fatalf("ProcessNext() = (%t, %v), want idle", processed, err)
	}
	if got := fixture.operations.values(); !reflect.DeepEqual(got, []string{"claim"}) {
		t.Fatalf("operations = %v", got)
	}
}

func TestExecutionWorkerRunReportsOnlyRedactedErrors(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.ConcurrencyLimit = 1
	fixture.launcher.err = errors.New("launch exposed " + executionDeveloperProviderSecret + " and " + executionDeveloperRepositoryCredential)
	fixture.outcomes.observation = executionObservation(workflow.TurnOutcomeInfrastructureFailed, store.AgentTurnFailed)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reported error
	fixture.config.OnError = func(err error) {
		reported = err
		cancel()
	}
	worker := fixture.worker(t).worker

	if err := worker.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want cancellation", err)
	}
	if reported == nil || strings.Contains(reported.Error(), executionDeveloperProviderSecret) || strings.Contains(reported.Error(), executionDeveloperRepositoryCredential) {
		t.Fatalf("OnError received unsafe error: %v", reported)
	}
}

func TestExecutionWorkerRunExecutesTwoBlockedTurnsAtLimitTwo(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	database := newExecutionRunStore(fixture.store.lease, fixture.store.execution, 2)
	credentials := newBlockingExecutionCredentials()
	worker := newExecutionRunWorker(t, fixture, database, credentials, 2, "execution-worker")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- worker.Run(ctx) }()

	waitForExecutionEntries(t, credentials.entered, 2)
	if credentials.maxConcurrentCalls() != 2 || database.maxActiveTurns() != 2 {
		t.Fatalf("concurrency = credentials %d, durable turns %d; want 2", credentials.maxConcurrentCalls(), database.maxActiveTurns())
	}
	cancel()
	waitForExecutionRun(t, result, context.Canceled)
}

func TestExecutionWorkerRunLimitOneStaysSerial(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	database := newExecutionRunStore(fixture.store.lease, fixture.store.execution, 2)
	credentials := newBlockingExecutionCredentials()
	worker := newExecutionRunWorker(t, fixture, database, credentials, 1, "execution-worker")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- worker.Run(ctx) }()

	waitForExecutionEntries(t, credentials.entered, 1)
	assertNoExecutionEntry(t, credentials.entered)
	credentials.release <- struct{}{}
	waitForExecutionEntries(t, credentials.entered, 1)
	if credentials.maxConcurrentCalls() != 1 || database.maxActiveTurns() != 1 {
		t.Fatalf("concurrency = credentials %d, durable turns %d; want 1", credentials.maxConcurrentCalls(), database.maxActiveTurns())
	}
	cancel()
	waitForExecutionRun(t, result, context.Canceled)
}

func TestExecutionWorkerRunCancellationExitsEveryProcessingLoop(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	baseStore := newExecutionRunStore(fixture.store.lease, fixture.store.execution, 0)
	database := &cancelBlockingExecutionStore{
		executionRunStore: baseStore,
		entered:           make(chan struct{}, 3),
		exited:            make(chan struct{}, 3),
	}
	credentials := newBlockingExecutionCredentials()
	worker := newExecutionRunWorker(t, fixture, database, credentials, 3, "execution-worker")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- worker.Run(ctx) }()

	waitForExecutionEntries(t, database.entered, 3)
	cancel()
	waitForExecutionRun(t, result, context.Canceled)
	waitForExecutionEntries(t, database.exited, 3)
}

func TestExecutionWorkerRunSharedStoreGloballyGovernsClaims(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	database := newExecutionRunStore(fixture.store.lease, fixture.store.execution, 4)
	credentials := newBlockingExecutionCredentials()
	first := newExecutionRunWorker(t, fixture, database, credentials, 2, "execution-worker-1")
	second := newExecutionRunWorker(t, fixture, database, credentials, 2, "execution-worker-2")
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan error, 2)
	go func() { results <- first.Run(ctx) }()
	go func() { results <- second.Run(ctx) }()

	waitForExecutionEntries(t, credentials.entered, 2)
	assertNoExecutionEntry(t, credentials.entered)
	if database.maxActiveTurns() != 2 || !database.onlyClaimLimit(2) {
		t.Fatalf("shared Store max active = %d, claim limits = %v", database.maxActiveTurns(), database.claimLimitsSnapshot())
	}
	cancel()
	waitForExecutionRun(t, results, context.Canceled)
	waitForExecutionRun(t, results, context.Canceled)
}

func TestNewExecutionWorkerValidatesConfiguration(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	validDependencies := fixture.dependencies()
	validConfig := fixture.config
	tests := []struct {
		name   string
		deps   legacyWorkerDependencies
		config legacyWorkerConfig
		want   error
	}{
		{name: "nil dependency", deps: func() legacyWorkerDependencies {
			value := validDependencies
			value.Store = nil
			return value
		}(), config: validConfig, want: agentturn.ErrInvalidLegacyTurns},
		{name: "missing prompt preparer", deps: func() legacyWorkerDependencies {
			value := validDependencies
			value.Prompts = nil
			return value
		}(), config: validConfig, want: agentturn.ErrInvalidLegacyTurns},
		{name: "missing Role policies", deps: func() legacyWorkerDependencies {
			value := validDependencies
			value.Policies = rolepkg.PolicyCatalog{}
			return value
		}(), config: validConfig, want: agentturn.ErrInvalidLegacyTurns},
		{name: "empty owner", deps: validDependencies, config: func() legacyWorkerConfig { value := validConfig; value.ClaimOwner = " "; return value }()},
		{name: "heartbeat not shorter", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.HeartbeatInterval = value.LeaseDuration
			return value
		}()},
		{name: "zero timeout", deps: validDependencies, config: func() legacyWorkerConfig { value := validConfig; value.TurnTimeout = 0; return value }()},
		{name: "invalid concurrency", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.ConcurrencyLimit = 0
			return value
		}()},
		{name: "array provider", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.ProviderCredentialJSON = json.RawMessage(`[]`)
			return value
		}()},
		{name: "empty provider", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.ProviderCredentialJSON = json.RawMessage(`{}`)
			return value
		}()},
		{name: "non-HTTPS remote", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.GitRemoteBaseURL = "http://git.example.test"
			return value
		}(), want: agentturn.ErrInvalidLegacyTurns},
		{name: "credentialed remote", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.GitRemoteBaseURL = "https://credential-sentinel@git.example.test"
			return value
		}(), want: agentturn.ErrInvalidLegacyTurns},
		{name: "unclean remote path", deps: validDependencies, config: func() legacyWorkerConfig {
			value := validConfig
			value.GitRemoteBaseURL = "https://git.example.test/source/../repos"
			return value
		}(), want: agentturn.ErrInvalidLegacyTurns},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			want := test.want
			if want == nil {
				want = turnexecution.ErrInvalidExecutionWorker
			}
			worker, err := newLegacyExecutionWorker(test.deps, test.config)
			if worker != nil || !errors.Is(err, want) {
				t.Fatalf("NewExecutionWorker() = (%#v, %v)", worker, err)
			}
			if strings.Contains(err.Error(), executionDeveloperProviderSecret) {
				t.Fatalf("configuration error leaks provider credential: %v", err)
			}
			if strings.Contains(err.Error(), "credential-sentinel") {
				t.Fatalf("configuration error leaks remote credential: %v", err)
			}
		})
	}
}

// The legacy prompt preparer owns the Definition and Role Policy validation
// the execution worker performed before the prompt port existed.
func TestNewLegacyPromptPreparerValidatesDefinitionAgainstRolePolicies(t *testing.T) {
	builtin := rolepkg.BuiltinPolicyCatalog()
	policies := make([]rolepkg.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		if id == rolepkg.Reviewer {
			policy.MCPTools = slices.DeleteFunc(slices.Clone(policy.MCPTools), func(tool string) bool { return tool == "submit_review" })
			delete(policy.ToolCredentialAuthorities, "submit_review")
		}
		policies = append(policies, policy)
	}
	withoutReview, err := rolepkg.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		definition workflow.Definition
		policies   rolepkg.PolicyCatalog
	}{
		{name: "missing Definition", policies: builtin},
		{name: "missing Role policies", definition: builtinDefinition(t)},
		{name: "Stage Role cannot emit its outcomes", definition: builtinDefinition(t), policies: withoutReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if preparer, err := agentturn.NewLegacyPromptPreparer(tc.definition, tc.policies); preparer != nil || !errors.Is(err, turnexecution.ErrInvalidExecutionWorker) {
				t.Fatalf("NewLegacyPromptPreparer() = (%#v, %v), want ErrInvalidExecutionWorker", preparer, err)
			}
		})
	}
}

func TestNewExecutionWorkerAllowsTurnTimeoutLongerThanRenewableLease(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	fixture.config.LeaseDuration = 30 * time.Second
	fixture.config.HeartbeatInterval = 10 * time.Second
	fixture.config.TurnTimeout = 2 * time.Hour

	if _, err := newLegacyExecutionWorker(fixture.dependencies(), fixture.config); err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
}

type executionWorkerFixture struct {
	operations           *executionOperations
	store                *executionStore
	developerCredentials *executionCredentialProvider
	reviewerCredentials  *executionCredentialProvider
	defaultBranch        *executionDefaultBranch
	launcher             *executionLauncher
	runtime              *executionRuntime
	prompter             *executionTurnConnection
	outcomes             *executionOutcomes
	workspace            *executionWorkspace
	policies             rolepkg.PolicyCatalog
	prompts              agentturn.LegacyPrompts
	config               legacyWorkerConfig
}

func newExecutionWorkerFixture(t *testing.T, role workflow.Role) *executionWorkerFixture {
	t.Helper()
	operations := &executionOperations{}
	runtimeProfile := runtimeLauncherProfile(t)
	var proposal *store.AgentTurnChangeProposal
	if role == workflow.RoleReviewer {
		proposal = &store.AgentTurnChangeProposal{
			ID: "60000000-0000-4000-8000-000000000001", PullRequestID: 61, PullRequestNumber: 23,
			BaseRef: "trunk", BaseSHA: runtimeTestDefaultSHA, HeadRef: "omnigrex/issue-17", HeadSHA: runtimeTestPRHeadSHA,
		}
	}
	execution, lease := runtimeExecutionContext(t, runtimeProfile, role, proposal)
	execution.Session.Status = store.AgentSessionActive
	execution.Session.RuntimeSessionID = execution.Session.ID
	execution.Session.RuntimeCapabilities = json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)
	execution.Turn.Purpose = workflow.TurnPurposeInitialDevelopment
	if role == workflow.RoleReviewer {
		execution.Turn.Purpose = workflow.TurnPurposeReview
	}
	lease.AgentTurn = execution.Turn
	lease.LeaseExpiresAt = time.Now().Add(2 * time.Hour)
	connection := &executionTurnConnection{operations: operations, response: agent.Outcome{Admitted: true, Status: agent.Completed}}
	runtime := &executionRuntime{operations: operations, lease: lease, agent: connection}
	fixture := &executionWorkerFixture{
		operations:           operations,
		store:                &executionStore{operations: operations, lease: lease, acquired: true, execution: execution, slotActive: true},
		developerCredentials: &executionCredentialProvider{operations: operations, operation: "developer-credential", credential: executionDeveloperRepositoryCredential},
		reviewerCredentials:  &executionCredentialProvider{operations: operations, operation: "reviewer-credential", credential: executionReviewerRepositoryCredential},
		defaultBranch:        &executionDefaultBranch{operations: operations, branch: githubapi.DefaultBranch{Name: "trunk", CommitSHA: runtimeTestDefaultSHA}},
		launcher:             &executionLauncher{operations: operations, runtime: runtime},
		runtime:              runtime,
		prompter:             connection,
		outcomes:             &executionOutcomes{operations: operations, observation: executionObservation(workflow.TurnOutcomeBlocked, store.AgentTurnSucceeded)},
		workspace:            &executionWorkspace{operations: operations},
		policies:             rolepkg.BuiltinPolicyCatalog(),
		prompts:              legacyPromptPreparer(t, builtinDefinition(t), rolepkg.BuiltinPolicyCatalog()),
		config: legacyWorkerConfig{
			ClaimOwner: "execution-worker", LeaseDuration: 2 * time.Hour, HeartbeatInterval: time.Hour,
			IdlePollInterval: time.Millisecond, TurnTimeout: time.Second, CleanupTimeout: time.Second,
			ConcurrencyLimit:       3,
			ProviderCredentialJSON: json.RawMessage(`{"openai":{"apiKey":"` + executionDeveloperProviderSecret + `"}}`),
			GitRemoteBaseURL:       "https://git.example.test/source/",
		},
	}
	return fixture
}

func legacyPromptPreparer(t *testing.T, definition workflow.Definition, policies rolepkg.PolicyCatalog) *agentturn.LegacyPromptPreparer {
	t.Helper()
	preparer, err := agentturn.NewLegacyPromptPreparer(definition, policies)
	if err != nil {
		t.Fatalf("NewLegacyPromptPreparer() error = %v", err)
	}
	return preparer
}

func (fixture *executionWorkerFixture) dependencies() legacyWorkerDependencies {
	return legacyWorkerDependencies{
		Store: fixture.store, DeveloperCredentials: fixture.developerCredentials,
		ReviewerCredentials: fixture.reviewerCredentials, DefaultBranch: fixture.defaultBranch,
		Launcher: fixture.launcher, Workspace: fixture.workspace,
		Policies: fixture.policies, Prompts: fixture.prompts,
		PublicationRecovery: executionPublicationRecoveryFunc(func(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error {
			return nil
		}),
	}
}

func (fixture *executionWorkerFixture) worker(t *testing.T) *executionPipeline {
	t.Helper()
	worker, err := newLegacyExecutionWorker(fixture.dependencies(), fixture.config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	return fixture.pipeline(t, worker)
}

// pipeline composes the execution worker with the legacy result consumer, so
// a published technical result is interpreted exactly as in production: by a
// separate consumer under its own delivery authority, after the worker
// released the Turn.
func (fixture *executionWorkerFixture) pipeline(t *testing.T, worker *turnexecution.ExecutionWorker) *executionPipeline {
	t.Helper()
	consumer, err := agentturn.NewResultConsumer(agentturn.ResultConsumerDependencies{
		Store: fixture.store, Outcomes: fixture.outcomes,
	}, agentturn.ResultConsumerConfig{
		ClaimOwner: "result-consumer", LeaseDuration: time.Hour, HeartbeatInterval: 30 * time.Minute,
		IdlePollInterval: time.Millisecond, RetryDelay: executionResultRetryDelay,
	})
	if err != nil {
		t.Fatalf("NewResultConsumer() error = %v", err)
	}
	return &executionPipeline{worker: worker, consumer: consumer, store: fixture.store}
}

const executionResultRetryDelay = 7 * time.Millisecond

type executionPipeline struct {
	worker   *turnexecution.ExecutionWorker
	consumer *agentturn.ResultConsumer
	store    *executionStore
}

// ProcessNext executes one Turn and then delivers its published result once.
// The consumer is a separate durable process: the worker's caller
// cancellation does not reach it.
func (pipeline *executionPipeline) ProcessNext(ctx context.Context) (bool, error) {
	processed, err := pipeline.worker.ProcessNext(ctx)
	if pipeline.store.resultPending() {
		_, consumeErr := pipeline.consumer.ProcessNext(context.WithoutCancel(ctx))
		err = errors.Join(err, consumeErr)
	}
	return processed, err
}

// deliverAgain runs one more delivery attempt of a still pending result.
func (pipeline *executionPipeline) deliverAgain(t *testing.T) error {
	t.Helper()
	if !pipeline.store.resultPending() {
		t.Fatal("no published result is pending delivery")
	}
	_, err := pipeline.consumer.ProcessNext(context.Background())
	return err
}

func newExecutionRunWorker(t *testing.T, fixture *executionWorkerFixture, database legacyWorkerStore, credentials agentturn.RepositoryCredentialProvider, limit int, owner string) *turnexecution.ExecutionWorker {
	t.Helper()
	dependencies := fixture.dependencies()
	dependencies.Store = database
	dependencies.DeveloperCredentials = credentials
	config := fixture.config
	config.ClaimOwner = owner
	config.ConcurrencyLimit = limit
	config.OnError = func(error) {}
	worker, err := newLegacyExecutionWorker(dependencies, config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	return worker
}

type executionRunStore struct {
	mutex       sync.Mutex
	lease       store.AgentTurnLease
	execution   store.AgentTurnExecutionContext
	remaining   int
	active      int
	maxActive   int
	claimLimits []int
	unsettled   []store.MutationReservation
	failed      []string
}

func newExecutionRunStore(lease store.AgentTurnLease, execution store.AgentTurnExecutionContext, turns int) *executionRunStore {
	return &executionRunStore{lease: lease, execution: execution, remaining: turns}
}

func (database *executionRunStore) ClaimAndAcquireAgentTurn(_ context.Context, _ string, _ time.Duration, limit int) (store.AgentTurnLease, bool, error) {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	database.claimLimits = append(database.claimLimits, limit)
	if database.remaining == 0 || database.active >= limit {
		return store.AgentTurnLease{}, false, nil
	}
	database.remaining--
	database.active++
	if database.active > database.maxActive {
		database.maxActive = database.active
	}
	return database.lease, true, nil
}

func (*executionRunStore) RefreshAgentTurnLease(_ context.Context, lease store.AgentTurnLease, _ time.Duration) (store.AgentTurnLease, error) {
	return lease, nil
}

func (database *executionRunStore) GetAgentTurnExecutionContext(context.Context, store.AgentTurnLease) (store.AgentTurnExecutionContext, error) {
	return database.execution, nil
}

func (*executionRunStore) OpenMutationAdmission(context.Context, store.AgentTurnLease) error {
	return nil
}

func (*executionRunStore) CloseMutationAdmissionWithPromptEvidence(context.Context, store.AgentTurnLease, string, string) error {
	return nil
}

func (*executionRunStore) CloseMutationAdmission(context.Context, store.AgentTurnLease) error {
	return nil
}

func (database *executionRunStore) ListUnsettledMutations(context.Context, store.AgentTurnLease) ([]store.MutationReservation, error) {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return append([]store.MutationReservation(nil), database.unsettled...), nil
}

func (database *executionRunStore) FailMutation(_ context.Context, _ store.AgentTurnLease, mutationID string, _ error) error {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	database.failed = append(database.failed, mutationID)
	for index, mutation := range database.unsettled {
		if mutation.ID == mutationID {
			database.unsettled = append(database.unsettled[:index], database.unsettled[index+1:]...)
			break
		}
	}
	return nil
}

func (*executionRunStore) MarkMutationUnknown(context.Context, store.AgentTurnLease, string, error) error {
	return nil
}

func (database *executionRunStore) BeginAgentTurnRecovery(context.Context, store.AgentTurnLease) (store.AgentTurnRecovery, error) {
	database.releaseTurn()
	return store.AgentTurnRecovery{}, nil
}

func (database *executionRunStore) PublishAgentTurnResult(context.Context, store.AgentTurnLease, store.AgentTurnTechnicalResult) (store.AgentTurnResult, error) {
	database.releaseTurn()
	return store.AgentTurnResult{}, nil
}

func (database *executionRunStore) releaseTurn() {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if database.active > 0 {
		database.active--
	}
}

func (database *executionRunStore) maxActiveTurns() int {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.maxActive
}

func (database *executionRunStore) activeTurns() int {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.active
}

func (database *executionRunStore) failedMutationsSnapshot() []string {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return append([]string(nil), database.failed...)
}

func (database *executionRunStore) onlyClaimLimit(want int) bool {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	for _, limit := range database.claimLimits {
		if limit != want {
			return false
		}
	}
	return len(database.claimLimits) != 0
}

func (database *executionRunStore) claimLimitsSnapshot() []int {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return append([]int(nil), database.claimLimits...)
}

type cancelBlockingExecutionStore struct {
	*executionRunStore
	entered chan struct{}
	exited  chan struct{}
}

func (database *cancelBlockingExecutionStore) ClaimAndAcquireAgentTurn(ctx context.Context, _ string, _ time.Duration, _ int) (store.AgentTurnLease, bool, error) {
	database.entered <- struct{}{}
	<-ctx.Done()
	database.exited <- struct{}{}
	return store.AgentTurnLease{}, false, ctx.Err()
}

type blockingExecutionCredentials struct {
	mutex         sync.Mutex
	entered       chan struct{}
	release       chan struct{}
	active        int
	maxConcurrent int
}

func newBlockingExecutionCredentials() *blockingExecutionCredentials {
	return &blockingExecutionCredentials{entered: make(chan struct{}, 16), release: make(chan struct{}, 16)}
}

func (credentials *blockingExecutionCredentials) RepositoryCredential(ctx context.Context, _, _ string) (string, error) {
	credentials.mutex.Lock()
	credentials.active++
	if credentials.active > credentials.maxConcurrent {
		credentials.maxConcurrent = credentials.active
	}
	credentials.mutex.Unlock()
	credentials.entered <- struct{}{}

	var err error
	select {
	case <-credentials.release:
		err = errors.New("controlled execution failure")
	case <-ctx.Done():
		err = ctx.Err()
	}
	credentials.mutex.Lock()
	credentials.active--
	credentials.mutex.Unlock()
	return "", err
}

func (credentials *blockingExecutionCredentials) maxConcurrentCalls() int {
	credentials.mutex.Lock()
	defer credentials.mutex.Unlock()
	return credentials.maxConcurrent
}

func waitForExecutionEntries(t *testing.T, entries <-chan struct{}, count int) {
	t.Helper()
	for range count {
		select {
		case <-entries:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %d execution entries", count)
		}
	}
}

func assertNoExecutionEntry(t *testing.T, entries <-chan struct{}) {
	t.Helper()
	select {
	case <-entries:
		t.Fatal("unexpected concurrent execution entry")
	case <-time.After(50 * time.Millisecond):
	}
}

func waitForExecutionRun(t *testing.T, result <-chan error, want error) {
	t.Helper()
	select {
	case err := <-result:
		if !errors.Is(err, want) {
			t.Fatalf("Run() error = %v, want %v", err, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run() did not stop")
	}
}

type executionOperations struct {
	mutex       sync.Mutex
	valuesSlice []string
}

func (operations *executionOperations) add(value string) {
	operations.mutex.Lock()
	defer operations.mutex.Unlock()
	operations.valuesSlice = append(operations.valuesSlice, value)
}

func (operations *executionOperations) values() []string {
	operations.mutex.Lock()
	defer operations.mutex.Unlock()
	return append([]string(nil), operations.valuesSlice...)
}

type executionStore struct {
	mutex                      sync.Mutex
	operations                 *executionOperations
	lease                      store.AgentTurnLease
	acquired                   bool
	execution                  store.AgentTurnExecutionContext
	heartbeatErrAt             int
	heartbeatErrAfterOperation string
	heartbeatErr               error
	heartbeatExpiry            time.Time
	heartbeatObserved          chan struct{}
	heartbeats                 int
	openErr                    error
	promptEvidenceErr          error
	recordedPromptError        string
	closeErr                   error
	unsettled                  []store.MutationReservation
	unsettledResults           [][]store.MutationReservation
	failMutationResults        []error
	markUnknownResults         []error
	markUnknownErr             error
	recoveryResults            []error
	publishResults             []error
	publishCommitOnError       bool
	publishWaitForHeartbeat    bool
	published                  *store.AgentTurnTechnicalResult
	publishedLease             store.AgentTurnLease
	publicationCommits         int
	publishBoundedCalls        int
	consumeResults             []error
	resultDelivered            bool
	deliveryAttempts           int
	deliveryFailures           []error
	deliveryRetryDelays        []time.Duration
	handedOff                  *executionCorroborationHandoff
	settled                    store.AgentTurnSettlementObservation
	heartbeatCtx               context.Context
	slotActive                 bool
	settlementCommits          int
	recoveryCommits            int
	successors                 int
	heartbeatFailure           chan struct{}
}

type executionCorroborationHandoff struct {
	sourceID, code string
	technical      store.AgentTurnTechnicalResult
}

func (database *executionStore) ClaimAndAcquireAgentTurn(context.Context, string, time.Duration, int) (store.AgentTurnLease, bool, error) {
	database.operations.add("claim")
	return database.lease, database.acquired, nil
}

func (database *executionStore) RefreshAgentTurnLease(ctx context.Context, lease store.AgentTurnLease, _ time.Duration) (store.AgentTurnLease, error) {
	database.operations.add("heartbeat")
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if database.heartbeatCtx == nil {
		database.heartbeatCtx = ctx
	}
	database.heartbeats++
	if database.heartbeatObserved != nil {
		database.heartbeatObserved <- struct{}{}
	}
	if database.heartbeatErrAfterOperation != "" && contains(database.operations.values(), database.heartbeatErrAfterOperation) {
		if database.heartbeatFailure != nil {
			close(database.heartbeatFailure)
			database.heartbeatFailure = nil
		}
		return store.AgentTurnLease{}, database.heartbeatErr
	}
	if database.heartbeatErrAt != 0 && database.heartbeats >= database.heartbeatErrAt {
		if database.heartbeatFailure != nil {
			close(database.heartbeatFailure)
			database.heartbeatFailure = nil
		}
		return store.AgentTurnLease{}, database.heartbeatErr
	}
	if !database.heartbeatExpiry.IsZero() {
		lease.LeaseExpiresAt = database.heartbeatExpiry
	}
	return lease, nil
}

func (database *executionStore) GetAgentTurnExecutionContext(context.Context, store.AgentTurnLease) (store.AgentTurnExecutionContext, error) {
	database.operations.add("execution")
	return database.execution, nil
}

func (database *executionStore) OpenMutationAdmission(context.Context, store.AgentTurnLease) error {
	database.operations.add("open-admission")
	return database.openErr
}

func (database *executionStore) CloseMutationAdmission(context.Context, store.AgentTurnLease) error {
	database.operations.add("close-admission")
	return database.closeErr
}

func (database *executionStore) CloseMutationAdmissionWithPromptEvidence(_ context.Context, _ store.AgentTurnLease, stopReason, errorClass string) error {
	database.operations.add("close-admission")
	database.recordedPromptError = errorClass
	if database.promptEvidenceErr != nil {
		return database.promptEvidenceErr
	}
	return database.closeErr
}

func (database *executionStore) ListUnsettledMutations(context.Context, store.AgentTurnLease) ([]store.MutationReservation, error) {
	database.operations.add("list-unsettled")
	if len(database.unsettledResults) != 0 {
		result := append([]store.MutationReservation(nil), database.unsettledResults[0]...)
		database.unsettledResults = database.unsettledResults[1:]
		return result, nil
	}
	return append([]store.MutationReservation(nil), database.unsettled...), nil
}

func (database *executionStore) FailMutation(context.Context, store.AgentTurnLease, string, error) error {
	database.operations.add("fail-mutation")
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if len(database.failMutationResults) == 0 {
		return nil
	}
	result := database.failMutationResults[0]
	database.failMutationResults = database.failMutationResults[1:]
	return result
}

func (database *executionStore) MarkMutationUnknown(context.Context, store.AgentTurnLease, string, error) error {
	database.operations.add("mark-unknown")
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if len(database.markUnknownResults) != 0 {
		result := database.markUnknownResults[0]
		database.markUnknownResults = database.markUnknownResults[1:]
		return result
	}
	return database.markUnknownErr
}

func (database *executionStore) BeginAgentTurnRecovery(context.Context, store.AgentTurnLease) (store.AgentTurnRecovery, error) {
	database.operations.add("recover")
	database.mutex.Lock()
	var result error
	if len(database.recoveryResults) != 0 {
		result = database.recoveryResults[0]
		database.recoveryResults = database.recoveryResults[1:]
	}
	if result == nil && database.recoveryCommits == 0 {
		database.recoveryCommits++
		database.successors++
	}
	if result == nil {
		database.slotActive = false
	}
	heartbeatFailure := database.heartbeatFailure
	database.mutex.Unlock()
	if result != nil && heartbeatFailure != nil {
		<-heartbeatFailure
	}
	return store.AgentTurnRecovery{}, result
}

func (database *executionStore) PublishAgentTurnResult(ctx context.Context, lease store.AgentTurnLease, technical store.AgentTurnTechnicalResult) (store.AgentTurnResult, error) {
	database.operations.add("publish")
	database.mutex.Lock()
	if _, bounded := ctx.Deadline(); bounded {
		database.publishBoundedCalls++
	}
	var result error
	if len(database.publishResults) != 0 {
		result = database.publishResults[0]
		database.publishResults = database.publishResults[1:]
	}
	if (result == nil || database.publishCommitOnError) && database.publicationCommits == 0 {
		database.publicationCommits++
		published := technical
		database.published = &published
		database.publishedLease = lease
		database.slotActive = false
	}
	heartbeatFailure := database.heartbeatFailure
	waitForHeartbeat := result != nil && database.publishWaitForHeartbeat && heartbeatFailure != nil
	database.mutex.Unlock()
	if waitForHeartbeat {
		select {
		case <-heartbeatFailure:
			<-ctx.Done()
		case <-ctx.Done():
			return store.AgentTurnResult{}, errors.Join(result, ctx.Err())
		}
	}
	if result != nil {
		return store.AgentTurnResult{}, result
	}
	return store.AgentTurnResult{AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch, Technical: technical}, nil
}

func (database *executionStore) resultPending() bool {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.published != nil && !database.resultDelivered
}

// The methods below are the result consumer's view of the same fake Store:
// one published result and its result-ready job.

const executionStoreResultJobID = "70000000-0000-4000-8000-000000000001"

func (database *executionStore) ResultDeliveries() turnexecution.ResultDeliveries {
	return executionResultDeliveries{database: database}
}

// executionResultDeliveries claims the fake Store's single pending result
// on the legacy route.
type executionResultDeliveries struct{ database *executionStore }

func (deliveries executionResultDeliveries) ClaimResult(_ context.Context, route turnexecution.ResultRoute, owner string, _ time.Duration) (turnexecution.ResultDelivery, bool, error) {
	database := deliveries.database
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if route != turnexecution.ResultRoute(store.LegacyAgentTurnResultRoute) {
		return nil, false, turnexecution.ErrResultRouteUnregistered
	}
	if database.published == nil || database.resultDelivered {
		return nil, false, nil
	}
	database.deliveryAttempts++
	lease := database.publishedLease
	return &executionResultDelivery{
		database: database,
		lease: store.JobLease{
			Job: store.Job{
				ID: executionStoreResultJobID, Queue: store.AgentTurnResultQueue, Kind: store.ConsumeAgentTurnResultJobKind,
				Status: store.JobLeased, LeaseOwner: owner,
				LeaseToken:   fmt.Sprintf("70000000-0000-4000-8000-%012d", database.deliveryAttempts),
				AttemptCount: database.deliveryAttempts, MaxAttempts: 3, WorkflowID: lease.JobLease.WorkflowID,
				WorkflowAttemptID: lease.WorkflowAttemptID, AgentParticipantID: lease.AgentParticipantID,
				AgentSessionID: lease.AgentSessionID, AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch,
			},
			Attempt: database.deliveryAttempts,
		},
		result: turnexecution.PublishedResult{
			AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch, Route: route,
			Technical: turnexecution.TechnicalResult{
				PromptResponse: database.published.PromptResponse,
				PromptError:    turnexecution.PromptErrorClassification(database.published.PromptError),
			},
		},
	}, true, nil
}

type executionResultDelivery struct {
	database *executionStore
	lease    store.JobLease
	result   turnexecution.PublishedResult
}

func (delivery *executionResultDelivery) Result() turnexecution.PublishedResult {
	return delivery.result
}

func (*executionResultDelivery) Heartbeat(context.Context, time.Duration) error { return nil }

func (delivery *executionResultDelivery) Release(_ context.Context, cause error, retryDelay time.Duration) error {
	database := delivery.database
	database.operations.add("delivery-failed")
	database.mutex.Lock()
	defer database.mutex.Unlock()
	database.deliveryFailures = append(database.deliveryFailures, cause)
	database.deliveryRetryDelays = append(database.deliveryRetryDelays, retryDelay)
	return nil
}

// Acknowledge is never reached: the legacy consumer commits its receipt
// with its settlement.
func (*executionResultDelivery) Acknowledge(context.Context, turnexecution.ConsumptionReceipt) error {
	return store.ErrLegacyResultConsumption
}

func (*executionStore) AgentTurnResultDeliveryLease(delivery turnexecution.ResultDelivery) (store.JobLease, error) {
	return delivery.(*executionResultDelivery).lease, nil
}

func (*executionStore) AgentTurnResultDeliveryRelease(turnexecution.ResultDelivery) (store.AgentTurnResultDeliveryAcknowledgement, error) {
	return store.AgentTurnResultDeliveryAcknowledgement{}, nil
}

// ConsumeRecoveredAgentTurnResult is never reached: this fake publishes only
// live results.
func (*executionStore) ConsumeRecoveredAgentTurnResult(context.Context, store.JobLease) (store.AgentTurnRecovery, error) {
	return store.AgentTurnRecovery{}, errors.New("the execution fake publishes no recovered result")
}

func (database *executionStore) GetAgentTurnResultContext(context.Context, store.JobLease) (store.AgentTurnResultContext, error) {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if database.published == nil || database.resultDelivered {
		return store.AgentTurnResultContext{}, store.ErrJobLeaseLost
	}
	return store.AgentTurnResultContext{
		Result: store.AgentTurnResult{
			AgentTurnID: database.publishedLease.ID, ExecutionEpoch: database.publishedLease.ExecutionEpoch,
			WorkflowID: database.execution.WorkflowID, Route: store.LegacyAgentTurnResultRoute, Technical: *database.published,
		},
		Execution: database.execution,
	}, nil
}

func (database *executionStore) ConsumeAgentTurnResult(_ context.Context, _ store.JobLease, observation store.AgentTurnSettlementObservation) (store.AgentTurnSettlement, error) {
	database.operations.add("settle")
	database.mutex.Lock()
	defer database.mutex.Unlock()
	database.settled = observation
	if len(database.consumeResults) != 0 {
		result := database.consumeResults[0]
		database.consumeResults = database.consumeResults[1:]
		if result != nil {
			return store.AgentTurnSettlement{}, result
		}
	}
	database.resultDelivered = true
	database.settlementCommits++
	database.successors++
	return store.AgentTurnSettlement{}, nil
}

func (database *executionStore) HandAgentTurnResultToCorroboration(_ context.Context, _ store.JobLease, sourceID, code string) (store.TerminalCorroboration, error) {
	database.operations.add("corroborate")
	database.mutex.Lock()
	defer database.mutex.Unlock()
	database.resultDelivered = true
	database.handedOff = &executionCorroborationHandoff{sourceID: sourceID, code: code, technical: *database.published}
	return store.TerminalCorroboration{VerificationJobID: "verification-job"}, nil
}

func (database *executionStore) finalizationState() (active bool, settlements, recoveries, successors, bounded int) {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.slotActive, database.settlementCommits, database.recoveryCommits, database.successors, database.publishBoundedCalls
}

func (database *executionStore) heartbeatStopped() bool {
	database.mutex.Lock()
	ctx := database.heartbeatCtx
	database.mutex.Unlock()
	if ctx == nil {
		return false
	}
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

type executionCredentialProvider struct {
	operations *executionOperations
	operation  string
	credential string
	err        error
	calls      int
}

func (provider *executionCredentialProvider) RepositoryCredential(context.Context, string, string) (string, error) {
	provider.operations.add(provider.operation)
	provider.calls++
	if provider.err != nil {
		return "", provider.err
	}
	return provider.credential, nil
}

type phaseAdvancingCacheProvider struct {
	cache    *githubapi.InstallationTokenCache
	id       int64
	clock    *expiryClock
	advances map[int]time.Duration
	calls    int
}

func (provider *phaseAdvancingCacheProvider) RepositoryCredential(ctx context.Context, _, _ string) (string, error) {
	provider.calls++
	if delta, ok := provider.advances[provider.calls]; ok {
		provider.clock.Advance(delta)
	}
	return provider.cache.Token(ctx, provider.id)
}

// TestExecutionWorkerReacquiresLaunchCredentialPerPhase bounds the delayed
// reuse of retained launch credentials with fake time: the fake clock expires
// the cached token between launch phases, and each phase (default-branch
// resolution, publication recovery, Runtime Process launch) must observe a
// credential that is current at its own use.
func TestExecutionWorkerReacquiresLaunchCredentialPerPhase(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	clock := &expiryClock{now: time.Date(2026, time.October, 8, 7, 45, 0, 0, time.UTC)}
	cache, _ := newExpiryCache(t, clock, "launch", 5*time.Minute, time.Hour)
	provider := &phaseAdvancingCacheProvider{cache: cache, id: 77, clock: clock, advances: map[int]time.Duration{
		// Prime outside the worker; the first in-turn acquisition then sees
		// an expired token and refreshes, and so on for each phase.
		2: 6 * time.Minute,
		3: 61 * time.Minute,
		4: 61 * time.Minute,
	}}
	primed, err := provider.RepositoryCredential(context.Background(), "acme", "widgets")
	if err != nil || primed != "launch-token-A" {
		t.Fatalf("prime launch token = %q, %v", primed, err)
	}
	dependencies := fixture.dependencies()
	dependencies.DeveloperCredentials = provider
	var recoveryCredential string
	dependencies.PublicationRecovery = executionPublicationRecoveryFunc(func(_ context.Context, _ store.AgentTurnLease, _ store.AgentTurnExecutionContext, _, credential, _ string) error {
		recoveryCredential = credential
		return nil
	})
	worker, err := newLegacyExecutionWorker(dependencies, fixture.config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pipeline(t, worker).ProcessNext(context.Background()); err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	// Call 1 primed token A; calls 2-4 are the three launch phases, each of
	// which must observe a credential current at its own use.
	if provider.calls != 4 {
		t.Fatalf("launch credential acquisitions = %d, want 4 (prime plus three phases)", provider.calls)
	}
	if fixture.defaultBranch.credential != "launch-token-B" {
		t.Fatalf("default-branch credential = %q, want refreshed token B", fixture.defaultBranch.credential)
	}
	if recoveryCredential != "launch-token-C" || fixture.launcher.request.Repository.Credential != "launch-token-D" {
		t.Fatalf("recovery credential = %q, launch credential = %q, want refreshed tokens C and D",
			recoveryCredential, fixture.launcher.request.Repository.Credential)
	}
	if fixture.outcomes.reconciliations() != 1 || fixture.outcomes.request.RepositoryCredential != "" || fixture.outcomes.request.ReviewerRepositoryCredential != "" {
		t.Fatal("reconciliation retained launch credentials beyond the execution")
	}
}

func TestExecutionWorkerRedactsEveryLaunchPhaseCredentialFromSettlementDiagnostic(t *testing.T) {
	fixture := newExecutionWorkerFixture(t, workflow.RoleReviewer)
	credentials := []string{"branch-phase-token", "recovery-phase-token", "launch-phase-token"}
	provider := &executionPhaseCredentialProvider{credentials: credentials}
	dependencies := fixture.dependencies()
	dependencies.DeveloperCredentials = provider
	fixture.prompter.err = errors.New(strings.Join(append(credentials, executionReviewerRepositoryCredential), " "))
	worker, err := newLegacyExecutionWorker(dependencies, fixture.config)
	if err != nil {
		t.Fatal(err)
	}
	processed, err := fixture.pipeline(t, worker).ProcessNext(t.Context())
	if !processed || err == nil || provider.calls != 3 {
		t.Fatalf("phase failure = %t, %v, acquisitions %d", processed, err, provider.calls)
	}
	for _, credential := range append(credentials, executionReviewerRepositoryCredential) {
		if strings.Contains(err.Error(), credential) || strings.Contains(fixture.outcomes.request.PromptDiagnostic, credential) ||
			strings.Contains(fixture.store.published.PromptDiagnostic, credential) {
			t.Fatalf("launch credential leaked into a failure diagnostic: %q", credential)
		}
	}
	if fixture.outcomes.reconciliations() != 1 {
		t.Fatal("the published failure diagnostic was not reconciled")
	}
}

type executionPhaseCredentialProvider struct {
	credentials []string
	calls       int
}

func (provider *executionPhaseCredentialProvider) RepositoryCredential(context.Context, string, string) (string, error) {
	credential := provider.credentials[provider.calls]
	provider.calls++
	return credential, nil
}

type executionDefaultBranch struct {
	operations *executionOperations
	branch     githubapi.DefaultBranch
	credential string
}

func (resolver *executionDefaultBranch) ResolveDefaultBranch(_ context.Context, credential, _, _ string) (githubapi.DefaultBranch, error) {
	resolver.operations.add("default-branch")
	resolver.credential = credential
	return resolver.branch, nil
}

type executionLauncher struct {
	operations            *executionOperations
	runtime               *executionRuntime
	request               turnexecution.LaunchRequest
	err                   error
	delay                 time.Duration
	launchStarted         chan struct{}
	registrationRelease   chan struct{}
	registrationPublished chan struct{}
	returnRelease         chan struct{}
}

type executionPublicationRecoveryFunc func(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error

func (recover executionPublicationRecoveryFunc) Recover(ctx context.Context, lease store.AgentTurnLease, execution store.AgentTurnExecutionContext, url, credential, base string) error {
	return recover(ctx, lease, execution, url, credential, base)
}

func (launcher *executionLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	launcher.operations.add("launch")
	launcher.request = request
	launcher.request.ProviderCredentialJSON = append(json.RawMessage(nil), request.ProviderCredentialJSON...)
	if launcher.launchStarted != nil {
		close(launcher.launchStarted)
	}
	if launcher.delay > 0 {
		select {
		case <-time.After(launcher.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if launcher.registrationRelease != nil {
		<-launcher.registrationRelease
	}
	if request.PublishMCPRenewal != nil {
		request.PublishMCPRenewal(launcher.runtime.RenewMCP)
	}
	if launcher.registrationPublished != nil {
		close(launcher.registrationPublished)
	}
	if launcher.returnRelease != nil {
		<-launcher.returnRelease
	}
	return launcher.runtime, launcher.err
}

type executionRuntime struct {
	mutex           sync.Mutex
	operations      *executionOperations
	lease           store.AgentTurnLease
	stepBudget      *stepbudget.Limit
	agent           turnexecution.TurnConnection
	drainResults    []error
	drainWaits      int
	cleanupResults  []error
	renewals        chan time.Time
	closed          bool
	closeStarted    chan struct{}
	closeRelease    chan struct{}
	closeOnce       sync.Once
	oomKilled       bool
	oomObserveErr   error
	oomAfterCleanup bool
}

func (runtime *executionRuntime) ObserveOOM(context.Context) (bool, error) {
	if runtime.oomObserveErr != nil {
		return false, runtime.oomObserveErr
	}
	return runtime.oomKilled, nil
}

func (runtime *executionRuntime) ConfirmedOOM() bool { return runtime.oomKilled }

func (runtime *executionRuntime) PreparedStepBudget() *stepbudget.Limit         { return runtime.stepBudget }
func (runtime *executionRuntime) AgentConnection() turnexecution.TurnConnection { return runtime.agent }
func (runtime *executionRuntime) RenewMCP(expiresAt time.Time) bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if runtime.closed {
		return true
	}
	runtime.operations.add("mcp-renew")
	if runtime.renewals != nil {
		runtime.renewals <- expiresAt
	}
	return true
}

// DrainMCP records the same drain as CloseMCP: the fake gateway has no
// admitted mutations to keep.
func (runtime *executionRuntime) DrainMCP(ctx context.Context) error { return runtime.CloseMCP(ctx) }

func (runtime *executionRuntime) CloseMCP(ctx context.Context) error {
	runtime.operations.add("mcp-drain")
	runtime.mutex.Lock()
	runtime.closed = true
	closeRelease := runtime.closeRelease
	runtime.closeOnce.Do(func() {
		if runtime.closeStarted != nil {
			close(runtime.closeStarted)
		}
	})
	if runtime.drainWaits > 0 {
		runtime.drainWaits--
		runtime.mutex.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	runtime.mutex.Unlock()
	if closeRelease != nil {
		select {
		case <-closeRelease:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if len(runtime.drainResults) == 0 {
		return nil
	}
	result := runtime.drainResults[0]
	runtime.drainResults = runtime.drainResults[1:]
	return result
}
func (runtime *executionRuntime) Cleanup(context.Context) error {
	runtime.operations.add("cleanup")
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if runtime.oomAfterCleanup {
		runtime.oomKilled = true
	}
	if len(runtime.cleanupResults) == 0 {
		return nil
	}
	result := runtime.cleanupResults[0]
	runtime.cleanupResults = runtime.cleanupResults[1:]
	return result
}
func (runtime *executionRuntime) drainCallCount() int {
	count := 0
	for _, operation := range runtime.operations.values() {
		if operation == "mcp-drain" {
			count++
		}
	}
	return count
}

type executionTurnConnection struct {
	operations *executionOperations
	request    executionPromptRequest
	response   agent.Outcome
	err        error
	prompt     func(context.Context) (agent.Outcome, error)
}

type executionPromptRequest struct {
	Session session.Record
	Text    string
	Sink    agentevent.Sink
}

func (prompter *executionTurnConnection) Prompt(ctx context.Context, durable session.Record, text string, sink agentevent.Sink) (agent.Outcome, error) {
	prompter.operations.add("prompt")
	prompter.request = executionPromptRequest{Session: durable, Text: text, Sink: sink}
	if prompter.prompt != nil {
		return prompter.prompt(ctx)
	}
	return prompter.response, prompter.err
}

func (*executionTurnConnection) Close() error { return nil }

type executionOutcomes struct {
	operations   *executionOperations
	request      agentturn.OutcomeReconciliation
	observation  store.AgentTurnSettlementObservation
	reconcile    func(agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation
	results      []error
	boundedCalls int
}

func (outcomes *executionOutcomes) reconciliations() int {
	return countOperation(outcomes.operations.values(), "reconcile")
}

func (outcomes *executionOutcomes) Reconcile(ctx context.Context, request agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
	outcomes.operations.add("reconcile")
	outcomes.request = request
	if _, bounded := ctx.Deadline(); bounded {
		outcomes.boundedCalls++
	}
	var result error
	if len(outcomes.results) != 0 {
		result = outcomes.results[0]
		outcomes.results = outcomes.results[1:]
	}
	if outcomes.reconcile != nil {
		return outcomes.reconcile(request), result
	}
	return outcomes.observation, result
}

type executionWorkspace struct {
	mutex      sync.Mutex
	operations *executionOperations
	key        execution.Key
	err        error
}

func (resolver *executionWorkspace) TerminalCapture(_ context.Context, key execution.Key) (execution.CaptureRef, error) {
	resolver.mutex.Lock()
	defer resolver.mutex.Unlock()
	resolver.operations.add("terminal-capture")
	resolver.key = key
	return execution.CaptureRef{Request: execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture}, SHA256: strings.Repeat("a", 64)}, resolver.err
}

func executionObservation(outcome workflow.TurnOutcome, status store.AgentTurnStatus) store.AgentTurnSettlementObservation {
	return store.AgentTurnSettlementObservation{
		ObservedAt: time.Now().UTC(), Outcome: outcome,
		Completion: store.AgentTurnCompletion{Status: status},
	}
}

func waitForPromptCancellation(ctx context.Context) (agent.Outcome, error) {
	<-ctx.Done()
	return agent.Outcome{Admitted: true, Status: agent.Unknown}, ctx.Err()
}

func mapPromptClassToStatus(classification turnexecution.PromptErrorClassification) store.AgentTurnStatus {
	switch classification {
	case turnexecution.PromptErrorDeadline:
		return store.AgentTurnTimedOut
	case turnexecution.PromptErrorCancellation:
		return store.AgentTurnInterrupted
	default:
		return store.AgentTurnFailed
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func countOperation(values []string, target string) int {
	count := 0
	for _, value := range values {
		if value == target {
			count++
		}
	}
	return count
}

func containsInOrder(values []string, sequence ...string) bool {
	index := 0
	for _, value := range values {
		if index < len(sequence) && value == sequence[index] {
			index++
		}
	}
	return index == len(sequence)
}
