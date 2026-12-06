package agentturn_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"go.opentelemetry.io/otel/attribute"
)

// The legacy adapter tests compose the technical execution platform with the
// legacy Agent Turn source exactly as production composition does. Their fake
// stores keep the lease-shaped store surface; legacyTurnStore binds the
// platform to it as the PostgreSQL binding does: the lease stays private and
// lost authority is classified with store.TurnExecutionError.

// legacyLaunchStore is the lease-shaped surface the launch tests' fake store provides.
type legacyLaunchStore interface {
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

// legacyWorkerStore is the lease-shaped surface the execution worker tests' fake store provides.
type legacyWorkerStore interface {
	ClaimAndAcquireAgentTurn(context.Context, string, time.Duration, int) (store.AgentTurnLease, bool, error)
	RefreshAgentTurnLease(context.Context, store.AgentTurnLease, time.Duration) (store.AgentTurnLease, error)
	GetAgentTurnExecutionContext(context.Context, store.AgentTurnLease) (store.AgentTurnExecutionContext, error)
	OpenMutationAdmission(context.Context, store.AgentTurnLease) error
	CloseMutationAdmission(context.Context, store.AgentTurnLease) error
	CloseMutationAdmissionWithPromptEvidence(context.Context, store.AgentTurnLease, string, string) error
	ListUnsettledMutations(context.Context, store.AgentTurnLease) ([]store.MutationReservation, error)
	FailMutation(context.Context, store.AgentTurnLease, string, error) error
	MarkMutationUnknown(context.Context, store.AgentTurnLease, string, error) error
	BeginAgentTurnRecovery(context.Context, store.AgentTurnLease) (store.AgentTurnRecovery, error)
	PublishAgentTurnResult(context.Context, store.AgentTurnLease, store.AgentTurnTechnicalResult) (store.AgentTurnResult, error)
}

var (
	_ legacyLaunchStore = (*store.Store)(nil)
	_ legacyWorkerStore = (*store.Store)(nil)
)

// legacyTurnStore binds the execution platform to a lease-shaped fake store.
type legacyTurnStore struct{ backend any }

func (s legacyTurnStore) ClaimAndAcquireAgentTurn(ctx context.Context, owner string, duration time.Duration, limit int) (store.AgentTurnLease, bool, error) {
	return s.backend.(legacyWorkerStore).ClaimAndAcquireAgentTurn(ctx, owner, duration, limit)
}

func (s legacyTurnStore) GetAgentTurnExecutionContext(ctx context.Context, lease store.AgentTurnLease) (store.AgentTurnExecutionContext, error) {
	return s.backend.(interface {
		GetAgentTurnExecutionContext(context.Context, store.AgentTurnLease) (store.AgentTurnExecutionContext, error)
	}).GetAgentTurnExecutionContext(ctx, lease)
}

func (s legacyTurnStore) AgentTurnExecution(lease store.AgentTurnLease) (turnexecution.Turn, error) {
	if lease.OwnerID == "" || lease.OwnerToken == "" || lease.LeaseExpiresAt.IsZero() {
		return nil, fmt.Errorf("%w: Agent Turn lease", turnexecution.ErrInvalidLaunchRequest)
	}
	return &legacyBoundTurn{backend: s.backend, lease: lease}, nil
}

type legacyBoundTurn struct {
	backend any
	lease   store.AgentTurnLease
}

func (t *legacyBoundTurn) launch() legacyLaunchStore { return t.backend.(legacyLaunchStore) }
func (t *legacyBoundTurn) work() legacyWorkerStore   { return t.backend.(legacyWorkerStore) }

func (t *legacyBoundTurn) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{Key: t.lease.ExecutionKey(), ControlRevision: t.lease.ControlRevision}
}

func (t *legacyBoundTurn) Validate(ctx context.Context) error {
	return store.TurnExecutionError(t.launch().ValidateTurnFence(ctx, t.lease))
}

func (t *legacyBoundTurn) Correlation() session.Correlation {
	return session.Correlation{WorkflowID: t.lease.JobLease.WorkflowID, RetryOfTurnID: t.lease.RetryOfTurnID}
}

func (t *legacyBoundTurn) Refresh(ctx context.Context, extension time.Duration) (time.Time, error) {
	refresher := t.backend.(interface {
		RefreshAgentTurnLease(context.Context, store.AgentTurnLease, time.Duration) (store.AgentTurnLease, error)
	})
	refreshed, err := refresher.RefreshAgentTurnLease(ctx, t.lease, extension)
	if err != nil {
		return time.Time{}, store.TurnExecutionError(err)
	}
	return refreshed.LeaseExpiresAt, nil
}

func (t *legacyBoundTurn) WithFence(ctx context.Context, operation func(context.Context) error) error {
	return store.TurnExecutionError(t.launch().WithAgentTurnFence(ctx, t.lease, operation))
}

func (t *legacyBoundTurn) WithCleanupFence(ctx context.Context, operation func(context.Context) error) error {
	return store.TurnExecutionError(t.launch().WithAgentTurnCleanupFence(ctx, t.lease, operation))
}

func (t *legacyBoundTurn) State(ctx context.Context) (execution.StateRef, error) {
	ref, err := t.launch().AgentTurnState(ctx, t.lease)
	return ref, store.TurnExecutionError(err)
}

func (t *legacyBoundTurn) MarkStateInitialized(ctx context.Context, ref execution.StateRef) error {
	return store.TurnExecutionError(t.launch().MarkAgentTurnStateInitialized(ctx, t.lease, ref))
}

func (t *legacyBoundTurn) Ledger() execution.Ledger { return t.launch().ExecutionLedger(t.lease) }

func (t *legacyBoundTurn) Session(key execution.Key) (session.TurnSession, error) {
	return t.launch().AgentTurnSession(t.lease, key)
}

func (t *legacyBoundTurn) RecordRuntimeOOM(ctx context.Context, resource string, exitCode int) error {
	return store.TurnExecutionError(t.launch().RecordAgentTurnRuntimeOOM(ctx, t.lease, resource, exitCode))
}

func (t *legacyBoundTurn) RecordUnpromptedCleanup(ctx context.Context) error {
	return store.TurnExecutionError(t.launch().RecordAgentTurnUnpromptedCleanup(ctx, t.lease))
}

func (t *legacyBoundTurn) Attributes() []attribute.KeyValue {
	lease := t.lease.JobLease
	return []attribute.KeyValue{
		attribute.String("workflow_id", lease.WorkflowID),
		attribute.String("agent_participant_id", lease.AgentParticipantID),
		attribute.String("agent_session_id", lease.AgentSessionID),
		attribute.String("agent_turn_id", lease.AgentTurnID),
	}
}

func (t *legacyBoundTurn) OpenMutationAdmission(ctx context.Context) error {
	return store.TurnExecutionError(t.work().OpenMutationAdmission(ctx, t.lease))
}

func (t *legacyBoundTurn) CloseMutationAdmission(ctx context.Context) error {
	return store.TurnExecutionError(t.work().CloseMutationAdmission(ctx, t.lease))
}

func (t *legacyBoundTurn) CloseMutationAdmissionWithPromptEvidence(ctx context.Context, stopReason string, class turnexecution.PromptErrorClassification) error {
	return store.TurnExecutionError(t.work().CloseMutationAdmissionWithPromptEvidence(ctx, t.lease, stopReason, string(class)))
}

func (t *legacyBoundTurn) ListUnsettledMutations(ctx context.Context) ([]turnexecution.UnsettledMutation, error) {
	reservations, err := t.work().ListUnsettledMutations(ctx, t.lease)
	if err != nil {
		return nil, store.TurnExecutionError(err)
	}
	return store.UnsettledMutations(reservations), nil
}

func (t *legacyBoundTurn) FailMutation(ctx context.Context, id string, cause error) error {
	return store.TurnExecutionError(t.work().FailMutation(ctx, t.lease, id, cause))
}

func (t *legacyBoundTurn) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	return store.TurnExecutionError(t.work().MarkMutationUnknown(ctx, t.lease, id, cause))
}

func (t *legacyBoundTurn) BeginRecovery(ctx context.Context) error {
	_, err := t.work().BeginAgentTurnRecovery(ctx, t.lease)
	return store.TurnExecutionError(err)
}

func (t *legacyBoundTurn) PublishResult(ctx context.Context, technical turnexecution.TechnicalResult) error {
	_, err := t.work().PublishAgentTurnResult(ctx, t.lease, store.TechnicalResult(technical))
	return store.TurnExecutionError(err)
}

// legacyGateway issues per-turn MCP authority and manages its lifecycle, as
// the legacy registrar does in production composition.
type legacyGateway interface {
	agentturn.MCPRegistrar
	turnexecution.CapabilityLifecycle
}

// legacyLaunchConfig composes the platform Launcher with the legacy source's
// launch dependencies.
type legacyLaunchConfig struct {
	Store                    legacyLaunchStore
	Registry                 turnexecution.RuntimeBindingResolver
	Workspace                turnexecution.RuntimeWorkspace
	Gateway                  legacyGateway
	Execution                execution.Factory
	States                   execution.RetainedState
	DeveloperCredentials     agentturn.RepositoryCredentialProvider
	ReviewerCredentials      agentturn.RepositoryCredentialProvider
	MemoryBytes              int64
	StopTimeout              time.Duration
	Policies                 role.PolicyCatalog
	PathEnvironmentAllowlist []string
	Materializer             agentturn.LegacyLaunchInputs
	AgentAdapters            map[string]turnexecution.TurnAdapter
}

// legacyLaunchRequest is one legacy launch: the claimed lease and its checked
// repository prerequisites.
type legacyLaunchRequest struct {
	Lease                  store.AgentTurnLease
	LeaseDuration          time.Duration
	RepositoryURL          string
	DefaultBranchName      string
	DefaultBranchSHA       string
	InitialFeatureBranch   string
	RepositoryCredential   string
	ProviderCredentialJSON json.RawMessage
	Stderr                 io.Writer
	PublishMCPRenewal      func(turnexecution.MCPRenewal)
}

type legacyLauncher struct {
	launcher *turnexecution.Launcher
	turns    *agentturn.LegacyTurns
}

func newLegacyLauncher(config legacyLaunchConfig) (*legacyLauncher, error) {
	var gateway turnexecution.CapabilityLifecycle
	var registrar agentturn.MCPRegistrar
	if config.Gateway != nil {
		gateway, registrar = config.Gateway, config.Gateway
	}
	launcher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: config.Registry, Workspace: config.Workspace, Gateway: gateway, Execution: config.Execution,
		States: config.States, MemoryBytes: config.MemoryBytes, StopTimeout: config.StopTimeout,
		PathEnvironmentAllowlist: config.PathEnvironmentAllowlist, AgentAdapters: config.AgentAdapters,
	})
	if err != nil {
		return nil, err
	}
	policies := config.Policies
	if len(policies.Roles()) == 0 {
		policies = role.BuiltinPolicyCatalog()
	}
	var materializer agentturn.LegacyLaunchInputs
	if config.Materializer != nil {
		materializer = config.Materializer
	}
	var turnStore agentturn.LegacyTurnStore
	if config.Store != nil {
		turnStore = legacyTurnStore{backend: config.Store}
	}
	turns, err := agentturn.NewLegacyTurns(agentturn.LegacyTurnsConfig{
		Store: turnStore, DeveloperCredentials: config.DeveloperCredentials, ReviewerCredentials: config.ReviewerCredentials,
		DefaultBranch: unusedLaunchPrerequisites{}, PublicationRecovery: unusedLaunchPrerequisites{},
		Registrar: registrar, Policies: policies, Materializer: materializer, Prompts: unusedLaunchPrerequisites{},
		GitRemoteBaseURL: "https://github.com/",
	})
	if err != nil {
		return nil, err
	}
	return &legacyLauncher{launcher: launcher, turns: turns}, nil
}

func (l *legacyLauncher) Launch(ctx context.Context, request legacyLaunchRequest) (*turnexecution.RuntimeHandle, error) {
	claim, err := l.turns.Bind(request.Lease)
	if err != nil {
		return nil, err
	}
	return l.launcher.Launch(ctx, turnexecution.LaunchRequest{
		Turn: claim.Turn, Application: claim.Application, LeaseDuration: request.LeaseDuration,
		Repository: turnexecution.Repository{
			URL: request.RepositoryURL, Credential: request.RepositoryCredential,
			DefaultBranch: request.DefaultBranchName, DefaultRevision: request.DefaultBranchSHA,
			InitialBranch: request.InitialFeatureBranch,
		},
		ProviderCredentialJSON: request.ProviderCredentialJSON, Stderr: request.Stderr,
		PublishMCPRenewal: request.PublishMCPRenewal,
	})
}

// unusedLaunchPrerequisites fills the legacy source's worker-only hooks in
// launch tests, which supply repository prerequisites directly.
type unusedLaunchPrerequisites struct{}

func (unusedLaunchPrerequisites) ResolveDefaultBranch(context.Context, string, string, string) (githubapi.DefaultBranch, error) {
	return githubapi.DefaultBranch{}, errors.New("launch tests resolve no default branch")
}

func (unusedLaunchPrerequisites) Recover(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error {
	return errors.New("launch tests recover no publication")
}

func (unusedLaunchPrerequisites) Refresh(context.Context, agentturn.LegacyPromptRefresh) (turnexecution.PromptRenderer, error) {
	return nil, errors.New("launch tests prepare no prompt")
}

// legacyWorkerDependencies composes the platform execution worker with the
// legacy source's dependencies.
type legacyWorkerDependencies struct {
	Subscription         turnexecution.SubscriptionAccess
	Store                legacyWorkerStore
	DeveloperCredentials agentturn.RepositoryCredentialProvider
	ReviewerCredentials  agentturn.RepositoryCredentialProvider
	DefaultBranch        agentturn.DefaultBranchResolver
	Launcher             turnexecution.ExecutionLauncher
	Workspace            turnexecution.ExecutionWorkspace
	PublicationRecovery  agentturn.ExecutionPublicationRecovery
	Policies             role.PolicyCatalog
	Prompts              agentturn.LegacyPrompts
	AgentEventSink       agentevent.Sink
}

// legacyWorkerConfig is the platform worker configuration and the legacy
// source's Git remote.
type legacyWorkerConfig struct {
	ClaimOwner             string
	LeaseDuration          time.Duration
	HeartbeatInterval      time.Duration
	IdlePollInterval       time.Duration
	TurnTimeout            time.Duration
	CleanupTimeout         time.Duration
	ConcurrencyLimit       int
	ProviderCredentialJSON json.RawMessage
	GitRemoteBaseURL       string
	OnError                func(error)
}

func newLegacyExecutionWorker(dependencies legacyWorkerDependencies, config legacyWorkerConfig) (*turnexecution.ExecutionWorker, error) {
	var turnStore agentturn.LegacyTurnStore
	if dependencies.Store != nil {
		turnStore = legacyTurnStore{backend: dependencies.Store}
	}
	var prompts agentturn.LegacyPrompts
	if dependencies.Prompts != nil {
		prompts = dependencies.Prompts
	}
	var recovery agentturn.ExecutionPublicationRecovery
	if dependencies.PublicationRecovery != nil {
		recovery = dependencies.PublicationRecovery
	}
	var developer, reviewer agentturn.RepositoryCredentialProvider
	if dependencies.DeveloperCredentials != nil {
		developer = dependencies.DeveloperCredentials
	}
	if dependencies.ReviewerCredentials != nil {
		reviewer = dependencies.ReviewerCredentials
	}
	turns, err := agentturn.NewLegacyTurns(agentturn.LegacyTurnsConfig{
		Store: turnStore, DeveloperCredentials: developer, ReviewerCredentials: reviewer,
		DefaultBranch: dependencies.DefaultBranch, PublicationRecovery: recovery,
		Registrar: unusedWorkerLaunch{}, Policies: dependencies.Policies, Materializer: unusedWorkerLaunch{},
		Prompts: prompts, GitRemoteBaseURL: config.GitRemoteBaseURL,
	})
	if err != nil {
		return nil, err
	}
	return turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: turns, Launcher: dependencies.Launcher, Workspace: dependencies.Workspace,
		Subscription: dependencies.Subscription, AgentEventSink: dependencies.AgentEventSink,
	}, config.platform())
}

func (config legacyWorkerConfig) platform() turnexecution.ExecutionWorkerConfig {
	return turnexecution.ExecutionWorkerConfig{
		ClaimOwner: config.ClaimOwner, LeaseDuration: config.LeaseDuration, HeartbeatInterval: config.HeartbeatInterval,
		IdlePollInterval: config.IdlePollInterval, TurnTimeout: config.TurnTimeout, CleanupTimeout: config.CleanupTimeout,
		ConcurrencyLimit: config.ConcurrencyLimit, ProviderCredentialJSON: config.ProviderCredentialJSON, OnError: config.OnError,
	}
}

// unusedWorkerLaunch fills the legacy source's launch hooks in execution
// worker tests, whose fake launcher never launches through them.
type unusedWorkerLaunch struct{}

func (unusedWorkerLaunch) Register(legacyworkflow.Scope) (mcp.Registration, error) {
	return mcp.Registration{}, errors.New("execution worker tests register no MCP authority")
}

func (unusedWorkerLaunch) Materialize(context.Context, agentturn.LegacyLaunchMaterialization) (turnlaunch.Inputs, error) {
	return turnlaunch.Inputs{}, errors.New("execution worker tests materialize no launch")
}
