package turnexecution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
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
	"github.com/jozala/omnigrex/internal/startuptiming"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
)

var (
	ErrInvalidLauncher      = errors.New("invalid Runtime Process Launcher")
	ErrInvalidLaunchRequest = errors.New("invalid Runtime Process launch request")
	ErrRuntimeBinding       = errors.New("Runtime Process binding mismatch")
)

// ErrRuntimeOOMKilled is attached only to a backend-confirmed and durably recorded OOM exit.
var ErrRuntimeOOMKilled = errors.New("Runtime Process was OOM-killed")

const (
	defaultCleanupTimeout = 10 * time.Second
	defaultStopTimeout    = 10 * time.Second
)

// TurnAdapter is selected by composition, never by Workflow or backend policy.
// It compiles the Runtime Process contract and configures the agent
// connection; the Launcher coordinates the durable Session around it.
type TurnAdapter interface {
	BuildProcess(runtimeprofile.Profile, execution.Key, string, int64, map[string]string) (execution.Request, error)
	Configure(context.Context, turnlaunch.Preparation) (agent.Connect, error)
}

// TurnConnection is the prepared agent connection of one launched Turn. Its
// prompts are admitted only under the Turn authority bound at launch.
type TurnConnection interface {
	Prompt(context.Context, session.Record, string, agentevent.Sink) (agent.Outcome, error)
	Close() error
}

// RuntimeWorkspace prepares assignment-isolated checkout and trusted tool state.
type RuntimeWorkspace interface {
	WithParticipantStorageWriter(context.Context, string, func(context.Context) error) error
	Prepare(context.Context, workspace.Preparation) (execution.WorkspaceRef, error)
	Capture(context.Context, execution.CaptureRequest) (execution.CaptureRef, error)
	PrepareTurnPaths(context.Context, string, string, turnconfig.Configuration, workspace.WorkspaceFence) (map[string]string, error)
	CleanupTurnPaths(context.Context, string, string, workspace.WorkspaceFence) error
	Discard(context.Context, execution.WorkspaceRef, workspace.WorkspaceFence) error
}

// CapabilityLifecycle renews, drains, and revokes one registered capability grant.
type CapabilityLifecycle interface {
	Renew(mcp.Registration, time.Time) bool
	CloseAndDrain(context.Context, mcp.Registration) error
	Drain(context.Context, mcp.Registration) error
	Revoke(mcp.Registration) bool
}

// RuntimeBindingResolver resolves the complete immutable binding persisted for a generation.
type RuntimeBindingResolver interface {
	ResolveBinding(runtimeprofile.Binding) (runtimeprofile.Profile, error)
}

var (
	_ RuntimeWorkspace    = (*workspace.Lifecycle)(nil)
	_ CapabilityLifecycle = (*mcp.Gateway)(nil)
)

// LauncherConfig supplies stable deployment dependencies.
type LauncherConfig struct {
	Registry                 RuntimeBindingResolver
	Workspace                RuntimeWorkspace
	Gateway                  CapabilityLifecycle
	Execution                execution.Factory
	States                   execution.RetainedState
	MemoryBytes              int64
	StopTimeout              time.Duration
	PathEnvironmentAllowlist []string
	AgentAdapters            map[string]TurnAdapter
}

// MCPRenewal can only extend the authority of the registration captured by its launcher.
type MCPRenewal func(time.Time) bool

// LaunchRequest binds one launch to a claimed Turn's authority and
// application, and carries its checked repository prerequisite and
// per-launch provider credentials.
type LaunchRequest struct {
	Turn                   LaunchAuthority
	Application            LaunchApplication
	LeaseDuration          time.Duration
	Repository             Repository
	ProviderCredentialJSON json.RawMessage
	Stderr                 io.Writer
	PublishMCPRenewal      func(MCPRenewal)
}

func (LaunchRequest) String() string   { return "Agent Turn launch request" }
func (LaunchRequest) GoString() string { return "turnexecution.LaunchRequest{<credentials redacted>}" }

// Launcher composes one epoch-fenced Runtime Process and Agent Session attachment.
type Launcher struct {
	registry                 RuntimeBindingResolver
	workspace                RuntimeWorkspace
	gateway                  CapabilityLifecycle
	execution                execution.Factory
	states                   execution.RetainedState
	memoryBytes              int64
	stopTimeout              time.Duration
	pathEnvironmentAllowlist []string
	agentAdapters            map[string]TurnAdapter
}

// RuntimeHandle retains the attached agent connection and owns deterministic launch cleanup.
type RuntimeHandle struct {
	agent TurnConnection
	turn  LaunchAuthority

	gateway                     CapabilityLifecycle
	registration                mcp.Registration
	registered                  bool
	workspace                   RuntimeWorkspace
	workspaceRef                execution.WorkspaceRef
	sessionPrepared             bool
	sessionPreparationAttempted bool
	creationAttempted           bool
	terminalCapture             *execution.CaptureRef
	assignmentID                string
	turnID                      string
	stepBudget                  *stepbudget.Limit
	engine                      execution.Engine
	process                     execution.Process
	exitObservation             *execution.ExitObservation
	oomRecorded                 bool
	observeExit                 bool
	stopTimeout                 time.Duration
	secrets                     []string
	mcpMutex                    sync.Mutex
	mcpClosed                   bool
	mcpDrained                  bool
	cleanupMutex                sync.Mutex
	processStopped              bool
	processRemoved              bool
	workspaceDiscarded          bool
	scratchCleaned              bool
	scratchPrepared             bool
	discardWorkspace            bool
	engineClosed                bool
}

// NewLauncher validates deployment dependencies before any turn is launched.
func NewLauncher(config LauncherConfig) (*Launcher, error) {
	if nilDependency(config.Registry) || nilDependency(config.Workspace) || nilDependency(config.Gateway) ||
		nilDependency(config.Execution) || nilDependency(config.States) || len(config.AgentAdapters) == 0 {
		return nil, fmt.Errorf("%w: dependency is nil", ErrInvalidLauncher)
	}
	if config.MemoryBytes <= 0 {
		return nil, fmt.Errorf("%w: Agent Turn memory must be positive", ErrInvalidLauncher)
	}
	for reference, adapter := range config.AgentAdapters {
		if strings.TrimSpace(reference) == "" || nilDependency(adapter) {
			return nil, fmt.Errorf("%w: invalid agent adapter", ErrInvalidLauncher)
		}
	}
	if config.StopTimeout < 0 {
		return nil, fmt.Errorf("%w: stop timeout", ErrInvalidLauncher)
	}
	if config.StopTimeout == 0 {
		config.StopTimeout = defaultStopTimeout
	}
	return &Launcher{
		registry: config.Registry, workspace: config.Workspace,
		gateway: config.Gateway, execution: config.Execution,
		states:      config.States,
		memoryBytes: config.MemoryBytes, stopTimeout: config.StopTimeout,
		pathEnvironmentAllowlist: append([]string(nil), config.PathEnvironmentAllowlist...),
		agentAdapters:            cloneAdapters(config.AgentAdapters),
	}, nil
}

// Launch starts and attaches one Runtime Process without submitting a prompt.
// Validating the Turn fence is always its first dependency action.
func (launcher *Launcher) Launch(ctx context.Context, request LaunchRequest) (handle *RuntimeHandle, err error) {
	secrets := launchSecrets(request)
	defer func() {
		if err != nil {
			err = sanitizeLaunchError(err, secrets)
		}
	}()
	if launcher == nil {
		return nil, ErrInvalidLauncher
	}
	if err := validateLaunchRequest(request); err != nil {
		return nil, err
	}
	turn := request.Turn
	keyForTiming := turn.Authority().Key
	steps := startuptiming.New(ctx, slog.Default(), "launcher")
	defer func() {
		steps.Finish(&err, "agent_turn_id", keyForTiming.AgentTurnID, "execution_epoch", keyForTiming.ExecutionEpoch)
	}()
	steps.Next("validate_fence")
	if err := turn.Validate(ctx); err != nil {
		return nil, fmt.Errorf("validate Agent Turn fence before launch: %w", err)
	}
	steps.Next("launch_intent")
	intent, err := request.Application.Launch(ctx)
	if err != nil {
		return nil, err
	}
	if nilDependency(intent.Hooks) {
		return nil, fmt.Errorf("%w: launch hooks", ErrRuntimeBinding)
	}

	steps.Next("runtime_binding")
	runtimeProfile, err := launcher.registry.ResolveBinding(intent.Runtime)
	if err != nil {
		return nil, fmt.Errorf("resolve assigned Runtime Profile: %w", err)
	}
	if err := validateRuntimeProfileBinding(runtimeProfile, intent); err != nil {
		return nil, err
	}
	// The launch intent identifies the claimed execution itself; terminal
	// evidence and Session coordination are bound to that same key.
	if intent.Key != turn.Authority().Key {
		return nil, fmt.Errorf("%w: launch intent execution identity", ErrRuntimeBinding)
	}
	if err := launcher.execution.CheckRequirements(runtimeRequirements(runtimeProfile)); err != nil {
		return nil, fmt.Errorf("validate repository environment capabilities: %w", err)
	}
	adapter := launcher.agentAdapters[runtimeProfile.Contract().Name+"/"+runtimeProfile.Contract().Version]
	if adapter == nil {
		return nil, fmt.Errorf("%w: agent adapter is unavailable", ErrRuntimeBinding)
	}
	revision, err := intent.Hooks.Checkout(request.Repository)
	if err != nil {
		return nil, err
	}

	key := intent.Key
	steps.Next("workspace")
	workspaceRef, err := launcher.workspace.Prepare(ctx, workspace.Preparation{Key: key, Checkout: workspace.Checkout{
		AssignmentID: key.AssignmentID, RepositoryURL: request.Repository.URL,
		Credential: request.Repository.Credential, Revision: revision, ExecutionEpoch: key.ExecutionEpoch,
		Fence: turn.WithFence,
	}})
	if err != nil {
		return nil, fmt.Errorf("prepare isolated Agent workspace: %w", err)
	}
	resources := &RuntimeHandle{
		gateway: launcher.gateway, stopTimeout: launcher.stopTimeout, turn: turn,
		secrets: append([]string(nil), secrets...),
	}
	resources.workspace = launcher.workspace
	resources.workspaceRef = workspaceRef
	resources.workspaceRef.Key = key
	resources.assignmentID = key.AssignmentID
	resources.turnID = key.AgentTurnID
	resources.discardWorkspace = intent.DiscardWorkspace
	// A failed or ambiguously acknowledged create/start may still have dispatched
	// the main environment for an existing Session. Establish its capture need
	// before either operation can fail, not only after Start acknowledges success.
	resources.sessionPrepared = intent.Session.Status != session.StatusCreating || len(intent.Session.RuntimeCapabilities) != 0
	defer func() {
		if err == nil {
			return
		}
		steps.Finish(&err, "agent_turn_id", keyForTiming.AgentTurnID, "execution_epoch", keyForTiming.ExecutionEpoch)
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
		defer cancel()
		if resources.process != nil && resources.sessionPreparationAttempted && !resources.sessionPrepared {
			// Session binding may have committed before continuation/configuration
			// failed. Match recovery's durable requirement before removing its
			// only source of terminal evidence; an unreadable binding is unknown.
			current, bindingErr := request.Application.CurrentSession(cleanupCtx)
			resources.sessionPrepared = bindingErr != nil || current.Status != session.StatusCreating || len(current.RuntimeCapabilities) != 0
			if bindingErr != nil {
				err = errors.Join(err, fmt.Errorf("inspect failed Agent Session preparation: %w", bindingErr))
			}
		}
		if resources.process != nil {
			_, observeErr := resources.ObserveOOM(cleanupCtx)
			if observeErr != nil {
				err = errors.Join(err, observeErr)
			} else if resources.oomRecorded {
				err = errors.Join(err, ErrRuntimeOOMKilled)
			}
		}
		cleanupErr := resources.Cleanup(cleanupCtx)
		if resources.ConfirmedOOM() && !errors.Is(err, ErrRuntimeOOMKilled) {
			err = errors.Join(err, ErrRuntimeOOMKilled)
		}
		err = errors.Join(err, cleanupErr)
		if cleanupErr != nil {
			handle = resources
		} else {
			handle = nil
		}
	}()
	if workspaceRef.Key != key || workspaceRef.Seed != strings.ToLower(revision) {
		return nil, fmt.Errorf("%w: prepared workspace identity", ErrRuntimeBinding)
	}
	steps.Next("turn_configuration")
	toolEnvironment := make(map[string]string)
	// The Turn configuration snapshot is parsed once per launch: it supplies
	// the requested paths, revalidated against this deployment's allowlist,
	// and the step budget frozen when the Turn was prepared.
	var turnConfiguration turnconfig.Configuration
	if len(intent.TurnConfiguration) > 0 {
		if err := json.Unmarshal(intent.TurnConfiguration, &turnConfiguration); err != nil {
			return nil, fmt.Errorf("%w: turn configuration snapshot: %v", ErrRuntimeBinding, err)
		}
	}
	if err := turnConfiguration.Validate(launcher.pathEnvironmentAllowlist); err != nil {
		return nil, fmt.Errorf("%w: turn configuration snapshot: %v", ErrRuntimeBinding, err)
	}
	resources.stepBudget = turnConfiguration.StepBudget
	resources.scratchPrepared = len(turnConfiguration.Directories) != 0
	steps.Next("turn_paths")
	pathEnvironment, err := launcher.workspace.PrepareTurnPaths(ctx, key.AssignmentID, key.AgentTurnID, turnConfiguration, turn.WithFence)
	if err != nil {
		return nil, fmt.Errorf("prepare Agent Turn paths: %w", err)
	}
	for name, value := range pathEnvironment {
		toolEnvironment[name] = value
	}
	steps.Next("refresh_lease")
	expiresAt, err := turn.Refresh(ctx, request.LeaseDuration)
	if err != nil {
		return nil, fmt.Errorf("refresh Agent Turn lease before Runtime Process launch: %w", err)
	}

	steps.Next("register_mcp")
	capabilities, err := intent.Hooks.RegisterCapabilities(expiresAt)
	resources.registration = capabilities.Registration
	secrets = append(secrets, registrationSecrets(capabilities.Registration)...)
	resources.secrets = append(resources.secrets, registrationSecrets(capabilities.Registration)...)
	if err != nil {
		launcher.gateway.Revoke(capabilities.Registration)
		return nil, fmt.Errorf("register per-turn MCP authority: %w", err)
	}
	grant := slices.Clone(capabilities.Grant)
	resources.registered = true
	if request.PublishMCPRenewal != nil {
		request.PublishMCPRenewal(resources.renewMCP)
	}

	steps.Next("runtime_state")
	stateRef, err := turn.State(ctx)
	if err != nil {
		return nil, err
	}
	if stateRef.ParticipantID != key.AssignmentID || stateRef.SessionID != key.AgentSessionID {
		return nil, ErrRuntimeBinding
	}
	if err := launcher.workspace.WithParticipantStorageWriter(ctx, key.AssignmentID, func(ctx context.Context) error { return launcher.states.Ensure(ctx, stateRef) }); err != nil {
		return nil, err
	}
	if err := turn.MarkStateInitialized(ctx, stateRef); err != nil {
		return nil, err
	}
	steps.Next("compile_process")
	spec, err := adapter.BuildProcess(runtimeProfile, key, turn.Correlation().WorkflowID, launcher.memoryBytes, toolEnvironment)
	if err != nil {
		return nil, fmt.Errorf("compile Runtime Process contract: %w", err)
	}
	telemetry.AddAttributes(ctx,
		attribute.String("backend", stateRef.Backend.Family),
		attribute.Int64("configured_memory_bytes", spec.MemoryBytes),
		attribute.Int64("configured_pids_limit", spec.PIDsLimit))
	spec.Workspace = resources.workspaceRef
	spec.State = stateRef
	spec.Command = append([]string{environment.Executable, "run"}, runtimeProfile.Contract().Command...)
	spec.GoldenResources = true
	spec.Environment = environment.BindEnvironment(spec.Environment)
	spec.Requirements = runtimeRequirements(runtimeProfile)
	// Workspace preparation performs unbounded trusted Git I/O. Reacquire
	// current repository authority immediately before dispatch, rather than
	// accepting a token that expired during checkout. Pi installs tools from
	// the working checkout in the Execution Environment; this prerequisite
	// token remains control-plane-only and never enters the adapter or spec.
	steps.Next("repository_credential")
	fresh, credentialErr := intent.Hooks.RepositoryCredential(ctx)
	if fresh != "" {
		secrets = append(secrets, fresh)
		resources.secrets = append(resources.secrets, fresh)
	}
	if credentialErr != nil {
		return nil, fmt.Errorf("refresh repository credential before Runtime Process launch: %w", credentialErr)
	}
	if strings.TrimSpace(fresh) == "" {
		return nil, errors.New("refresh repository credential before Runtime Process launch: repository credential is empty")
	}
	steps.Next("execution_engine")
	engine, err := launcher.execution.New(spec, turn.Ledger())
	if !nilDependency(engine) {
		resources.engine = engine
	}
	if err != nil {
		return nil, fmt.Errorf("create restricted execution engine: %w", err)
	}
	if nilDependency(engine) {
		return nil, errors.New("create restricted execution engine: factory returned nil")
	}
	// The lease-bound ledger commits admission before dispatch. Provisioning must
	// not run inside the Turn fence: its durable evidence operations need the
	// same pool, and lease heartbeats must remain possible during external calls.
	steps.Next("create_process")
	resources.creationAttempted = true
	stderr := request.Stderr
	if stderr == nil {
		stderr = startuptiming.BootstrapWriter(ctx, slog.Default(), key.AgentTurnID, key.ExecutionEpoch)
	}
	process, createErr := engine.Create(ctx, spec, stderr)
	if !nilDependency(process) {
		resources.process = process
	}
	if createErr != nil {
		return nil, fmt.Errorf("create restricted Runtime Process: %w", createErr)
	}
	if nilDependency(process) {
		return nil, errors.New("create restricted Runtime Process: engine returned no process")
	}
	steps.Next("start_process")
	err = turn.WithFence(ctx, func(fenceCtx context.Context) error {
		if startErr := process.Start(fenceCtx); startErr != nil {
			return fmt.Errorf("start restricted Runtime Process: %w", startErr)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("create Runtime Process under Agent Turn fence: %w", err)
	}
	if err := turn.Validate(ctx); err != nil {
		return nil, fmt.Errorf("validate Agent Turn fence after Runtime Process start: %w", err)
	}
	transport := process.Transport()
	if transport == nil {
		return nil, errors.New("start restricted Runtime Process: engine returned no transport")
	}
	// The application launch hook revalidates captured intent against current
	// policy and composes this deployment's guidance for every launch. Its
	// rejection keeps the invalid-binding classification and never reaches the
	// agent adapter.
	steps.Next("materialize_inputs")
	inputs, err := intent.Hooks.Materialize(ctx, LaunchMaterialization{Grant: slices.Clone(grant), StepBudget: cloneStepBudget(turnConfiguration.StepBudget)})
	if err != nil {
		return nil, fmt.Errorf("materialize checked launch inputs: %w", err)
	}
	if !slices.Equal(inputs.MCPTools, grant) {
		return nil, fmt.Errorf("%w: materialized MCP tools differ from the registered grant", ErrRuntimeBinding)
	}
	if inputs.StepBudget != nil && !piresources.SupportsStepBudget(runtimeProfile.Contract().GoldenResourceContract) {
		if inputs.StepBudget.Finite() {
			return nil, fmt.Errorf("%w: finite step budget requires qualified budget-capable Runtime Profile resources", ErrRuntimeBinding)
		}
		inputs.StepBudget = nil // Historical unlimited runtime: usage remains unknown.
	}
	steps.Next("prepare_session")
	resources.sessionPreparationAttempted = true
	prepared, prepareErr := launcher.prepareSession(ctx, adapter, turn, intent.Session, stateRef, turnlaunch.Preparation{Key: key, Transport: transport, Inputs: inputs, MCP: capabilities.Registration.Server, Credentials: request.ProviderCredentialJSON})
	if prepareErr != nil {
		return nil, fmt.Errorf("prepare Agent Session: %w", prepareErr)
	}
	resources.agent = prepared
	resources.sessionPrepared = true
	return resources, nil
}

// prepareSession configures the agent connection and coordinates the durable
// Session around it under the launched Turn's authority. The adapter receives
// neither the authority nor Session coordination.
func (launcher *Launcher) prepareSession(ctx context.Context, adapter TurnAdapter, turn LaunchAuthority, durable session.Record, state execution.StateRef, preparation turnlaunch.Preparation) (TurnConnection, error) {
	connect, err := adapter.Configure(ctx, preparation)
	if err != nil {
		return nil, err
	}
	bound, err := turn.Session(preparation.Key)
	if err != nil {
		return nil, err
	}
	coordinator := session.NewRuntimeCoordinator(bound, turn.Correlation())
	result, err := coordinator.Prepare(ctx, session.RuntimePrepareRequest{Session: durable, State: state, Connect: connect})
	if err != nil {
		return nil, err
	}
	return &coordinatedConnection{coordinator: coordinator, connection: result.Connection}, nil
}

// coordinatedConnection admits each prompt through the Session coordinator
// bound to the launched Turn's authority.
type coordinatedConnection struct {
	coordinator *session.RuntimeCoordinator
	connection  agent.Connection
}

func (c *coordinatedConnection) Prompt(ctx context.Context, durable session.Record, text string, sink agentevent.Sink) (agent.Outcome, error) {
	return c.coordinator.Prompt(ctx, session.RuntimePromptRequest{Session: durable, Connection: c.connection, Text: text, Sink: sink})
}

func (c *coordinatedConnection) Close() error { return c.connection.Close() }

// ObserveOOM saves a stopped Runtime Process's OOM state before resource removal.
// A missing or running process cannot establish an OOM cause.
func (handle *RuntimeHandle) ObserveOOM(ctx context.Context) (bool, error) {
	if handle == nil || handle.process == nil {
		return false, nil
	}
	handle.observeExit = true
	if handle.exitObservation == nil {
		observation, err := handle.process.ObserveExit(ctx)
		if err != nil {
			return false, err
		}
		if observation.Exited && (observation.OOMKilled || observation.ExitCode != 137) {
			handle.exitObservation = &observation
		}
	}
	if handle.exitObservation == nil || !handle.exitObservation.OOMKilled {
		return false, nil
	}
	if !handle.oomRecorded {
		observation := handle.exitObservation
		if err := handle.turn.RecordRuntimeOOM(ctx, string(observation.Resource), observation.ExitCode); err != nil {
			return false, fmt.Errorf("persist Runtime Process OOM before removal: %w", err)
		}
		handle.oomRecorded = true
	}
	return true, nil
}

// ConfirmedOOM reports whether backend OOM exit evidence was recorded before cleanup.
func (handle *RuntimeHandle) ConfirmedOOM() bool {
	return handle != nil && handle.oomRecorded
}

// LaunchExecution exposes Launch through the execution worker's narrow runtime boundary.
func (launcher *Launcher) LaunchExecution(ctx context.Context, request LaunchRequest) (ExecutionRuntime, error) {
	handle, err := launcher.Launch(ctx, request)
	if handle == nil {
		return nil, err
	}
	return handle, err
}

// CloseMCP revokes MCP authority, cancels admitted mutations, and waits for
// them to reach a durable terminal or recoverable state.
func (handle *RuntimeHandle) CloseMCP(ctx context.Context) error {
	return handle.closeMCP(ctx, true)
}

// DrainMCP revokes MCP authority and waits for admitted mutations to finish
// without cancelling them: a cancelled Turn keeps the effects it admitted.
func (handle *RuntimeHandle) DrainMCP(ctx context.Context) error {
	return handle.closeMCP(ctx, false)
}

func (handle *RuntimeHandle) closeMCP(ctx context.Context, cancelAdmitted bool) (err error) {
	if handle == nil {
		return nil
	}
	defer func() {
		if err != nil {
			err = sanitizeLaunchError(err, handle.secrets)
		}
	}()
	handle.mcpMutex.Lock()
	defer handle.mcpMutex.Unlock()
	if handle.mcpDrained || handle.gateway == nil || !handle.registered {
		return nil
	}
	handle.mcpClosed = true
	drain := handle.gateway.Drain
	if cancelAdmitted {
		drain = handle.gateway.CloseAndDrain
	}
	drainErr := drain(ctx, handle.registration)
	if drainErr == nil || errors.Is(drainErr, mcp.ErrMutationDrainUnresolved) {
		handle.mcpDrained = true
	}
	return drainErr
}

func (handle *RuntimeHandle) renewMCP(expiresAt time.Time) bool {
	if handle == nil {
		return false
	}
	handle.mcpMutex.Lock()
	defer handle.mcpMutex.Unlock()
	if handle.mcpClosed {
		return true
	}
	return handle.gateway != nil && handle.registered && handle.gateway.Renew(handle.registration, expiresAt)
}

// AgentConnection is the prepared agent connection of the launched Turn.
func (handle *RuntimeHandle) AgentConnection() TurnConnection {
	if handle == nil {
		return nil
	}
	return handle.agent
}

// PreparedStepBudget is the step budget frozen when the Turn was prepared, as
// read from the launch's Turn configuration snapshot.
func (handle *RuntimeHandle) PreparedStepBudget() *stepbudget.Limit {
	if handle == nil {
		return nil
	}
	return cloneStepBudget(handle.stepBudget)
}

func cloneAdapters(adapters map[string]TurnAdapter) map[string]TurnAdapter {
	result := make(map[string]TurnAdapter, len(adapters))
	for key, value := range adapters {
		result[key] = value
	}
	return result
}

func cloneStepBudget(limit *stepbudget.Limit) *stepbudget.Limit {
	if limit == nil {
		return nil
	}
	clone := *limit
	return &clone
}

// Cleanup drains MCP authority, stops execution, seals terminal evidence, and then removes resources.
func (handle *RuntimeHandle) Cleanup(ctx context.Context) (err error) {
	if handle == nil {
		return nil
	}
	defer func() {
		if err != nil {
			err = sanitizeLaunchError(err, handle.secrets)
		}
	}()
	handle.cleanupMutex.Lock()
	defer handle.cleanupMutex.Unlock()
	if handle.observeExit && handle.process != nil && !handle.processRemoved {
		observeCtx, cancel := handle.teardownContext(ctx)
		_, observeErr := handle.ObserveOOM(observeCtx)
		cancel()
		if observeErr != nil {
			return fmt.Errorf("observe Runtime Process before cleanup: %w", observeErr)
		}
	}

	var cleanupErrors []error
	if err := handle.CloseMCP(ctx); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("close and drain MCP authority: %w", err))
	}
	if handle.agent != nil {
		if err := handle.agent.Close(); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("close agent transport: %w", err))
		} else {
			handle.agent = nil
		}
	}
	if handle.process != nil && !handle.processRemoved {
		if !handle.processStopped {
			stopCtx, cancelStop := handle.teardownContext(ctx)
			err := handle.process.Stop(stopCtx, handle.stopTimeout)
			cancelStop()
			if err != nil {
				cleanupErrors = append(cleanupErrors, err)
			} else {
				handle.processStopped = true
			}
		}
		// A drain timeout or an unconfirmed stop cannot authorize destruction of
		// the environment needed to retry the terminal observation.
		if handle.processStopped && (!handle.registered || handle.mcpDrained) {
			captureReady := handle.terminalCapture != nil
			if !handle.sessionPrepared {
				proofCtx, cancelProof := handle.teardownContext(ctx)
				proofErr := handle.turn.RecordUnpromptedCleanup(proofCtx)
				cancelProof()
				if proofErr != nil {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("record preparation-only Runtime Process cleanup: %w", proofErr))
				} else {
					captureReady = true
				}
			} else if !captureReady {
				captureCtx, cancelCapture := handle.teardownContext(ctx)
				ref, captureErr := captureTerminalWorkspace(captureCtx, handle.workspaceRef.Key, handle.workspace.Capture, handle.turn.WithCleanupFence)
				cancelCapture()
				if captureErr != nil {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("capture stopped Agent Turn workspace: %w", captureErr))
				} else {
					handle.terminalCapture = &ref
					captureReady = true
				}
			}
			if captureReady {
				removeCtx, cancelRemove := handle.teardownContext(ctx)
				err := handle.process.Remove(removeCtx)
				cancelRemove()
				if err != nil {
					cleanupErrors = append(cleanupErrors, err)
				} else {
					handle.processRemoved = true
				}
			}
		}
	}
	if handle.process == nil && handle.engine != nil && !handle.processRemoved {
		if handle.creationAttempted {
			// A missing process handle is not no-dispatch evidence. Exact-key
			// recovery must stop and capture any ambiguously created environment.
			cleanupErrors = append(cleanupErrors, errors.New("terminal capture unavailable after ambiguous Runtime Process creation; exact-key recovery required"))
		} else {
			removeCtx, cancel := handle.teardownContext(ctx)
			err := handle.engine.EnsureAbsent(removeCtx)
			cancel()
			if err != nil {
				cleanupErrors = append(cleanupErrors, err)
			} else {
				handle.processRemoved = true
			}
		}
	}
	processRemoved := handle.processRemoved || handle.process == nil && handle.engine == nil
	if processRemoved && handle.scratchPrepared && handle.workspace != nil && !handle.scratchCleaned {
		if err := handle.workspace.CleanupTurnPaths(ctx, handle.assignmentID, handle.turnID, handle.turn.WithCleanupFence); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("clean Agent Turn scratch: %w", err))
		} else {
			handle.scratchCleaned = true
		}
	}
	if processRemoved && handle.discardWorkspace && handle.workspace != nil && !handle.workspaceDiscarded {
		if err := handle.workspace.Discard(ctx, handle.workspaceRef, handle.turn.WithCleanupFence); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("discard Reviewer workspace: %w", err))
		} else {
			handle.workspaceDiscarded = true
		}
	}
	if processRemoved && handle.engine != nil && !handle.engineClosed {
		if err := handle.engine.Close(); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("close execution engine: %w", err))
		} else {
			handle.engineClosed = true
		}
	}
	return errors.Join(cleanupErrors...)
}

func terminalCaptureRequest(key execution.Key) execution.CaptureRequest {
	return execution.CaptureRequest{
		Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture,
	}
}

// Capture transfer and sealing run outside database transactions so heartbeats
// and recovery can progress. Both admission and adoption require a short fence.
func captureTerminalWorkspace(ctx context.Context, key execution.Key,
	capture func(context.Context, execution.CaptureRequest) (execution.CaptureRef, error),
	fence workspace.WorkspaceFence) (execution.CaptureRef, error) {
	validate := func(context.Context) error { return nil }
	if err := fence(ctx, validate); err != nil {
		return execution.CaptureRef{}, fmt.Errorf("admit terminal workspace capture: %w", err)
	}
	request := terminalCaptureRequest(key)
	ref, err := capture(ctx, request)
	if err != nil {
		return execution.CaptureRef{}, err
	}
	if ref.Request != request || len(ref.SHA256) != 64 {
		return execution.CaptureRef{}, fmt.Errorf("%w: terminal capture identity", ErrRuntimeBinding)
	}
	if err := fence(ctx, validate); err != nil {
		return execution.CaptureRef{}, fmt.Errorf("adopt sealed terminal workspace capture: %w", err)
	}
	return ref, nil
}

func (handle *RuntimeHandle) teardownContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), handle.stopTimeout)
}

func validateLaunchRequest(request LaunchRequest) error {
	if nilDependency(request.Turn) || nilDependency(request.Application) {
		return ErrInvalidLaunchRequest
	}
	key := request.Turn.Authority().Key
	repository := request.Repository
	if key.AgentTurnID == "" || key.ExecutionEpoch <= 0 ||
		request.LeaseDuration < time.Microsecond || request.LeaseDuration > maximumWorkerDuration ||
		strings.TrimSpace(repository.URL) == "" ||
		strings.TrimSpace(repository.DefaultBranch) == "" || strings.TrimSpace(repository.DefaultBranch) != repository.DefaultBranch ||
		strings.TrimSpace(repository.DefaultRevision) == "" ||
		strings.TrimSpace(repository.Credential) == "" || len(request.ProviderCredentialJSON) == 0 {
		return ErrInvalidLaunchRequest
	}
	return nil
}

func validateRuntimeProfileBinding(runtimeProfile runtimeprofile.Profile, intent LaunchIntent) error {
	contract := runtimeProfile.Contract()
	binding := intent.Runtime
	if contract.Name != binding.Name || contract.Version != binding.Version ||
		runtimeProfile.ContentSHA256() != binding.ContentSHA256 || contract.Image != binding.Image ||
		intent.SessionRuntime != binding {
		return ErrRuntimeBinding
	}
	return nil
}

func runtimeRequirements(profile runtimeprofile.Profile) []execution.Requirement {
	requirements := []execution.Requirement{execution.ToolInstallation}
	if environment := profile.Contract().RepositoryEnvironment; environment != nil {
		for _, requirement := range environment.Requirements {
			if requirement != string(execution.ToolInstallation) {
				requirements = append(requirements, execution.Requirement(requirement))
			}
		}
	}
	return requirements
}

func launchSecrets(request LaunchRequest) []string {
	secrets := []string{request.Repository.Credential, string(request.ProviderCredentialJSON)}
	var decoded any
	if json.Unmarshal(request.ProviderCredentialJSON, &decoded) == nil {
		collectStringSecrets(decoded, &secrets)
	}
	return secrets
}

func registrationSecrets(registration mcp.Registration) []string {
	secrets := make([]string, 0, len(registration.Server.Headers)*2)
	for _, header := range registration.Server.Headers {
		secrets = append(secrets, header.Value)
		if token, found := strings.CutPrefix(header.Value, "Bearer "); found {
			secrets = append(secrets, token)
		}
	}
	return secrets
}
