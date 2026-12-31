package turnexecution_test

// Unit tests of the Launcher and its RuntimeHandle. They drive the real
// Launcher through its neutral ports only: a fake Turn authority and
// application, a fake Runtime Profile resolver, workspace, capability
// lifecycle, execution backend, and agent adapter. Session coordination is
// the real session.RuntimeCoordinator over a fake TurnSession.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	piresources "github.com/jozala/omnigrex/agent/pi"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/environment"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
)

const (
	launchImage           = "registry.example/test-runtime@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	launchRevision        = "1111111111111111111111111111111111111111"
	launchAssignment      = "10000000-0000-4000-8000-000000000001"
	launchSession         = "20000000-0000-4000-8000-000000000001"
	launchTurnID          = "30000000-0000-4000-8000-000000000001"
	launchWorkflow        = "40000000-0000-4000-8000-000000000001"
	launchEpoch           = int64(7)
	launchControlRevision = int64(9)
	launchCredential      = "repository-secret"
	launchFreshCredential = "fresh-repository-secret"
	launchProviderKey     = "provider-secret"
	launchMCPSecret       = "mcp-secret"
	launchCapabilities    = `{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`
)

var errLaunchFenceLost = fmt.Errorf("fake Agent Turn fence lost: %w", execution.ErrAuthorityLost)

// recordedOperations is a concurrency-safe ordered operation log.
type recordedOperations struct {
	mutex  sync.Mutex
	values []string
}

// add records value and returns the operations up to it, so that what a fake decides
// by them holds for the recorded order.
func (operations *recordedOperations) add(value string) []string {
	operations.mutex.Lock()
	defer operations.mutex.Unlock()
	operations.values = append(operations.values, value)
	return slices.Clone(operations.values)
}

func (operations *recordedOperations) list() []string {
	operations.mutex.Lock()
	defer operations.mutex.Unlock()
	return slices.Clone(operations.values)
}

func (operations *recordedOperations) reset() {
	operations.mutex.Lock()
	defer operations.mutex.Unlock()
	operations.values = nil
}

func containsOperation(values []string, target string) bool { return slices.Contains(values, target) }

func countOperation(values []string, target string) int {
	count := 0
	for _, value := range values {
		if value == target {
			count++
		}
	}
	return count
}

// containsInOrder reports whether sequence occurs in values as a subsequence.
func containsInOrder(values []string, sequence ...string) bool {
	index := 0
	for _, value := range values {
		if index < len(sequence) && value == sequence[index] {
			index++
		}
	}
	return index == len(sequence)
}

// launchTurn is the fake LaunchAuthority of one claimed Turn.
type launchTurn struct {
	ops         *recordedOperations
	application *launchApplication
	authority   execution.TurnAuthority
	expiration  time.Time
	state       execution.StateRef

	mutex                  sync.Mutex
	validateResults        []error
	validateErr            error
	refreshErr             error
	withFenceErr           error
	withFenceAttempted     chan struct{}
	attemptOnce            sync.Once
	fence                  sync.Mutex
	inCleanupFence         bool
	oomRecordErr           error
	oomResource            string
	oomExitCode            int
	unpromptedCleanupErr   error
	unpromptedCleanupCalls int
	sessionKey             execution.Key
	sessionState           execution.StateRef
	sessionAuthorityLost   bool
}

func (turn *launchTurn) Authority() execution.TurnAuthority { return turn.authority }

func (turn *launchTurn) Validate(context.Context) error {
	turn.ops.add("fence")
	turn.mutex.Lock()
	defer turn.mutex.Unlock()
	if len(turn.validateResults) != 0 {
		err := turn.validateResults[0]
		turn.validateResults = turn.validateResults[1:]
		return err
	}
	return turn.validateErr
}

func (turn *launchTurn) Correlation() session.Correlation {
	return session.Correlation{WorkflowID: launchWorkflow}
}

func (turn *launchTurn) Refresh(_ context.Context, extension time.Duration) (time.Time, error) {
	turn.ops.add("refresh")
	if turn.refreshErr != nil {
		return time.Time{}, turn.refreshErr
	}
	return turn.expiration.Add(extension), nil
}

func (turn *launchTurn) WithFence(ctx context.Context, operation func(context.Context) error) error {
	turn.ops.add("turn-fence")
	if turn.withFenceAttempted != nil {
		turn.attemptOnce.Do(func() { close(turn.withFenceAttempted) })
	}
	turn.fence.Lock()
	defer turn.fence.Unlock()
	if turn.withFenceErr != nil {
		return turn.withFenceErr
	}
	return operation(ctx)
}

func (turn *launchTurn) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	turn.inCleanupFence = true
	defer func() { turn.inCleanupFence = false }()
	return turn.WithFence(ctx, operation)
}

// acquireRecoveryLock models a recovery transaction that conflicts with the
// Turn fence.
func (turn *launchTurn) acquireRecoveryLock(attempted, acquired chan<- struct{}) {
	close(attempted)
	turn.fence.Lock()
	close(acquired)
	turn.fence.Unlock()
}

func (turn *launchTurn) State(context.Context) (execution.StateRef, error) { return turn.state, nil }

func (turn *launchTurn) MarkStateInitialized(context.Context, execution.StateRef) error { return nil }

func (turn *launchTurn) Ledger() execution.Ledger { return nil }

func (turn *launchTurn) Session(key execution.Key) (session.TurnSession, error) {
	turn.sessionKey = key
	return &launchTurnSession{turn: turn, authority: execution.TurnAuthority{Key: key, ControlRevision: turn.authority.ControlRevision}}, nil
}

func (turn *launchTurn) RecordRuntimeOOM(_ context.Context, resource string, exitCode int) error {
	turn.ops.add("oom-record")
	if turn.oomRecordErr == nil {
		turn.oomResource, turn.oomExitCode = resource, exitCode
	}
	return turn.oomRecordErr
}

func (turn *launchTurn) RecordUnpromptedCleanup(ctx context.Context) error {
	return turn.WithCleanupFence(ctx, func(context.Context) error {
		turn.ops.add("unprompted-cleanup")
		turn.unpromptedCleanupCalls++
		return turn.unpromptedCleanupErr
	})
}

// launchTurnSession is the fake durable Session bound to the launched Turn.
type launchTurnSession struct {
	turn      *launchTurn
	authority execution.TurnAuthority
}

func (s *launchTurnSession) Authority() execution.TurnAuthority { return s.authority }
func (s *launchTurnSession) Validate(context.Context) error     { return s.authorityErr() }

func (s *launchTurnSession) authorityErr() error {
	if s.turn.sessionAuthorityLost {
		return errLaunchFenceLost
	}
	return nil
}

func (s *launchTurnSession) ReserveRuntime(context.Context) (session.Record, error) {
	record := s.turn.application.currentSession()
	if record.RuntimeSessionID == "" {
		record.RuntimeSessionID = record.ID
	}
	return record, nil
}

func (s *launchTurnSession) BindRuntime(_ context.Context, ready agent.Ready) (session.Record, error) {
	s.turn.ops.add("session-bind")
	record := s.turn.application.currentSession()
	record.RuntimeSessionID, record.RuntimeCapabilities, record.Status = ready.RuntimeSessionID, ready.Capabilities, session.StatusActive
	return record, nil
}

func (s *launchTurnSession) MarkStateInitialized(_ context.Context, ref execution.StateRef) error {
	s.turn.sessionState = ref
	return nil
}

func (s *launchTurnSession) ValidatePromptFence(context.Context, string) error {
	return s.authorityErr()
}

// launchApplication is the fake trusted application of the launched Turn.
type launchApplication struct {
	ops       *recordedOperations
	hooks     *launchHooks
	key       execution.Key
	runtime   runtimeprofile.Binding
	launchErr error
	noHooks   bool

	mutex             sync.Mutex
	session           session.Record
	sessionRuntime    *runtimeprofile.Binding
	turnConfiguration json.RawMessage
	discardWorkspace  bool
	currentErr        error
}

func (application *launchApplication) currentSession() session.Record {
	application.mutex.Lock()
	defer application.mutex.Unlock()
	return application.session
}

func (application *launchApplication) setSession(update func(*session.Record)) {
	application.mutex.Lock()
	defer application.mutex.Unlock()
	update(&application.session)
}

func (application *launchApplication) Launch(context.Context) (turnexecution.LaunchIntent, error) {
	application.ops.add("launch-intent")
	if application.launchErr != nil {
		return turnexecution.LaunchIntent{}, application.launchErr
	}
	sessionRuntime := application.runtime
	if application.sessionRuntime != nil {
		sessionRuntime = *application.sessionRuntime
	}
	intent := turnexecution.LaunchIntent{
		Key: application.key, Runtime: application.runtime, SessionRuntime: sessionRuntime,
		Session: application.currentSession(), TurnConfiguration: application.turnConfiguration,
		DiscardWorkspace: application.discardWorkspace, Hooks: application.hooks,
	}
	if application.noHooks {
		intent.Hooks = nil
	}
	return intent, nil
}

func (application *launchApplication) CurrentSession(context.Context) (session.Record, error) {
	application.ops.add("current-session")
	return application.currentSession(), application.currentErr
}

// launchHooks are the fake trusted launch hooks.
type launchHooks struct {
	ops          *recordedOperations
	registration mcp.Registration
	grant        []string

	checkoutRevision string
	registered       time.Time
	registerErr      error
	credential       string
	credentialErr    error
	credentialCalls  int
	materialized     turnexecution.LaunchMaterialization
	materializeErr   error
	tools            func([]string) []string
}

func (hooks *launchHooks) Checkout(repository turnexecution.Repository) (string, error) {
	hooks.ops.add("checkout")
	if hooks.checkoutRevision != "" {
		return hooks.checkoutRevision, nil
	}
	return repository.DefaultRevision, nil
}

func (hooks *launchHooks) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	hooks.ops.add("mcp-register")
	hooks.registered = expiresAt
	return turnexecution.CapabilityRegistration{Registration: hooks.registration, Grant: slices.Clone(hooks.grant)}, hooks.registerErr
}

func (hooks *launchHooks) RepositoryCredential(context.Context) (string, error) {
	hooks.ops.add("repository-credential")
	hooks.credentialCalls++
	return hooks.credential, hooks.credentialErr
}

func (hooks *launchHooks) Materialize(_ context.Context, materialization turnexecution.LaunchMaterialization) (turnlaunch.Inputs, error) {
	hooks.ops.add("materialize")
	hooks.materialized = materialization
	if hooks.materializeErr != nil {
		return turnlaunch.Inputs{}, hooks.materializeErr
	}
	tools := slices.Clone(materialization.Grant)
	if hooks.tools != nil {
		tools = hooks.tools(tools)
	}
	return turnlaunch.Inputs{
		StepBudget: materialization.StepBudget, Selection: agent.ModelSelection{Model: "test/model"},
		Tools: []string{"read", "edit"}, Instructions: "CHECKED_GUIDANCE", MCPTools: tools,
	}, nil
}

type launchRegistry struct {
	ops     *recordedOperations
	resolve func(runtimeprofile.Binding) (runtimeprofile.Profile, error)
}

func (registry *launchRegistry) ResolveBinding(binding runtimeprofile.Binding) (runtimeprofile.Profile, error) {
	registry.ops.add("profile")
	return registry.resolve(binding)
}

// launchWorkspace is the fake RuntimeWorkspace.
type launchWorkspace struct {
	ops *recordedOperations

	checkout        workspace.Checkout
	preparationKey  execution.Key
	requireFence    bool
	prepareRef      *execution.WorkspaceRef
	captureErr      error
	captureRef      execution.CaptureRef
	captureHook     func(context.Context) error
	captureRequests []execution.CaptureRequest
	pathsPrepared   int
	cleanedTurnID   string
	discardErr      error
	discardedRef    execution.WorkspaceRef
	discards        int
}

func (lifecycle *launchWorkspace) WithParticipantStorageWriter(ctx context.Context, _ string, operation func(context.Context) error) error {
	return operation(ctx)
}

func (lifecycle *launchWorkspace) Prepare(ctx context.Context, preparation workspace.Preparation) (execution.WorkspaceRef, error) {
	lifecycle.ops.add("workspace")
	lifecycle.checkout = preparation.Checkout
	lifecycle.preparationKey = preparation.Key
	if lifecycle.requireFence {
		if preparation.Checkout.Fence == nil {
			return execution.WorkspaceRef{}, errors.New("workspace promotion is not fenced")
		}
		if err := preparation.Checkout.Fence(ctx, func(context.Context) error { return nil }); err != nil {
			return execution.WorkspaceRef{}, err
		}
	}
	if lifecycle.prepareRef != nil {
		return *lifecycle.prepareRef, nil
	}
	return execution.WorkspaceRef{Key: preparation.Key, Seed: strings.ToLower(preparation.Checkout.Revision)}, nil
}

func (lifecycle *launchWorkspace) Capture(ctx context.Context, request execution.CaptureRequest) (execution.CaptureRef, error) {
	lifecycle.ops.add("workspace-capture")
	lifecycle.captureRequests = append(lifecycle.captureRequests, request)
	if lifecycle.captureHook != nil {
		if err := lifecycle.captureHook(ctx); err != nil {
			return execution.CaptureRef{}, err
		}
	}
	if lifecycle.captureErr != nil {
		return execution.CaptureRef{}, lifecycle.captureErr
	}
	if lifecycle.captureRef != (execution.CaptureRef{}) {
		return lifecycle.captureRef, nil
	}
	return execution.CaptureRef{Request: request, SHA256: strings.Repeat("a", 64)}, nil
}

func (lifecycle *launchWorkspace) PrepareTurnPaths(ctx context.Context, _, turnID string, configuration turnconfig.Configuration, fence workspace.WorkspaceFence) (map[string]string, error) {
	lifecycle.pathsPrepared++
	if len(configuration.Directories) != 0 {
		if err := fence(ctx, func(context.Context) error { return nil }); err != nil {
			return nil, err
		}
	}
	values := make(map[string]string, len(configuration.Environment))
	for name, directory := range configuration.Environment {
		lifecycle := configuration.Directories[directory]
		prefix := "/tool-data/" + string(lifecycle) + "/"
		if lifecycle == turnconfig.Turn {
			prefix += turnID + "/"
		}
		values[name] = prefix + directory
	}
	return values, nil
}

func (lifecycle *launchWorkspace) CleanupTurnPaths(ctx context.Context, _, turnID string, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error {
		lifecycle.ops.add("scratch-cleanup")
		lifecycle.cleanedTurnID = turnID
		return nil
	})
}

func (lifecycle *launchWorkspace) Discard(ctx context.Context, ref execution.WorkspaceRef, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error {
		lifecycle.ops.add("workspace-discard")
		lifecycle.discards++
		lifecycle.discardedRef = ref
		return lifecycle.discardErr
	})
}

// launchGateway is the fake CapabilityLifecycle.
type launchGateway struct {
	ops *recordedOperations

	mutex        sync.Mutex
	renewals     []time.Time
	revoked      int
	drained      int
	kept         int
	drainErr     error
	drainWait    bool
	drainStarted chan struct{}
	drainRelease chan struct{}
}

func (gateway *launchGateway) Renew(_ mcp.Registration, expiresAt time.Time) bool {
	gateway.ops.add("mcp-renew")
	gateway.mutex.Lock()
	defer gateway.mutex.Unlock()
	gateway.renewals = append(gateway.renewals, expiresAt)
	return true
}

func (gateway *launchGateway) renewed() []time.Time {
	gateway.mutex.Lock()
	defer gateway.mutex.Unlock()
	return slices.Clone(gateway.renewals)
}

func (gateway *launchGateway) Revoke(mcp.Registration) bool {
	gateway.ops.add("mcp-revoke")
	gateway.mutex.Lock()
	defer gateway.mutex.Unlock()
	gateway.revoked++
	return true
}

func (gateway *launchGateway) Drain(ctx context.Context, _ mcp.Registration) error {
	gateway.ops.add("mcp-drain")
	gateway.mutex.Lock()
	gateway.kept++
	gateway.mutex.Unlock()
	return gateway.drainResult(ctx)
}

func (gateway *launchGateway) CloseAndDrain(ctx context.Context, _ mcp.Registration) error {
	gateway.ops.add("mcp-close-and-drain")
	gateway.mutex.Lock()
	gateway.drained++
	gateway.mutex.Unlock()
	return gateway.drainResult(ctx)
}

func (gateway *launchGateway) drainResult(ctx context.Context) error {
	if gateway.drainStarted != nil {
		close(gateway.drainStarted)
	}
	if gateway.drainRelease != nil {
		select {
		case <-gateway.drainRelease:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if gateway.drainWait {
		<-ctx.Done()
		return ctx.Err()
	}
	return gateway.drainErr
}

// launchEngineFactory is the fake execution backend.
type launchEngineFactory struct {
	ops          *recordedOperations
	newErr       error
	unsupported  map[execution.Requirement]bool
	requirements [][]execution.Requirement
	spec         execution.Request
	engine       launchEngine
}

func (factory *launchEngineFactory) CheckRequirements(requirements []execution.Requirement) error {
	factory.ops.add("requirements")
	factory.requirements = append(factory.requirements, slices.Clone(requirements))
	for _, requirement := range requirements {
		if factory.unsupported[requirement] {
			return fmt.Errorf("%w: %s", execution.ErrUnsupportedRequirement, requirement)
		}
	}
	return nil
}

func (factory *launchEngineFactory) New(spec execution.Request, _ execution.Ledger) (execution.Engine, error) {
	factory.ops.add("engine-new")
	factory.spec = spec
	factory.engine.ops = factory.ops
	factory.engine.process.ops = factory.ops
	if factory.engine.process.transport == nil {
		factory.engine.process.transport = launchTransport{}
	}
	return &factory.engine, factory.newErr
}

type launchEngine struct {
	stderr               io.Writer
	ops                  *recordedOperations
	process              launchProcess
	createErr            error
	createWithoutProcess bool
	closed               int
	closeErr             error
	absenceCalls         int
}

func (engine *launchEngine) Create(_ context.Context, _ execution.Request, stderr io.Writer) (execution.Process, error) {
	engine.stderr = stderr
	engine.ops.add("process-create")
	if engine.createWithoutProcess {
		return nil, engine.createErr
	}
	return &engine.process, engine.createErr
}

func (engine *launchEngine) EnsureAbsent(context.Context) error {
	engine.ops.add("engine-ensure-absent")
	engine.absenceCalls++
	return nil
}

func (engine *launchEngine) Close() error {
	engine.ops.add("engine-close")
	engine.closed++
	return engine.closeErr
}

type launchProcess struct {
	ops              *recordedOperations
	transport        io.ReadWriteCloser
	started          int
	startErr         error
	startEntered     chan<- struct{}
	releaseStart     <-chan struct{}
	stopped          int
	stopErr          error
	stopContextErr   error
	removed          int
	removeErr        error
	removeContextErr error
	exitObservation  execution.ExitObservation
	observeResults   []execution.ExitObservation
}

func (process *launchProcess) Start(context.Context) error {
	process.ops.add("process-start")
	process.started++
	if process.startEntered != nil {
		close(process.startEntered)
	}
	if process.releaseStart != nil {
		<-process.releaseStart
	}
	return process.startErr
}

func (process *launchProcess) Transport() io.ReadWriteCloser { return process.transport }

func (process *launchProcess) ObserveExit(context.Context) (execution.ExitObservation, error) {
	if len(process.observeResults) != 0 {
		result := process.observeResults[0]
		process.observeResults = process.observeResults[1:]
		return result, nil
	}
	return process.exitObservation, nil
}

func (process *launchProcess) Stop(ctx context.Context, _ time.Duration) error {
	process.ops.add("process-stop")
	process.stopped++
	process.stopContextErr = ctx.Err()
	return process.stopErr
}

func (process *launchProcess) Remove(ctx context.Context) error {
	process.ops.add("process-remove")
	process.removed++
	process.removeContextErr = ctx.Err()
	return process.removeErr
}

type launchTransport struct{}

func (launchTransport) Read([]byte) (int, error)       { return 0, io.EOF }
func (launchTransport) Write(data []byte) (int, error) { return len(data), nil }
func (launchTransport) Close() error                   { return nil }

// launchAdapter is the fake TurnAdapter; its connection is the fake agent.
type launchAdapter struct {
	ops         *recordedOperations
	connection  *launchConnection
	prepareErr  error
	prepareHook func()

	built       runtimeprofile.Profile
	builtTools  map[string]string
	builtFlow   string
	builtMemory int64
	preparation turnlaunch.Preparation
	identity    agent.SessionIdentity
}

func (adapter *launchAdapter) BuildProcess(profile runtimeprofile.Profile, key execution.Key, workflowID string, memoryBytes int64, tools map[string]string) (execution.Request, error) {
	adapter.ops.add("build-process")
	adapter.built, adapter.builtFlow, adapter.builtMemory = profile, workflowID, memoryBytes
	adapter.builtTools = make(map[string]string, len(tools))
	environment := []string{"PATH=/usr/bin"}
	for name, value := range tools {
		adapter.builtTools[name] = value
		environment = append(environment, name+"="+value)
	}
	slices.Sort(environment)
	return execution.Request{Key: key, Image: profile.Contract().Image, MemoryBytes: memoryBytes, PIDsLimit: 64, Environment: environment}, nil
}

func (adapter *launchAdapter) Configure(_ context.Context, preparation turnlaunch.Preparation) (agent.Connect, error) {
	adapter.ops.add("session-prepare")
	adapter.preparation = preparation
	if adapter.prepareHook != nil {
		adapter.prepareHook()
	}
	adapter.connection.prepareErr = adapter.prepareErr
	return func(_ context.Context, identity agent.SessionIdentity) (agent.Connection, error) {
		adapter.identity = identity
		adapter.connection.runtimeSessionID = identity.RuntimeSessionID
		return adapter.connection, nil
	}, nil
}

type launchConnection struct {
	ops              *recordedOperations
	runtimeSessionID string
	prepareErr       error
	closeErr         error
	closed           int
	prompts          int
}

func (connection *launchConnection) Prepare(context.Context) (agent.Ready, error) {
	if connection.prepareErr != nil {
		return agent.Ready{}, connection.prepareErr
	}
	return agent.Ready{RuntimeSessionID: connection.runtimeSessionID, Capabilities: json.RawMessage(launchCapabilities)}, nil
}

func (connection *launchConnection) PreparedSessionID() string { return connection.runtimeSessionID }

func (*launchConnection) Replay(_ context.Context, cursor agent.HistoryCursor, _ agentevent.Sink) (agent.HistoryCursor, error) {
	return cursor, nil
}

func (*launchConnection) SetAgentEventContext(agentevent.Context) {}

func (connection *launchConnection) Prompt(context.Context, string, agentevent.Sink) (agent.Outcome, error) {
	connection.prompts++
	return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
}

func (*launchConnection) Cancel(context.Context) error { return nil }

func (connection *launchConnection) Close() error {
	connection.ops.add("agent-close")
	connection.closed++
	return connection.closeErr
}

type launchRetainedState struct{ ensured []execution.StateRef }

func (states *launchRetainedState) Ensure(_ context.Context, ref execution.StateRef) error {
	if err := ref.Validate(); err != nil {
		return err
	}
	states.ensured = append(states.ensured, ref)
	return nil
}

func (*launchRetainedState) Inspect(context.Context, execution.StateRef) error { return nil }
func (*launchRetainedState) Collect(context.Context, execution.StateRef) error { return nil }

// launchFixture composes the fakes around one claimed Turn.
type launchFixture struct {
	t           *testing.T
	ops         *recordedOperations
	profile     runtimeprofile.Profile
	key         execution.Key
	turn        *launchTurn
	application *launchApplication
	hooks       *launchHooks
	registry    *launchRegistry
	workspace   *launchWorkspace
	gateway     *launchGateway
	factory     *launchEngineFactory
	adapter     *launchAdapter
	connection  *launchConnection
	states      *launchRetainedState
	allowlist   []string
	renewal     turnexecution.MCPRenewal
	request     turnexecution.LaunchRequest
}

func launchPiProfile(t *testing.T, image string) runtimeprofile.Profile {
	t.Helper()
	profile, err := runtimeprofile.NewPiV2(image, runtimeprofile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatalf("NewPiV2() error = %v", err)
	}
	return profile
}

func newLaunchFixture(t *testing.T) *launchFixture {
	t.Helper()
	return newLaunchFixtureWithProfile(t, launchPiProfile(t, launchImage))
}

func newLaunchFixtureWithProfile(t *testing.T, profile runtimeprofile.Profile) *launchFixture {
	t.Helper()
	ops := &recordedOperations{}
	contract := profile.Contract()
	key := execution.Key{
		AssignmentID: launchAssignment, AgentSessionID: launchSession, AgentTurnID: launchTurnID, ExecutionEpoch: launchEpoch,
		RuntimeProfileName: contract.Name, RuntimeProfileVersion: contract.Version,
	}
	turn := &launchTurn{
		ops: ops, authority: execution.TurnAuthority{Key: key, ControlRevision: launchControlRevision},
		expiration: time.Date(2026, 9, 3, 12, 1, 0, 0, time.UTC),
		state: execution.StateRef{
			ID: launchAssignment, ParticipantID: launchAssignment, SessionID: launchSession,
			Backend: execution.BackendBinding{Family: "test", Version: 1, Namespace: "launcher-test"}, Format: "pi-session/v3",
			RuntimeProfileSHA256: profile.ContentSHA256(), Image: contract.Image,
		},
	}
	hooks := &launchHooks{
		ops: ops, credential: launchFreshCredential, grant: []string{"counter_increment", "counter_read"},
		registration: mcp.Registration{Server: agent.MCPEndpoint{
			Name: "omnigrex", URL: "http://mcp:8080/mcp", Headers: []agent.Header{{Name: "Authorization", Value: "Bearer " + launchMCPSecret}},
		}},
	}
	application := &launchApplication{
		ops: ops, hooks: hooks, key: key, runtime: profile.Binding(),
		session: session.Record{
			ID: launchSession, ParticipantID: launchAssignment,
			RuntimeProfileContentSHA256: profile.ContentSHA256(), RuntimeImageDigest: contract.Image,
			Status: session.StatusCreating, ControlOwner: session.ControlAutomation,
			ControlRevision: launchControlRevision, NextExecutionEpoch: launchEpoch + 1,
		},
	}
	turn.application = application
	connection := &launchConnection{ops: ops}
	fixture := &launchFixture{
		t: t, ops: ops, profile: profile, key: key, turn: turn, application: application, hooks: hooks,
		registry: &launchRegistry{ops: ops, resolve: func(binding runtimeprofile.Binding) (runtimeprofile.Profile, error) {
			if binding.Name != contract.Name || binding.Version != contract.Version {
				return runtimeprofile.Profile{}, fmt.Errorf("unknown Runtime Profile binding %#v", binding)
			}
			return profile, nil
		}},
		workspace:  &launchWorkspace{ops: ops},
		gateway:    &launchGateway{ops: ops},
		factory:    &launchEngineFactory{ops: ops},
		adapter:    &launchAdapter{ops: ops, connection: connection},
		connection: connection,
		states:     &launchRetainedState{},
		allowlist:  []string{"TMPDIR"},
	}
	fixture.request = turnexecution.LaunchRequest{
		Turn: turn, Application: application, LeaseDuration: time.Minute,
		Repository: turnexecution.Repository{
			URL: "https://git.example.test/acme/widgets.git", Credential: launchCredential,
			DefaultBranch: "trunk", DefaultRevision: launchRevision, InitialBranch: "feature",
		},
		ProviderCredentialJSON: json.RawMessage(`{"test":{"apiKey":"` + launchProviderKey + `"}}`),
		PublishMCPRenewal: func(renewal turnexecution.MCPRenewal) {
			if !containsOperation(ops.list(), "mcp-register") {
				t.Error("MCP renewal published before registration")
			}
			fixture.renewal = renewal
		},
	}
	return fixture
}

func (fixture *launchFixture) config() turnexecution.LauncherConfig {
	return turnexecution.LauncherConfig{
		Registry: fixture.registry, Workspace: fixture.workspace, Gateway: fixture.gateway,
		Execution: fixture.factory, States: fixture.states, MemoryBytes: 1 << 30,
		PathEnvironmentAllowlist: fixture.allowlist,
		AgentAdapters:            map[string]turnexecution.TurnAdapter{fixture.profile.Contract().Name + "/" + fixture.profile.Contract().Version: fixture.adapter},
	}
}

func (fixture *launchFixture) launcher() *turnexecution.Launcher {
	fixture.t.Helper()
	launcher, err := turnexecution.NewLauncher(fixture.config())
	if err != nil {
		fixture.t.Fatalf("NewLauncher() error = %v", err)
	}
	return launcher
}

func (fixture *launchFixture) launch() (*turnexecution.RuntimeHandle, error) {
	fixture.t.Helper()
	return fixture.launcher().Launch(context.Background(), fixture.request)
}

// launched launches successfully, clears the operation log, and cleans up the
// handle at the end of the test.
func (fixture *launchFixture) launched() *turnexecution.RuntimeHandle {
	fixture.t.Helper()
	handle, err := fixture.launch()
	if err != nil {
		fixture.t.Fatalf("Launch() error = %v", err)
	}
	fixture.t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })
	fixture.ops.reset()
	return handle
}

func (fixture *launchFixture) process() *launchProcess { return &fixture.factory.engine.process }

func (fixture *launchFixture) activeSession() {
	fixture.application.setSession(func(record *session.Record) {
		record.Status, record.RuntimeSessionID = session.StatusActive, record.ID
		record.RuntimeCapabilities = json.RawMessage(launchCapabilities)
	})
}

var launchCleanupSequence = []string{"mcp-close-and-drain", "agent-close", "process-stop", "turn-fence", "workspace-capture", "turn-fence", "process-remove", "engine-close"}

func TestNewLauncherValidatesItsDependencies(t *testing.T) {
	for name, mutate := range map[string]func(*turnexecution.LauncherConfig){
		"no memory":            func(config *turnexecution.LauncherConfig) { config.MemoryBytes = 0 },
		"negative memory":      func(config *turnexecution.LauncherConfig) { config.MemoryBytes = -1 },
		"no registry":          func(config *turnexecution.LauncherConfig) { config.Registry = nil },
		"no workspace":         func(config *turnexecution.LauncherConfig) { config.Workspace = nil },
		"no gateway":           func(config *turnexecution.LauncherConfig) { config.Gateway = nil },
		"no execution backend": func(config *turnexecution.LauncherConfig) { config.Execution = nil },
		"no retained state":    func(config *turnexecution.LauncherConfig) { config.States = nil },
		"typed nil state":      func(config *turnexecution.LauncherConfig) { config.States = (*launchRetainedState)(nil) },
		"no agent adapters":    func(config *turnexecution.LauncherConfig) { config.AgentAdapters = nil },
		"nil agent adapter": func(config *turnexecution.LauncherConfig) {
			config.AgentAdapters = map[string]turnexecution.TurnAdapter{"pi-rpc/v2": nil}
		},
		"blank adapter reference": func(config *turnexecution.LauncherConfig) {
			config.AgentAdapters = map[string]turnexecution.TurnAdapter{" ": &launchAdapter{}}
		},
		"negative stop timeout": func(config *turnexecution.LauncherConfig) { config.StopTimeout = -time.Second },
	} {
		t.Run(name, func(t *testing.T) {
			config := newLaunchFixture(t).config()
			mutate(&config)
			if launcher, err := turnexecution.NewLauncher(config); launcher != nil || !errors.Is(err, turnexecution.ErrInvalidLauncher) {
				t.Fatalf("NewLauncher() = (%v, %v), want ErrInvalidLauncher", launcher, err)
			}
		})
	}
	var launcher *turnexecution.Launcher
	if handle, err := launcher.Launch(context.Background(), newLaunchFixture(t).request); handle != nil || !errors.Is(err, turnexecution.ErrInvalidLauncher) {
		t.Fatalf("nil Launcher Launch() = (%v, %v), want ErrInvalidLauncher", handle, err)
	}
}

func TestLauncherRejectsAnInvalidLaunchRequestBeforeAnyDependencyAction(t *testing.T) {
	for name, mutate := range map[string]func(*launchFixture, *turnexecution.LaunchRequest){
		"no Turn":        func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.Turn = nil },
		"no application": func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.Application = nil },
		"no execution epoch": func(fixture *launchFixture, _ *turnexecution.LaunchRequest) {
			fixture.turn.authority.Key.ExecutionEpoch = 0
		},
		"no lease":          func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.LeaseDuration = 0 },
		"no repository URL": func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.Repository.URL = " " },
		"padded branch": func(_ *launchFixture, request *turnexecution.LaunchRequest) {
			request.Repository.DefaultBranch = " trunk"
		},
		"no revision":        func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.Repository.DefaultRevision = "" },
		"no credential":      func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.Repository.Credential = "" },
		"no provider secret": func(_ *launchFixture, request *turnexecution.LaunchRequest) { request.ProviderCredentialJSON = nil },
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			mutate(fixture, &fixture.request)
			handle, err := fixture.launch()
			if handle != nil || !errors.Is(err, turnexecution.ErrInvalidLaunchRequest) {
				t.Fatalf("Launch() = (%v, %v), want ErrInvalidLaunchRequest", handle, err)
			}
			if operations := fixture.ops.list(); len(operations) != 0 {
				t.Fatalf("dependency operations = %v, want none", operations)
			}
		})
	}
}

func TestLaunchRequestAndRepositoryFormattingRedactCredentials(t *testing.T) {
	request := newLaunchFixture(t).request
	for _, rendered := range []string{
		fmt.Sprint(request), fmt.Sprintf("%v", request), fmt.Sprintf("%#v", request),
		fmt.Sprint(request.Repository), fmt.Sprintf("%#v", request.Repository),
	} {
		if strings.Contains(rendered, launchCredential) || strings.Contains(rendered, launchProviderKey) {
			t.Fatalf("formatted launch input %q exposes a credential", rendered)
		}
	}
	if got := fmt.Sprintf("%#v", request); got != "turnexecution.LaunchRequest{<credentials redacted>}" {
		t.Fatalf("Go-formatted launch request = %q", got)
	}
}

func TestLauncherLaunchesUnderTheTurnFenceInDependencyOrder(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.hooks.checkoutRevision = strings.ToUpper("abcdef0123456789abcdef0123456789abcdef01")
	handle, err := fixture.launch()
	if err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })

	want := []string{
		"fence", "launch-intent", "profile", "requirements", "checkout", "workspace", "refresh", "mcp-register",
		"build-process", "repository-credential", "engine-new", "process-create", "turn-fence", "process-start", "fence",
		"materialize", "session-prepare", "session-bind",
	}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("dependency operations = %v, want %v", got, want)
	}
	checkout := fixture.workspace.checkout
	if checkout.Revision != fixture.hooks.checkoutRevision || checkout.AssignmentID != launchAssignment ||
		checkout.Credential != launchCredential || checkout.RepositoryURL != fixture.request.Repository.URL ||
		checkout.ExecutionEpoch != launchEpoch || checkout.Fence == nil || fixture.workspace.preparationKey != fixture.key {
		t.Fatalf("workspace checkout = %#v under key %#v, want the selected revision bound to the full execution identity", checkout, fixture.workspace.preparationKey)
	}
	if want := fixture.turn.expiration.Add(time.Minute); !fixture.hooks.registered.Equal(want) {
		t.Fatalf("capability registration expires %s, want the refreshed lease expiry %s", fixture.hooks.registered, want)
	}

	// The published renewal extends only the captured registration and stops
	// once MCP authority is closing.
	if fixture.renewal == nil {
		t.Fatal("Launch() did not publish MCP renewal authority")
	}
	renewed := fixture.hooks.registered.Add(time.Minute)
	if !fixture.renewal(renewed) || !slices.Equal(fixture.gateway.renewed(), []time.Time{renewed}) {
		t.Fatalf("published MCP renewal expiries = %v, want %s", fixture.gateway.renewed(), renewed)
	}
	fixture.gateway.drainStarted = make(chan struct{})
	fixture.gateway.drainRelease = make(chan struct{})
	closed := make(chan error, 1)
	go func() { closed <- handle.CloseMCP(context.Background()) }()
	<-fixture.gateway.drainStarted
	renewal := make(chan bool, 1)
	go func() { renewal <- fixture.renewal(renewed.Add(time.Minute)) }()
	select {
	case <-renewal:
		t.Fatal("MCP renewal raced past an in-progress close")
	case <-time.After(20 * time.Millisecond):
	}
	close(fixture.gateway.drainRelease)
	if err := <-closed; err != nil {
		t.Fatalf("CloseMCP() error = %v", err)
	}
	if !<-renewal || !slices.Equal(fixture.gateway.renewed(), []time.Time{renewed}) {
		t.Fatalf("post-close MCP renewal reached the gateway: %v", fixture.gateway.renewed())
	}

	spec := fixture.factory.spec
	if fixture.adapter.builtMemory != 1<<30 || spec.MemoryBytes != 1<<30 || fixture.adapter.builtFlow != launchWorkflow ||
		fixture.adapter.built.ContentSHA256() != fixture.profile.ContentSHA256() {
		t.Fatalf("BuildProcess() received memory %d, Workflow %q, profile %s", fixture.adapter.builtMemory, fixture.adapter.builtFlow, fixture.adapter.built.ContentSHA256())
	}
	if !slices.Equal(spec.Command, append([]string{environment.Executable, "run"}, fixture.profile.Contract().Command...)) || !spec.GoldenResources {
		t.Fatalf("Runtime Process command = %v, want the in-environment bootstrap of the profile command", spec.Command)
	}
	if spec.State != fixture.turn.state || spec.Workspace.Key != fixture.key || spec.Workspace.Seed != strings.ToLower(fixture.hooks.checkoutRevision) {
		t.Fatalf("Runtime Process state %#v and workspace %#v, want the Turn's state and prepared workspace", spec.State, spec.Workspace)
	}
	if !slices.Contains(spec.Requirements, execution.ToolInstallation) || !slices.Equal(fixture.factory.requirements[0], spec.Requirements) {
		t.Fatalf("Runtime Process requirements = %v, checked %v", spec.Requirements, fixture.factory.requirements)
	}
	for _, secret := range []string{launchCredential, launchFreshCredential, launchMCPSecret} {
		if strings.Contains(strings.Join(spec.Environment, "\n"), secret) {
			t.Errorf("Runtime Process environment contains non-provider credential %q", secret)
		}
	}
	if len(fixture.states.ensured) != 1 || fixture.states.ensured[0] != fixture.turn.state || fixture.turn.sessionState != fixture.turn.state {
		t.Fatal("retained state attachment lost the Session's exact state binding")
	}

	preparation := fixture.adapter.preparation
	if preparation.Key != fixture.key || preparation.Transport != fixture.process().transport ||
		preparation.MCP.URL != fixture.hooks.registration.Server.URL || len(preparation.MCP.Headers) != 1 ||
		!slices.Equal(preparation.Inputs.MCPTools, fixture.hooks.grant) || preparation.Inputs.Instructions != "CHECKED_GUIDANCE" ||
		!slices.Equal(fixture.hooks.materialized.Grant, fixture.hooks.grant) {
		t.Fatalf("agent adapter preparation = %#v, want the launched key, transport, registered endpoint, and grant", preparation)
	}
	if string(preparation.Credentials) != string(fixture.request.ProviderCredentialJSON) ||
		strings.Contains(string(preparation.Credentials), launchFreshCredential) || strings.Contains(string(preparation.Credentials), launchCredential) {
		t.Fatal("agent adapter did not receive exactly the provider credentials")
	}
	if fixture.turn.sessionKey != fixture.key {
		t.Fatalf("Session coordination bound to %#v, want the launched Turn authority", fixture.turn.sessionKey)
	}
	if fixture.adapter.identity != (agent.SessionIdentity{AgentSessionID: launchSession, RuntimeSessionID: launchSession}) {
		t.Fatalf("agent connection opened Session identity %#v", fixture.adapter.identity)
	}
	if handle.AgentConnection() == nil || fixture.connection.prompts != 0 {
		t.Fatalf("launch prompted the agent %d times", fixture.connection.prompts)
	}
	active := fixture.application.currentSession()
	active.Status, active.RuntimeSessionID = session.StatusActive, launchSession
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if outcome, err := handle.AgentConnection().Prompt(ctx, active, "work", agentevent.NoopSink{}); err != nil || outcome.Status != agent.Completed || fixture.connection.prompts != 1 {
		t.Fatalf("coordinated prompt = (%#v, %v), prompts = %d", outcome, err, fixture.connection.prompts)
	}
}

func TestLaunchedConnectionRefusesPromptAfterBoundAuthorityIsLost(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	fixture.turn.sessionAuthorityLost = true
	active := fixture.application.currentSession()
	active.Status, active.RuntimeSessionID = session.StatusActive, launchSession
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	outcome, err := handle.AgentConnection().Prompt(ctx, active, "must-not-run", agentevent.NoopSink{})
	if !errors.Is(err, execution.ErrAuthorityLost) || outcome.Status != agent.Rejected || outcome.Admitted || fixture.connection.prompts != 0 {
		t.Fatalf("Prompt() after authority loss = (%#v, %v), runtime prompts = %d", outcome, err, fixture.connection.prompts)
	}
}

func TestLauncherInjectsApprovedDiskBackedPathsIntoTurn(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.allowlist = []string{"TMPDIR", "GOCACHE"}
	fixture.application.turnConfiguration = json.RawMessage(`{"directories":{"build":"turn","go-cache":"assignment"},"environment":{"TMPDIR":"build","GOCACHE":"go-cache"}}`)
	handle, err := fixture.launch()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"TMPDIR": "/tool-data/turn/" + launchTurnID + "/build", "GOCACHE": "/tool-data/assignment/go-cache"}
	for name, value := range want {
		if fixture.adapter.builtTools[name] != value || !slices.Contains(fixture.factory.spec.Environment, name+"="+value) {
			t.Errorf("tool environment %s = %q, want %q in the Runtime Process", name, fixture.adapter.builtTools[name], value)
		}
	}
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fixture.workspace.cleanedTurnID != launchTurnID || !containsInOrder(fixture.ops.list(), "process-remove", "scratch-cleanup", "engine-close") {
		t.Fatalf("Agent Turn scratch cleanup targeted %q after %v, want %q after removal", fixture.workspace.cleanedTurnID, fixture.ops.list(), launchTurnID)
	}
}

func TestLauncherRejectsATurnConfigurationOutsideTheDeploymentAllowlist(t *testing.T) {
	for name, configuration := range map[string]string{
		"control path override": `{"directories":{"cache":"turn"},"environment":{"PI_CODING_AGENT_DIR":"cache"}}`,
		"unapproved variable":   `{"directories":{"cache":"turn"},"environment":{"GOCACHE":"cache"}}`,
		"malformed snapshot":    `{"directories":`,
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			fixture.application.turnConfiguration = json.RawMessage(configuration)
			handle, err := fixture.launch()
			if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Launch() = (%v, %v), want ErrRuntimeBinding", handle, err)
			}
			if operations := fixture.ops.list(); fixture.gateway.drained != 0 || fixture.workspace.pathsPrepared != 0 || containsOperation(operations, "engine-new") {
				t.Fatalf("dependency operations = %v, drains = %d, want no paths or Runtime Process", operations, fixture.gateway.drained)
			}
		})
	}
}

func TestLauncherFenceFailureHasNoOtherDependencyAction(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.turn.validateErr = errLaunchFenceLost
	if _, err := fixture.launch(); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Launch() error = %v, want authority loss", err)
	}
	if got := fixture.ops.list(); !slices.Equal(got, []string{"fence"}) {
		t.Fatalf("dependency operations = %v, want only fence", got)
	}
}

func TestLauncherRechecksFenceAfterWorkspaceProvisioningBeforeRuntimeSideEffects(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.turn.refreshErr = errLaunchFenceLost
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Launch() = (%v, %v), want authority loss", handle, err)
	}
	want := []string{"fence", "launch-intent", "profile", "requirements", "checkout", "workspace", "refresh"}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("dependency operations = %v, want %v", got, want)
	}
}

func TestLauncherDoesNotStartRuntimeProcessWhenLeaseBecomesStaleBeforeFenceAcquisition(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.turn.withFenceAttempted = make(chan struct{})
	launcher := fixture.launcher()
	fixture.turn.fence.Lock()
	locked := true
	defer func() {
		if locked {
			fixture.turn.fence.Unlock()
		}
	}()
	result := make(chan error, 1)
	go func() {
		_, err := launcher.Launch(context.Background(), fixture.request)
		result <- err
	}()
	select {
	case <-fixture.turn.withFenceAttempted:
	case <-time.After(5 * time.Second):
		t.Fatal("Launch() did not attempt to acquire the Agent Turn fence")
	}
	fixture.turn.withFenceErr = errLaunchFenceLost
	fixture.turn.fence.Unlock()
	locked = false
	if err := <-result; !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Launch() error = %v, want authority loss", err)
	}
	if process := fixture.process(); process.started != 0 || process.removed != 0 || containsOperation(fixture.ops.list(), "session-prepare") {
		t.Fatalf("dependency operations = %v, want an unstarted process retained after proof fence loss", fixture.ops.list())
	}
}

func TestLauncherHoldsAgentTurnFenceUntilRuntimeProcessStartFinishes(t *testing.T) {
	fixture := newLaunchFixture(t)
	startEntered := make(chan struct{})
	releaseStart := make(chan struct{})
	fixture.process().startEntered = startEntered
	fixture.process().releaseStart = releaseStart
	launcher := fixture.launcher()
	result := make(chan error, 1)
	go func() {
		handle, err := launcher.Launch(context.Background(), fixture.request)
		if handle != nil {
			err = errors.Join(err, handle.Cleanup(context.Background()))
		}
		result <- err
	}()
	select {
	case <-startEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Runtime Process Start() was not called")
	}
	attempted, acquired := make(chan struct{}), make(chan struct{})
	go fixture.turn.acquireRecoveryLock(attempted, acquired)
	<-attempted
	select {
	case <-acquired:
		t.Fatal("recovery acquired its conflicting lock before Runtime Process Start() finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseStart)
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("recovery did not acquire its lock after Runtime Process Start() finished")
	}
	if err := <-result; err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
}

func TestLauncherCleansCreatedProcessWhenStartCannotCrossRecoveryFence(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.process().startErr = errLaunchFenceLost
	if _, err := fixture.launch(); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Launch() error = %v, want authority loss", err)
	}
	if process := fixture.process(); process.started != 1 || process.removed != 1 || containsOperation(fixture.ops.list(), "session-prepare") {
		t.Fatalf("process lifecycle = started %d, removed %d, operations %v", process.started, process.removed, fixture.ops.list())
	}
}

func TestLauncherRevalidatesFenceImmediatelyAfterStartAndCleansBeforeReturn(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.turn.validateResults = []error{nil, errLaunchFenceLost}
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Launch() = (%v, %v), want authority loss", handle, err)
	}
	operations := fixture.ops.list()
	if process := fixture.process(); process.started != 1 || process.removed != 1 || containsOperation(operations, "session-prepare") {
		t.Fatalf("process lifecycle = started %d, removed %d, operations %v", process.started, process.removed, operations)
	}
	start := slices.Index(operations, "process-start")
	if start < 0 || operations[start+1] != "fence" || slices.Index(operations, "process-remove") < start {
		t.Fatalf("post-start fence and cleanup ordering = %v", operations)
	}
}

func TestLauncherRejectsRuntimeProfileDriftBeforeWorkspaceSideEffects(t *testing.T) {
	for name, mutate := range map[string]func(*launchFixture){
		"binding hash": func(fixture *launchFixture) {
			fixture.application.runtime.ContentSHA256 = strings.Repeat("b", 64)
			fixture.application.sessionRuntime = &fixture.application.runtime
		},
		"binding image": func(fixture *launchFixture) {
			fixture.application.runtime.Image = "registry.example/test-runtime@sha256:" + strings.Repeat("b", 64)
			fixture.application.sessionRuntime = &fixture.application.runtime
		},
		"Session binding": func(fixture *launchFixture) {
			drifted := fixture.profile.Binding()
			drifted.Version = "different"
			fixture.application.sessionRuntime = &drifted
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			mutate(fixture)
			if _, err := fixture.launch(); !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Launch() error = %v, want ErrRuntimeBinding", err)
			}
			if got := fixture.ops.list(); !slices.Equal(got, []string{"fence", "launch-intent", "profile"}) {
				t.Fatalf("dependency operations = %v, want no workspace side effect", got)
			}
		})
	}
}

func TestLauncherStopsBeforeRuntimeResolutionWhenTheLaunchIntentIsUnavailable(t *testing.T) {
	failure := errors.New("launch intent is not bound to the claimed lease")
	for name, mutate := range map[string]func(*launchFixture) error{
		"intent error": func(fixture *launchFixture) error { fixture.application.launchErr = failure; return failure },
		"no hooks": func(fixture *launchFixture) error {
			fixture.application.noHooks = true
			return turnexecution.ErrRuntimeBinding
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			want := mutate(fixture)
			if handle, err := fixture.launch(); handle != nil || !errors.Is(err, want) {
				t.Fatalf("Launch() = (%v, %v), want %v", handle, err, want)
			}
			if got := fixture.ops.list(); !slices.Equal(got, []string{"fence", "launch-intent"}) {
				t.Fatalf("dependency operations = %v, want no Runtime Profile resolution or side effect", got)
			}
		})
	}
}

func TestLauncherRejectsLaunchIntentForAnotherExecutionBeforeWorkspaceSideEffects(t *testing.T) {
	for name, mutate := range map[string]func(*execution.Key){
		"execution epoch":         func(key *execution.Key) { key.ExecutionEpoch++ },
		"Runtime Profile version": func(key *execution.Key) { key.RuntimeProfileVersion = "different" },
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			mutate(&fixture.turn.authority.Key)
			handle, err := fixture.launch()
			if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) || !strings.Contains(err.Error(), "launch intent execution identity") {
				t.Fatalf("Launch() = (%v, %v), want labelled ErrRuntimeBinding", handle, err)
			}
			if got := fixture.ops.list(); !slices.Equal(got, []string{"fence", "launch-intent", "profile"}) {
				t.Fatalf("dependency operations = %v, want no workspace, authority, or Runtime Process side effect", got)
			}
		})
	}
}

func TestUnsupportedEnvironmentRequirementsFailBeforeRepositoryWork(t *testing.T) {
	for _, requirement := range []execution.Requirement{execution.HardwareIsolation, execution.NestedContainers} {
		t.Run(string(requirement), func(t *testing.T) {
			base := launchPiProfile(t, launchImage)
			bound, err := base.WithEnvironment(base.Contract().Image, base.Contract().Platform, []string{string(requirement)})
			if err != nil {
				t.Fatal(err)
			}
			fixture := newLaunchFixtureWithProfile(t, bound)
			fixture.factory.unsupported = map[execution.Requirement]bool{requirement: true}
			handle, err := fixture.launch()
			if handle != nil || !errors.Is(err, execution.ErrUnsupportedRequirement) || !strings.Contains(err.Error(), string(requirement)) {
				t.Fatalf("Launch() = (%v, %v), want the unsupported requirement", handle, err)
			}
			if len(fixture.factory.requirements) != 1 || !slices.Equal(fixture.factory.requirements[0], []execution.Requirement{execution.ToolInstallation, requirement}) {
				t.Fatalf("checked requirements = %v, want tool installation and %s", fixture.factory.requirements, requirement)
			}
			if operations := fixture.ops.list(); containsOperation(operations, "workspace") || containsOperation(operations, "mcp-register") || containsOperation(operations, "engine-new") {
				t.Fatalf("unsupported environment began repository work: %v", operations)
			}
		})
	}
}

func TestLauncherContinuesARetainedSessionWithItsImmutableBinding(t *testing.T) {
	current := launchPiProfile(t, launchImage)
	contract := current.Contract()
	contract.Image = "registry.example/retained@sha256:" + strings.Repeat("b", 64)
	retained, err := runtimeprofile.New(contract)
	if err != nil {
		t.Fatal(err)
	}
	// The historical binding resolves through the deployment's current
	// catalog, as the first Turn after an orchestrator upgrade does.
	catalog, err := runtimeprofile.NewCatalog([]runtimeprofile.Profile{current}, []runtimeprofile.Profile{retained})
	if err != nil {
		t.Fatal(err)
	}
	fixture := newLaunchFixtureWithProfile(t, retained)
	fixture.registry.resolve = catalog.ResolveBinding
	fixture.activeSession()
	handle, err := fixture.launch()
	if err != nil {
		t.Fatal(err)
	}
	if fixture.adapter.built.ContentSHA256() != retained.ContentSHA256() || fixture.factory.spec.Image != contract.Image ||
		!slices.Equal(fixture.factory.spec.Command, append([]string{environment.Executable, "run"}, retained.Contract().Command...)) {
		t.Fatal("retained Participant was rebound or bypassed in-environment tool provisioning")
	}
	if fixture.adapter.identity != (agent.SessionIdentity{AgentSessionID: launchSession, RuntimeSessionID: launchSession, MustExist: true}) {
		t.Fatalf("retained Session identity = %#v, want an existing Session", fixture.adapter.identity)
	}
	if fixture.factory.spec.State != fixture.turn.state || fixture.turn.state.RuntimeProfileSHA256 != retained.ContentSHA256() ||
		len(fixture.states.ensured) != 1 || fixture.states.ensured[0] != fixture.turn.state {
		t.Fatal("retained state attachment lost the immutable Participant binding")
	}
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLauncherRejectsMaterializedToolsThatDifferFromTheRegisteredGrant(t *testing.T) {
	for name, tools := range map[string]func([]string) []string{
		"narrowed":  func(grant []string) []string { return grant[:1] },
		"widened":   func(grant []string) []string { return append(grant, "submit_review") },
		"reordered": func(grant []string) []string { slices.Reverse(grant); return grant },
		"empty":     func([]string) []string { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			fixture.hooks.tools = tools
			handle, err := fixture.launch()
			if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Launch() returned handle %t, error %v; want ErrRuntimeBinding without a handle", handle != nil, err)
			}
			if operations := fixture.ops.list(); containsOperation(operations, "session-prepare") || !containsOperation(operations, "process-remove") {
				t.Fatalf("operations = %v, want no agent configuration and a removed process", operations)
			}
		})
	}
}

func TestLauncherMaterializationFailureIsCleanedBeforeAgentConfiguration(t *testing.T) {
	fixture := newLaunchFixture(t)
	failure := fmt.Errorf("%w: captured intent no longer matches current policy", turnexecution.ErrRuntimeBinding)
	fixture.hooks.materializeErr = failure
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, failure) {
		t.Fatalf("Launch() = (%v, %v), want the materialization failure", handle, err)
	}
	if operations := fixture.ops.list(); containsOperation(operations, "session-prepare") || !containsInOrder(operations, "materialize", "process-stop", "process-remove") {
		t.Fatalf("operations = %v, want cleanup without agent configuration", operations)
	}
}

func TestLauncherHandsThePreparedStepBudgetOnlyToABudgetCapableRuntime(t *testing.T) {
	current := launchPiProfile(t, launchImage)
	contract := current.Contract()
	var inventory piresources.ResourceContract
	if err := json.Unmarshal(contract.GoldenResourceContract, &inventory); err != nil {
		t.Fatal(err)
	}
	inventory.Files = slices.DeleteFunc(inventory.Files, func(file piresources.ResourceFile) bool { return file.Name == "step-budget.mjs" })
	contract.GoldenResourceContract, _ = json.Marshal(inventory)
	historical, err := runtimeprofile.New(contract)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		profile  runtimeprofile.Profile
		budget   string
		wantErr  bool
		wantSent string
	}{
		{name: "finite on budget-capable runtime", profile: current, budget: `3`, wantSent: "3"},
		{name: "unlimited on historical runtime", profile: historical, budget: `"unlimited"`},
		{name: "finite on historical runtime", profile: historical, budget: `3`, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newLaunchFixtureWithProfile(t, test.profile)
			fixture.application.turnConfiguration = json.RawMessage(`{"step_budget":` + test.budget + `}`)
			handle, err := fixture.launch()
			if test.wantErr {
				if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) || containsOperation(fixture.ops.list(), "session-prepare") {
					t.Fatalf("Launch() = (%v, %v), operations %v, want ErrRuntimeBinding before agent configuration", handle, err, fixture.ops.list())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })
			sent := fixture.adapter.preparation.Inputs.StepBudget
			if (sent == nil) != (test.wantSent == "") || sent != nil && sent.String() != test.wantSent {
				t.Fatalf("agent step budget = %v, want %q", sent, test.wantSent)
			}
			var prepared turnconfig.Configuration
			if err := json.Unmarshal(fixture.application.turnConfiguration, &prepared); err != nil {
				t.Fatal(err)
			}
			if got := handle.PreparedStepBudget(); got == nil || *got != *prepared.StepBudget || fixture.hooks.materialized.StepBudget == nil {
				t.Fatalf("PreparedStepBudget() = %v, want the Turn configuration snapshot's %v", got, prepared.StepBudget)
			}
		})
	}
	var none *turnexecution.RuntimeHandle
	if none.PreparedStepBudget() != nil || none.AgentConnection() != nil || none.ConfirmedOOM() {
		t.Fatal("nil RuntimeHandle reported runtime evidence")
	}
	unbudgeted := newLaunchFixture(t).launched()
	if limit := unbudgeted.PreparedStepBudget(); limit != nil {
		t.Fatalf("PreparedStepBudget() without a snapshot budget = %v, want nil", limit)
	}
}

func TestRuntimeHandleCleanupIsOrderedAndIdempotent(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() second error = %v", err)
	}
	if got := fixture.ops.list(); !slices.Equal(got, launchCleanupSequence) {
		t.Fatalf("cleanup operations = %v, want %v", got, launchCleanupSequence)
	}
	process := fixture.process()
	if fixture.gateway.drained != 1 || fixture.connection.closed != 1 || process.stopped != 1 || process.removed != 1 || fixture.factory.engine.closed != 1 {
		t.Errorf("cleanup counts: drains=%d agent=%d stop=%d remove=%d engine=%d", fixture.gateway.drained,
			fixture.connection.closed, process.stopped, process.removed, fixture.factory.engine.closed)
	}
}

func TestRuntimeHandleCloseMCPIsIdempotentAcrossCleanup(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	for range 2 {
		if err := handle.CloseMCP(context.Background()); err != nil {
			t.Fatalf("CloseMCP() error = %v", err)
		}
	}
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if got := fixture.ops.list(); !slices.Equal(got, launchCleanupSequence) || fixture.gateway.drained != 1 {
		t.Fatalf("close and cleanup operations = %v with %d drains, want %v once", got, fixture.gateway.drained, launchCleanupSequence)
	}
}

func TestRuntimeHandleDrainMCPKeepsAdmittedMutations(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	if err := handle.DrainMCP(context.Background()); err != nil {
		t.Fatalf("DrainMCP() error = %v", err)
	}
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	operations := fixture.ops.list()
	if fixture.gateway.kept != 1 || fixture.gateway.drained != 0 || operations[0] != "mcp-drain" || containsOperation(operations, "mcp-close-and-drain") {
		t.Fatalf("operations = %v, want one non-cancelling drain that cleanup does not repeat", operations)
	}
}

func TestRuntimeHandleCaptureFailureRetainsEvidenceAndRetriesBeforeWorkspaceDiscard(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	fixture.application.turnConfiguration = json.RawMessage(`{"directories":{"scratch":"turn"},"environment":{"TMPDIR":"scratch"}}`)
	handle := fixture.launched()
	failure := errors.New("terminal capture unavailable")
	fixture.workspace.captureErr = failure
	if err := handle.Cleanup(context.Background()); !errors.Is(err, failure) {
		t.Fatalf("Cleanup() = %v, want capture failure", err)
	}
	process := fixture.process()
	if process.removed != 0 || fixture.factory.engine.closed != 0 || fixture.workspace.discards != 0 || fixture.workspace.cleanedTurnID != "" {
		t.Fatalf("capture failure destroyed retry evidence: %v", fixture.ops.list())
	}
	wantRequest := execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: fixture.key}, OperationID: launchTurnID, Purpose: execution.TerminalCapture}
	if !slices.Equal(fixture.workspace.captureRequests, []execution.CaptureRequest{wantRequest}) {
		t.Fatalf("terminal capture identity = %#v, want %#v", fixture.workspace.captureRequests, wantRequest)
	}
	fixture.workspace.captureErr = nil
	for range 2 {
		if err := handle.Cleanup(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if process.stopped != 1 || process.removed != 1 || len(fixture.workspace.captureRequests) != 2 || fixture.workspace.captureRequests[1] != wantRequest ||
		fixture.workspace.cleanedTurnID != launchTurnID || fixture.workspace.discards != 1 || fixture.workspace.discardedRef.Key != fixture.key {
		t.Fatalf("capture retry did not finish exactly once: %v", fixture.ops.list())
	}
	if !containsInOrder(fixture.ops.list(), "mcp-close-and-drain", "process-stop", "workspace-capture", "process-remove", "scratch-cleanup", "workspace-discard", "engine-close") {
		t.Fatalf("invalid capture, removal, and discard ordering: %v", fixture.ops.list())
	}
}

func TestRuntimeHandleRejectsMismatchedTerminalCaptureWithoutRemoval(t *testing.T) {
	for name, ref := range map[string]func(execution.Key) execution.CaptureRef{
		"other purpose": func(key execution.Key) execution.CaptureRef {
			return execution.CaptureRef{Request: execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.PublicationCapture}, SHA256: strings.Repeat("a", 64)}
		},
		"other execution": func(key execution.Key) execution.CaptureRef {
			key.ExecutionEpoch++
			return execution.CaptureRef{Request: execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture}, SHA256: strings.Repeat("a", 64)}
		},
		"short digest": func(key execution.Key) execution.CaptureRef {
			return execution.CaptureRef{Request: execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture}, SHA256: "abc"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			handle := fixture.launched()
			fixture.workspace.captureRef = ref(fixture.key)
			if err := handle.Cleanup(context.Background()); !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Cleanup() = %v, want invalid capture binding", err)
			}
			if fixture.process().removed != 0 || fixture.factory.engine.closed != 0 {
				t.Fatal("mismatched terminal evidence authorized destruction")
			}
			fixture.workspace.captureRef = execution.CaptureRef{}
			if err := handle.Cleanup(context.Background()); err != nil || fixture.process().removed != 1 {
				t.Fatalf("Cleanup() retry = %v, removed %d", err, fixture.process().removed)
			}
		})
	}
}

func TestRuntimeHandleFencesCaptureAdmissionAndAdoptionOutsideTransfer(t *testing.T) {
	for _, loseDuringCapture := range []bool{false, true} {
		t.Run(fmt.Sprint(loseDuringCapture), func(t *testing.T) {
			fixture := newLaunchFixture(t)
			handle := fixture.launched()
			if loseDuringCapture {
				fixture.workspace.captureHook = func(context.Context) error {
					if fixture.turn.inCleanupFence {
						t.Error("capture transfer ran inside the cleanup transaction")
					}
					fixture.turn.withFenceErr = errLaunchFenceLost
					return nil
				}
			} else {
				fixture.turn.withFenceErr = errLaunchFenceLost
			}
			if err := handle.Cleanup(context.Background()); !errors.Is(err, execution.ErrAuthorityLost) {
				t.Fatalf("Cleanup() = %v, want capture fence loss", err)
			}
			if fixture.process().removed != 0 || fixture.factory.engine.closed != 0 {
				t.Fatal("stale capture admission or adoption destroyed recovery evidence")
			}
			wantCaptures := 0
			if loseDuringCapture {
				wantCaptures = 1
			}
			if len(fixture.workspace.captureRequests) != wantCaptures {
				t.Fatalf("capture calls = %d, want %d", len(fixture.workspace.captureRequests), wantCaptures)
			}
			fixture.turn.withFenceErr = nil
			fixture.workspace.captureHook = nil
			if err := handle.Cleanup(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(fixture.workspace.captureRequests) != wantCaptures+1 {
				t.Fatal("failed adoption retained an unfenced capture on the handle")
			}
		})
	}
}

func TestLauncherPreparationOnlyFailureDoesNotRequireTerminalCapture(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	failure := errors.New("Agent Session was never prepared")
	fixture.adapter.prepareErr = failure
	fixture.workspace.captureErr = errors.New("no useful Turn exists to capture")
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, failure) || len(fixture.workspace.captureRequests) != 0 ||
		fixture.process().removed != 1 || fixture.turn.unpromptedCleanupCalls != 1 || fixture.workspace.discards != 1 {
		t.Fatalf("preparation-only cleanup = (%v, %v), operations %v", handle, err, fixture.ops.list())
	}
}

func TestLauncherPreparationFailureAfterDurableBindingRetainsCaptureSource(t *testing.T) {
	fixture := newLaunchFixture(t)
	prepareErr := errors.New("configuration failed after binding the Session")
	captureErr := errors.New("capture transport unavailable")
	fixture.adapter.prepareErr = prepareErr
	fixture.adapter.prepareHook = func() {
		fixture.application.setSession(func(record *session.Record) { record.RuntimeCapabilities = json.RawMessage(launchCapabilities) })
	}
	fixture.workspace.captureErr = captureErr
	handle, err := fixture.launch()
	if handle == nil || !errors.Is(err, prepareErr) || !errors.Is(err, captureErr) || fixture.process().removed != 0 {
		t.Fatalf("partially bound preparation = (%v, %v), operations %v", handle, err, fixture.ops.list())
	}
	if len(fixture.workspace.captureRequests) != 1 || fixture.turn.unpromptedCleanupCalls != 0 || handle.AgentConnection() != nil {
		t.Fatal("partially bound Session was incorrectly exempted from terminal capture")
	}
	fixture.workspace.captureErr = nil
	if err := handle.Cleanup(context.Background()); err != nil || fixture.process().removed != 1 {
		t.Fatalf("capture retry = %v, removed %d, want the partially prepared execution released", err, fixture.process().removed)
	}
}

func TestLauncherUnreadableSessionAfterPreparationFailureRetainsCaptureSource(t *testing.T) {
	fixture := newLaunchFixture(t)
	prepareErr := errors.New("configuration failed")
	readErr := errors.New("Session read unavailable")
	fixture.adapter.prepareErr = prepareErr
	fixture.application.currentErr = readErr
	handle, err := fixture.launch()
	if !errors.Is(err, prepareErr) || !errors.Is(err, readErr) || len(fixture.workspace.captureRequests) != 1 || fixture.turn.unpromptedCleanupCalls != 0 {
		t.Fatalf("unknown Session binding = (%v, %v), captures %d, want capture before removal", handle, err, len(fixture.workspace.captureRequests))
	}
}

func TestLauncherExistingSessionRetainsEvidenceAfterCreateOrStartFailure(t *testing.T) {
	for _, failCreate := range []bool{false, true} {
		t.Run(fmt.Sprint(failCreate), func(t *testing.T) {
			fixture := newLaunchFixture(t)
			fixture.activeSession()
			captureErr := errors.New("stopped workspace capture unavailable")
			fixture.workspace.captureErr = captureErr
			if failCreate {
				fixture.factory.engine.createErr = execution.ErrUnknownEffect
			} else {
				fixture.process().startErr = execution.ErrUnknownEffect
			}
			handle, err := fixture.launch()
			if handle == nil || !errors.Is(err, execution.ErrUnknownEffect) || !errors.Is(err, captureErr) {
				t.Fatalf("ambiguous existing-Session launch = (%v, %v)", handle, err)
			}
			process := fixture.process()
			if process.removed != 0 || fixture.factory.engine.closed != 0 || len(fixture.workspace.captureRequests) != 1 {
				t.Fatalf("failed creation or start destroyed terminal evidence: %v", fixture.ops.list())
			}
			fixture.workspace.captureErr = nil
			if err := handle.Cleanup(context.Background()); err != nil {
				t.Fatal(err)
			}
			if process.stopped != 1 || process.removed != 1 || len(fixture.workspace.captureRequests) != 2 {
				t.Fatalf("capture retry repeated teardown or missed evidence: %v", fixture.ops.list())
			}
		})
	}
}

func TestLauncherExistingSessionAmbiguousCreateWithoutHandleRequiresExactRecovery(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.activeSession()
	fixture.factory.engine.createErr = execution.ErrUnknownEffect
	fixture.factory.engine.createWithoutProcess = true
	handle, err := fixture.launch()
	if handle == nil || !errors.Is(err, execution.ErrUnknownEffect) || fixture.factory.engine.absenceCalls != 0 || fixture.factory.engine.closed != 0 {
		t.Fatalf("ambiguous creation without handle = (%v, %v), operations %v", handle, err, fixture.ops.list())
	}
	if err := handle.Cleanup(context.Background()); err == nil || !strings.Contains(err.Error(), "exact-key recovery required") || fixture.factory.engine.absenceCalls != 0 {
		t.Fatalf("Cleanup() = %v: a missing process handle authorized destruction without exact-key stop and capture", err)
	}
}

func TestLauncherCreatingSessionRetainsResourceUntilCleanupProofCommits(t *testing.T) {
	fixture := newLaunchFixture(t)
	proofErr := errors.New("preparation-only proof could not be committed")
	fixture.process().startErr = execution.ErrUnknownEffect
	fixture.turn.unpromptedCleanupErr = proofErr
	handle, err := fixture.launch()
	if handle == nil || !errors.Is(err, proofErr) || fixture.process().removed != 0 || fixture.turn.unpromptedCleanupCalls != 1 {
		t.Fatalf("unprompted cleanup without durable proof = (%v, %v), operations %v", handle, err, fixture.ops.list())
	}
	fixture.turn.unpromptedCleanupErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fixture.process().removed != 1 || fixture.turn.unpromptedCleanupCalls != 2 || len(fixture.workspace.captureRequests) != 0 {
		t.Fatalf("preparation-only cleanup did not retry proof before removal: %v", fixture.ops.list())
	}
}

func TestLauncherCreatingSessionAmbiguousCreateWithoutHandleCannotDeclareProof(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.factory.engine.createErr = execution.ErrUnknownEffect
	fixture.factory.engine.createWithoutProcess = true
	handle, err := fixture.launch()
	if handle == nil || !errors.Is(err, execution.ErrUnknownEffect) || fixture.factory.engine.absenceCalls != 0 || fixture.turn.unpromptedCleanupCalls != 0 {
		t.Fatalf("unknown first-Session creation declared absence or proof = (%v, %v), operations %v", handle, err, fixture.ops.list())
	}
}

// An engine whose construction failed never dispatched a create, so cleanup
// may prove its absence and close it.
func TestLauncherEnsuresAbsenceOfAnEngineThatNeverAttemptedCreation(t *testing.T) {
	fixture := newLaunchFixture(t)
	failure := errors.New("engine construction failed")
	fixture.factory.newErr = failure
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, failure) {
		t.Fatalf("Launch() = (%v, %v), want the engine construction failure without a handle", handle, err)
	}
	if engine := fixture.factory.engine; engine.absenceCalls != 1 || engine.closed != 1 || containsOperation(fixture.ops.list(), "process-create") {
		t.Fatalf("operations = %v, want absence proven and the engine closed without a create", fixture.ops.list())
	}
}

func TestRuntimeHandleUnresolvedMCPDrainIsNotRetriedDuringCleanup(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	fixture.gateway.drainErr = mcp.ErrMutationDrainUnresolved
	if err := handle.CloseMCP(context.Background()); !errors.Is(err, mcp.ErrMutationDrainUnresolved) {
		t.Fatalf("CloseMCP() error = %v, want ErrMutationDrainUnresolved", err)
	}
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	if got := fixture.ops.list(); !slices.Equal(got, launchCleanupSequence) || fixture.gateway.drained != 1 {
		t.Fatalf("cleanup operations = %v with %d drains, want %v once", got, fixture.gateway.drained, launchCleanupSequence)
	}
}

func TestRuntimeHandleCleanupContinuesTeardownAndRetriesMCPDrain(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	fixture.gateway.drainErr = context.DeadlineExceeded
	if err := handle.Cleanup(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Cleanup() error = %v, want drain timeout", err)
	}
	if want := []string{"mcp-close-and-drain", "agent-close", "process-stop"}; !slices.Equal(fixture.ops.list(), want) {
		t.Fatalf("cleanup operations = %v, want %v", fixture.ops.list(), want)
	}
	fixture.gateway.drainErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	want := []string{"mcp-close-and-drain", "agent-close", "process-stop", "mcp-close-and-drain", "turn-fence", "workspace-capture", "turn-fence", "process-remove", "engine-close"}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("cleanup retry operations = %v, want %v", got, want)
	}
}

func TestRuntimeHandleCleanupRetainsDiscardableWorkspaceUntilMCPDrainCompletes(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	handle := fixture.launched()
	fixture.gateway.drainErr = context.DeadlineExceeded
	if err := handle.Cleanup(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Cleanup() error = %v, want drain timeout", err)
	}
	if want := []string{"mcp-close-and-drain", "agent-close", "process-stop"}; !slices.Equal(fixture.ops.list(), want) {
		t.Fatalf("cleanup operations = %v, want %v", fixture.ops.list(), want)
	}
}

func TestRuntimeHandleCleanupDoesNotDiscardWorkspaceAfterFenceLoss(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	handle := fixture.launched()
	fixture.turn.withFenceErr = errLaunchFenceLost
	if err := handle.Cleanup(context.Background()); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Cleanup() = %v, want lost fence", err)
	}
	if containsOperation(fixture.ops.list(), "workspace-discard") || fixture.workspace.discards != 0 {
		t.Fatalf("lost fence discarded a successor's workspace: %v", fixture.ops.list())
	}
}

func TestLauncherRefusesToPromoteWorkspaceAfterTurnFenceLoss(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.workspace.requireFence = true
	fixture.turn.withFenceErr = errLaunchFenceLost
	handle, err := fixture.launch()
	if !errors.Is(err, execution.ErrAuthorityLost) || handle != nil {
		t.Fatalf("Launch() = (%v, %v), want lost fence before launch", handle, err)
	}
	if operations := fixture.ops.list(); containsOperation(operations, "refresh") || containsOperation(operations, "engine-new") {
		t.Fatalf("stale workspace promotion progressed to repository setup or Runtime Process: %v", operations)
	}
}

func TestLauncherRejectsWorkspaceReferenceForAnotherExecutionBeforeStartingRuntime(t *testing.T) {
	for name, ref := range map[string]execution.WorkspaceRef{
		"other epoch":    {Key: execution.Key{AssignmentID: launchAssignment, AgentSessionID: launchSession, AgentTurnID: launchTurnID, ExecutionEpoch: launchEpoch + 1, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2"}, Seed: launchRevision},
		"other revision": {Key: execution.Key{AssignmentID: launchAssignment, AgentSessionID: launchSession, AgentTurnID: launchTurnID, ExecutionEpoch: launchEpoch, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2"}, Seed: strings.Repeat("2", 40)},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newLaunchFixture(t)
			fixture.workspace.prepareRef = &ref
			handle, err := fixture.launch()
			if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Launch() = (%v, %v), want wrong execution binding", handle, err)
			}
			if operations := fixture.ops.list(); containsOperation(operations, "refresh") || containsOperation(operations, "engine-new") {
				t.Fatalf("mismatched workspace progressed to execution: %v", operations)
			}
		})
	}
}

func TestLauncherRevokesAPartialCapabilityRegistration(t *testing.T) {
	fixture := newLaunchFixture(t)
	failure := errors.New("registration failed with " + launchMCPSecret)
	fixture.hooks.registerErr = failure
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, failure) || strings.Contains(err.Error(), launchMCPSecret) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("Launch() = (%v, %v), want the redacted registration failure", handle, err)
	}
	if fixture.gateway.revoked != 1 || fixture.gateway.drained != 0 || fixture.renewal != nil || containsOperation(fixture.ops.list(), "engine-new") {
		t.Fatalf("operations = %v, revocations %d, want the partial registration revoked without renewal or drain", fixture.ops.list(), fixture.gateway.revoked)
	}
}

// A slow trusted checkout must not bypass the current-credential prelaunch gate.
func TestLauncherReacquiresCredentialAfterCheckoutBeforeDispatch(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareHook = func() {
		if fixture.hooks.credentialCalls != 1 {
			t.Errorf("credential acquisitions at agent configuration = %d, want one post-checkout refresh", fixture.hooks.credentialCalls)
		}
	}
	fixture.launched()
	if fixture.workspace.checkout.Credential != launchCredential {
		t.Fatalf("workspace checkout credential = %q, want the prerequisite credential", fixture.workspace.checkout.Credential)
	}
	for _, credential := range []string{launchCredential, launchFreshCredential} {
		if strings.Contains(strings.Join(fixture.factory.spec.Environment, "\n"), credential) || strings.Contains(string(fixture.adapter.preparation.Credentials), credential) {
			t.Fatal("repository credential entered the Runtime Process or agent adapter")
		}
	}
}

func TestLauncherFailsSafeWhenCredentialRefreshFailsAfterCheckout(t *testing.T) {
	fixture := newLaunchFixture(t)
	authErr := errors.New("git: authentication failed: credentials expired")
	fixture.hooks.credentialErr = authErr
	handle, err := fixture.launch()
	if !errors.Is(err, authErr) || !strings.Contains(err.Error(), "refresh repository credential") || handle != nil {
		t.Fatalf("Launch() = (%v, %v), want credential refresh failure without a handle", handle, err)
	}
	operations := fixture.ops.list()
	if containsOperation(operations, "engine-new") || containsOperation(operations, "session-prepare") {
		t.Fatalf("failed credential refresh progressed to Runtime Process: %v", operations)
	}
	if !containsInOrder(operations, "workspace", "repository-credential", "mcp-close-and-drain") {
		t.Fatalf("launch operations = %v, want checkout, refresh, and authority cleanup", operations)
	}
}

func TestLauncherRequiresNonemptyFreshCredentialBeforeDispatch(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.hooks.credential = " \t"
	handle, err := fixture.launch()
	if err == nil || !strings.Contains(err.Error(), "repository credential is empty") || handle != nil || fixture.hooks.credentialCalls != 1 {
		t.Fatalf("empty prelaunch credential = (%v, %v), acquisitions %d", handle, err, fixture.hooks.credentialCalls)
	}
	if operations := fixture.ops.list(); containsOperation(operations, "engine-new") || containsOperation(operations, "session-prepare") {
		t.Fatalf("empty credential authorized dispatch: %v", operations)
	}
}

func TestLauncherRedactsFreshCredentialsFromRefreshAndCleanupErrors(t *testing.T) {
	const fresh = "refreshed-repository-token"
	for _, failRefresh := range []bool{false, true} {
		t.Run(fmt.Sprint(failRefresh), func(t *testing.T) {
			fixture := newLaunchFixture(t)
			fixture.hooks.credential = fresh
			if failRefresh {
				fixture.hooks.credentialErr = errors.New("refresh exposed " + fresh)
			}
			handle, err := fixture.launch()
			if failRefresh {
				if err == nil || handle != nil || strings.Contains(err.Error(), fresh) || !strings.Contains(err.Error(), "[REDACTED]") {
					t.Fatalf("credential acquisition error = (%v, %v)", handle, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			fixture.process().stopErr = errors.New("stop exposed " + fresh)
			if err := handle.Cleanup(t.Context()); err == nil || strings.Contains(err.Error(), fresh) || !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("cleanup error = %v", err)
			}
			fixture.process().stopErr = nil
			if err := handle.Cleanup(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRuntimeHandleCleanupUsesFreshBoundedContextAfterDrainConsumesDeadline(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	fixture.gateway.drainWait = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := handle.Cleanup(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Cleanup() error = %v, want drain timeout", err)
	}
	if want := []string{"mcp-close-and-drain", "agent-close", "process-stop"}; !slices.Equal(fixture.ops.list(), want) {
		t.Fatalf("cleanup operations = %v, want %v", fixture.ops.list(), want)
	}
	if fixture.process().stopContextErr != nil {
		t.Fatalf("teardown received a cancelled context: %v", fixture.process().stopContextErr)
	}
	fixture.gateway.drainWait = false
}

func TestRuntimeHandleCleanupRetriesAgentClosureWithoutRepeatingSuccessfulSteps(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	closeErr := errors.New("agent close failed")
	fixture.connection.closeErr = closeErr
	if err := handle.Cleanup(context.Background()); !errors.Is(err, closeErr) {
		t.Fatalf("Cleanup() error = %v, want agent close failure", err)
	}
	fixture.connection.closeErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	want := append(slices.Clone(launchCleanupSequence), "agent-close")
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("cleanup retry operations = %v, want %v", got, want)
	}
}

func TestRuntimeHandleCleanupRetriesProcessStopAndRemovalBeforeClosingEngine(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	stopErr := errors.New("process stop failed")
	fixture.process().stopErr = stopErr
	fixture.process().removeErr = errors.New("process removal failed")
	if err := handle.Cleanup(context.Background()); !errors.Is(err, stopErr) {
		t.Fatalf("Cleanup() error = %v, want stop failure", err)
	}
	if fixture.process().removed != 0 || len(fixture.workspace.captureRequests) != 0 || containsOperation(fixture.ops.list(), "engine-close") {
		t.Fatalf("an unconfirmed stop captured, removed, or closed the engine: %v", fixture.ops.list())
	}
	fixture.process().stopErr = nil
	fixture.process().removeErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	want := []string{"mcp-close-and-drain", "agent-close", "process-stop", "process-stop", "turn-fence", "workspace-capture", "turn-fence", "process-remove", "engine-close"}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("cleanup retry operations = %v, want %v", got, want)
	}
}

func TestRuntimeHandleCleanupRetriesWorkspaceDiscard(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	handle := fixture.launched()
	discardErr := errors.New("workspace discard failed")
	fixture.workspace.discardErr = discardErr
	if err := handle.Cleanup(context.Background()); !errors.Is(err, discardErr) {
		t.Fatalf("Cleanup() error = %v, want workspace discard failure", err)
	}
	fixture.workspace.discardErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	want := []string{"mcp-close-and-drain", "agent-close", "process-stop", "turn-fence", "workspace-capture", "turn-fence", "process-remove", "turn-fence", "workspace-discard", "engine-close", "turn-fence", "workspace-discard"}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("cleanup retry operations = %v, want %v", got, want)
	}
}

func TestRuntimeHandleCleanupRetriesEngineClosure(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	closeErr := errors.New("engine close failed")
	fixture.factory.engine.closeErr = closeErr
	if err := handle.Cleanup(context.Background()); !errors.Is(err, closeErr) {
		t.Fatalf("Cleanup() error = %v, want engine close failure", err)
	}
	fixture.factory.engine.closeErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	want := append(slices.Clone(launchCleanupSequence), "engine-close")
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("cleanup retry operations = %v, want %v", got, want)
	}
}

func TestRuntimeHandleCleanupSerializesConcurrentCalls(t *testing.T) {
	fixture := newLaunchFixture(t)
	handle := fixture.launched()
	start := make(chan struct{})
	results := make(chan error, 32)
	for range 32 {
		go func() {
			<-start
			results <- handle.Cleanup(context.Background())
		}()
	}
	close(start)
	for range 32 {
		if err := <-results; err != nil {
			t.Errorf("concurrent Cleanup() error = %v", err)
		}
	}
	if got := fixture.ops.list(); !slices.Equal(got, launchCleanupSequence) {
		t.Fatalf("concurrent cleanup operations = %v, want %v", got, launchCleanupSequence)
	}
}

func TestRuntimeHandleCleanupDiscardsWorkspaceAfterProcessRemoval(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	handle := fixture.launched()
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() error = %v", err)
	}
	want := []string{"mcp-close-and-drain", "agent-close", "process-stop", "turn-fence", "workspace-capture", "turn-fence", "process-remove", "turn-fence", "workspace-discard", "engine-close"}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("discarding cleanup operations = %v, want %v", got, want)
	}
	if fixture.workspace.discardedRef.Key != fixture.key {
		t.Errorf("discarded workspace = %#v, want the launched execution's", fixture.workspace.discardedRef)
	}
}

func TestRuntimeHandleCleanupKeepsWorkspaceWhenProcessRemovalFails(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.application.discardWorkspace = true
	handle := fixture.launched()
	removeErr := errors.New("process remains mounted")
	fixture.process().removeErr = removeErr
	if err := handle.Cleanup(context.Background()); !errors.Is(err, removeErr) {
		t.Fatalf("Cleanup() error = %v, want process removal error", err)
	}
	if operations := fixture.ops.list(); containsOperation(operations, "workspace-discard") || containsOperation(operations, "engine-close") {
		t.Fatalf("workspace discarded or engine closed while the process remains: %v", operations)
	}
	fixture.process().removeErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	want := []string{"mcp-close-and-drain", "agent-close", "process-stop", "turn-fence", "workspace-capture", "turn-fence", "process-remove", "process-remove", "turn-fence", "workspace-discard", "engine-close"}
	if got := fixture.ops.list(); !slices.Equal(got, want) {
		t.Fatalf("cleanup retry operations = %v, want %v", got, want)
	}
}

func TestLauncherFailureCleansResourcesAndRedactsEveryCredential(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareErr = errors.New("failed with " + launchCredential + " " + launchProviderKey + " " + launchMCPSecret + " " + launchFreshCredential)
	handle, err := fixture.launch()
	if err == nil || handle != nil {
		t.Fatalf("Launch() = (%v, %v), want a cleaned failure", handle, err)
	}
	for _, secret := range []string{launchCredential, launchProviderKey, launchMCPSecret, launchFreshCredential} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("Launch() error exposes credential %q: %v", secret, err)
		}
	}
	// Session coordination closes the connection whose preparation failed
	// before launch cleanup drains MCP authority and stops the process.
	wantSuffix := []string{"session-prepare", "agent-close", "current-session", "mcp-close-and-drain", "process-stop", "turn-fence", "unprompted-cleanup", "process-remove", "engine-close"}
	operations := fixture.ops.list()
	if len(operations) < len(wantSuffix) || !slices.Equal(operations[len(operations)-len(wantSuffix):], wantSuffix) {
		t.Fatalf("failure operations = %v, want suffix %v", operations, wantSuffix)
	}
	if fixture.gateway.drained != 1 || fixture.connection.closed != 1 || fixture.process().removed != 1 || fixture.factory.engine.closed != 1 {
		t.Error("failure cleanup did not release every resource")
	}
	runtime, err := fixture.launcher().LaunchExecution(context.Background(), fixture.request)
	if err == nil || runtime != nil {
		t.Fatalf("LaunchExecution() = (%v, %v), want a nil runtime interface with the failure", runtime, err)
	}
}

func TestLauncherFailureReturnsRecoverableHandleWhenCleanupCannotProveRemoval(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareErr = errors.New("prepare failed")
	fixture.process().removeErr = errors.New("remove failed with " + launchCredential + " " + launchProviderKey + " " + launchMCPSecret)
	handle, err := fixture.launch()
	if err == nil || handle == nil {
		t.Fatalf("Launch() = (%#v, %v), want a recoverable handle and failure", handle, err)
	}
	if handle.AgentConnection() != nil {
		t.Fatal("failed launch returned a stale prompt capability")
	}
	for _, secret := range []string{launchCredential, launchProviderKey, launchMCPSecret} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("Launch() cleanup error exposes credential %q: %v", secret, err)
		}
	}
	if fixture.process().removed != 1 || fixture.factory.engine.closed != 0 {
		t.Fatalf("initial cleanup = removed %d, engine closed %d", fixture.process().removed, fixture.factory.engine.closed)
	}
	fixture.process().removeErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("recoverable handle Cleanup() error = %v", err)
	}
	if fixture.process().removed != 2 || fixture.factory.engine.closed != 1 {
		t.Fatalf("retried cleanup = removed %d, engine closed %d", fixture.process().removed, fixture.factory.engine.closed)
	}
	fixture.process().removeErr = errors.New("remove failed")
	runtime, err := fixture.launcher().LaunchExecution(context.Background(), fixture.request)
	if err == nil || runtime == nil {
		t.Fatalf("LaunchExecution() = (%v, %v), want the recoverable runtime with the failure", runtime, err)
	}
	fixture.process().removeErr = nil
	if err := runtime.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLauncherPreservesOOMBeforeRemovingProcessAfterSessionResumeFails(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareErr = io.EOF
	fixture.process().exitObservation = execution.ExitObservation{Exited: true, OOMKilled: true, ExitCode: 137, Resource: "container-oom"}
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) {
		t.Fatalf("Launch() = (%v, %v), want classified OOM with a cleaned handle", handle, err)
	}
	if fixture.turn.oomResource != "container-oom" || fixture.turn.oomExitCode != 137 {
		t.Fatalf("saved OOM = (%q, %d)", fixture.turn.oomResource, fixture.turn.oomExitCode)
	}
	if operations := fixture.ops.list(); countOperation(operations, "oom-record") != 1 || !containsInOrder(operations, "oom-record", "process-stop", "process-remove") {
		t.Fatalf("OOM evidence must be durable once, before process cleanup: %v", operations)
	}
}

func TestLauncherReportsOOMFirstConfirmedDuringCleanup(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareErr = io.EOF
	fixture.process().observeResults = []execution.ExitObservation{
		{Running: true},
		{Exited: true, OOMKilled: true, ExitCode: 137, Resource: "late-oom"},
	}
	handle, err := fixture.launch()
	if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeOOMKilled) || fixture.turn.oomResource != "late-oom" {
		t.Fatalf("Launch() = (%v, %v), saved resource %q", handle, err, fixture.turn.oomResource)
	}
	if !containsInOrder(fixture.ops.list(), "oom-record", "process-stop", "process-remove") {
		t.Fatalf("cleanup removed the Runtime Process before recording OOM: %v", fixture.ops.list())
	}
}

func TestLauncherDoesNotTreatAnUnconfirmedExit137AsOOM(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareErr = io.EOF
	fixture.process().exitObservation = execution.ExitObservation{Exited: true, ExitCode: 137, Resource: "killed"}
	handle, err := fixture.launch()
	if handle != nil || err == nil || errors.Is(err, turnexecution.ErrRuntimeOOMKilled) || containsOperation(fixture.ops.list(), "oom-record") {
		t.Fatalf("Launch() = (%v, %v), operations %v, want no OOM without backend confirmation", handle, err, fixture.ops.list())
	}
}

func TestLauncherDoesNotRemoveOOMProcessIfEvidenceCannotBePersisted(t *testing.T) {
	fixture := newLaunchFixture(t)
	fixture.adapter.prepareErr = io.EOF
	fixture.process().exitObservation = execution.ExitObservation{Exited: true, OOMKilled: true, ExitCode: 137, Resource: "container-oom"}
	fixture.turn.oomRecordErr = errors.New("database temporarily unavailable")
	handle, err := fixture.launch()
	if err == nil || handle == nil || fixture.process().removed != 0 {
		t.Fatalf("Launch() = (%v, %v), removed %d processes", handle, err, fixture.process().removed)
	}
	fixture.turn.oomRecordErr = nil
	if err := handle.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup() retry error = %v", err)
	}
	if fixture.process().removed != 1 || !handle.ConfirmedOOM() {
		t.Fatalf("removed processes after OOM persistence = %d, confirmed %t", fixture.process().removed, handle.ConfirmedOOM())
	}
}
