package agentturn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	piresources "github.com/jozala/omnigrex/agent/pi"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/environment"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
)

var (
	ErrInvalidLauncher      = errors.New("invalid Runtime Process Launcher")
	ErrInvalidLaunchRequest = errors.New("invalid Runtime Process launch request")
	ErrRuntimeBinding       = errors.New("Runtime Process binding mismatch")
)

const (
	defaultCleanupTimeout = 10 * time.Second
	defaultStopTimeout    = 10 * time.Second
)

// LauncherStore supplies launch context only under an already-acquired Agent Turn fence.
type LauncherStore interface {
	AgentTurnState(context.Context, store.AgentTurnLease) (execution.StateRef, error)
	MarkAgentTurnStateInitialized(context.Context, store.AgentTurnLease, execution.StateRef) error
	ExecutionLedger(store.AgentTurnLease) execution.Ledger
	ValidateTurnFence(context.Context, store.AgentTurnLease) error
	RefreshAgentTurnLease(context.Context, store.AgentTurnLease, time.Duration) (store.AgentTurnLease, error)
	GetAgentTurnExecutionContext(context.Context, store.AgentTurnLease) (store.AgentTurnExecutionContext, error)
	WithAgentTurnFence(context.Context, store.AgentTurnLease, func(context.Context) error) error
	WithAgentTurnCleanupFence(context.Context, store.AgentTurnLease, func(context.Context) error) error
	RecordAgentTurnRuntimeOOM(context.Context, store.AgentTurnLease, string, int) error
	RecordAgentTurnUnpromptedCleanup(context.Context, store.AgentTurnLease) error
	AgentTurnSession(store.AgentTurnLease, execution.Key) (session.TurnSession, error)
}

// TurnAdapter is selected by composition, never by Workflow or backend policy.
// It compiles the Runtime Process contract and configures the agent
// connection; the Launcher coordinates the durable Session around it.
type TurnAdapter interface {
	BuildProcess(runtimeprofile.Profile, execution.Key, string, int64, map[string]string) (execution.Request, error)
	Configure(context.Context, turnlaunch.Preparation) (turnlaunch.Connect, error)
}

// TurnConnection is the prepared agent connection of one launched Turn. Its
// prompts are admitted only under the Turn authority bound at launch.
type TurnConnection interface {
	Prompt(context.Context, store.AgentSession, string, agentevent.Sink) (agent.Outcome, error)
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

// MCPRegistrar issues, drains, and revokes exact per-turn MCP authority.
type MCPRegistrar interface {
	Register(mcp.TokenScope) (mcp.Registration, error)
	Renew(mcp.Registration, time.Time) bool
	CloseAndDrain(context.Context, mcp.Registration) error
	Revoke(mcp.Registration) bool
}

// RuntimeProcess is the restricted process resource owned by a launch.
type RuntimeProcess = execution.Process

// RuntimeEngine creates one stopped process under a compiled Runtime Policy.
type RuntimeEngine = execution.Engine

// RuntimeEngineFactory binds an engine to the exact policy compiled for a launch.
type RuntimeEngineFactory = execution.Factory

// RuntimeBindingResolver resolves the complete immutable binding persisted for a generation.
type RuntimeBindingResolver interface {
	ResolveBinding(runtimeprofile.Binding) (runtimeprofile.Profile, error)
}

var (
	_ LauncherStore    = (*store.Store)(nil)
	_ RuntimeWorkspace = (*workspace.Lifecycle)(nil)
	_ MCPRegistrar     = (*mcp.Gateway)(nil)
)

// LauncherConfig supplies stable deployment dependencies.
type LauncherConfig struct {
	Store                    LauncherStore
	Registry                 RuntimeBindingResolver
	Workspace                RuntimeWorkspace
	Gateway                  MCPRegistrar
	Execution                RuntimeEngineFactory
	States                   execution.RetainedState
	DeveloperCredentials     RepositoryCredentialProvider
	ReviewerCredentials      RepositoryCredentialProvider
	MemoryBytes              int64
	StopTimeout              time.Duration
	Policies                 role.PolicyCatalog
	PathEnvironmentAllowlist []string
	Definition               workflow.Definition
	OperatorInstructions     agentinstructions.Operator
	AgentAdapters            map[string]TurnAdapter
}

// MCPRenewal can only extend the authority of the registration captured by its launcher.
type MCPRenewal func(time.Time) bool

// LaunchRequest contains per-turn credentials and exact repository revisions.
type LaunchRequest struct {
	Lease                  store.AgentTurnLease
	LeaseDuration          time.Duration
	RepositoryURL          string
	DefaultBranchName      string
	DefaultBranchSHA       string
	InitialFeatureBranch   string
	RepositoryCredential   string
	ProviderCredentialJSON json.RawMessage
	Stderr                 io.Writer
	PublishMCPRenewal      func(MCPRenewal)
}

func (LaunchRequest) String() string   { return "Agent Turn launch request" }
func (LaunchRequest) GoString() string { return "agentturn.LaunchRequest{<credentials redacted>}" }

// Launcher composes one epoch-fenced Runtime Process and Agent Session attachment.
type Launcher struct {
	store                    LauncherStore
	registry                 RuntimeBindingResolver
	workspace                RuntimeWorkspace
	gateway                  MCPRegistrar
	execution                RuntimeEngineFactory
	states                   execution.RetainedState
	developerCredentials     RepositoryCredentialProvider
	reviewerCredentials      RepositoryCredentialProvider
	memoryBytes              int64
	stopTimeout              time.Duration
	policies                 role.PolicyCatalog
	pathEnvironmentAllowlist []string
	definition               workflow.Definition
	operatorInstructions     agentinstructions.Operator
	agentAdapters            map[string]TurnAdapter
}

// RuntimeHandle retains the attached agent connection and owns deterministic launch cleanup.
type RuntimeHandle struct {
	agent TurnConnection
	lease store.AgentTurnLease

	gateway                     MCPRegistrar
	registration                mcp.Registration
	registered                  bool
	workspace                   RuntimeWorkspace
	workspaceRef                execution.WorkspaceRef
	sessionPrepared             bool
	sessionPreparationAttempted bool
	creationAttempted           bool
	terminalCapture             *execution.CaptureRef
	store                       LauncherStore
	assignmentID                string
	engine                      RuntimeEngine
	process                     RuntimeProcess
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
	if nilInterface(config.Store) || nilInterface(config.Registry) || nilInterface(config.Workspace) ||
		nilInterface(config.Gateway) || nilInterface(config.Execution) || nilInterface(config.States) ||
		nilInterface(config.DeveloperCredentials) || nilInterface(config.ReviewerCredentials) || len(config.AgentAdapters) == 0 {
		return nil, fmt.Errorf("%w: dependency is nil", ErrInvalidLauncher)
	}
	if config.MemoryBytes <= 0 {
		return nil, fmt.Errorf("%w: Agent Turn memory must be positive", ErrInvalidLauncher)
	}
	for reference, adapter := range config.AgentAdapters {
		if strings.TrimSpace(reference) == "" || nilInterface(adapter) {
			return nil, fmt.Errorf("%w: invalid agent adapter", ErrInvalidLauncher)
		}
	}
	if config.StopTimeout < 0 {
		return nil, fmt.Errorf("%w: stop timeout", ErrInvalidLauncher)
	}
	if config.StopTimeout == 0 {
		config.StopTimeout = defaultStopTimeout
	}
	if len(config.Policies.Roles()) == 0 {
		config.Policies = role.BuiltinPolicyCatalog()
	}
	if !config.Definition.Valid() {
		var err error
		config.Definition, err = workflow.NewBuiltinDefinition(role.BuiltinCatalog())
		if err != nil {
			return nil, fmt.Errorf("%w: Workflow Definition: %v", ErrInvalidLauncher, err)
		}
	}
	return &Launcher{
		store: config.Store, registry: config.Registry, workspace: config.Workspace,
		gateway: config.Gateway, execution: config.Execution,
		states:               config.States,
		developerCredentials: config.DeveloperCredentials, reviewerCredentials: config.ReviewerCredentials,
		memoryBytes: config.MemoryBytes,
		stopTimeout: config.StopTimeout, policies: config.Policies,
		pathEnvironmentAllowlist: append([]string(nil), config.PathEnvironmentAllowlist...),
		definition:               config.Definition, operatorInstructions: config.OperatorInstructions,
		agentAdapters: cloneAdapters(config.AgentAdapters),
	}, nil
}

// legacyToolGrant compiles the explicit MCP tool grant for a legacy Workflow
// Agent Turn: the full tool set of the Role's current Role Policy. The gateway
// never expands an empty grant, so the Role set is always supplied here.
func legacyToolGrant(policy role.Policy) []string {
	return slices.Clone(policy.MCPTools)
}

// launchCredentialProvider selects the authority for trusted repository preparation.
func (launcher *Launcher) launchCredentialProvider(policy role.Policy) (RepositoryCredentialProvider, error) {
	switch policy.RepositoryCredentialAuthority {
	case role.OrchestratorAuthority:
		return launcher.developerCredentials, nil
	case role.ReviewerAuthority:
		return launcher.reviewerCredentials, nil
	default:
		return nil, fmt.Errorf("%w: repository credential authority", ErrRuntimeBinding)
	}
}

// Launch starts and attaches one Runtime Process without submitting a prompt.
// ValidateTurnFence is always its first dependency action.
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
	if err := launcher.store.ValidateTurnFence(ctx, request.Lease); err != nil {
		return nil, fmt.Errorf("validate Agent Turn fence before launch: %w", err)
	}
	var stateRef execution.StateRef
	var spec execution.Request
	execution, err := launcher.store.GetAgentTurnExecutionContext(ctx, request.Lease)
	if err != nil {
		return nil, fmt.Errorf("get fenced Agent Turn execution context: %w", err)
	}
	if err := validateExecutionBinding(execution, request.Lease); err != nil {
		return nil, err
	}
	rolePolicy, ok := launcher.policies.Lookup(execution.Participant.Role)
	if !ok {
		return nil, fmt.Errorf("%w: Role policy", ErrRuntimeBinding)
	}

	runtimeProfile, err := launcher.registry.ResolveBinding(runtimeprofile.Binding{
		Name: execution.Participant.RuntimeProfileName, Version: execution.Participant.RuntimeProfileVersion,
		ContentSHA256: execution.Participant.RuntimeProfileContentSHA256,
		Image:         execution.Participant.RuntimeImageDigest,
	})
	if err != nil {
		return nil, fmt.Errorf("resolve assigned Runtime Profile: %w", err)
	}
	if err := validateRuntimeProfileBinding(runtimeProfile, execution); err != nil {
		return nil, err
	}
	if err := launcher.execution.CheckRequirements(runtimeRequirements(runtimeProfile)); err != nil {
		return nil, fmt.Errorf("validate repository environment capabilities: %w", err)
	}
	adapter := launcher.agentAdapters[runtimeProfile.Contract().Name+"/"+runtimeProfile.Contract().Version]
	if adapter == nil {
		return nil, fmt.Errorf("%w: agent adapter is unavailable", ErrRuntimeBinding)
	}
	revision, branch, headSHA, pullRequest, err := checkoutSelection(execution, request, rolePolicy)
	if err != nil {
		return nil, err
	}

	key := runtimeKey(execution)
	workspaceRef, err := launcher.workspace.Prepare(ctx, workspace.Preparation{Key: key, Checkout: workspace.Checkout{
		AssignmentID: execution.Participant.ID, RepositoryURL: request.RepositoryURL,
		Credential: request.RepositoryCredential, Revision: revision, ExecutionEpoch: request.Lease.ExecutionEpoch,
		Fence: func(ctx context.Context, operation func(context.Context) error) error {
			return launcher.store.WithAgentTurnFence(ctx, request.Lease, operation)
		},
	}})
	if err != nil {
		return nil, fmt.Errorf("prepare isolated Agent workspace: %w", err)
	}
	resources := &RuntimeHandle{
		gateway: launcher.gateway, stopTimeout: launcher.stopTimeout, lease: request.Lease,
		store:   launcher.store,
		secrets: append([]string(nil), secrets...),
	}
	resources.workspace = launcher.workspace
	resources.workspaceRef = workspaceRef
	resources.workspaceRef.Key = key
	resources.store = launcher.store
	resources.assignmentID = execution.Participant.ID
	resources.discardWorkspace = rolePolicy.DiscardWorkspace
	// A failed or ambiguously acknowledged create/start may still have dispatched
	// the main environment for an existing Session. Establish its capture need
	// before either operation can fail, not only after Start acknowledges success.
	resources.sessionPrepared = execution.Session.Status != store.AgentSessionCreating || len(execution.Session.RuntimeCapabilities) != 0
	defer func() {
		if err == nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
		defer cancel()
		if resources.process != nil && resources.sessionPreparationAttempted && !resources.sessionPrepared {
			// Session binding may have committed before continuation/configuration
			// failed. Match recovery's durable requirement before removing its
			// only source of terminal evidence; an unreadable binding is unknown.
			current, bindingErr := launcher.store.GetAgentTurnExecutionContext(cleanupCtx, resources.lease)
			resources.sessionPrepared = bindingErr != nil || current.Session.Status != store.AgentSessionCreating || len(current.Session.RuntimeCapabilities) != 0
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
	toolEnvironment := make(map[string]string)
	var turnConfiguration turnconfig.Configuration
	if len(execution.Turn.TurnConfiguration) > 0 {
		if err := json.Unmarshal(execution.Turn.TurnConfiguration, &turnConfiguration); err != nil {
			return nil, fmt.Errorf("%w: turn configuration snapshot: %v", ErrRuntimeBinding, err)
		}
	}
	if err := turnConfiguration.Validate(launcher.pathEnvironmentAllowlist); err != nil {
		return nil, fmt.Errorf("%w: turn configuration snapshot: %v", ErrRuntimeBinding, err)
	}
	resources.scratchPrepared = len(turnConfiguration.Directories) != 0
	pathEnvironment, err := launcher.workspace.PrepareTurnPaths(ctx, execution.Participant.ID, execution.Turn.ID, turnConfiguration,
		func(ctx context.Context, operation func(context.Context) error) error {
			return launcher.store.WithAgentTurnFence(ctx, request.Lease, operation)
		})
	if err != nil {
		return nil, fmt.Errorf("prepare Agent Turn paths: %w", err)
	}
	for name, value := range pathEnvironment {
		toolEnvironment[name] = value
	}
	refreshedLease, err := launcher.store.RefreshAgentTurnLease(ctx, request.Lease, request.LeaseDuration)
	if err != nil {
		return nil, fmt.Errorf("refresh Agent Turn lease before Runtime Process launch: %w", err)
	}
	request.Lease = refreshedLease
	resources.lease = refreshedLease

	registration, err := launcher.gateway.Register(mcp.TokenScope{
		RuntimeProfileName: execution.Participant.RuntimeProfileName, RuntimeProfileVersion: execution.Participant.RuntimeProfileVersion,
		Lease: request.Lease, WorkflowID: execution.WorkflowID, Role: execution.Participant.Role,
		Repository: mcp.RepositoryScope{ID: execution.Repository.ID, Owner: execution.Repository.Owner, Name: execution.Repository.Name},
		Issue:      mcp.IssueScope{ID: execution.Issue.ID, Number: execution.Issue.Number}, PullRequest: pullRequest,
		Branch: branch, BranchExists: execution.Publication != nil || execution.ChangeProposal != nil,
		RecoveredPublication: execution.Publication != nil,
		DefaultBranch:        request.DefaultBranchName, HeadSHA: headSHA, AllowedTools: legacyToolGrant(rolePolicy),
		ExpiresAt: request.Lease.LeaseExpiresAt,
	})
	resources.registration = registration
	secrets = append(secrets, registrationSecrets(registration)...)
	resources.secrets = append(resources.secrets, registrationSecrets(registration)...)
	if err != nil {
		launcher.gateway.Revoke(registration)
		return nil, fmt.Errorf("register per-turn MCP authority: %w", err)
	}
	resources.registered = true
	if request.PublishMCPRenewal != nil {
		request.PublishMCPRenewal(resources.renewMCP)
	}

	stateRef, err = launcher.store.AgentTurnState(ctx, request.Lease)
	if err != nil {
		return nil, err
	}
	if stateRef.ParticipantID != key.AssignmentID || stateRef.SessionID != key.AgentSessionID {
		return nil, ErrRuntimeBinding
	}
	if err := launcher.workspace.WithParticipantStorageWriter(ctx, key.AssignmentID, func(ctx context.Context) error { return launcher.states.Ensure(ctx, stateRef) }); err != nil {
		return nil, err
	}
	if err := launcher.store.MarkAgentTurnStateInitialized(ctx, request.Lease, stateRef); err != nil {
		return nil, err
	}
	spec, err = adapter.BuildProcess(runtimeProfile, runtimeKey(execution), execution.WorkflowID, launcher.memoryBytes, toolEnvironment)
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
	provider, err := launcher.launchCredentialProvider(rolePolicy)
	if err != nil {
		return nil, err
	}
	fresh, credentialErr := provider.RepositoryCredential(ctx, execution.Repository.Owner, execution.Repository.Name)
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
	engine, err := launcher.execution.New(spec, launcher.store.ExecutionLedger(request.Lease))
	if !nilInterface(engine) {
		resources.engine = engine
	}
	if err != nil {
		return nil, fmt.Errorf("create restricted execution engine: %w", err)
	}
	if nilInterface(engine) {
		return nil, errors.New("create restricted execution engine: factory returned nil")
	}
	// The lease-bound ledger commits admission before dispatch. Provisioning must
	// not run inside WithAgentTurnFence: its durable evidence operations need the
	// same pool, and lease heartbeats must remain possible during external calls.
	resources.creationAttempted = true
	process, createErr := engine.Create(ctx, spec, request.Stderr)
	if !nilInterface(process) {
		resources.process = process
	}
	if createErr != nil {
		return nil, fmt.Errorf("create restricted Runtime Process: %w", createErr)
	}
	if nilInterface(process) {
		return nil, errors.New("create restricted Runtime Process: engine returned no process")
	}
	err = launcher.store.WithAgentTurnFence(ctx, request.Lease, func(fenceCtx context.Context) error {
		if startErr := process.Start(fenceCtx); startErr != nil {
			return fmt.Errorf("start restricted Runtime Process: %w", startErr)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("create Runtime Process under Agent Turn fence: %w", err)
	}
	if err := launcher.store.ValidateTurnFence(ctx, request.Lease); err != nil {
		return nil, fmt.Errorf("validate Agent Turn fence after Runtime Process start: %w", err)
	}
	transport := process.Transport()
	if transport == nil {
		return nil, errors.New("start restricted Runtime Process: engine returned no transport")
	}
	stage, ok := launcher.definition.Stage(execution.Turn.Stage)
	if !ok || stage.Role != rolePolicy.Role || !launcher.definition.AcceptsPurpose(stage.ID, execution.Turn.Purpose) {
		return nil, ErrRuntimeBinding
	}
	runtimeBudget := turnConfiguration.StepBudget
	if runtimeBudget != nil && !piresources.SupportsStepBudget(runtimeProfile.Contract().GoldenResourceContract) {
		if runtimeBudget.Finite() {
			return nil, fmt.Errorf("%w: finite step budget requires qualified budget-capable Runtime Profile resources", ErrRuntimeBinding)
		}
		runtimeBudget = nil // Historical unlimited runtime: usage remains unknown.
	}
	resources.sessionPreparationAttempted = true
	prepared, prepareErr := launcher.prepareSession(ctx, adapter, request.Lease, execution.Session, stateRef, turnlaunch.Preparation{Key: runtimeKey(execution), StepBudget: runtimeBudget, Transport: transport, Profile: execution.Turn.AgentProfileConfig, ProfileName: execution.Participant.AgentProfileName, Policy: rolePolicy, Stage: stage, Purpose: execution.Turn.Purpose, Operator: launcher.operatorInstructions, MCP: registration.Server, Credentials: request.ProviderCredentialJSON})
	if prepareErr != nil {
		return nil, fmt.Errorf("prepare Agent Session: %w", prepareErr)
	}
	resources.agent = prepared
	resources.sessionPrepared = true
	return resources, nil
}

// prepareSession configures the agent connection and coordinates the durable
// Session around it under the launched Turn's authority. The adapter receives
// neither the lease nor Session coordination.
func (launcher *Launcher) prepareSession(ctx context.Context, adapter TurnAdapter, lease store.AgentTurnLease, durable store.AgentSession, state execution.StateRef, preparation turnlaunch.Preparation) (TurnConnection, error) {
	connect, err := adapter.Configure(ctx, preparation)
	if err != nil {
		return nil, err
	}
	turn, err := launcher.store.AgentTurnSession(lease, preparation.Key)
	if err != nil {
		return nil, err
	}
	coordinator := session.NewRuntimeCoordinator(turn, session.Correlation{WorkflowID: lease.JobLease.WorkflowID, RetryOfTurnID: lease.RetryOfTurnID})
	result, err := coordinator.Prepare(ctx, session.RuntimePrepareRequest{Session: durable.SessionRecord(), State: state, Connect: session.RuntimeConnect(connect)})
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

func (c *coordinatedConnection) Prompt(ctx context.Context, durable store.AgentSession, text string, sink agentevent.Sink) (agent.Outcome, error) {
	return c.coordinator.Prompt(ctx, session.RuntimePromptRequest{Session: durable.SessionRecord(), Connection: c.connection, Text: text, Sink: sink})
}

func (c *coordinatedConnection) Close() error { return c.connection.Close() }

// ErrRuntimeOOMKilled is attached only to a backend-confirmed and durably recorded OOM exit.
var ErrRuntimeOOMKilled = errors.New("Runtime Process was OOM-killed")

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
		if err := handle.store.RecordAgentTurnRuntimeOOM(ctx, handle.lease, string(observation.Resource), observation.ExitCode); err != nil {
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

// CloseMCP revokes MCP authority and waits for admitted mutations to reach durable completion.
func (handle *RuntimeHandle) CloseMCP(ctx context.Context) (err error) {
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
	drainErr := handle.gateway.CloseAndDrain(ctx, handle.registration)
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

// CurrentLease returns the lease whose expiration was refreshed immediately before MCP registration.
func (handle *RuntimeHandle) CurrentLease() store.AgentTurnLease {
	if handle == nil {
		return store.AgentTurnLease{}
	}
	return handle.lease
}

func (handle *RuntimeHandle) AgentConnection() TurnConnection {
	if handle == nil {
		return nil
	}
	return handle.agent
}

func cloneAdapters(adapters map[string]TurnAdapter) map[string]TurnAdapter {
	result := make(map[string]TurnAdapter, len(adapters))
	for key, value := range adapters {
		result[key] = value
	}
	return result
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
				proofErr := handle.store.RecordAgentTurnUnpromptedCleanup(proofCtx, handle.lease)
				cancelProof()
				if proofErr != nil {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("record preparation-only Runtime Process cleanup: %w", proofErr))
				} else {
					captureReady = true
				}
			} else if !captureReady {
				captureCtx, cancelCapture := handle.teardownContext(ctx)
				fence := func(ctx context.Context, operation func(context.Context) error) error {
					return handle.store.WithAgentTurnCleanupFence(ctx, handle.lease, operation)
				}
				ref, captureErr := captureTerminalWorkspace(captureCtx, handle.workspaceRef.Key, handle.workspace.Capture, fence)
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
		fence := func(ctx context.Context, operation func(context.Context) error) error {
			return handle.store.WithAgentTurnCleanupFence(ctx, handle.lease, operation)
		}
		if err := handle.workspace.CleanupTurnPaths(ctx, handle.assignmentID, handle.lease.ID, fence); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("clean Agent Turn scratch: %w", err))
		} else {
			handle.scratchCleaned = true
		}
	}
	if processRemoved && handle.discardWorkspace && handle.workspace != nil && !handle.workspaceDiscarded {
		fence := func(ctx context.Context, operation func(context.Context) error) error {
			return handle.store.WithAgentTurnCleanupFence(ctx, handle.lease, operation)
		}
		if err := handle.workspace.Discard(ctx, handle.workspaceRef, fence); err != nil {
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
	if request.Lease.ID == "" || request.Lease.ExecutionEpoch <= 0 || request.Lease.OwnerID == "" || request.Lease.OwnerToken == "" ||
		request.Lease.LeaseExpiresAt.IsZero() || request.LeaseDuration < time.Microsecond || request.LeaseDuration > maximumWorkerDuration ||
		strings.TrimSpace(request.RepositoryURL) == "" ||
		strings.TrimSpace(request.DefaultBranchName) == "" || strings.TrimSpace(request.DefaultBranchName) != request.DefaultBranchName ||
		strings.TrimSpace(request.DefaultBranchSHA) == "" ||
		strings.TrimSpace(request.RepositoryCredential) == "" || len(request.ProviderCredentialJSON) == 0 {
		return ErrInvalidLaunchRequest
	}
	return nil
}

func validateExecutionBinding(execution store.AgentTurnExecutionContext, lease store.AgentTurnLease) error {
	if execution.WorkflowID == "" || execution.WorkflowID != lease.JobLease.WorkflowID ||
		execution.Participant.ID != lease.AgentParticipantID || execution.Participant.WorkflowID != execution.WorkflowID ||
		execution.Session.ID != lease.AgentSessionID || execution.Session.AgentParticipantID != execution.Participant.ID ||
		execution.Turn.ID != lease.ID || execution.Turn.AgentParticipantID != lease.AgentParticipantID ||
		execution.Turn.AgentSessionID != lease.AgentSessionID || execution.Turn.ExecutionEpoch != lease.ExecutionEpoch ||
		execution.Turn.ControlRevision != lease.ControlRevision || execution.Session.ControlRevision != lease.ControlRevision ||
		execution.Session.NextExecutionEpoch-1 != lease.ExecutionEpoch || execution.Repository.ID <= 0 ||
		strings.TrimSpace(execution.Repository.Owner) == "" || strings.TrimSpace(execution.Repository.Name) == "" ||
		execution.Issue.ID <= 0 || execution.Issue.Number <= 0 {
		return ErrRuntimeBinding
	}
	if execution.ChangeProposal == nil {
		if lease.ChangeProposalID != "" || lease.ExpectedHeadSHA != "" {
			return ErrRuntimeBinding
		}
		return nil
	}
	proposal := execution.ChangeProposal
	if proposal.ID == "" || proposal.ID != lease.ChangeProposalID || proposal.PullRequestID <= 0 || proposal.PullRequestNumber <= 0 ||
		proposal.HeadSHA == "" || proposal.HeadSHA != lease.ExpectedHeadSHA || proposal.HeadRef == "" {
		return ErrRuntimeBinding
	}
	return nil
}

func validateRuntimeProfileBinding(runtimeProfile runtimeprofile.Profile, execution store.AgentTurnExecutionContext) error {
	contract := runtimeProfile.Contract()
	binding := execution.Participant.ParticipantRuntimeBinding
	if contract.Name != binding.RuntimeProfileName || contract.Version != binding.RuntimeProfileVersion ||
		runtimeProfile.ContentSHA256() != binding.RuntimeProfileContentSHA256 || contract.Image != binding.RuntimeImageDigest ||
		execution.Session.RuntimeProfileName != binding.RuntimeProfileName ||
		execution.Session.RuntimeProfileVersion != binding.RuntimeProfileVersion ||
		execution.Session.RuntimeProfileContentSHA256 != binding.RuntimeProfileContentSHA256 ||
		execution.Session.RuntimeImageDigest != binding.RuntimeImageDigest {
		return ErrRuntimeBinding
	}
	return nil
}

func checkoutSelection(execution store.AgentTurnExecutionContext, request LaunchRequest, policy role.Policy) (string, string, string, *mcp.PullRequestScope, error) {
	if execution.ChangeProposal == nil {
		if policy.Role != execution.Participant.Role || policy.RequiresChangeProposal {
			return "", "", "", nil, fmt.Errorf("%w: Role requires a Change Proposal", ErrRuntimeBinding)
		}
		if publication := execution.Publication; publication != nil {
			if publication.HeadRef != request.InitialFeatureBranch || publication.BaseRef != request.DefaultBranchName || publication.HeadSHA == "" ||
				(publication.PullRequestID == 0) != (publication.PullRequestNumber == 0) {
				return "", "", "", nil, fmt.Errorf("%w: in-progress publication", ErrRuntimeBinding)
			}
			var pullRequest *mcp.PullRequestScope
			if publication.PullRequestID > 0 {
				pullRequest = &mcp.PullRequestScope{ID: publication.PullRequestID, Number: publication.PullRequestNumber}
			}
			return publication.HeadSHA, publication.HeadRef, publication.HeadSHA, pullRequest, nil
		}
		if strings.TrimSpace(request.InitialFeatureBranch) == "" {
			return "", "", "", nil, fmt.Errorf("%w: initial Developer branch", ErrRuntimeBinding)
		}
		return request.DefaultBranchSHA, request.InitialFeatureBranch, request.DefaultBranchSHA, nil, nil
	}
	proposal := execution.ChangeProposal
	if proposal.BaseRef != request.DefaultBranchName {
		return "", "", "", nil, fmt.Errorf("%w: Pull Request base branch", ErrRuntimeBinding)
	}
	return proposal.HeadSHA, proposal.HeadRef, proposal.HeadSHA,
		&mcp.PullRequestScope{ID: proposal.PullRequestID, Number: proposal.PullRequestNumber}, nil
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
	secrets := []string{request.RepositoryCredential, string(request.ProviderCredentialJSON)}
	var decoded any
	if json.Unmarshal(request.ProviderCredentialJSON, &decoded) == nil {
		collectStringSecrets(decoded, &secrets)
	}
	return secrets
}

func collectStringSecrets(value any, secrets *[]string) {
	switch typed := value.(type) {
	case string:
		*secrets = append(*secrets, typed)
	case []any:
		for _, item := range typed {
			collectStringSecrets(item, secrets)
		}
	case map[string]any:
		for _, item := range typed {
			collectStringSecrets(item, secrets)
		}
	}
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

type safeLaunchError struct {
	message string
	cause   error
}

func (err safeLaunchError) Error() string        { return err.message }
func (err safeLaunchError) Is(target error) bool { return errors.Is(err.cause, target) }

func sanitizeLaunchError(err error, secrets []string) error {
	return safeLaunchError{message: redactSecrets(err.Error(), secrets), cause: err}
}

func redactSecrets(message string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[REDACTED]")
		}
	}
	return message
}

func nilInterface(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

func runtimeKey(context store.AgentTurnExecutionContext) execution.Key {
	return execution.Key{
		AssignmentID: context.Participant.ID, AgentSessionID: context.Session.ID,
		AgentTurnID: context.Turn.ID, ExecutionEpoch: context.Turn.ExecutionEpoch,
		RuntimeProfileName: context.Participant.RuntimeProfileName, RuntimeProfileVersion: context.Participant.RuntimeProfileVersion,
	}
}
