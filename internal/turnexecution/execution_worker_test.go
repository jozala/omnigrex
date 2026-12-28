package turnexecution_test

// Unit tests of the ExecutionWorker. They drive the real worker through its
// neutral ports only: a fake Turn source, Turn, and trusted application, a
// fake launcher and live runtime, and a fake terminal capture resolver. The
// worker publishes a technical result and never interprets it, so these tests
// assert the published TechnicalResult and the ordered port operations.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	collector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"
)

const workerPromptContent = `{"agent_turn_id":"` + launchTurnID + `"}`

// workerTurn is the fake claimed Turn and its durable execution authority.
type workerTurn struct {
	ops       *recordedOperations
	authority execution.TurnAuthority
	onRelease func()

	mutex                      sync.Mutex
	heartbeatCtx               context.Context
	heartbeatErrAfterOperation string
	heartbeatErr               error
	heartbeatExpiry            time.Time
	heartbeatObserved          chan struct{}
	heartbeatFailure           chan struct{}
	openErr                    error
	closeErr                   error
	promptEvidenceErr          error
	closeStopReason            string
	closeClassification        turnexecution.PromptErrorClassification
	unsettled                  []turnexecution.UnsettledMutation
	unsettledResults           [][]turnexecution.UnsettledMutation
	failMutationResults        []error
	failedMutations            []string
	markUnknownErr             error
	recoveryResults            []error
	recoveryCommits            int
	publishResults             []error
	publishCommitOnError       bool
	publishWaitForHeartbeat    bool
	publishBoundedCalls        int
	publicationCommits         int
	published                  *turnexecution.TechnicalResult
	invalidPublication         error
	releaseOnce                sync.Once
	released                   bool
}

func newWorkerTurn(ops *recordedOperations) *workerTurn {
	return &workerTurn{ops: ops, authority: execution.TurnAuthority{Key: execution.Key{
		AssignmentID: launchAssignment, AgentSessionID: launchSession, AgentTurnID: launchTurnID, ExecutionEpoch: launchEpoch,
		RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
	}, ControlRevision: launchControlRevision}}
}

func (turn *workerTurn) Authority() execution.TurnAuthority { return turn.authority }
func (*workerTurn) Validate(context.Context) error          { return nil }
func (*workerTurn) Correlation() session.Correlation {
	return session.Correlation{WorkflowID: launchWorkflow}
}

func (turn *workerTurn) Refresh(ctx context.Context, extension time.Duration) (time.Time, error) {
	operations := turn.ops.add("heartbeat")
	turn.mutex.Lock()
	defer turn.mutex.Unlock()
	if turn.heartbeatCtx == nil {
		turn.heartbeatCtx = ctx
	}
	if turn.heartbeatObserved != nil {
		select {
		case turn.heartbeatObserved <- struct{}{}:
		default:
		}
	}
	if turn.heartbeatErrAfterOperation != "" && containsOperation(operations, turn.heartbeatErrAfterOperation) {
		if turn.heartbeatFailure != nil {
			close(turn.heartbeatFailure)
			turn.heartbeatFailure = nil
		}
		return time.Time{}, turn.heartbeatErr
	}
	if !turn.heartbeatExpiry.IsZero() {
		return turn.heartbeatExpiry, nil
	}
	return time.Now().Add(extension), nil
}

func (*workerTurn) WithFence(ctx context.Context, operation func(context.Context) error) error {
	return operation(ctx)
}

func (*workerTurn) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	return operation(ctx)
}

func (*workerTurn) State(context.Context) (execution.StateRef, error) {
	return execution.StateRef{}, nil
}
func (*workerTurn) MarkStateInitialized(context.Context, execution.StateRef) error { return nil }
func (*workerTurn) Ledger() execution.Ledger                                       { return nil }
func (*workerTurn) Session(execution.Key) (session.TurnSession, error) {
	return nil, errors.New("the execution Worker never coordinates a Session itself")
}
func (*workerTurn) RecordRuntimeOOM(context.Context, string, int) error { return nil }
func (*workerTurn) RecordUnpromptedCleanup(context.Context) error       { return nil }

func (*workerTurn) Attributes() []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("agent_turn_id", launchTurnID)}
}

func (turn *workerTurn) OpenMutationAdmission(context.Context) error {
	turn.ops.add("open-admission")
	return turn.openErr
}

func (turn *workerTurn) CloseMutationAdmission(context.Context) error {
	turn.ops.add("close-admission")
	return turn.closeErr
}

func (turn *workerTurn) CloseMutationAdmissionWithPromptEvidence(_ context.Context, stopReason string, classification turnexecution.PromptErrorClassification) error {
	turn.ops.add("close-admission")
	turn.mutex.Lock()
	defer turn.mutex.Unlock()
	turn.closeStopReason, turn.closeClassification = stopReason, classification
	if turn.promptEvidenceErr != nil {
		return turn.promptEvidenceErr
	}
	return turn.closeErr
}

func (turn *workerTurn) ListUnsettledMutations(context.Context) ([]turnexecution.UnsettledMutation, error) {
	turn.ops.add("list-unsettled")
	turn.mutex.Lock()
	defer turn.mutex.Unlock()
	if len(turn.unsettledResults) != 0 {
		result := slices.Clone(turn.unsettledResults[0])
		turn.unsettledResults = turn.unsettledResults[1:]
		return result, nil
	}
	return slices.Clone(turn.unsettled), nil
}

func (turn *workerTurn) FailMutation(_ context.Context, mutationID string, _ error) error {
	turn.ops.add("fail-mutation")
	turn.mutex.Lock()
	defer turn.mutex.Unlock()
	if len(turn.failMutationResults) != 0 {
		result := turn.failMutationResults[0]
		turn.failMutationResults = turn.failMutationResults[1:]
		if result != nil {
			return result
		}
	}
	turn.failedMutations = append(turn.failedMutations, mutationID)
	turn.unsettled = slices.DeleteFunc(turn.unsettled, func(mutation turnexecution.UnsettledMutation) bool { return mutation.ID == mutationID })
	return nil
}

func (turn *workerTurn) MarkMutationUnknown(context.Context, string, error) error {
	turn.ops.add("mark-unknown")
	return turn.markUnknownErr
}

func (turn *workerTurn) release() {
	turn.releaseOnce.Do(func() {
		turn.released = true
		if turn.onRelease != nil {
			turn.onRelease()
		}
	})
}

func (turn *workerTurn) BeginRecovery(context.Context) error {
	turn.ops.add("recover")
	turn.mutex.Lock()
	var result error
	if len(turn.recoveryResults) != 0 {
		result = turn.recoveryResults[0]
		turn.recoveryResults = turn.recoveryResults[1:]
	}
	if result == nil {
		turn.recoveryCommits++
	}
	heartbeatFailure := turn.heartbeatFailure
	turn.mutex.Unlock()
	if result == nil {
		turn.release()
	} else if heartbeatFailure != nil {
		<-heartbeatFailure
	}
	return result
}

func (turn *workerTurn) PublishResult(ctx context.Context, technical turnexecution.TechnicalResult) error {
	turn.ops.add("publish")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	turn.mutex.Lock()
	if err := technical.Validate(); err != nil {
		turn.invalidPublication = err
	}
	if _, bounded := ctx.Deadline(); bounded {
		turn.publishBoundedCalls++
	}
	var result error
	if len(turn.publishResults) != 0 {
		result = turn.publishResults[0]
		turn.publishResults = turn.publishResults[1:]
	}
	committed := false
	if (result == nil || turn.publishCommitOnError) && turn.publicationCommits == 0 {
		turn.publicationCommits++
		published := technical
		turn.published = &published
		committed = true
	}
	heartbeatFailure := turn.heartbeatFailure
	waitForHeartbeat := turn.publishWaitForHeartbeat && heartbeatFailure != nil
	turn.mutex.Unlock()
	if committed {
		turn.release()
	}
	if waitForHeartbeat {
		<-heartbeatFailure
		synctest.Wait() // The heartbeat has cancelled what it can.
		if ctx.Err() != nil {
			return errors.Join(result, ctx.Err())
		}
	}
	return result
}

func (turn *workerTurn) heartbeatStopped() bool {
	turn.mutex.Lock()
	ctx := turn.heartbeatCtx
	turn.mutex.Unlock()
	return ctx != nil && ctx.Err() != nil
}

// workerApplication is the fake trusted application of the claimed Turn.
type workerApplication struct {
	ops              *recordedOperations
	description      turnexecution.Description
	describeErr      error
	repository       turnexecution.Repository
	phaseCredentials []string
	prerequisitesErr error
	gate             *workerGate
	session          session.Record
	refreshErr       error
	noRenderer       bool
	renderErr        error

	mutex     sync.Mutex
	refreshed []turnexecution.PromptRefresh
}

func (*workerApplication) Launch(context.Context) (turnexecution.LaunchIntent, error) {
	return turnexecution.LaunchIntent{}, errors.New("the fake launcher never reads the launch intent")
}

func (application *workerApplication) CurrentSession(context.Context) (session.Record, error) {
	application.ops.add("current-session")
	return application.session, nil
}

func (application *workerApplication) Describe(context.Context) (turnexecution.Description, error) {
	application.ops.add("describe")
	return application.description, application.describeErr
}

func (application *workerApplication) Prerequisites(ctx context.Context, redact func(string)) (turnexecution.Repository, error) {
	application.ops.add("prerequisites")
	for _, credential := range application.phaseCredentials {
		redact(credential)
	}
	if application.gate != nil {
		if err := application.gate.enter(ctx); err != nil {
			return turnexecution.Repository{}, err
		}
	}
	return application.repository, application.prerequisitesErr
}

func (application *workerApplication) Refresh(_ context.Context, refresh turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	application.ops.add("prompt-refresh")
	application.mutex.Lock()
	application.refreshed = append(application.refreshed, refresh)
	application.mutex.Unlock()
	if application.refreshErr != nil || application.noRenderer {
		return nil, application.refreshErr
	}
	return workerRenderer{err: application.renderErr}, nil
}

type workerRenderer struct{ err error }

func (renderer workerRenderer) Render() (string, error) { return workerPromptContent, renderer.err }

// workerGate blocks the launch prerequisites of concurrently executing Turns.
type workerGate struct {
	mutex         sync.Mutex
	entered       chan struct{}
	release       chan struct{}
	active        int
	maxConcurrent int
}

func newWorkerGate() *workerGate {
	return &workerGate{entered: make(chan struct{}, 16), release: make(chan struct{}, 16)}
}

func (gate *workerGate) enter(ctx context.Context) error {
	gate.mutex.Lock()
	gate.active++
	gate.maxConcurrent = max(gate.maxConcurrent, gate.active)
	gate.mutex.Unlock()
	gate.entered <- struct{}{}
	var err error
	select {
	case <-gate.release:
		err = errors.New("controlled execution failure")
	case <-ctx.Done():
		err = ctx.Err()
	}
	gate.mutex.Lock()
	gate.active--
	gate.mutex.Unlock()
	return err
}

func (gate *workerGate) maxConcurrentCalls() int {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()
	return gate.maxConcurrent
}

// workerLauncher is the fake ExecutionLauncher.
type workerLauncher struct {
	ops     *recordedOperations
	runtime *workerRuntime
	err     error
	delay   time.Duration

	launchStarted         chan struct{}
	registrationRelease   chan struct{}
	registrationPublished chan struct{}
	returnRelease         chan struct{}

	mutex   sync.Mutex
	request *turnexecution.LaunchRequest
}

func (launcher *workerLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	launcher.ops.add("launch")
	recorded := request
	recorded.ProviderCredentialJSON = slices.Clone(request.ProviderCredentialJSON)
	launcher.mutex.Lock()
	launcher.request = &recorded
	launcher.mutex.Unlock()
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
		request.PublishMCPRenewal(launcher.runtime.renewMCP)
	}
	if launcher.registrationPublished != nil {
		close(launcher.registrationPublished)
	}
	if launcher.returnRelease != nil {
		<-launcher.returnRelease
	}
	return launcher.runtime, launcher.err
}

func (launcher *workerLauncher) launched() *turnexecution.LaunchRequest {
	launcher.mutex.Lock()
	defer launcher.mutex.Unlock()
	return launcher.request
}

// workerRuntime is the fake live runtime. Its optional ObserveOOM is the
// backend observation the worker consults after a prompt error.
type workerRuntime struct {
	ops        *recordedOperations
	connection turnexecution.TurnConnection
	stepBudget *stepbudget.Limit

	mutex           sync.Mutex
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

func (runtime *workerRuntime) AgentConnection() turnexecution.TurnConnection {
	return runtime.connection
}
func (runtime *workerRuntime) PreparedStepBudget() *stepbudget.Limit { return runtime.stepBudget }

func (runtime *workerRuntime) ConfirmedOOM() bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	return runtime.oomKilled
}

func (runtime *workerRuntime) ObserveOOM(context.Context) (bool, error) {
	if runtime.oomObserveErr != nil {
		return false, runtime.oomObserveErr
	}
	return runtime.ConfirmedOOM(), nil
}

func (runtime *workerRuntime) renewMCP(expiresAt time.Time) bool {
	runtime.mutex.Lock()
	defer runtime.mutex.Unlock()
	if runtime.closed {
		return true
	}
	runtime.ops.add("mcp-renew")
	if runtime.renewals != nil {
		select {
		case runtime.renewals <- expiresAt:
		default:
		}
	}
	return true
}

// CloseMCP cancels admitted mutations; DrainMCP lets them finish. The fake
// gateway records which one finalization chose.
func (runtime *workerRuntime) CloseMCP(ctx context.Context) error {
	return runtime.closeAuthority(ctx, "mcp-close")
}

func (runtime *workerRuntime) DrainMCP(ctx context.Context) error {
	return runtime.closeAuthority(ctx, "mcp-drain")
}

func (runtime *workerRuntime) closeAuthority(ctx context.Context, operation string) error {
	runtime.ops.add(operation)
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

func (runtime *workerRuntime) Cleanup(context.Context) error {
	runtime.ops.add("cleanup")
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

// workerConnection is the fake coordinated agent connection.
type workerConnection struct {
	ops      *recordedOperations
	response agent.Outcome
	err      error
	prompt   func(context.Context) (agent.Outcome, error)

	mutex       sync.Mutex
	session     session.Record
	text        string
	sink        agentevent.Sink
	hasDeadline bool
}

func (connection *workerConnection) Prompt(ctx context.Context, durable session.Record, text string, sink agentevent.Sink) (agent.Outcome, error) {
	connection.ops.add("prompt")
	_, hasDeadline := ctx.Deadline()
	connection.mutex.Lock()
	connection.session, connection.text, connection.sink, connection.hasDeadline = durable, text, sink, hasDeadline
	connection.mutex.Unlock()
	if connection.prompt != nil {
		return connection.prompt(ctx)
	}
	return connection.response, connection.err
}

func (*workerConnection) Close() error { return nil }

type workerWorkspace struct {
	ops *recordedOperations
	err error

	mutex sync.Mutex
	key   execution.Key
}

func (workspace *workerWorkspace) TerminalCapture(_ context.Context, key execution.Key) (execution.CaptureRef, error) {
	workspace.ops.add("terminal-capture")
	workspace.mutex.Lock()
	defer workspace.mutex.Unlock()
	workspace.key = key
	if workspace.err != nil {
		return execution.CaptureRef{}, workspace.err
	}
	return execution.CaptureRef{
		Request: execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture},
		SHA256:  strings.Repeat("a", 64),
	}, nil
}

type workerSubscription struct {
	err     error
	checks  int
	reports []string
}

func (subscription *workerSubscription) Check() error {
	subscription.checks++
	return subscription.err
}

func (subscription *workerSubscription) Report(generation, class string) error {
	subscription.reports = append(subscription.reports, generation+"/"+class)
	return nil
}

// workerSource claims the fixture's single Turn.
type workerSource struct {
	ops      *recordedOperations
	claim    turnexecution.Claim
	acquired bool
	err      error
}

func (source *workerSource) Claim(context.Context, string, time.Duration, int) (turnexecution.Claim, bool, error) {
	source.ops.add("claim")
	if source.err != nil || !source.acquired {
		return turnexecution.Claim{}, false, source.err
	}
	return source.claim, true, nil
}

// workerRunSource claims fresh Turns against one shared, durable concurrency
// limit, as the shared execution store does for every worker.
type workerRunSource struct {
	newClaim func(release func()) turnexecution.Claim

	mutex       sync.Mutex
	remaining   int
	active      int
	maxActive   int
	claimLimits []int
}

func (source *workerRunSource) Claim(_ context.Context, _ string, _ time.Duration, limit int) (turnexecution.Claim, bool, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.claimLimits = append(source.claimLimits, limit)
	if source.remaining == 0 || source.active >= limit {
		return turnexecution.Claim{}, false, nil
	}
	source.remaining--
	source.active++
	source.maxActive = max(source.maxActive, source.active)
	return source.newClaim(source.release), true, nil
}

func (source *workerRunSource) release() {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.active--
}

func (source *workerRunSource) snapshot() (active, maxActive int, limits []int) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	return source.active, source.maxActive, slices.Clone(source.claimLimits)
}

type blockingWorkerSource struct {
	entered chan struct{}
	exited  chan struct{}
}

func (source blockingWorkerSource) Claim(ctx context.Context, _ string, _ time.Duration, _ int) (turnexecution.Claim, bool, error) {
	source.entered <- struct{}{}
	<-ctx.Done()
	source.exited <- struct{}{}
	return turnexecution.Claim{}, false, ctx.Err()
}

type workerFixture struct {
	ops          *recordedOperations
	turn         *workerTurn
	application  *workerApplication
	source       *workerSource
	launcher     *workerLauncher
	runtime      *workerRuntime
	connection   *workerConnection
	workspace    *workerWorkspace
	subscription turnexecution.SubscriptionAccess
	events       agentevent.Sink
	config       turnexecution.ExecutionWorkerConfig
}

func newWorkerFixture() *workerFixture {
	ops := &recordedOperations{}
	turn := newWorkerTurn(ops)
	application := &workerApplication{
		ops: ops,
		description: turnexecution.Description{
			Attributes: []attribute.KeyValue{attribute.String("role", "developer")}, Role: "developer",
		},
		repository: turnexecution.Repository{
			URL: "https://git.example.test/acme/widgets.git", Credential: launchCredential,
			DefaultBranch: "trunk", DefaultRevision: launchRevision, InitialBranch: "omnigrex/w-17",
		},
		phaseCredentials: []string{launchCredential},
		session: session.Record{
			ID: launchSession, ParticipantID: launchAssignment, RuntimeSessionID: launchSession, Status: session.StatusActive,
			ControlOwner: session.ControlAutomation, ControlRevision: launchControlRevision, NextExecutionEpoch: launchEpoch + 1,
		},
	}
	connection := &workerConnection{ops: ops, response: agent.Outcome{Admitted: true, Status: agent.Completed}}
	runtime := &workerRuntime{ops: ops, connection: connection}
	return &workerFixture{
		ops: ops, turn: turn, application: application,
		source:   &workerSource{ops: ops, claim: turnexecution.Claim{Turn: turn, Application: application}, acquired: true},
		launcher: &workerLauncher{ops: ops, runtime: runtime}, runtime: runtime, connection: connection,
		workspace: &workerWorkspace{ops: ops},
		config: turnexecution.ExecutionWorkerConfig{
			ClaimOwner: "execution-worker", LeaseDuration: 2 * time.Hour, HeartbeatInterval: time.Hour,
			IdlePollInterval: time.Millisecond, TurnTimeout: time.Second, CleanupTimeout: time.Second,
			ConcurrencyLimit:       3,
			ProviderCredentialJSON: json.RawMessage(`{"test":{"apiKey":"` + launchProviderKey + `"}}`),
		},
	}
}

func (fixture *workerFixture) dependencies() turnexecution.ExecutionWorkerDependencies {
	return turnexecution.ExecutionWorkerDependencies{
		Turns: fixture.source, Launcher: fixture.launcher, Workspace: fixture.workspace, Subscription: fixture.subscription,
		AgentEventSink: fixture.events,
	}
}

func (fixture *workerFixture) worker(t *testing.T) *turnexecution.ExecutionWorker {
	t.Helper()
	worker, err := turnexecution.NewExecutionWorker(fixture.dependencies(), fixture.config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	return worker
}

func (fixture *workerFixture) processNext(t *testing.T, ctx context.Context) (bool, error) {
	t.Helper()
	processed, err := fixture.worker(t).ProcessNext(ctx)
	if fixture.turn.invalidPublication != nil {
		t.Fatalf("published TechnicalResult is invalid: %v", fixture.turn.invalidPublication)
	}
	return processed, err
}

// published returns the committed technical result or fails the test.
func (fixture *workerFixture) published(t *testing.T) turnexecution.TechnicalResult {
	t.Helper()
	if fixture.turn.published == nil {
		t.Fatalf("no technical result was published; operations %v", fixture.ops.list())
	}
	return *fixture.turn.published
}

// runWorker composes a worker over a shared run source whose Turns block in
// their launch prerequisites until the gate releases them.
func (fixture *workerFixture) runWorker(t *testing.T, source turnexecution.TurnSource, limit int, owner string) *turnexecution.ExecutionWorker {
	t.Helper()
	dependencies := fixture.dependencies()
	dependencies.Turns = source
	config := fixture.config
	config.ClaimOwner, config.ConcurrencyLimit, config.OnError = owner, limit, func(error) {}
	worker, err := turnexecution.NewExecutionWorker(dependencies, config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	return worker
}

func (fixture *workerFixture) runSource(turns int) *workerRunSource {
	return &workerRunSource{remaining: turns, newClaim: func(release func()) turnexecution.Claim {
		turn := newWorkerTurn(fixture.ops)
		turn.onRelease = release
		return turnexecution.Claim{Turn: turn, Application: fixture.application}
	}}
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
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func assertNoSignal(t *testing.T, signals <-chan struct{}) {
	t.Helper()
	select {
	case <-signals:
		t.Fatal("unexpected concurrent execution entry")
	case <-time.After(50 * time.Millisecond):
	}
}

func waitForRun(t *testing.T, result <-chan error, want error) {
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

func waitForPromptCancellation(ctx context.Context) (agent.Outcome, error) {
	<-ctx.Done()
	return agent.Outcome{Admitted: true, Status: agent.Unknown}, ctx.Err()
}

func TestExecutionWorkerPublishesItsTechnicalResultInDependencyOrder(t *testing.T) {
	fixture := newWorkerFixture()
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want processed success", processed, err)
	}
	want := []string{
		"claim", "heartbeat", "describe", "prerequisites", "launch", "current-session", "prompt-refresh",
		"open-admission", "prompt", "close-admission", "mcp-close", "list-unsettled", "cleanup", "terminal-capture", "publish",
	}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("operations = %v, want %v", got, want)
	}
	result := fixture.published(t)
	key := fixture.turn.authority.Key
	if result.PromptResponse == nil || *result.PromptResponse != fixture.connection.response || result.PromptError != "" || result.PromptDiagnostic != "" {
		t.Fatalf("published result = %#v, want the admitted prompt response", result)
	}
	if fixture.workspace.key != key || result.Capture.Request.Workspace.Key != key {
		t.Fatalf("terminal evidence is not bound to the full execution key: %#v", result.Capture)
	}
	if fixture.turn.closeStopReason != string(agent.Completed) || fixture.turn.closeClassification != "" {
		t.Fatalf("prompt evidence checkpoint = (%q, %q)", fixture.turn.closeStopReason, fixture.turn.closeClassification)
	}
	// The launched connection admits prompts only under the claimed Turn
	// authority, so the launch carries that Turn and its application.
	request := fixture.launcher.launched()
	if request == nil || request.Turn != fixture.turn || request.Application != fixture.application || request.LeaseDuration != fixture.config.LeaseDuration ||
		request.Repository != fixture.application.repository || request.PublishMCPRenewal == nil ||
		string(request.ProviderCredentialJSON) != string(fixture.config.ProviderCredentialJSON) {
		t.Fatalf("launch request = %#v, want the claimed Turn, its prerequisites, and provider credentials", request)
	}
	if !slices.Equal(fixture.application.refreshed, []turnexecution.PromptRefresh{{DefaultRevision: launchRevision}}) {
		t.Fatalf("prompt refresh = %#v, want the prerequisite default revision", fixture.application.refreshed)
	}
	if fixture.connection.text != workerPromptContent || !reflect.DeepEqual(fixture.connection.session, fixture.application.session) ||
		fixture.connection.sink == nil || !fixture.connection.hasDeadline {
		t.Fatalf("prompt = %q for Session %#v, want the rendered content under the refreshed Session and a Turn deadline", fixture.connection.text, fixture.connection.session)
	}
	if !fixture.turn.released || !fixture.turn.heartbeatStopped() {
		t.Fatal("publication did not release the Turn and stop its heartbeat")
	}
}

func TestExecutionWorkerPublishesAnInfrastructurePromptFailure(t *testing.T) {
	for name, promptErr := range map[string]error{
		"transport": errors.New("agent transport unavailable"),
		"EOF":       fmt.Errorf("submit agent prompt: %w", io.EOF),
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newWorkerFixture()
			fixture.connection.err = promptErr
			processed, err := fixture.processNext(t, context.Background())
			if !processed || !errors.Is(err, promptErr) {
				t.Fatalf("ProcessNext() = (%t, %v), want the published prompt failure", processed, err)
			}
			result := fixture.published(t)
			if result.PromptResponse != nil || result.PromptError != turnexecution.PromptErrorFailure || !strings.Contains(result.PromptDiagnostic, promptErr.Error()) {
				t.Fatalf("published result = %#v, want an infrastructure prompt failure", result)
			}
			if fixture.turn.closeClassification != turnexecution.PromptErrorFailure ||
				!containsInOrder(fixture.ops.list(), "prompt", "close-admission", "mcp-close", "list-unsettled", "cleanup", "terminal-capture", "publish") {
				t.Fatalf("checkpoint %q, operations %v", fixture.turn.closeClassification, fixture.ops.list())
			}
		})
	}
}

func TestExecutionWorkerPublishesAPrerequisiteConflictWithoutLaunchingAgent(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.application.prerequisitesErr = fmt.Errorf("existing pull request: %w", turnexecution.ErrPrerequisiteConflict)
	processed, err := fixture.processNext(t, context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want a published conflict", processed, err)
	}
	if result := fixture.published(t); !result.PrerequisiteConflict {
		t.Fatalf("published result = %#v, want a prerequisite conflict", result)
	}
	want := []string{"claim", "heartbeat", "describe", "prerequisites", "close-admission", "publish"}
	if got := fixture.ops.list(); !slices.Equal(got, want) || fixture.launcher.launched() != nil {
		t.Fatalf("operations = %v, want %v without launch", got, want)
	}
}

func TestExecutionWorkerHeartbeatLossCancelsPromptAndOnlyCleansRuntime(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.turn.heartbeatErrAfterOperation = "prompt-ready"
	fixture.turn.heartbeatErr = errLaunchFenceLost
	fixture.config.HeartbeatInterval = time.Millisecond
	fixture.connection.prompt = func(ctx context.Context) (agent.Outcome, error) {
		// An agent can have many in-flight child operations. Cancellation wakes
		// the prompt before propagation through all children has completed, so
		// lease authority must already be revoked when the prompt wakes.
		for range 1024 {
			_, cancel := context.WithCancel(ctx)
			t.Cleanup(cancel)
		}
		fixture.ops.add("prompt-ready")
		<-ctx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, ctx.Err()
	}
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want heartbeat fence loss", processed, err)
	}
	operations := fixture.ops.list()
	if !containsInOrder(operations, "prompt", "cleanup") {
		t.Fatalf("operations = %v, want prompt cancellation followed by cleanup", operations)
	}
	for _, forbidden := range []string{"close-admission", "list-unsettled", "publish", "recover"} {
		if containsOperation(operations, forbidden) {
			t.Fatalf("operations = %v, fence loss must not perform %s", operations, forbidden)
		}
	}
	// Healthy heartbeats may renew MCP while the prompt prepares its child
	// operations. The final heartbeat fails and must not renew that authority.
	failedHeartbeat := len(operations) - 1
	for failedHeartbeat >= 0 && operations[failedHeartbeat] != "heartbeat" {
		failedHeartbeat--
	}
	if failedHeartbeat < 0 || containsOperation(operations[failedHeartbeat+1:], "mcp-renew") {
		t.Fatalf("operations = %v, failed heartbeat must not renew MCP authority", operations)
	}
}

func TestExecutionWorkerRenewsMCPDuringLaunchOnlyAfterRegistrationAndBeforeClose(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.HeartbeatInterval = time.Millisecond
	fixture.turn.heartbeatExpiry = time.Now().Add(3 * time.Hour)
	fixture.turn.heartbeatObserved = make(chan struct{}, 32)
	fixture.launcher.launchStarted = make(chan struct{})
	fixture.launcher.registrationRelease = make(chan struct{})
	fixture.launcher.registrationPublished = make(chan struct{})
	fixture.launcher.returnRelease = make(chan struct{})
	fixture.runtime.renewals = make(chan time.Time, 32)
	fixture.runtime.closeStarted = make(chan struct{})
	fixture.runtime.closeRelease = make(chan struct{})
	worker := fixture.worker(t)
	type outcome struct {
		processed bool
		err       error
	}
	result := make(chan outcome, 1)
	go func() {
		processed, err := worker.ProcessNext(context.Background())
		result <- outcome{processed, err}
	}()

	<-fixture.launcher.launchStarted
	drainSignals(fixture.turn.heartbeatObserved)
	waitForSignals(t, fixture.turn.heartbeatObserved, 3, "heartbeats before MCP registration")
	if containsOperation(fixture.ops.list(), "mcp-renew") {
		t.Fatalf("operations before registration = %v, want no MCP renewal", fixture.ops.list())
	}
	close(fixture.launcher.registrationRelease)
	<-fixture.launcher.registrationPublished
	for range 3 {
		select {
		case expiry := <-fixture.runtime.renewals:
			if !expiry.Equal(fixture.turn.heartbeatExpiry) {
				t.Fatalf("MCP renewal expiry = %s, want durable heartbeat expiry %s", expiry, fixture.turn.heartbeatExpiry)
			}
		case <-time.After(2 * time.Second):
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
	drainSignals(fixture.turn.heartbeatObserved)
	renewalsAtClose := countOperation(fixture.ops.list(), "mcp-renew")
	waitForSignals(t, fixture.turn.heartbeatObserved, 3, "heartbeats after MCP close")
	if renewals := countOperation(fixture.ops.list(), "mcp-renew"); renewals != renewalsAtClose {
		t.Fatalf("MCP renewals after close = %d, want %d", renewals, renewalsAtClose)
	}
	close(fixture.runtime.closeRelease)
	if completed := <-result; completed.err != nil || !completed.processed {
		t.Fatalf("ProcessNext() = (%t, %v), want renewed success", completed.processed, completed.err)
	}
	if !containsInOrder(fixture.ops.list(), "heartbeat", "mcp-renew") {
		t.Fatalf("operations = %v, want a durable heartbeat before MCP renewal", fixture.ops.list())
	}
}

func TestExecutionWorkerOperationFenceLossOnlyCleansRuntime(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.turn.openErr = errLaunchFenceLost
	if _, err := fixture.processNext(t, context.Background()); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("ProcessNext() error = %v, want fence loss", err)
	}
	operations := fixture.ops.list()
	if !containsOperation(operations, "cleanup") || containsOperation(operations, "prompt") || containsOperation(operations, "close-admission") || containsOperation(operations, "publish") {
		t.Fatalf("operations after fence loss = %v", operations)
	}
}

func TestExecutionWorkerHandsAnyUnsettledMutationToRecovery(t *testing.T) {
	for _, state := range []mcp.MutationState{mcp.MutationUnknown, mcp.MutationReconciling} {
		t.Run(string(state), func(t *testing.T) {
			fixture := newWorkerFixture()
			fixture.turn.unsettled = []turnexecution.UnsettledMutation{{ID: "mutation", State: state}}
			processed, err := fixture.processNext(t, context.Background())
			if err != nil || !processed {
				t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
			}
			operations := fixture.ops.list()
			if !containsInOrder(operations, "list-unsettled", "cleanup", "recover") || containsOperation(operations, "terminal-capture") || containsOperation(operations, "publish") {
				t.Fatalf("recovery handoff operations = %v", operations)
			}
		})
	}
}

func TestExecutionWorkerWaitsForResidualInFlightMutationBeforePublishing(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.turn.unsettledResults = [][]turnexecution.UnsettledMutation{
		{{ID: "mutation", State: mcp.MutationInFlight}},
		{{ID: "mutation", State: mcp.MutationReserved}},
		nil,
	}
	if _, err := fixture.processNext(t, context.Background()); err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "list-unsettled") != 3 || countOperation(operations, "heartbeat") < 2 ||
		!containsInOrder(operations, "list-unsettled", "list-unsettled", "list-unsettled", "cleanup", "publish") || containsOperation(operations, "recover") {
		t.Fatalf("residual mutation wait operations = %v", operations)
	}
}

func TestExecutionWorkerCleanupFailureHandsZeroMutationTurnToRecovery(t *testing.T) {
	fixture := newWorkerFixture()
	cleanupErr := errors.New("Runtime Process removal unproven")
	fixture.runtime.cleanupResults = []error{cleanupErr, cleanupErr}
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 10 * time.Microsecond
	fixture.turn.recoveryResults = []error{context.DeadlineExceeded, nil}
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, cleanupErr) {
		t.Fatalf("ProcessNext() = (%t, %v), want controlled cleanup recovery", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "cleanup") != 2 || countOperation(operations, "recover") != 2 || countOperation(operations, "heartbeat") < 2 ||
		!containsInOrder(operations, "list-unsettled", "cleanup", "cleanup", "recover", "recover") {
		t.Fatalf("cleanup recovery operations = %v", operations)
	}
	if containsOperation(operations, "terminal-capture") || containsOperation(operations, "publish") || !fixture.turn.released {
		t.Fatalf("cleanup failure resolved evidence or published: %v", operations)
	}
}

func TestExecutionWorkerMissingCaptureStillPublishesWithoutWorkspaceEvidence(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.workspace.err = errors.New("capture unavailable " + launchCredential)
	processed, err := fixture.processNext(t, context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
	}
	if result := fixture.published(t); result.Capture != (execution.CaptureRef{}) || result.PromptResponse == nil {
		t.Fatalf("missing capture changed prompt evidence: %#v", result)
	}
	if !containsInOrder(fixture.ops.list(), "cleanup", "terminal-capture", "publish") {
		t.Fatalf("capture lookup before cleanup: %v", fixture.ops.list())
	}
}

func TestExecutionWorkerCaptureLookupFenceLossPreventsPublication(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.workspace.err = fmt.Errorf("terminal capture lookup: %w", execution.ErrAuthorityLost)
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("capture lookup fence loss = %t, %v", processed, err)
	}
	operations := fixture.ops.list()
	if !containsInOrder(operations, "cleanup", "terminal-capture") || containsOperation(operations, "publish") || containsOperation(operations, "recover") {
		t.Fatalf("capture lookup ignored fence loss: %v", operations)
	}
}

func TestExecutionWorkerCleanupRetryCanProveAbsenceAndPublish(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.runtime.cleanupResults = []error{errors.New("temporary Runtime Process cleanup failure"), nil}
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want publication after cleanup retry", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "cleanup") != 2 || containsOperation(operations, "recover") || !containsOperation(operations, "publish") {
		t.Fatalf("cleanup retry operations = %v", operations)
	}
}

func TestExecutionWorkerHeartbeatLossDuringDrainFencesFinalization(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.turn.heartbeatErrAfterOperation = "mcp-close"
	fixture.turn.heartbeatErr = errLaunchFenceLost
	fixture.runtime.drainWaits = 1
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("ProcessNext() = (%t, %v), want heartbeat fence loss", processed, err)
	}
	operations := fixture.ops.list()
	if !containsInOrder(operations, "close-admission", "mcp-close", "heartbeat", "cleanup") {
		t.Fatalf("drain fence-loss operations = %v", operations)
	}
	for _, forbidden := range []string{"list-unsettled", "recover", "publish"} {
		if containsOperation(operations, forbidden) {
			t.Fatalf("drain fence loss performed %s: %v", forbidden, operations)
		}
	}
}

func TestExecutionWorkerClassifiesPromptDeadlineAndCancellation(t *testing.T) {
	for _, test := range []struct {
		name      string
		configure func(*workerFixture)
		wantError error
		wantClass turnexecution.PromptErrorClassification
	}{
		{
			name: "deadline", wantError: context.DeadlineExceeded, wantClass: turnexecution.PromptErrorDeadline,
			configure: func(fixture *workerFixture) {
				fixture.config.TurnTimeout = time.Millisecond
				fixture.connection.prompt = waitForPromptCancellation
			},
		},
		{
			name: "cancellation", wantError: context.Canceled, wantClass: turnexecution.PromptErrorCancellation,
			configure: func(fixture *workerFixture) {
				fixture.connection.response, fixture.connection.err = agent.Outcome{Admitted: true, Status: agent.Unknown}, context.Canceled
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newWorkerFixture()
			test.configure(fixture)
			if _, err := fixture.processNext(t, context.Background()); !errors.Is(err, test.wantError) {
				t.Fatalf("ProcessNext() error = %v, want %v", err, test.wantError)
			}
			if result := fixture.published(t); result.PromptError != test.wantClass || result.PromptResponse != nil {
				t.Fatalf("published result = %#v, want %s", result, test.wantClass)
			}
		})
	}
}

func TestExecutionWorkerTurnDeadlineIncludesLaunchAndDoesNotAdmitPrompt(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.TurnTimeout = 40 * time.Millisecond
	fixture.launcher.delay = 100 * time.Millisecond
	processed, err := fixture.processNext(t, t.Context())
	if !processed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("launch exceeded Turn deadline: processed=%t err=%v", processed, err)
	}
	if result := fixture.published(t); containsOperation(fixture.ops.list(), "prompt") || result.PromptError != turnexecution.PromptErrorDeadline {
		t.Fatalf("deadline admitted prompt or did not publish a timeout: operations=%v result=%#v", fixture.ops.list(), result)
	}
}

func TestExecutionWorkerTreatsAbortedOutcomeAfterTurnDeadlineAsDeadline(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.TurnTimeout = time.Millisecond
	fixture.connection.prompt = func(ctx context.Context) (agent.Outcome, error) {
		<-ctx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Aborted}, nil
	}
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ProcessNext() = (%t, %v), want a published deadline", processed, err)
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorDeadline || result.PromptResponse != nil {
		t.Fatalf("deadline-induced agent abort = %#v, want a deadline error", result)
	}
}

func TestExecutionWorkerKeepsAnExplicitAbortedOutcome(t *testing.T) {
	fixture := newWorkerFixture()
	ctx, cancel := context.WithCancel(context.Background())
	fixture.connection.prompt = func(promptCtx context.Context) (agent.Outcome, error) {
		cancel()
		<-promptCtx.Done()
		return agent.Outcome{Admitted: true, Status: agent.Aborted}, nil
	}
	processed, err := fixture.processNext(t, ctx)
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want a published explicit cancellation", processed, err)
	}
	result := fixture.published(t)
	if result.PromptResponse == nil || *result.PromptResponse != (agent.Outcome{Admitted: true, Status: agent.Aborted}) || result.PromptError != "" {
		t.Fatalf("explicit agent abort = %#v, want the admitted aborted outcome", result)
	}
	if fixture.turn.closeStopReason != string(agent.Aborted) || !containsOperation(fixture.ops.list(), "mcp-drain") || containsOperation(fixture.ops.list(), "mcp-close") {
		t.Fatalf("cancelled Turn checkpoint %q with operations %v, want admitted mutations drained", fixture.turn.closeStopReason, fixture.ops.list())
	}
}

func TestExecutionWorkerFailedPromptEvidenceCheckpointPublishesNothing(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.connection.response = agent.Outcome{Admitted: true, Status: agent.Failed}
	fixture.turn.promptEvidenceErr = errors.New("temporary PostgreSQL failure")
	processed, err := fixture.processNext(t, context.Background())
	if err == nil || fixture.turn.published != nil {
		t.Fatalf("known failure after failed checkpoint = processed %t, error %v, published %#v", processed, err, fixture.turn.published)
	}
	if operations := fixture.ops.list(); countOperation(operations, "close-admission") != 3 || !containsOperation(operations, "cleanup") || containsOperation(operations, "recover") {
		t.Fatalf("operations = %v, want three bounded checkpoint attempts and runtime cleanup", operations)
	}
}

func TestExecutionWorkerOOMObservationDeadlineDoesNotReclassifyPromptCancellation(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.connection.err = context.Canceled
	fixture.runtime.oomObserveErr = context.DeadlineExceeded
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, context.Canceled) || fixture.turn.closeClassification != turnexecution.PromptErrorCancellation {
		t.Fatalf("cancelled prompt = processed %t, error %v, checkpoint %q", processed, err, fixture.turn.closeClassification)
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("cancelled agent prompt was reclassified by backend observation: %#v", result)
	}
}

func TestExecutionWorkerConfirmedOOMDoesNotOverrideExplicitPromptCancellation(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.connection.err = context.Canceled
	fixture.runtime.oomKilled = true
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) || fixture.turn.closeClassification != turnexecution.PromptErrorCancellation {
		t.Fatalf("cancelled prompt with OOM = processed %t, error %v, checkpoint %q", processed, err, fixture.turn.closeClassification)
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorCancellation || result.PromptDiagnostic != turnexecution.RuntimeOOMDiagnostic {
		t.Fatalf("published result = %#v, want cancellation with the OOM diagnostic", result)
	}
}

func TestExecutionWorkerClassifiesAProtocolFailureAsAnInvalidResponse(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.connection.err = fmt.Errorf("submit agent prompt: %w", agent.ErrProtocol)
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, agent.ErrProtocol) {
		t.Fatalf("ProcessNext() = (%t, %v), want rejected protocol response", processed, err)
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorInvalidResponse || result.PromptResponse != nil {
		t.Fatalf("protocol failure = %#v, want an invalid response", result)
	}
}

func TestExecutionWorkerReportsConfirmedOOMWithoutChangingFinalizationBarriers(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.runtime.oomKilled = true
	fixture.connection.response, fixture.connection.err = agent.Outcome{Admitted: true, Status: agent.Unknown}, io.EOF
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) {
		t.Fatalf("ProcessNext() = (%t, %v), want confirmed OOM", processed, err)
	}
	if result := fixture.published(t); result.PromptDiagnostic != turnexecution.RuntimeOOMDiagnostic || result.PromptError != turnexecution.PromptErrorFailure {
		t.Fatalf("published result = %#v, want the OOM diagnostic", result)
	}
	if !containsInOrder(fixture.ops.list(), "prompt", "close-admission", "mcp-close", "cleanup", "publish") {
		t.Fatalf("OOM finalization operations = %v", fixture.ops.list())
	}
}

func TestExecutionWorkerUsesOOMDiscoveredDuringCleanup(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.runtime.oomAfterCleanup = true
	fixture.connection.response, fixture.connection.err = agent.Outcome{Admitted: true, Status: agent.Unknown}, io.EOF
	processed, err := fixture.processNext(t, context.Background())
	if result := fixture.published(t); !processed || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) || result.PromptDiagnostic != turnexecution.RuntimeOOMDiagnostic {
		t.Fatalf("cleanup-discovered OOM = (%t, %v), diagnostic %q", processed, err, result.PromptDiagnostic)
	}
}

func TestExecutionWorkerPublishesParentCancellationWhileHeartbeatRemainsLive(t *testing.T) {
	fixture := newWorkerFixture()
	ctx, cancel := context.WithCancel(context.Background())
	fixture.connection.prompt = func(promptCtx context.Context) (agent.Outcome, error) {
		cancel()
		return waitForPromptCancellation(promptCtx)
	}
	if _, err := fixture.processNext(t, ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessNext() error = %v, want cancellation", err)
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published class = %s, want cancellation", result.PromptError)
	}
	if !containsInOrder(fixture.ops.list(), "prompt", "cleanup", "publish") {
		t.Fatalf("cancellation finalization operations = %v", fixture.ops.list())
	}
}

func TestExecutionWorkerParentCancellationStillDrainsBeforePublication(t *testing.T) {
	fixture := newWorkerFixture()
	ctx, cancel := context.WithCancel(context.Background())
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.runtime.drainWaits = 1
	fixture.connection.prompt = func(promptCtx context.Context) (agent.Outcome, error) {
		cancel()
		return waitForPromptCancellation(promptCtx)
	}
	processed, err := fixture.processNext(t, ctx)
	if !processed || !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessNext() = (%t, %v), want published parent cancellation", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "mcp-drain") != 2 || countOperation(operations, "heartbeat") < 2 ||
		!containsInOrder(operations, "prompt", "close-admission", "mcp-drain", "mcp-drain", "list-unsettled", "cleanup", "publish") {
		t.Fatalf("parent-cancelled drain operations = %v", operations)
	}
}

func TestExecutionWorkerRetriesDrainTimeoutUntilAdmittedMutationCompletes(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	fixture.runtime.drainWaits = 1
	if _, err := fixture.processNext(t, context.Background()); err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "mcp-close") != 2 ||
		!containsInOrder(operations, "close-admission", "mcp-close", "heartbeat", "mcp-close", "list-unsettled", "cleanup", "terminal-capture", "publish") {
		t.Fatalf("finalization operations = %v", operations)
	}
}

func TestExecutionWorkerUnresolvedDrainImmediatelyEntersControlledRecovery(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want controlled recovery", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "mcp-close") != 1 || !containsInOrder(operations, "close-admission", "mcp-close", "list-unsettled", "cleanup", "recover") ||
		containsOperation(operations, "publish") {
		t.Fatalf("unresolved drain operations = %v", operations)
	}
}

func TestExecutionWorkerRepairsTransientResidualMutationsBeforeRecovery(t *testing.T) {
	fixture := newWorkerFixture()
	transient := errors.New("temporary mutation finalization failure")
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	fixture.turn.unsettledResults = [][]turnexecution.UnsettledMutation{
		{{ID: "reserved", State: mcp.MutationReserved}, {ID: "in-flight", State: mcp.MutationInFlight}},
		{{ID: "reserved", State: mcp.MutationReserved}, {ID: "in-flight", State: mcp.MutationUnknown}},
	}
	fixture.turn.failMutationResults = []error{transient, nil}
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want repaired recovery", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "fail-mutation") != 2 || countOperation(operations, "mark-unknown") != 1 ||
		!containsInOrder(operations, "mcp-close", "list-unsettled", "fail-mutation", "mark-unknown", "list-unsettled", "fail-mutation", "cleanup", "recover") ||
		containsOperation(operations, "publish") {
		t.Fatalf("residual mutation repair operations = %v", operations)
	}
}

func TestExecutionWorkerRetriesTransientPublicationWithoutDuplicateResult(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.turn.publishResults = []error{errors.New("temporary publication failure"), nil}
	fixture.config.CleanupTimeout = time.Millisecond
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want publication after retry", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "publish") != 2 || containsOperation(operations, "recover") ||
		fixture.turn.publicationCommits != 1 || fixture.turn.publishBoundedCalls != 2 || !fixture.turn.released {
		t.Fatalf("transient publication operations = %v, commits %d, bounded calls %d", operations, fixture.turn.publicationCommits, fixture.turn.publishBoundedCalls)
	}
}

func TestExecutionWorkerExhaustedPublicationEntersControlledRecovery(t *testing.T) {
	fixture := newWorkerFixture()
	persistent := errors.New("persistent publication failure")
	fixture.turn.publishResults = []error{persistent, persistent, persistent}
	fixture.config.CleanupTimeout = time.Millisecond
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, persistent) {
		t.Fatalf("ProcessNext() = (%t, %v), want controlled publication recovery", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "publish") != 3 || countOperation(operations, "recover") != 1 || fixture.turn.publishBoundedCalls != 3 ||
		fixture.turn.recoveryCommits != 1 || fixture.turn.published != nil || !fixture.turn.heartbeatStopped() {
		t.Fatalf("exhausted publication operations = %v, recoveries %d", operations, fixture.turn.recoveryCommits)
	}
}

func TestExecutionWorkerRecognizesReleaseAfterAmbiguousPublicationCommit(t *testing.T) {
	fixture := newWorkerFixture()
	ambiguous := errors.New("publication response lost after commit")
	heartbeatAfterRelease := errors.New("heartbeat observed released authority")
	fixture.turn.publishResults = []error{ambiguous, ambiguous, ambiguous}
	fixture.turn.publishCommitOnError = true
	fixture.turn.recoveryResults = []error{errLaunchFenceLost}
	fixture.turn.heartbeatFailure = make(chan struct{})
	fixture.turn.heartbeatErrAfterOperation = "recover"
	fixture.turn.heartbeatErr = heartbeatAfterRelease
	fixture.config.CleanupTimeout = time.Millisecond
	fixture.config.HeartbeatInterval = 100 * time.Microsecond
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, ambiguous) || errors.Is(err, heartbeatAfterRelease) {
		t.Fatalf("ProcessNext() = (%t, %v), want a recognized ambiguous publication", processed, err)
	}
	operations := fixture.ops.list()
	if countOperation(operations, "publish") != 3 || countOperation(operations, "recover") != 1 ||
		fixture.turn.publicationCommits != 1 || fixture.turn.recoveryCommits != 0 || !fixture.turn.heartbeatStopped() {
		t.Fatalf("ambiguous publication operations = %v, commits %d, recoveries %d", operations, fixture.turn.publicationCommits, fixture.turn.recoveryCommits)
	}
}

// Publishing ends the lease as it commits, so a heartbeat beside it finds no
// lease. The store alone decides whether the result is published.
func TestExecutionWorkerLetsNoHeartbeatInterruptAPublication(t *testing.T) {
	brokenConnection := errors.New("connection broken")
	heartbeatErr := fmt.Errorf("heartbeat after the publication: %w", errLaunchFenceLost)
	for name, test := range map[string]struct {
		waitForHeartbeat bool
		results          []error
		commitOnError    bool
		wantErr          error
		wantPublications int
		wantCommits      int
	}{
		"answer after the heartbeat":            {waitForHeartbeat: true, wantPublications: 1, wantCommits: 1},
		"heartbeat before the next attempt":     {results: []error{brokenConnection}, commitOnError: true, wantPublications: 2, wantCommits: 1},
		"refusal after the lease was lost":      {waitForHeartbeat: true, results: []error{errLaunchFenceLost}, wantErr: errLaunchFenceLost, wantPublications: 1},
		"no answer from the store after a loss": {results: []error{brokenConnection, brokenConnection, brokenConnection}, wantErr: brokenConnection, wantPublications: 3},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fixture := newWorkerFixture()
				fixture.turn.publishResults = test.results
				fixture.turn.publishCommitOnError = test.commitOnError
				fixture.turn.publishWaitForHeartbeat = test.waitForHeartbeat
				fixture.turn.heartbeatFailure = make(chan struct{})
				fixture.turn.heartbeatErrAfterOperation = "publish"
				fixture.turn.heartbeatErr = heartbeatErr
				fixture.config.HeartbeatInterval = time.Millisecond
				processed, err := fixture.processNext(t, context.Background())
				if !processed || !errors.Is(err, test.wantErr) || errors.Is(err, heartbeatErr) {
					t.Errorf("ProcessNext() = (%t, %v), want error %v without the heartbeat's", processed, err, test.wantErr)
				}
				operations := fixture.ops.list()
				if countOperation(operations, "publish") != test.wantPublications || fixture.turn.publishBoundedCalls != test.wantPublications ||
					fixture.turn.publicationCommits != test.wantCommits || containsOperation(operations, "recover") || !fixture.turn.heartbeatStopped() {
					t.Errorf("publication operations = %v, commits %d, bounded calls %d", operations, fixture.turn.publicationCommits, fixture.turn.publishBoundedCalls)
				}
			})
		})
	}
}

func TestExecutionWorkerRepairsAmbiguousReservationAndReleasesConcurrencySlot(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	var first *workerTurn
	source := &workerRunSource{remaining: 2}
	source.newClaim = func(release func()) turnexecution.Claim {
		turn := newWorkerTurn(fixture.ops)
		turn.onRelease = release
		if first == nil {
			first = turn
			turn.unsettled = []turnexecution.UnsettledMutation{{ID: "ambiguous-reservation", State: mcp.MutationReserved}}
		}
		return turnexecution.Claim{Turn: turn, Application: fixture.application}
	}
	dependencies := fixture.dependencies()
	dependencies.Turns = source
	fixture.config.ConcurrencyLimit = 1
	worker, err := turnexecution.NewExecutionWorker(dependencies, fixture.config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	if processed, err := worker.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("first ProcessNext() = (%t, %v), want recovery", processed, err)
	}
	if active, _, _ := source.snapshot(); !slices.Equal(first.failedMutations, []string{"ambiguous-reservation"}) || active != 0 || first.recoveryCommits != 1 {
		t.Fatalf("failed residual mutations = %v, active Turns %d, want the reservation failed and the slot released", first.failedMutations, active)
	}
	if processed, err := worker.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("second ProcessNext() = (%t, %v), want the released slot to admit the next Turn", processed, err)
	}
}

func TestExecutionWorkerPersistentResidualRepairStopsOnlyAfterFenceLoss(t *testing.T) {
	fixture := newWorkerFixture()
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	fixture.connection.prompt = func(context.Context) (agent.Outcome, error) {
		cancelParent()
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, context.Canceled
	}
	fixture.runtime.drainResults = []error{mcp.ErrMutationDrainUnresolved}
	fixture.turn.unsettled = []turnexecution.UnsettledMutation{{ID: "in-flight", State: mcp.MutationInFlight}}
	fixture.turn.markUnknownErr = errors.New("persistent mutation storage failure")
	fixture.turn.heartbeatErrAfterOperation = "mark-unknown"
	fixture.turn.heartbeatErr = errLaunchFenceLost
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
		if !errors.Is(err, context.Canceled) || !errors.Is(err, execution.ErrAuthorityLost) {
			t.Fatalf("ProcessNext() error = %v, want parent cancellation and fence loss", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("persistent mutation repair did not stop after fence loss")
	}
	operations := fixture.ops.list()
	if countOperation(operations, "mark-unknown") == 0 || containsOperation(operations, "recover") || containsOperation(operations, "publish") {
		t.Fatalf("persistent repair operations = %v", operations)
	}
}

func TestExecutionWorkerLaunchesWithTheApplicationsPrerequisites(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.application.repository.DefaultRevision = strings.Repeat("c", 40)
	if _, err := fixture.processNext(t, context.Background()); err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	request := fixture.launcher.launched()
	if request.Repository != fixture.application.repository || !strings.Contains(string(request.ProviderCredentialJSON), launchProviderKey) {
		t.Fatalf("launch repository = %#v, want the application's prerequisites and the deployment provider credential", request.Repository)
	}
	if !slices.Equal(fixture.application.refreshed, []turnexecution.PromptRefresh{{DefaultRevision: strings.Repeat("c", 40)}}) {
		t.Fatalf("prompt refresh = %#v, want the prerequisite default revision", fixture.application.refreshed)
	}
	// Launch credentials never cross the published result: a result consumer
	// acquires current operation-scoped credentials itself.
	if rendered := fmt.Sprintf("%#v", fixture.published(t)); strings.Contains(rendered, launchCredential) || strings.Contains(rendered, launchProviderKey) {
		t.Fatalf("published result retains a launch credential: %s", rendered)
	}
}

func TestExecutionWorkerPublishesAPrerequisiteFailureWithoutLaunching(t *testing.T) {
	fixture := newWorkerFixture()
	failure := errors.New("GitHub App is not installed for repository acme/widgets")
	fixture.application.prerequisitesErr = failure
	processed, err := fixture.processNext(t, context.Background())
	if !processed || !errors.Is(err, failure) {
		t.Fatalf("ProcessNext() = (%t, %v), want the prerequisite failure", processed, err)
	}
	for _, forbidden := range []string{"launch", "open-admission", "prompt"} {
		if containsOperation(fixture.ops.list(), forbidden) {
			t.Fatalf("operations = %v, an unavailable prerequisite must not reach %s", fixture.ops.list(), forbidden)
		}
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorFailure || !strings.Contains(result.PromptDiagnostic, "GitHub App is not installed") {
		t.Fatalf("published result = %#v, want the classified prerequisite failure", result)
	}
}

func TestExecutionWorkerRedactsEveryPrerequisiteCredentialFromItsDiagnostic(t *testing.T) {
	fixture := newWorkerFixture()
	credentials := []string{"branch-phase-token", "recovery-phase-token", "launch-phase-token"}
	fixture.application.phaseCredentials = credentials
	fixture.connection.err = errors.New(strings.Join(append(slices.Clone(credentials), launchProviderKey), " "))
	processed, err := fixture.processNext(t, t.Context())
	if !processed || err == nil {
		t.Fatalf("ProcessNext() = (%t, %v), want a published failure", processed, err)
	}
	diagnostic := fixture.published(t).PromptDiagnostic
	for _, credential := range append(credentials, launchProviderKey) {
		if strings.Contains(err.Error(), credential) || strings.Contains(diagnostic, credential) {
			t.Fatalf("launch credential %q leaked into a failure diagnostic", credential)
		}
	}
	if !strings.Contains(diagnostic, "[REDACTED]") {
		t.Fatalf("redacted diagnostic = %q", diagnostic)
	}
}

func TestExecutionWorkerDeepCopiesAndRedactsProviderCredentials(t *testing.T) {
	fixture := newWorkerFixture()
	providerConfig := fixture.config.ProviderCredentialJSON
	if rendered := fmt.Sprint(fixture.config); rendered != "Agent Turn execution Worker config" {
		t.Fatalf("formatted execution Worker config = %q", rendered)
	}
	if rendered := fmt.Sprintf("%#v", fixture.config); rendered != "turnexecution.ExecutionWorkerConfig{<credentials redacted>}" {
		t.Fatalf("Go-formatted execution Worker config = %q", rendered)
	}
	worker := fixture.worker(t)
	if rendered := fmt.Sprint(worker); rendered != "Agent Turn execution Worker" {
		t.Fatalf("formatted execution Worker = %q", rendered)
	}
	if rendered := fmt.Sprintf("%#v", worker); rendered != "turnexecution.ExecutionWorker{<credentials redacted>}" {
		t.Fatalf("Go-formatted execution Worker = %q", rendered)
	}
	for index := range providerConfig {
		providerConfig[index] = 'x'
	}
	fixture.launcher.err = errors.New("failed with " + launchProviderKey + " and " + launchCredential)
	_, err := worker.ProcessNext(context.Background())
	if err == nil {
		t.Fatal("ProcessNext() error = nil")
	}
	diagnostic := fixture.published(t).PromptDiagnostic
	for _, secret := range []string{launchProviderKey, launchCredential} {
		if strings.Contains(err.Error(), secret) || strings.Contains(diagnostic, secret) {
			t.Fatalf("secret %q leaked in error %q or diagnostic %q", secret, err, diagnostic)
		}
	}
	if !strings.Contains(diagnostic, "[REDACTED]") {
		t.Fatalf("redacted diagnostic = %q", diagnostic)
	}
	if !strings.Contains(string(fixture.launcher.launched().ProviderCredentialJSON), launchProviderKey) {
		t.Fatal("launch provider credential did not use the constructor's private copy")
	}
}

func TestExecutionWorkerNoWorkDoesNothingElse(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.source.acquired = false
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || processed {
		t.Fatalf("ProcessNext() = (%t, %v), want idle", processed, err)
	}
	if got := fixture.ops.list(); !slices.Equal(got, []string{"claim"}) {
		t.Fatalf("operations = %v", got)
	}
	failure := errors.New("claim store unavailable")
	fixture.source.err = failure
	if processed, err := fixture.processNext(t, context.Background()); processed || !errors.Is(err, failure) {
		t.Fatalf("ProcessNext() after claim failure = (%t, %v)", processed, err)
	}
}

func TestExecutionWorkerRunReportsOnlyRedactedErrors(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.ConcurrencyLimit = 1
	fixture.launcher.err = errors.New("launch exposed " + launchProviderKey + " and " + launchCredential)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reported error
	fixture.config.OnError = func(err error) {
		reported = err
		cancel()
	}
	if err := fixture.worker(t).Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want cancellation", err)
	}
	if reported == nil || strings.Contains(reported.Error(), launchProviderKey) || strings.Contains(reported.Error(), launchCredential) {
		t.Fatalf("OnError received unsafe error: %v", reported)
	}
}

func TestExecutionWorkerRunExecutesTwoTurnsAtLimitTwo(t *testing.T) {
	fixture := newWorkerFixture()
	gate := newWorkerGate()
	fixture.application.gate = gate
	source := fixture.runSource(2)
	worker := fixture.runWorker(t, source, 2, "execution-worker")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- worker.Run(ctx) }()
	waitForSignals(t, gate.entered, 2, "two concurrent executions")
	if _, maxActive, _ := source.snapshot(); gate.maxConcurrentCalls() != 2 || maxActive != 2 {
		t.Fatalf("concurrency = prerequisites %d, durable Turns %d; want 2", gate.maxConcurrentCalls(), maxActive)
	}
	cancel()
	waitForRun(t, result, context.Canceled)
}

func TestExecutionWorkerRunLimitOneStaysSerial(t *testing.T) {
	fixture := newWorkerFixture()
	gate := newWorkerGate()
	fixture.application.gate = gate
	source := fixture.runSource(2)
	worker := fixture.runWorker(t, source, 1, "execution-worker")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- worker.Run(ctx) }()
	waitForSignals(t, gate.entered, 1, "the first execution")
	assertNoSignal(t, gate.entered)
	gate.release <- struct{}{}
	waitForSignals(t, gate.entered, 1, "the second execution")
	if _, maxActive, _ := source.snapshot(); gate.maxConcurrentCalls() != 1 || maxActive != 1 {
		t.Fatalf("concurrency = prerequisites %d, durable Turns %d; want 1", gate.maxConcurrentCalls(), maxActive)
	}
	cancel()
	waitForRun(t, result, context.Canceled)
}

func TestExecutionWorkerRunCancellationExitsEveryProcessingLoop(t *testing.T) {
	fixture := newWorkerFixture()
	source := blockingWorkerSource{entered: make(chan struct{}, 3), exited: make(chan struct{}, 3)}
	worker := fixture.runWorker(t, source, 3, "execution-worker")
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- worker.Run(ctx) }()
	waitForSignals(t, source.entered, 3, "three claim loops")
	cancel()
	waitForRun(t, result, context.Canceled)
	waitForSignals(t, source.exited, 3, "three exited claim loops")
}

func TestExecutionWorkerRunSharedSourceGloballyGovernsClaims(t *testing.T) {
	fixture := newWorkerFixture()
	gate := newWorkerGate()
	fixture.application.gate = gate
	source := fixture.runSource(4)
	first := fixture.runWorker(t, source, 2, "execution-worker-1")
	second := fixture.runWorker(t, source, 2, "execution-worker-2")
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan error, 2)
	go func() { results <- first.Run(ctx) }()
	go func() { results <- second.Run(ctx) }()
	waitForSignals(t, gate.entered, 2, "two shared executions")
	assertNoSignal(t, gate.entered)
	_, maxActive, limits := source.snapshot()
	if maxActive != 2 || len(limits) == 0 || slices.ContainsFunc(limits, func(limit int) bool { return limit != 2 }) {
		t.Fatalf("shared source max active = %d, claim limits = %v", maxActive, limits)
	}
	cancel()
	waitForRun(t, results, context.Canceled)
	waitForRun(t, results, context.Canceled)
}

func TestNewExecutionWorkerValidatesConfiguration(t *testing.T) {
	for name, mutate := range map[string]func(*turnexecution.ExecutionWorkerDependencies, *turnexecution.ExecutionWorkerConfig){
		"nil Turn source": func(deps *turnexecution.ExecutionWorkerDependencies, _ *turnexecution.ExecutionWorkerConfig) {
			deps.Turns = nil
		},
		"typed nil Turn source": func(deps *turnexecution.ExecutionWorkerDependencies, _ *turnexecution.ExecutionWorkerConfig) {
			deps.Turns = (*workerSource)(nil)
		},
		"nil launcher": func(deps *turnexecution.ExecutionWorkerDependencies, _ *turnexecution.ExecutionWorkerConfig) {
			deps.Launcher = nil
		},
		"nil workspace": func(deps *turnexecution.ExecutionWorkerDependencies, _ *turnexecution.ExecutionWorkerConfig) {
			deps.Workspace = nil
		},
		"empty owner": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ClaimOwner = " "
		},
		"padded owner": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ClaimOwner = " execution-worker"
		},
		"heartbeat not shorter": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.HeartbeatInterval = config.LeaseDuration
		},
		"zero timeout": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.TurnTimeout = 0
		},
		"sub-microsecond cleanup": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.CleanupTimeout = time.Nanosecond
		},
		"unbounded idle poll": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.IdlePollInterval = 366 * 24 * time.Hour
		},
		"zero concurrency": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ConcurrencyLimit = 0
		},
		"excessive concurrency": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ConcurrencyLimit = 10_001
		},
		"array provider": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ProviderCredentialJSON = json.RawMessage(`[]`)
		},
		"empty provider": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ProviderCredentialJSON = json.RawMessage(`{}`)
		},
		"malformed provider": func(_ *turnexecution.ExecutionWorkerDependencies, config *turnexecution.ExecutionWorkerConfig) {
			config.ProviderCredentialJSON = json.RawMessage(`{"test":{"apiKey":"` + launchProviderKey + `"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newWorkerFixture()
			dependencies := fixture.dependencies()
			mutate(&dependencies, &fixture.config)
			worker, err := turnexecution.NewExecutionWorker(dependencies, fixture.config)
			if worker != nil || !errors.Is(err, turnexecution.ErrInvalidExecutionWorker) {
				t.Fatalf("NewExecutionWorker() = (%#v, %v), want ErrInvalidExecutionWorker", worker, err)
			}
			if strings.Contains(err.Error(), launchProviderKey) {
				t.Fatalf("configuration error leaks the provider credential: %v", err)
			}
		})
	}
}

func TestNewExecutionWorkerAllowsTurnTimeoutLongerThanRenewableLease(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.config.LeaseDuration = 30 * time.Second
	fixture.config.HeartbeatInterval = 10 * time.Second
	fixture.config.TurnTimeout = 2 * time.Hour
	if _, err := turnexecution.NewExecutionWorker(fixture.dependencies(), fixture.config); err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
}

func TestExecutionWorkerPreservesNeutralPromptEndings(t *testing.T) {
	for _, tc := range []struct {
		name           string
		outcome        agent.Outcome
		preserved      bool
		classification turnexecution.PromptErrorClassification
	}{
		{"settled", agent.Outcome{Admitted: true, Status: agent.Completed}, true, ""},
		{"runtime limit", agent.Outcome{Admitted: true, Status: agent.Completed, LimitReached: true}, true, ""},
		{"abort", agent.Outcome{Admitted: true, Status: agent.Aborted}, true, ""},
		{"provider failure", agent.Outcome{Admitted: true, Status: agent.Failed}, false, turnexecution.PromptErrorFailure},
		{"subscription quota", agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "subscription_quota"}, false, turnexecution.PromptErrorSubscriptionQuota},
		{"subscription login", agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "subscription_auth"}, false, turnexecution.PromptErrorSubscriptionAuth},
		{"subscription configuration", agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "subscription_configuration"}, false, turnexecution.PromptErrorSubscriptionConfiguration},
		{"temporary subscription failure", agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "subscription_temporary"}, false, turnexecution.PromptErrorFailure},
		{"lost settlement", agent.Outcome{Admitted: true, Status: agent.Unknown}, false, turnexecution.PromptErrorFailure},
		{"rejected admission", agent.Outcome{Status: agent.Rejected}, false, turnexecution.PromptErrorFailure},
		{"admitted rejection", agent.Outcome{Admitted: true, Status: agent.Rejected}, false, turnexecution.PromptErrorFailure},
		{"unconfirmed completed admission", agent.Outcome{Status: agent.Completed}, false, turnexecution.PromptErrorFailure},
		{"unconfirmed aborted admission", agent.Outcome{Status: agent.Aborted}, false, turnexecution.PromptErrorFailure},
		{"unconfirmed unknown admission", agent.Outcome{Status: agent.Unknown}, false, turnexecution.PromptErrorFailure},
		{"invalid status", agent.Outcome{Admitted: true, Status: "unrecognized"}, false, turnexecution.PromptErrorInvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newWorkerFixture()
			fixture.connection.response = tc.outcome
			processed, err := fixture.processNext(t, t.Context())
			if !processed || fixture.connection.text != workerPromptContent {
				t.Fatal("neutral runtime did not receive the rendered prompt")
			}
			if tc.preserved != (err == nil) {
				t.Fatalf("ProcessNext() error = %v, preserved ending = %t", err, tc.preserved)
			}
			result := fixture.published(t)
			if result.PromptError != tc.classification {
				t.Fatalf("classification = %s, want %s", result.PromptError, tc.classification)
			}
			if !tc.preserved {
				if result.PromptResponse != nil {
					t.Fatal("an uncertain or failed ending became a completion")
				}
			} else if result.PromptResponse == nil || *result.PromptResponse != tc.outcome {
				t.Fatalf("ending = %+v, want %+v", result.PromptResponse, tc.outcome)
			}
			wantStop := ""
			switch {
			case tc.preserved && tc.outcome.LimitReached:
				wantStop = "limit_reached"
			case tc.preserved:
				wantStop = string(tc.outcome.Status)
			}
			if fixture.turn.closeStopReason != wantStop || fixture.turn.closeClassification != tc.classification {
				t.Fatalf("prompt evidence checkpoint = (%q, %q), want (%q, %q)", fixture.turn.closeStopReason, fixture.turn.closeClassification, wantStop, tc.classification)
			}
		})
	}
}

func TestSubscriptionTemporarySummaryRetainsObservationInsteadOfRuntimeRejection(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.connection.response = agent.Outcome{
		Admitted: true, Status: agent.Failed, FailureClass: "subscription_temporary",
		FailureDiagnostic: agent.ParseProviderDiagnostic([]byte(`{"stage":"provider_http","cause":"http","http_status":502,"code":"model_not_found"}`)),
	}
	if _, err := fixture.processNext(t, t.Context()); err == nil {
		t.Fatal("expected failure")
	}
	diagnostic := fixture.published(t).PromptDiagnostic
	for _, want := range []string{"subscription_temporary", "stage=provider_http", "http_status=502", "code=model_not_found"} {
		if !strings.Contains(diagnostic, want) {
			t.Errorf("missing %s: %s", want, diagnostic)
		}
	}
	if strings.Contains(diagnostic, "runtime rejected") {
		t.Fatalf("misleading rejection: %s", diagnostic)
	}
}

func TestSummaryProviderCategorySurvivesWithoutChangingFailureClassification(t *testing.T) {
	for _, category := range []string{"subscription_temporary", "subscription_quota", "subscription_auth", "subscription_configuration", "SENTINEL"} {
		t.Run(category, func(t *testing.T) {
			fixture := newWorkerFixture()
			diagnostic := agent.ParseProviderDiagnostic([]byte(`{"category":"` + category + `","stage":"provider_http","cause":"http","http_status":502,"code":"subscription_sharing_usage_unavailable"}`))
			fixture.connection.response = agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: "provider_failure", FailureDiagnostic: diagnostic}
			_, err := fixture.processNext(t, t.Context())
			result := fixture.published(t)
			if err == nil || result.PromptError != turnexecution.PromptErrorFailure || result.PromptProviderDiagnostic == nil {
				t.Fatalf("summary changed the failure classification: %v, %#v", err, result)
			}
			wants := []string{"provider_failure", "stage=provider_http", "cause=http", "http_status=502", "code=subscription_sharing_usage_unavailable"}
			if category != "SENTINEL" {
				wants = append(wants, "category="+category)
			}
			for _, want := range wants {
				if !strings.Contains(result.PromptDiagnostic, want) {
					t.Errorf("summary diagnostic lost %s: %s", want, result.PromptDiagnostic)
				}
			}
			if strings.Contains(result.PromptDiagnostic, "runtime rejected") || strings.Contains(result.PromptDiagnostic, "SENTINEL") {
				t.Errorf("misleading or unsafe diagnostic: %s", result.PromptDiagnostic)
			}
		})
	}
}

func TestSubscriptionAdmissionBlockPreventsRuntimeLaunch(t *testing.T) {
	for _, entitled := range []bool{true, false} {
		t.Run(fmt.Sprint(entitled), func(t *testing.T) {
			fixture := newWorkerFixture()
			fixture.application.description.ProviderAuthEntitled = entitled
			gate := &workerSubscription{err: providerauth.ErrQuota}
			fixture.subscription = gate
			processed, err := fixture.processNext(t, context.Background())
			if !entitled {
				if err != nil || gate.checks != 0 || fixture.launcher.launched() == nil {
					t.Fatalf("unentitled Turn = (%t, %v), subscription checks %d, want launch without a subscription check", processed, err, gate.checks)
				}
				return
			}
			if !processed || !errors.Is(err, providerauth.ErrQuota) || fixture.launcher.launched() != nil {
				t.Fatalf("blocked execution = (%t, %v), launched %t", processed, err, fixture.launcher.launched() != nil)
			}
			if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorSubscriptionQuota {
				t.Fatalf("admission lost the durable failure classification: %#v", result)
			}
		})
	}
}

func TestSubscriptionQuotaReportsReachTheOrchestratorGate(t *testing.T) {
	fixture := newWorkerFixture()
	fixture.application.description.ProviderAuthEntitled = true
	fixture.connection.response = agent.Outcome{Admitted: true, Status: agent.Failed, FailureClass: providerauth.QuotaFailure, FailureGeneration: "fixture-generation"}
	gate := &workerSubscription{}
	fixture.subscription = gate
	_, _ = fixture.processNext(t, context.Background())
	if !slices.Equal(gate.reports, []string{"fixture-generation/" + providerauth.QuotaFailure}) {
		t.Fatalf("subscription reports = %v, want the observed quota failure", gate.reports)
	}
	if result := fixture.published(t); result.PromptError != turnexecution.PromptErrorSubscriptionQuota {
		t.Fatalf("published class = %s, want subscription quota", result.PromptError)
	}
}

func TestExecutionWorkerCarriesAdmittedAbortDiagnostic(t *testing.T) {
	fixture := newWorkerFixture()
	diagnostic := agent.ParseProviderDiagnostic(json.RawMessage(`{"stage":"transport","cause":"timeout"}`))
	fixture.connection.response = agent.Outcome{Admitted: true, Status: agent.Aborted, FailureDiagnostic: diagnostic}
	processed, err := fixture.processNext(t, context.Background())
	if !processed || err != nil {
		t.Fatalf("ProcessNext() = (%t, %v), want a published abort", processed, err)
	}
	result := fixture.published(t)
	if result.PromptProviderDiagnostic == nil || result.PromptProviderDiagnostic.Cause != "timeout" ||
		result.PromptResponse == nil || result.PromptResponse.Status != agent.Aborted || result.PromptError != "" {
		t.Fatalf("lost admitted abort evidence: %+v", result)
	}
}

func workerSpanRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })
	return recorder
}

func TestExecutionOperationNestsLaunchAndCleanup(t *testing.T) {
	recorder := workerSpanRecorder(t)
	fixture := newWorkerFixture()
	if processed, err := fixture.processNext(t, context.Background()); err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
	}
	spans := recorder.Ended()
	if len(spans) != 3 {
		t.Fatalf("ended spans = %d, want launch, cleanup, and execution", len(spans))
	}
	launch, cleanup, execute := spans[0], spans[1], spans[2]
	if launch.Name() != string(telemetry.RuntimeProcessLaunch) || cleanup.Name() != string(telemetry.RuntimeProcessCleanup) ||
		execute.Name() != string(telemetry.AgentTurnExecute) || execute.Status().Code == codes.Error || execute.Parent().IsValid() {
		t.Fatalf("spans = %s, %s, %s with execution status %v", launch.Name(), cleanup.Name(), execute.Name(), execute.Status())
	}
	for _, child := range []sdktrace.ReadOnlySpan{launch, cleanup} {
		if child.Parent().SpanID() != execute.SpanContext().SpanID() {
			t.Fatalf("%s lost its execution parent", child.Name())
		}
	}
	attributes := spanAttributes(execute)
	if attributes["agent_turn_id"] != launchTurnID || attributes["role"] != "developer" {
		t.Fatalf("execution attributes = %v, want the Turn's and its description's attributes", attributes)
	}
	for _, span := range spans {
		for _, attr := range span.Attributes() {
			if strings.Contains(attr.Value.Emit(), "secret") {
				t.Fatalf("credential in %s attributes", span.Name())
			}
		}
	}
}

func TestUnresolvedExecutionReportsFailureAfterSuccessfulRecoveryHandoff(t *testing.T) {
	recorder := workerSpanRecorder(t)
	fixture := newWorkerFixture()
	fixture.turn.unsettled = []turnexecution.UnsettledMutation{{ID: "unresolved", State: mcp.MutationUnknown}}
	if _, err := fixture.processNext(t, context.Background()); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if execute := spans[len(spans)-1]; execute.Name() != string(telemetry.AgentTurnExecute) || execute.Status().Code != codes.Error {
		t.Fatalf("unresolved execution reported as successful: %s %v", execute.Name(), execute.Status())
	}
}

func TestEmptyExecutionPollProducesNoOperationSpan(t *testing.T) {
	recorder := workerSpanRecorder(t)
	fixture := newWorkerFixture()
	fixture.source.acquired = false
	processed, err := fixture.processNext(t, context.Background())
	if err != nil || processed || len(recorder.Started()) != 0 {
		t.Fatalf("empty poll produced telemetry: %v, %v", processed, err)
	}
}

func TestExecutionOperationRecordsOnlyThePreparedStepBudget(t *testing.T) {
	for _, prepared := range []string{"", "3"} {
		t.Run("budget "+prepared, func(t *testing.T) {
			recorder := workerSpanRecorder(t)
			fixture := newWorkerFixture()
			if prepared != "" {
				limit, err := stepbudget.Parse(prepared)
				if err != nil {
					t.Fatal(err)
				}
				fixture.runtime.stepBudget = &limit
			}
			if processed, err := fixture.processNext(t, context.Background()); err != nil || !processed {
				t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
			}
			recorded, found := "", false
			for _, span := range recorder.Ended() {
				if span.Name() == string(telemetry.AgentTurnExecute) {
					recorded, found = spanAttributes(span)["configured_step_budget"]
				}
			}
			if found != (prepared != "") || recorded != prepared {
				t.Fatalf("configured_step_budget = (%q, %t), want the prepared budget %q", recorded, found, prepared)
			}
		})
	}
}

// TestExecutionBudgetMetricsUseThePreparedStepBudgetWithoutRuntimeEvidence
// pins the prepared budget the worker hands to the Agent Turn observer: with
// no step-budget evidence from the runtime, only that budget determines the
// recorded budget mode and step limit.
func TestExecutionBudgetMetricsUseThePreparedStepBudgetWithoutRuntimeEvidence(t *testing.T) {
	for _, prepared := range []string{"", "3"} {
		t.Run("budget "+prepared, func(t *testing.T) {
			request := exportedExecutionMetrics(t, func() {
				fixture := newWorkerFixture()
				if prepared != "" {
					limit, err := stepbudget.Parse(prepared)
					if err != nil {
						t.Fatal(err)
					}
					fixture.runtime.stepBudget = &limit
				}
				if processed, err := fixture.processNext(t, context.Background()); err != nil || !processed {
					t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
				}
			})
			mode, stepLimit, stepLimitFound := "", float64(0), false
			for _, resource := range request.ResourceMetrics {
				for _, scope := range resource.ScopeMetrics {
					for _, metric := range scope.Metrics {
						switch metric.Name {
						case "omnigrex.agent_turn.budget_observations":
							for _, attr := range metric.GetSum().DataPoints[0].Attributes {
								if attr.Key == "budget_mode" {
									mode = attr.Value.GetStringValue()
								}
							}
						case "omnigrex.agent_turn.step_limit":
							stepLimit, stepLimitFound = metric.GetHistogram().DataPoints[0].GetSum(), true
						}
					}
				}
			}
			wantMode, wantLimit := "unknown", float64(0)
			if prepared != "" {
				wantMode, wantLimit = "finite", 3
			}
			if mode != wantMode || stepLimitFound != (prepared != "") || stepLimit != wantLimit {
				t.Fatalf("budget mode %q, step limit (%v, %t); want %q, %v", mode, stepLimit, stepLimitFound, wantMode, wantLimit)
			}
		})
	}
}

// exportedExecutionMetrics runs execute with OTLP metrics enabled and returns
// the metrics exported at shutdown.
func exportedExecutionMetrics(t *testing.T, execute func()) *collector.ExportMetricsServiceRequest {
	t.Helper()
	received := make(chan *collector.ExportMetricsServiceRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		request := new(collector.ExportMetricsServiceRequest)
		if err := proto.Unmarshal(body, request); err != nil {
			t.Error(err)
		}
		select {
		case received <- request:
		default:
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer server.Close()
	for _, key := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_METRICS_HEADERS", "OTEL_SDK_DISABLED"} {
		t.Setenv(key, "")
	}
	t.Setenv("OTEL_METRICS_EXPORTER", "otlp")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", server.URL+"/v1/metrics")
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "60000")
	previousMeter, previousTracer := otel.GetMeterProvider(), otel.GetTracerProvider()
	defer func() { otel.SetMeterProvider(previousMeter); otel.SetTracerProvider(previousTracer) }()
	shutdown, err := telemetry.Init(context.Background(), "worker-budget-test")
	if err != nil {
		t.Fatal(err)
	}
	execute()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-received:
		return request
	default:
		t.Fatal("no budget export")
		return nil
	}
}
