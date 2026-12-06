package mcptest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
)

// LegacyConfig is the shared test composition of the legacy Workflow
// gateway: the generic gateway, the legacy registration path, and the legacy
// ledger binding over a test Store.
type LegacyConfig struct {
	EndpointURL string
	Store       legacyworkflow.Store
	// Backend is the production *mcpgithub.Provider or a fake toolBackend.
	Backend                     any
	Ledger                      *RecordingLedger
	Logger                      *slog.Logger
	LifecycleContext            context.Context
	MaxRequestBytes             int64
	MutationFenceCheckInterval  time.Duration
	MutationFinalizationTimeout time.Duration
	MutationOperationTimeout    time.Duration
	Now                         func() time.Time
	Random                      io.Reader
	ProviderAuth                mcp.RuntimeCredentialProvider
	Policies                    role.PolicyCatalog
}

// LegacyGateway serves the generic gateway and registers legacy Turn scopes.
type LegacyGateway struct {
	*mcp.Gateway
	registrar *legacyworkflow.Registrar
}

func (gateway *LegacyGateway) Register(scope legacyworkflow.Scope) (mcp.Registration, error) {
	return gateway.registrar.Register(scope)
}

// NewLegacyGateway composes the generic gateway with the legacy Workflow registrar.
func NewLegacyGateway(config LegacyConfig) (*LegacyGateway, error) {
	if config.Backend == nil || config.Store == nil {
		return nil, mcp.ErrInvalidConfiguration
	}
	capabilities, err := LegacyCapabilities(config.Backend)
	if err != nil {
		return nil, err
	}
	var releasers []mcp.TurnReleaser
	if releaser, ok := config.Backend.(mcp.TurnReleaser); ok {
		releasers = append(releasers, releaser)
	}
	gateway, err := mcp.New(mcp.Config{
		Capabilities: capabilities, TurnReleasers: releasers, ProviderAuth: config.ProviderAuth,
		EndpointURL: config.EndpointURL, Logger: config.Logger, LifecycleContext: config.LifecycleContext,
		MutationFenceCheckInterval: config.MutationFenceCheckInterval, MutationFinalizationTimeout: config.MutationFinalizationTimeout,
		MutationOperationTimeout: config.MutationOperationTimeout, MaxRequestBytes: config.MaxRequestBytes,
		Now: config.Now, Random: config.Random,
	})
	if err != nil {
		return nil, err
	}
	durable := config.Store
	if config.Ledger != nil {
		durable = readRecordingStore{Store: durable, ledger: config.Ledger}
	}
	registrar, err := legacyworkflow.NewRegistrar(legacyworkflow.RegistrarConfig{
		Gateway: gateway, Store: durable, Policies: config.Policies, Now: config.Now,
	})
	if err != nil {
		return nil, err
	}
	return &LegacyGateway{Gateway: gateway, registrar: registrar}, nil
}

// ToolBackend executes composed tools in place of their capabilities.
type ToolBackend interface {
	Execute(context.Context, mcp.Invocation) (json.RawMessage, error)
}

// LegacyCapabilities is the legacy composition. A production GitHub provider
// runs the real tool groups. A fake backend executes every tool, while each
// tool keeps the real definition and hooks of the production composition.
func LegacyCapabilities(configured any) ([]mcp.Capability, error) {
	if production, ok := configured.(*mcpgithub.Provider); ok {
		return legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: production, Channel: production})
	}
	backend, ok := configured.(ToolBackend)
	if !ok {
		return nil, mcp.ErrInvalidConfiguration
	}
	provider, err := definitionProvider()
	if err != nil {
		return nil, err
	}
	if legacy, ok := backend.(LegacyToolBackend); ok {
		// The tool hooks share the provider's per-Turn publication progress.
		provider = legacy.Provider
	}
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: provider, Channel: provider})
	if err != nil {
		return nil, err
	}
	for index, capability := range composed {
		composed[index] = backendExecuted{capability: capability, backend: backend}
	}
	return composed, nil
}

// definitionProvider is a GitHub provider whose dependencies are never used:
// a fake backend executes every tool in its place.
func definitionProvider() (*mcpgithub.Provider, error) {
	return mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: unusedGitHub{}, Credentials: unusedCredentials{}, Publisher: unusedPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{},
	})
}

type (
	unusedGitHub      struct{ mcpgithub.GitHubAPI }
	unusedCredentials struct {
		mcpgithub.RepositoryCredentials
	}
	unusedPublisher struct{ mcpgithub.WorkspacePublisher }
)

// backendExecuted keeps a composed tool's definition and hooks and executes it through a fake backend.
type backendExecuted struct {
	capability mcp.Capability
	backend    ToolBackend
}

func (tool backendExecuted) Definition() mcp.ToolDefinition { return tool.capability.Definition() }

func (tool backendExecuted) BindDefinition(scope mcp.ToolScope) mcp.ToolDefinition {
	if binder, ok := tool.capability.(mcp.DefinitionBinder); ok {
		return binder.BindDefinition(scope)
	}
	return tool.capability.Definition()
}

func (tool backendExecuted) AuthorizeCall(invocation mcp.Invocation) error {
	if authorizer, ok := tool.capability.(mcp.CallAuthorizer); ok {
		return authorizer.AuthorizeCall(invocation)
	}
	return nil
}

func (tool backendExecuted) PrepareArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	if preparer, ok := tool.capability.(mcp.ArgumentPreparer); ok {
		return preparer.PrepareArguments(invocation)
	}
	return invocation.Arguments, nil
}

func (tool backendExecuted) PlanMutation(ctx context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	if planner, ok := tool.capability.(mcp.MutationPlanner); ok {
		return planner.PlanMutation(ctx, invocation)
	}
	return mcp.MutationMetadata{}, nil
}

func (tool backendExecuted) RestoreMutationReplay(ctx context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	if restorer, ok := tool.capability.(mcp.MutationReplayRestorer); ok {
		return restorer.RestoreMutationReplay(ctx, invocation, source)
	}
	return errors.New("replay is unavailable")
}

func (tool backendExecuted) ReservedArguments(invocation mcp.Invocation, reserved json.RawMessage) json.RawMessage {
	if restorer, ok := tool.capability.(mcp.ReservedArgumentsRestorer); ok {
		return restorer.ReservedArguments(invocation, reserved)
	}
	return reserved
}

func (tool backendExecuted) FailureRecordMessage(record string) (string, bool) {
	if renderer, ok := tool.capability.(mcp.FailureRecordRenderer); ok {
		return renderer.FailureRecordMessage(record)
	}
	return "", false
}

func (tool backendExecuted) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	return tool.backend.Execute(ctx, invocation)
}

// RecordingLedger records the read evidence that the legacy binding persists.
type RecordingLedger struct {
	Mutex   sync.Mutex
	Records []store.ReadInvocation
	Err     error
}

func (ledger *RecordingLedger) Record(read store.ReadInvocation) error {
	ledger.Mutex.Lock()
	defer ledger.Mutex.Unlock()
	ledger.Records = append(ledger.Records, read)
	return ledger.Err
}

func (ledger *RecordingLedger) Count() int {
	ledger.Mutex.Lock()
	defer ledger.Mutex.Unlock()
	return len(ledger.Records)
}

// readRecordingStore routes durable read evidence to a RecordingLedger.
type readRecordingStore struct {
	legacyworkflow.Store
	ledger *RecordingLedger
}

func (durable readRecordingStore) ListAgentTurnPublicationReads(ctx context.Context, lease store.AgentTurnLease, includeReplays bool) ([]store.MutationReservation, error) {
	reads, ok := durable.Store.(interface {
		ListAgentTurnPublicationReads(context.Context, store.AgentTurnLease, bool) ([]store.MutationReservation, error)
	})
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	return reads.ListAgentTurnPublicationReads(ctx, lease, includeReplays)
}

func (durable readRecordingStore) RecordReadInvocation(_ context.Context, _ store.AgentTurnLease, read store.ReadInvocation) (store.ReadInvocationRecord, error) {
	return store.ReadInvocationRecord{}, durable.ledger.Record(read)
}

// LegacyToolBackend executes the composed legacy tools directly with
// registration-bound ports, exactly as the gateway hands them to a tool.
type LegacyToolBackend struct {
	*mcpgithub.Provider
	ports        mcp.TurnPorts
	capabilities map[string]mcp.Capability
}

// NewLegacyToolBackend composes the legacy tools over a production GitHub provider bound to ports.
func NewLegacyToolBackend(config mcpgithub.ProviderConfig, ports mcp.TurnPorts) (LegacyToolBackend, error) {
	backend, err := mcpgithub.NewProvider(config)
	if err != nil {
		return LegacyToolBackend{}, err
	}
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: backend, Channel: backend})
	if err != nil {
		return LegacyToolBackend{}, err
	}
	capabilities := make(map[string]mcp.Capability, len(composed))
	for _, capability := range composed {
		capabilities[capability.Definition().Name] = capability
	}
	return LegacyToolBackend{Provider: backend, ports: ports, capabilities: capabilities}, nil
}

func (backend LegacyToolBackend) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	capability, ok := backend.capabilities[invocation.Name]
	if !ok {
		return nil, mcp.ErrToolNotAuthorized
	}
	// Validate the agent arguments against the bound definition, as the
	// gateway does before the server-owned signature is added.
	definition := capability.Definition()
	if binder, ok := capability.(mcp.DefinitionBinder); ok {
		definition = binder.BindDefinition(invocation.Scope)
	}
	arguments := invocation.Arguments
	if unsigned := store.WithoutReservationSignature(invocation.Name, arguments); len(unsigned) != 0 {
		arguments = unsigned
	}
	if mcp.ValidateArguments(arguments, definition.InputSchema) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	invocation.Ports = backend.ports
	return capability.Execute(ctx, invocation)
}

// DirectProvider calls the composed tools of one GitHub provider directly,
// as the gateway does after admission, with the registration-bound ports a
// test supplies. Without test ports, a call has no publication evidence and
// records no proposed tip, and no snapshot installation fence is bound.
type DirectProvider struct {
	provider     *mcpgithub.Provider
	capabilities map[string]mcp.Capability
}

// Direct returns the direct invoker of the composed tools of provider.
func Direct(t *testing.T, provider *mcpgithub.Provider) DirectProvider {
	t.Helper()
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: provider, Channel: provider})
	if err != nil {
		t.Fatal(err)
	}
	capabilities := make(map[string]mcp.Capability, len(composed))
	for _, capability := range composed {
		capabilities[capability.Definition().Name] = capability
	}
	return DirectProvider{provider: provider, capabilities: capabilities}
}

func (tools DirectProvider) capability(name string) (mcp.Capability, error) {
	capability, ok := tools.capabilities[name]
	if !ok {
		return nil, mcp.ErrToolNotAuthorized
	}
	return capability, nil
}

func (tools DirectProvider) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	capability, err := tools.capability(invocation.Name)
	if err != nil {
		return nil, err
	}
	if invocation.Ports == nil {
		invocation.Ports = unboundPorts{}
	}
	return capability.Execute(ctx, invocation)
}

func (tools DirectProvider) PlanMutation(ctx context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	capability, err := tools.capability(invocation.Name)
	if err != nil {
		return mcp.MutationMetadata{}, err
	}
	planner, ok := capability.(mcp.MutationPlanner)
	if !ok {
		return mcp.MutationMetadata{}, mcp.ErrToolNotAuthorized
	}
	return planner.PlanMutation(ctx, invocation)
}

// RestoreMutationReplay restores source as the gateway does when the bound
// ledger returned it to this registration.
func (tools DirectProvider) RestoreMutationReplay(ctx context.Context, invocation mcp.Invocation, source store.MutationReservation) error {
	capability, err := tools.capability(invocation.Name)
	if err != nil {
		return err
	}
	restorer, ok := capability.(mcp.MutationReplayRestorer)
	if !ok {
		return mcp.ErrToolNotAuthorized
	}
	invocation.Ports = replayPorts{source: source}
	return restorer.RestoreMutationReplay(ctx, invocation, NeutralReservation(source))
}

// unboundPorts lists no publication evidence and records no proposed tip.
type unboundPorts struct{}

func (unboundPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (unboundPorts) ListPublicationReads(context.Context, bool) ([]store.MutationReservation, error) {
	return nil, nil
}

func (unboundPorts) RecordProposedPublicationTip(context.Context, string, string) error { return nil }

// replayPorts returns the legacy record of one replay source.
type replayPorts struct{ source store.MutationReservation }

func (replayPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (ports replayPorts) ReplaySource(id string) (store.MutationReservation, bool) {
	return ports.source, id == ports.source.ID
}

// ComposedCapability returns one tool of the production legacy composition.
func ComposedCapability(t *testing.T, backend *mcpgithub.Provider, name string) mcp.Capability {
	t.Helper()
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: backend, Channel: backend})
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range composed {
		if capability.Definition().Name == name {
			return capability
		}
	}
	t.Fatalf("composed tool %s missing", name)
	return nil
}

// NeutralReservation is the neutral ledger view of a legacy reservation.
func NeutralReservation(record store.MutationReservation) mcp.MutationReservation {
	return mcp.MutationReservation{
		ID: record.ID, Provenance: mcp.MutationProvenance{AgentTurnID: record.AgentTurnID, ExecutionEpoch: record.ExecutionEpoch},
		OperationID: record.OperationID, ToolName: record.ToolName, Arguments: record.Request,
		Metadata: mcp.MutationMetadata{ExternalService: record.ExternalService, ExternalResourceID: record.ExternalResourceID, ExpectedSHA: record.ExpectedSHA},
		State:    mcp.MutationState(record.State), Result: record.Result, LastError: record.LastError,
	}
}
