package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// legacyConfig is the shared test composition of the legacy Workflow
// gateway: the generic gateway, the legacy registration path, and the legacy
// ledger binding over a test Store.
type legacyConfig struct {
	EndpointURL                 string
	Store                       legacyworkflow.Store
	Backend                     mcp.Backend
	Ledger                      *recordingLedger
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

// legacyGateway serves the generic gateway and registers legacy Turn scopes.
type legacyGateway struct {
	*mcp.Gateway
	registrar *legacyworkflow.Registrar
}

func (gateway *legacyGateway) Register(scope legacyworkflow.Scope) (mcp.Registration, error) {
	return gateway.registrar.Register(scope)
}

func newLegacyGateway(config legacyConfig) (*legacyGateway, error) {
	if config.Backend == nil || config.Store == nil {
		return nil, mcp.ErrInvalidConfiguration
	}
	capabilities, err := testCapabilities(config.Backend)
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
	return &legacyGateway{Gateway: gateway, registrar: registrar}, nil
}

// testCapabilities is the legacy composition. A production backend runs the
// real tool groups. A fake backend also executes the collaboration and
// Workflow tools, while every tool keeps its real definition and hooks.
func testCapabilities(backend mcp.Backend) ([]mcp.Capability, error) {
	if production, ok := backend.(*mcp.ProductionBackend); ok {
		return legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: production, Channel: production})
	}
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: backend, Channel: signingChannel{}})
	if err != nil {
		return nil, err
	}
	for index, capability := range composed {
		if slices.Contains(backendExecutedTools, capability.Definition().Name) {
			composed[index] = backendExecuted{capability: capability, backend: backend}
		}
	}
	return composed, nil
}

var backendExecutedTools = []string{
	mcp.ToolGetCollaborationRecord, mcp.ToolCompletePlanning, mcp.ToolPublishPlanCheckpoint, mcp.ToolRequestClarification,
	mcp.ToolAssessHumanInput, mcp.ToolResolveClarification, mcp.ToolReportBlocked,
}

// signingChannel signs collaboration publications exactly as the GitHub channel does.
type signingChannel struct{}

func (signingChannel) CollaborationPublisher(mcp.Invocation) collaboration.Publisher { return nil }

func (signingChannel) SignCollaborationArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	return mcp.SignPublicationArguments(invocation)
}

func (signingChannel) CollaborationPublicationFailure(err error) error { return err }

// backendExecuted keeps a composed tool's definition and hooks and executes it through a fake backend.
type backendExecuted struct {
	capability mcp.Capability
	backend    mcp.Backend
}

func (tool backendExecuted) Definition() mcp.ToolDefinition { return tool.capability.Definition() }

func (tool backendExecuted) BindDefinition(scope mcp.ToolScope) mcp.ToolDefinition {
	if binder, ok := tool.capability.(mcp.DefinitionBinder); ok {
		return binder.BindDefinition(scope)
	}
	return tool.capability.Definition()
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

func (tool backendExecuted) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	return tool.backend.Execute(ctx, invocation)
}

// recordingLedger records the read evidence that the legacy binding persists.
type recordingLedger struct {
	mutex   sync.Mutex
	records []store.ReadInvocation
	err     error
}

func (ledger *recordingLedger) record(read store.ReadInvocation) error {
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	ledger.records = append(ledger.records, read)
	return ledger.err
}

func (ledger *recordingLedger) count() int {
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	return len(ledger.records)
}

// readRecordingStore routes durable read evidence to a recordingLedger.
type readRecordingStore struct {
	legacyworkflow.Store
	ledger *recordingLedger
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
	return store.ReadInvocationRecord{}, durable.ledger.record(read)
}

// legacyToolBackend executes the composed legacy tools directly with
// registration-bound ports, exactly as the gateway hands them to a tool.
type legacyToolBackend struct {
	*mcp.ProductionBackend
	ports        mcp.TurnPorts
	capabilities map[string]mcp.Capability
}

func newLegacyToolBackend(config mcp.ProductionBackendConfig, ports mcp.TurnPorts) (legacyToolBackend, error) {
	backend, err := mcp.NewProductionBackend(config)
	if err != nil {
		return legacyToolBackend{}, err
	}
	composed, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: backend, Channel: backend})
	if err != nil {
		return legacyToolBackend{}, err
	}
	capabilities := make(map[string]mcp.Capability, len(composed))
	for _, capability := range composed {
		capabilities[capability.Definition().Name] = capability
	}
	return legacyToolBackend{ProductionBackend: backend, ports: ports, capabilities: capabilities}, nil
}

func (backend legacyToolBackend) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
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

// composedCapability returns one tool of the production legacy composition.
func composedCapability(t *testing.T, backend *mcp.ProductionBackend, name string) mcp.Capability {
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

// neutralReservation is the neutral ledger view of a legacy reservation.
func neutralReservation(record store.MutationReservation) mcp.MutationReservation {
	return mcp.MutationReservation{
		ID: record.ID, Provenance: mcp.MutationProvenance{AgentTurnID: record.AgentTurnID, ExecutionEpoch: record.ExecutionEpoch},
		OperationID: record.OperationID, ToolName: record.ToolName, Arguments: record.Request,
		Metadata: mcp.MutationMetadata{ExternalService: record.ExternalService, ExternalResourceID: record.ExternalResourceID, ExpectedSHA: record.ExpectedSHA},
		State:    mcp.MutationState(record.State), Result: record.Result, LastError: record.LastError,
	}
}
