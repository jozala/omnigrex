package mcptest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// advertisementOrder is the stable tools/list order of the composed tool set.
var advertisementOrder = []string{
	mcp.ToolGetCollaborationRecord, mcp.ToolRequestClarification, mcp.ToolAssessHumanInput, mcp.ToolResolveClarification,
	mcp.ToolRefreshDefaultBranch, mcp.ToolGetIssue, mcp.ToolListIssueComments, mcp.ToolGetPullRequest,
	mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetCheckRuns, mcp.ToolGetHandoff,
	mcp.ToolGetCheckRunDiagnostics, mcp.ToolListCIRuns, mcp.ToolGetCIRun, mcp.ToolGetCIJobLogs, mcp.ToolSearchCIJobLogs,
	mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolRequestReview, mcp.ToolSubmitReview, mcp.ToolCommentOnIssue,
	mcp.ToolCommentOnPullRequest,
}

// Capabilities composes the clarification and GitHub capability groups of
// provider, whose collaboration channel publishes clarification rounds, in
// advertisement order: the tool set of the test-only coordinator's gateway
// and of the gateway fixtures. Production serves no clarification tool until
// V6 composes the clarification group with its coordinator ports.
func Capabilities(provider *mcpgithub.Provider) ([]mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: GitHub provider is nil", mcp.ErrInvalidConfiguration)
	}
	byName, err := clarification.Capabilities(clarification.Config{Channel: provider, BindRequestDefinition: bindQuestionLimit})
	if err != nil {
		return nil, err
	}
	for _, capability := range provider.Capabilities() {
		byName[capability.Definition().Name] = capability
	}
	if len(byName) != len(advertisementOrder) {
		return nil, fmt.Errorf("%w: tool composition", mcp.ErrInvalidConfiguration)
	}
	ordered := make([]mcp.Capability, 0, len(advertisementOrder))
	for _, name := range advertisementOrder {
		capability, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("%w: tool %q", mcp.ErrInvalidConfiguration, name)
		}
		ordered = append(ordered, capability)
	}
	return ordered, nil
}

// clarificationQuestionLimit is the platform bound of one clarification
// round that the collaboration model and the Store enforce.
const clarificationQuestionLimit = 50

// bindQuestionLimit advertises the clarification question limit in prose
// instead of as a schema bound. Pi validates discovered schemas before
// execute, so a hard count bound would mask the server-owned actionable
// admission rejection of a count mistake. Item validation stays; the limit
// is enforced under the Store fence.
func bindQuestionLimit(definition mcp.ToolDefinition, _ mcp.ToolScope) mcp.ToolDefinition {
	definition.InputSchema = maps.Clone(definition.InputSchema)
	properties := maps.Clone(definition.InputSchema["properties"].(map[string]any))
	questions := maps.Clone(properties["questions"].(map[string]any))
	delete(questions, "maxItems")
	properties["questions"] = questions
	definition.InputSchema["properties"] = properties
	definition.Description += fmt.Sprintf(" This Role may submit at most %d questions; count mistakes return actionable admission rejection.", clarificationQuestionLimit)
	return definition
}

func capabilityMap(t *testing.T, provider *mcpgithub.Provider) map[string]mcp.Capability {
	t.Helper()
	composed, err := Capabilities(provider)
	if err != nil {
		t.Fatal(err)
	}
	capabilities := make(map[string]mcp.Capability, len(composed))
	for _, capability := range composed {
		capabilities[capability.Definition().Name] = capability
	}
	return capabilities
}

// Context is the capability context that the binding registers for one
// Turn: its GitHub Scope, which also carries the opaque owner correlation
// that the clarification group reads.
type Context struct {
	GitHub mcpgithub.Scope
}

// CloneCapabilityContext implements mcp.CapabilityContext.
func (context Context) CloneCapabilityContext() mcp.CapabilityContext {
	return Context{GitHub: context.GitHub.Clone()}
}

// GitHubScope implements mcpgithub.ScopeSource.
func (context Context) GitHubScope() mcpgithub.Scope { return context.GitHub.Clone() }

// ClarificationScope implements clarification.ScopeSource.
func (context Context) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.GitHub.WorkflowID, HeadSHA: context.GitHub.HeadSHA}
}

// Correlation is the diagnostic correlation of one fixture Turn: its owner
// and its Role.
func Correlation(ownerID string, roleID role.ID) mcp.Correlation {
	return mcp.Correlation{
		Owner:  mcp.Label{Key: "workflow_id", Value: ownerID},
		Labels: []mcp.Label{{Key: "role", Value: string(roleID)}},
	}
}

// TurnStore is the durable Turn state that the binding's ledger runs on.
// *Store implements it with every optional capability below.
type TurnStore interface {
	ValidateTurnFence(context.Context, Turn) error
	ReserveMutation(context.Context, Turn, mcp.MutationRequest) (mcpgithub.PublicationRecord, error)
	AcknowledgeMutationReplay(context.Context, Turn, string, mcp.MutationRequest) error
	StartMutation(context.Context, Turn, string) error
	CompleteMutation(context.Context, Turn, string, json.RawMessage) error
	FailMutation(context.Context, Turn, string, error) error
	MarkMutationUnknown(context.Context, Turn, string, error) error
	RecordRead(context.Context, Turn, mcp.ReadEvidence) error
	RecordProposedPublicationTip(context.Context, Turn, string, string) error
}

// The optional TurnStore capabilities below back application ports. A store
// without one fails the dependent tool closed with mcp.ErrToolDependency.
type (
	publicationReadStore interface {
		ListPublicationReads(context.Context, Turn, bool) ([]mcpgithub.PublicationRecord, error)
	}
	snapshotFenceStore interface {
		WithSnapshotInstallationFence(context.Context, Turn, execution.Key, func(context.Context) error) error
	}
	reviewHistoryStore interface {
		HasPriorSuccessfulReview(context.Context, Turn) (bool, error)
	}
)

// Config is the shared test composition of the gateway, the registration
// binding, and its ledger over a test TurnStore.
type Config struct {
	EndpointURL string
	Store       TurnStore
	// Backend is a production *mcpgithub.Provider or a fake ToolBackend.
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
}

// Gateway serves the generic gateway and registers fixture Turn scopes.
type Gateway struct {
	*mcp.Gateway
	store  TurnStore
	ledger *RecordingLedger
}

// NewGateway composes the generic gateway with the fixture registration binding.
func NewGateway(config Config) (*Gateway, error) {
	if config.Backend == nil || config.Store == nil {
		return nil, mcp.ErrInvalidConfiguration
	}
	capabilities, err := composedCapabilities(config.Backend)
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
	return &Gateway{Gateway: gateway, store: config.Store, ledger: config.Ledger}, nil
}

// Register binds the Turn's ledger and registers exactly its explicit grant.
func (gateway *Gateway) Register(scope Scope) (mcp.Registration, error) {
	ledger := &turnLedger{store: gateway.store, reads: gateway.ledger, turn: scope.Turn, records: map[string]mcpgithub.PublicationRecord{}}
	var pullRequest *mcpgithub.PullRequestScope
	if scope.PullRequest != nil {
		clone := *scope.PullRequest
		pullRequest = &clone
	}
	displayName := ""
	if metadata, ok := role.BuiltinCatalog().Lookup(scope.Role); ok {
		displayName = metadata.DisplayName
	}
	return gateway.Gateway.Register(mcp.TokenScope{
		Ledger: ledger, Ports: turnPorts{ledger: ledger}, AllowedTools: slices.Clone(scope.AllowedTools), ExpiresAt: scope.ExpiresAt,
		ProviderAuthEntitled: strings.HasPrefix(scope.Model, "openai/"),
		Correlation:          Correlation(scope.WorkflowID, scope.Role),
		Context: Context{GitHub: mcpgithub.Scope{
			WorkflowID: scope.WorkflowID, Role: scope.Role, AgentProfileName: scope.AgentProfileName, RoleDisplayName: displayName,
			Repository: scope.Repository, Issue: scope.Issue, PullRequest: pullRequest,
			Branch: scope.Branch, BranchExists: scope.BranchExists, RecoveredPublication: scope.RecoveredPublication,
			DefaultBranch: scope.DefaultBranch, HeadSHA: scope.HeadSHA, TurnCreatedAt: scope.Turn.CreatedAt,
		}},
	})
}

// turnLedger is the registration-bound ledger of one fixture Turn over a TurnStore.
type turnLedger struct {
	store TurnStore
	reads *RecordingLedger
	turn  Turn

	mutex   sync.Mutex
	records map[string]mcpgithub.PublicationRecord
}

var (
	_ mcp.Ledger                          = (*turnLedger)(nil)
	_ mcpgithub.PublicationReadPorts      = turnPorts{}
	_ mcpgithub.PublicationTipPorts       = turnPorts{}
	_ mcpgithub.SnapshotInstallationPorts = turnPorts{}
	_ mcpgithub.ReviewHistoryPorts        = turnPorts{}
	_ mcpgithub.ReplaySourcePorts         = turnPorts{}
	_ TurnStore                           = (*Store)(nil)
	_ publicationReadStore                = (*Store)(nil)
)

func (ledger *turnLedger) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{Key: ledger.turn.Key()}
}

func (ledger *turnLedger) Validate(ctx context.Context) error {
	return ledger.store.ValidateTurnFence(ctx, ledger.turn)
}

func (ledger *turnLedger) ReserveMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	record, err := ledger.store.ReserveMutation(ctx, ledger.turn, request)
	if err != nil {
		return mcp.MutationReservation{}, err
	}
	ledger.mutex.Lock()
	ledger.records[record.ID] = record
	ledger.mutex.Unlock()
	reservation := record.MutationReservation
	reservation.Arguments = append(json.RawMessage(nil), reservation.Arguments...)
	reservation.Result = append(json.RawMessage(nil), reservation.Result...)
	return reservation, nil
}

func (ledger *turnLedger) AcknowledgeReplay(ctx context.Context, sourceID string, request mcp.MutationRequest) error {
	return ledger.store.AcknowledgeMutationReplay(ctx, ledger.turn, sourceID, request)
}

func (ledger *turnLedger) StartMutation(ctx context.Context, id string) error {
	return ledger.store.StartMutation(ctx, ledger.turn, id)
}

func (ledger *turnLedger) CompleteMutation(ctx context.Context, id string, result json.RawMessage) error {
	return ledger.store.CompleteMutation(ctx, ledger.turn, id, result)
}

func (ledger *turnLedger) FailMutation(ctx context.Context, id string, cause error) error {
	return ledger.store.FailMutation(ctx, ledger.turn, id, cause)
}

func (ledger *turnLedger) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	return ledger.store.MarkMutationUnknown(ctx, ledger.turn, id, cause)
}

func (ledger *turnLedger) RecordRead(ctx context.Context, read mcp.ReadEvidence) error {
	if ledger.reads != nil {
		return ledger.reads.Record(read)
	}
	return ledger.store.RecordRead(ctx, ledger.turn, read)
}

// turnPorts is the capability view of one turnLedger. It exposes no Ledger
// method, as the production binding does not.
type turnPorts struct{ ledger *turnLedger }

func (ports turnPorts) Authority() execution.TurnAuthority { return ports.ledger.Authority() }

// ReplaySource returns the record of a reservation that this ledger returned.
func (ports turnPorts) ReplaySource(id string) (mcpgithub.PublicationRecord, bool) {
	ports.ledger.mutex.Lock()
	defer ports.ledger.mutex.Unlock()
	record, ok := ports.ledger.records[id]
	return record, ok
}

func (ports turnPorts) RecordProposedPublicationTip(ctx context.Context, mutationID, tip string) error {
	return ports.ledger.store.RecordProposedPublicationTip(ctx, ports.ledger.turn, mutationID, tip)
}

func (ports turnPorts) ListPublicationReads(ctx context.Context, includeReplays bool) ([]mcpgithub.PublicationRecord, error) {
	reads, ok := ports.ledger.store.(publicationReadStore)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	return reads.ListPublicationReads(ctx, ports.ledger.turn, includeReplays)
}

func (ports turnPorts) WithSnapshotInstallationFence(ctx context.Context, key execution.Key, apply func(context.Context) error) error {
	fenced, ok := ports.ledger.store.(snapshotFenceStore)
	if !ok {
		return mcp.ErrToolDependency
	}
	return fenced.WithSnapshotInstallationFence(ctx, ports.ledger.turn, key, apply)
}

func (ports turnPorts) HasPriorSuccessfulReview(ctx context.Context) (bool, error) {
	history, ok := ports.ledger.store.(reviewHistoryStore)
	if !ok {
		return false, mcp.ErrToolDependency
	}
	return history.HasPriorSuccessfulReview(ctx, ports.ledger.turn)
}

// RecordingLedger records the read evidence that the binding persists.
type RecordingLedger struct {
	Mutex   sync.Mutex
	Records []mcp.ReadEvidence
	Err     error
}

func (ledger *RecordingLedger) Record(read mcp.ReadEvidence) error {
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

// ToolBackend executes composed tools in place of their capabilities.
type ToolBackend interface {
	Execute(context.Context, mcp.Invocation) (json.RawMessage, error)
}

// composedCapabilities runs the real tool groups of a production GitHub
// provider. A fake backend executes every tool, while each tool keeps the
// real definition and hooks of the production composition.
func composedCapabilities(configured any) ([]mcp.Capability, error) {
	if production, ok := configured.(*mcpgithub.Provider); ok {
		return Capabilities(production)
	}
	backend, ok := configured.(ToolBackend)
	if !ok {
		return nil, mcp.ErrInvalidConfiguration
	}
	provider, err := definitionProvider()
	if err != nil {
		return nil, err
	}
	if bound, ok := backend.(ProviderBackend); ok {
		// The tool hooks share the provider's per-Turn publication progress.
		provider = bound.Provider
	}
	composed, err := Capabilities(provider)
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
		Publications: &ReconciliationPublications{}, Policies: Policies(),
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

// ProviderBackend executes the composed tools of a production GitHub
// provider directly with test-supplied ports, exactly as the gateway hands
// them to a tool.
type ProviderBackend struct {
	*mcpgithub.Provider
	ports        mcp.TurnPorts
	capabilities map[string]mcp.Capability
}

// NewProviderBackend composes the tools over a production GitHub provider bound to ports.
// Without Policies it uses the gateway fixtures' Role Policy.
func NewProviderBackend(config mcpgithub.ProviderConfig, ports mcp.TurnPorts) (ProviderBackend, error) {
	if len(config.Policies.Roles()) == 0 {
		config.Policies = Policies()
	}
	provider, err := mcpgithub.NewProvider(config)
	if err != nil {
		return ProviderBackend{}, err
	}
	composed, err := Capabilities(provider)
	if err != nil {
		return ProviderBackend{}, err
	}
	capabilities := make(map[string]mcp.Capability, len(composed))
	for _, capability := range composed {
		capabilities[capability.Definition().Name] = capability
	}
	return ProviderBackend{Provider: provider, ports: ports, capabilities: capabilities}, nil
}

func (backend ProviderBackend) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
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
	if unsigned := mcpgithub.WithoutReservationSignature(invocation.Name, arguments); len(unsigned) != 0 {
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
	capabilities map[string]mcp.Capability
}

// Direct returns the direct invoker of the composed tools of provider.
func Direct(t *testing.T, provider *mcpgithub.Provider) DirectProvider {
	t.Helper()
	return DirectProvider{capabilities: capabilityMap(t, provider)}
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
func (tools DirectProvider) RestoreMutationReplay(ctx context.Context, invocation mcp.Invocation, source mcpgithub.PublicationRecord) error {
	capability, err := tools.capability(invocation.Name)
	if err != nil {
		return err
	}
	restorer, ok := capability.(mcp.MutationReplayRestorer)
	if !ok {
		return mcp.ErrToolNotAuthorized
	}
	invocation.Ports = replayPorts{source: source}
	return restorer.RestoreMutationReplay(ctx, invocation, source.MutationReservation)
}

// unboundPorts lists no publication evidence and records no proposed tip.
type unboundPorts struct{}

func (unboundPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (unboundPorts) ListPublicationReads(context.Context, bool) ([]mcpgithub.PublicationRecord, error) {
	return nil, nil
}

func (unboundPorts) RecordProposedPublicationTip(context.Context, string, string) error { return nil }

// replayPorts returns the record of one replay source.
type replayPorts struct{ source mcpgithub.PublicationRecord }

func (replayPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (ports replayPorts) ReplaySource(id string) (mcpgithub.PublicationRecord, bool) {
	return ports.source, id == ports.source.ID
}

// ComposedCapability returns one tool of the production composition.
func ComposedCapability(t *testing.T, provider *mcpgithub.Provider, name string) mcp.Capability {
	t.Helper()
	capability, ok := capabilityMap(t, provider)[name]
	if !ok {
		t.Fatalf("composed tool %s missing", name)
	}
	return capability
}
