// Package legacytarget is the integration-tier legacy target of the
// phase-two scenario driver. It is test support and never imported by
// production code; it lives until F1 removes the legacy coordinator.
//
// The target composes the legacy coordinator as cmd/omnigrex does, on a real
// PostgreSQL database of its own from the postgrestest harness: the webhook
// Handler and Processor, pending-event reconciliation, Agent Turn
// preparation with review admission and CI polling, the execution worker
// over the legacy Turn source, the result consumer and its outcome
// reconciler, terminal corroboration, the legacy MCP groups (legacy
// Workflow, clarification, and GitHub) behind the real gateway and
// registrar, mutation recovery, expired-Turn recovery, the stale Runtime
// Process stop worker, the GitHub label, collaboration status, and Human
// Handoff workers, and the Workflow action failure and closure workers.
// Every component is built with its production constructor.
//
// Only the edges differ, as on the memory target: the scripted agent's
// Runtime replaces Pi and the execution backend, including its Workspace,
// the fake GitHub replaces GitHub through the real API client, and the
// shared fakegithub.Publisher is the Git remote of publications. The
// production repository installation credential providers mint installation
// tokens from the fake GitHub with the fake's App JWTs in place of signed
// ones. Components that act only on events no baseline scenario emits are
// not composed: installation provisioning (its webhook processor and label
// provisioning worker), Assignment retention, which acts after the 30-day
// retention period on host storage the scripted runtime does not have, and
// the host tool cache monitor.
//
// Each ProcessNext of a worker handles at most one item, so stepping is
// deterministic. PostgreSQL decides leases, retries, and deadlines with its
// own clock; AdvanceClock moves every persisted time back instead (see
// AdvanceClock).
package legacytarget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jozala/omnigrex/internal/legacycoordinator/githubeffects"
	"github.com/jozala/omnigrex/internal/legacycoordinator/workflowevents"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/postgrestest"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workflowaction"
)

const (
	gatewayURL = "https://mcp.scenario.test/mcp"
	claimOwner = "scenario-legacy"
	// leaseDuration and heartbeatInterval bound every worker lease. Leases
	// never expire while a step holds them, and none is held between steps.
	leaseDuration     = 10 * time.Minute
	heartbeatInterval = time.Minute
	pollInterval      = time.Second
	// retryDelay delays the retry of failed work past any Step: a failure is
	// visible in the effects instead of being retried at once.
	retryDelay = time.Minute
)

// resultRoutes are the result routes with a consumer in the legacy
// composition, as in cmd/omnigrex.
var resultRoutes = []store.AgentTurnResultRoute{store.LegacyAgentTurnResultRoute}

// shared is the PostgreSQL server of the test binary; Main removes it.
var shared postgrestest.Shared

// Main runs the tests of a package that uses the legacy target and removes
// the shared PostgreSQL server afterwards. Call it from TestMain.
func Main(m *testing.M) int {
	code := m.Run()
	if err := shared.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "legacytarget: remove the shared PostgreSQL server: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// New returns the factory of legacy targets of test t. Each target gets its
// own empty database, migrated on open and dropped when t ends.
func New(t testing.TB) scenario.TargetFactory {
	t.Helper()
	return func(environment scenario.Environment) (scenario.Target, error) {
		databaseURL := shared.Database(t)
		passwordFile := filepath.Join(t.TempDir(), "database-password")
		if err := os.WriteFile(passwordFile, []byte(postgrestest.Password), 0o600); err != nil {
			return nil, err
		}
		return newTarget(t.Context(), environment, databaseURL, passwordFile)
	}
}

type target struct {
	database *store.Store
	// pool is a direct connection pool to the target's database, for the
	// clock shift and for reading legacy state the store does not expose.
	pool  *pgxpool.Pool
	clock *databaseClock
	// stops tells the target's own stops of live Turns from outside ones:
	// the scripted runtime.
	stops   interface{ StoppedByTarget(agentTurnID string) bool }
	handler http.Handler
	workers []scenario.Worker

	mutex      sync.Mutex
	receipts   []scenario.Receipt
	admissions []scenario.Admission
	profiles   map[string]string
	operations int
	// claimed is the Agent Turn the execution worker claimed last.
	claimed string
}

func newTarget(ctx context.Context, environment scenario.Environment, databaseURL, passwordFile string) (built *target, err error) {
	roleCatalog := role.BuiltinCatalog()
	definition, err := workflow.NewBuiltinDefinition(roleCatalog)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Workflow Definition: %w", err)
	}
	rolePolicies, err := role.NewBuiltinPolicyCatalog(definition.Roles())
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Role Policy Catalog: %w", err)
	}
	operatorInstructions, err := agentinstructions.Load("", rolePolicies)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: operator agent instructions: %w", err)
	}
	reducer, err := workflow.NewReducer(definition, workflow.BuiltinInfrastructureRetryLimit)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Workflow Reducer: %w", err)
	}
	database, err := store.Open(ctx, databaseURL, passwordFile, store.Config{Reducer: reducer, Policies: rolePolicies, ResultRoutes: resultRoutes})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: open the database: %w", err)
	}
	built = &target{database: database, profiles: map[string]string{}}
	defer func() {
		if err != nil {
			_ = built.Close()
		}
	}()
	if built.pool, err = pgxpool.New(ctx, databaseURL); err != nil {
		return nil, fmt.Errorf("legacytarget: open the database pool: %w", err)
	}
	built.clock = &databaseClock{pool: built.pool}
	if err := database.ValidateAgentTurnResultRoutes(ctx, resultRoutes...); err != nil {
		return nil, fmt.Errorf("legacytarget: validate Agent Turn result routes: %w", err)
	}

	api, err := githubapi.NewAPIClient(nil, environment.GitHub.URL())
	if err != nil {
		return nil, fmt.Errorf("legacytarget: GitHub API client: %w", err)
	}
	developer, err := repositoryCredentials(environment, api, scenario.DeveloperApp, githubapi.DeveloperAppPermissions())
	if err != nil {
		return nil, err
	}
	reviewer, err := repositoryCredentials(environment, api, scenario.ReviewerApp, githubapi.ReviewerAppPermissions())
	if err != nil {
		return nil, err
	}
	roles := roleCredentials{developer: developer, reviewer: reviewer}
	publisher, err := fakegithub.NewPublisher(environment.GitHub)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: workspace publisher: %w", err)
	}

	// The scripted runtime issues tool calls through the gateway, whose GitHub
	// group publishes through the runtime's workspaces.
	var gateway *mcp.Gateway
	runtime, err := environment.Agent.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) { gateway.ServeHTTP(response, request) }),
		Intents: built.bindIntent, Profile: built.profileOf,
	})
	if err != nil {
		return nil, err
	}
	built.stops = runtime
	githubProvider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: api, Credentials: roles, Publisher: runtime.Publishing(publisher), Workflow: mcpgithub.LedgerWorkflowMutations{},
		Handoffs: database, Policies: rolePolicies, RoleCatalog: roleCatalog,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: GitHub capability provider: %w", err)
	}
	capabilities, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: githubProvider, Channel: githubProvider})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: MCP tools: %w", err)
	}
	gateway, err = mcp.New(mcp.Config{
		Capabilities: capabilities, TurnReleasers: []mcp.TurnReleaser{githubProvider}, EndpointURL: gatewayURL,
		LifecycleContext: ctx, MutationFinalizationTimeout: 10 * time.Second, MutationOperationTimeout: 2 * time.Hour,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: MCP gateway: %w", err)
	}
	registrar, err := legacyworkflow.NewRegistrar(legacyworkflow.RegistrarConfig{
		Gateway: gateway, Store: database, Policies: rolePolicies, RoleCatalog: roleCatalog,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: MCP registrar: %w", err)
	}
	mutationReconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{
		GitHub: api, Credentials: roles, Publications: publisher, Clarifications: database,
		ReportBlockedResult: legacyworkflow.ReportBlockedResult, Policies: rolePolicies,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: MCP mutation reconciler: %w", err)
	}

	scriptedProfile, err := runtime.ResolveBinding(runtime.Binding())
	if err != nil {
		return nil, err
	}
	registry, err := runtimeprofile.NewRegistry(scriptedProfile)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Runtime Profile Registry: %w", err)
	}
	runtimeRegistry := runtimeprofile.Resolver{Catalog: registry.Catalog, Source: database}
	if err := database.BindExecutionBackend(ctx, executionBackend); err != nil {
		return nil, fmt.Errorf("legacytarget: bind the execution backend: %w", err)
	}

	profileLoader := agentprofile.NewLoader(api, rolePolicies)
	preparer := agentturn.NewPreparerWithChangeProposalVerifier(profileLoader, agentprofile.SingletonSelector{}, runtimeRegistry, database, api)
	preparer.SetReviewGate(&agentturn.ReviewGate{Store: database, Source: api, Observer: api})
	// The deployment default Agent Turn step limit when
	// OMNIGREX_AGENT_MAX_STEPS is unset: unlimited, so Role and Agent Profile
	// limits decide.
	preparer.SetDefaultMaxSteps(stepbudget.Limit{})
	preparation, err := agentturn.NewWorker(database, developer, preparer, agentturn.WorkerConfig{
		ClaimOwner: claimOwner + ":prepare-agent-turn", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Agent Turn preparation worker: %w", err)
	}
	mutationRecovery, err := legacyworkflow.NewRecoveryWorker(database, mutationReconciler, legacyworkflow.RecoveryWorkerConfig{
		ClaimOwner: claimOwner + ":reconcile-agent-turn-mutations", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: mutation recovery worker: %w", err)
	}
	expiredTurns, err := turnexecution.NewMonitor(database.ExecutionRecovery(), turnexecution.MonitorOptions{PollInterval: pollInterval, MaxRecoveriesPerPoll: 1})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: expired Agent Turn monitor: %w", err)
	}
	staleStops, err := turnexecution.NewStopWorker(database, runtime, runtime, turnexecution.StopWorkerConfig{
		ClaimOwner: claimOwner + ":stop-stale-runtime", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, CleanupRetryInterval: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: stale Runtime Process stop worker: %w", err)
	}
	launchMaterializer, err := agentturn.NewLegacyLaunchMaterializer(agentturn.LegacyLaunchMaterializerConfig{
		Definition: definition, Policies: rolePolicies, Operator: operatorInstructions,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Agent Turn launch materializer: %w", err)
	}
	prompts, err := agentturn.NewLegacyPromptPreparer(definition, rolePolicies)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Agent Turn prompt preparer: %w", err)
	}
	launcher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: runtimeRegistry, Workspace: runtime, Gateway: registrar, States: runtime, Execution: runtime,
		MemoryBytes: 512 << 20, AgentAdapters: map[string]turnexecution.TurnAdapter{runtime.AdapterReference(): runtime},
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Runtime Process Launcher: %w", err)
	}
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
		Store: database, GitHub: api, Workspace: runtime,
		DeveloperCredentials: developer, ReviewerCredentials: reviewer,
		ProviderCredentialJSON: []json.RawMessage{providerCredential},
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Agent Turn outcome reconciler: %w", err)
	}
	legacyTurns, err := agentturn.NewLegacyTurns(agentturn.LegacyTurnsConfig{
		Store: admittingTurns{LegacyTurnStore: database, target: built}, DeveloperCredentials: developer, ReviewerCredentials: reviewer,
		DefaultBranch: api, PublicationRecovery: agentturn.NewPublicationRecoveryWithCredentials(database, publisher, api, developer),
		Registrar: registrar, Policies: rolePolicies, Materializer: launchMaterializer, Prompts: prompts,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: legacy Agent Turn source: %w", err)
	}
	executions, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: legacyTurns, Launcher: launcher, Workspace: runtime,
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: claimOwner + ":execute-agent-turn", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, TurnTimeout: time.Hour, CleanupTimeout: 10 * time.Second, ConcurrencyLimit: 1,
		ProviderCredentialJSON: providerCredential,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Agent Turn execution worker: %w", err)
	}
	results, err := agentturn.NewResultConsumer(agentturn.ResultConsumerDependencies{Store: database, Outcomes: outcomes}, agentturn.ResultConsumerConfig{
		ClaimOwner: claimOwner + ":consume-agent-turn-result", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Agent Turn result consumer: %w", err)
	}
	corroboration, err := agentturn.NewTerminalCorroborationWorker(database, outcomes, developer, reviewer, runtime, agentturn.TerminalCorroborationWorkerConfig{
		ClaimOwner: claimOwner + ":verify-terminal-intent", Window: 30 * time.Minute, PollInterval: pollInterval, LeaseDuration: leaseDuration,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: terminal corroboration worker: %w", err)
	}
	corroboration = corroboration.WithChangeProposalVerifier(api)

	collaboration := &webhook.IssueCollaboration{Store: workflowevents.CollaborationStore{Store: database}, API: api, Credentials: developer}
	coordinator, err := workflowevents.NewCoordinator(database, 30*24*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: webhook processor: %w", err)
	}
	processor, err := webhook.NewProcessor(workflowevents.NewInbox(database), webhook.ProcessorConfig{
		Coordinator: coordinator, Collaboration: collaboration, ClaimOwner: claimOwner + ":process-webhooks", LeaseDuration: leaseDuration,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: webhook processor: %w", err)
	}
	reconciliation, err := workflowevents.NewReconciliationWorker(database, coordinator, workflowevents.ReconciliationWorkerConfig{
		ClaimOwner: claimOwner + ":reconcile-pending-events", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: pending-event reconciliation worker: %w", err)
	}
	effects := githubeffects.VisibleEffectWorkerConfig{
		ClaimOwner: claimOwner + ":github-effects", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	}
	labels, err := githubeffects.NewLabelWorker(database, developer, api, effects)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: GitHub label worker: %w", err)
	}
	handoffs, err := githubeffects.NewHumanHandoffWorker(database, developer, api, effects)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: GitHub Human Handoff worker: %w", err)
	}
	collaborationStatus := &workflowevents.CollaborationStatusWorker{Store: database, Adapter: collaboration, Owner: claimOwner + ":collaboration-status"}
	failures, err := workflowaction.NewFailureWorker(database, workflowaction.FailureWorkerConfig{
		ClaimOwner: claimOwner + ":escalate-workflow-action-failure", LeaseDuration: leaseDuration, IdlePollInterval: pollInterval,
	})
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Workflow action failure worker: %w", err)
	}
	closure := workflowaction.ClosureWorkerConfig{
		ClaimOwner: claimOwner + ":workflow-closure", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	}
	closureStops, err := workflowaction.NewClosureStopWorker(database, runtime, closure)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: closure Agent Turn stop worker: %w", err)
	}
	closureSettlements, err := workflowaction.NewClosureSettlementWorker(database, mutationReconciler, closure)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: Workflow closure settlement worker: %w", err)
	}
	built.handler, err = webhook.NewHandler(environment.WebhookSecret, receivingInbox{DeliveryInbox: workflowevents.DeliveryInbox{Store: database}, target: built}, nil)
	if err != nil {
		return nil, fmt.Errorf("legacytarget: webhook handler: %w", err)
	}
	built.workers = []scenario.Worker{
		processor, reconciliation, preparation, scenario.RunsTurns(scriptedEndings{worker: executions, target: built}), results,
		scenario.WorkerFunc(corroboration.ProcessOne), staleStops, mutationRecovery,
		scenario.WorkerFunc(func(ctx context.Context) (bool, error) {
			recovered, err := expiredTurns.Reconcile(ctx)
			return recovered != 0, err
		}),
		labels, collaborationStatus, handoffs, failures, closureStops, closureSettlements,
	}
	return built, nil
}

// executionBackend is the retained-state binding of the scripted execution
// backend, which retains no state.
var executionBackend = execution.BackendBinding{Family: "scripted", Version: 1, Namespace: "scenario"}

// providerCredential is the provider credential bundle of every Turn; the
// scripted agent never uses it.
var providerCredential = json.RawMessage(`{"scripted-agent":{"apiKey":"unused"}}`)

func (target *target) Webhooks() http.Handler { return target.handler }

func (target *target) Workers() []scenario.Worker { return slices.Clone(target.workers) }

func (target *target) Admissions() []scenario.Admission {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	return slices.Clone(target.admissions)
}

func (target *target) Receipts() []scenario.Receipt {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	return slices.Clone(target.receipts)
}

// receivingInbox is the durable webhook inbox, which records its decision
// on every delivery the Handler authenticated as a receipt.
type receivingInbox struct {
	webhook.DeliveryInbox
	target *target
}

func (inbox receivingInbox) InsertWebhookDelivery(ctx context.Context, delivery webhook.Delivery) (bool, error) {
	inserted, err := inbox.DeliveryInbox.InsertWebhookDelivery(ctx, delivery)
	if err != nil {
		return inserted, err
	}
	inbox.target.mutex.Lock()
	defer inbox.target.mutex.Unlock()
	inbox.target.receipts = append(inbox.target.receipts, scenario.Receipt{DeliveryID: delivery.DeliveryID, Accepted: inserted})
	return inserted, nil
}

// AdvanceClock moves every persisted time of the database back by d. See
// databaseClock.
func (target *target) AdvanceClock(d time.Duration) error {
	return target.clock.advance(context.Background(), d)
}

// Close closes the database connections; the database itself is dropped
// when the test ends.
func (target *target) Close() error {
	if target.pool != nil {
		target.pool.Close()
	}
	target.database.Close()
	return nil
}

// profileOf resolves the Agent Profile of an admitted Turn.
func (target *target) profileOf(key execution.Key) (string, error) {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	profile, found := target.profiles[key.AgentTurnID]
	if !found {
		return "", fmt.Errorf("legacytarget: Turn %s has no admission", key.AgentTurnID)
	}
	return profile, nil
}

// admittingTurns is the legacy Turn source's store. It records the admission
// of every Agent Turn the execution worker claims and acquires: legacy
// admits a Turn to execution only once its preparation, review admission
// included, is complete.
type admittingTurns struct {
	agentturn.LegacyTurnStore
	target *target
}

func (turns admittingTurns) ClaimAndAcquireAgentTurn(ctx context.Context, owner string, lease time.Duration, limit int) (store.AgentTurnLease, bool, error) {
	acquired, found, err := turns.LegacyTurnStore.ClaimAndAcquireAgentTurn(ctx, owner, lease, limit)
	if err != nil || !found {
		return acquired, found, err
	}
	execution, err := turns.GetAgentTurnExecutionContext(ctx, acquired)
	if err != nil {
		return acquired, found, fmt.Errorf("legacytarget: describe the admitted Agent Turn %s: %w", acquired.ID, err)
	}
	admission, err := admission(execution)
	if err != nil {
		return acquired, found, err
	}
	target := turns.target
	target.mutex.Lock()
	defer target.mutex.Unlock()
	target.admissions = append(target.admissions, admission)
	target.profiles[execution.Turn.ID] = admission.Profile
	target.claimed = execution.Turn.ID
	return acquired, found, nil
}

// admission describes an admitted Turn: its Agent Profile, Workflow Role,
// legacy Stage, the Issue, the Change Proposal at the Turn's expected head
// when it has one, and the human answers delivered to it.
func admission(execution store.AgentTurnExecutionContext) (scenario.Admission, error) {
	inputs := []scenario.Input{scenario.IssueInput(int(execution.Issue.Number))}
	if proposal := execution.ChangeProposal; proposal != nil {
		inputs = append(inputs, scenario.PullRequestInput(int(proposal.PullRequestNumber), execution.Turn.ExpectedHeadSHA))
	}
	answers, err := answerInputs(execution.Turn.TurnConfiguration)
	if err != nil {
		return scenario.Admission{}, err
	}
	inputs = append(inputs, answers...)
	if execution.Participant.AgentProfileName == "" {
		return scenario.Admission{}, errors.New("legacytarget: an admitted Agent Turn has no Agent Profile")
	}
	return scenario.Admission{
		Profile: execution.Participant.AgentProfileName, Role: string(execution.Participant.Role),
		Stage: string(execution.Turn.Stage), Inputs: inputs,
	}, nil
}

// scriptedEndings is the execution worker. A Turn that ends as its script
// says, such as a crashed Runtime Process, ends the worker's ProcessNext
// with exactly that scripted ending, which is no target failure. So does a
// live Turn that the legacy closure stopped (see stoppedByClosure). Any
// other error, even one joined with an ending, reaches Step.
type scriptedEndings struct {
	worker *turnexecution.ExecutionWorker
	target *target
}

func (executions scriptedEndings) ProcessNext(ctx context.Context) (bool, error) {
	executions.target.claim("")
	processed, err := executions.worker.ProcessNext(ctx)
	if scriptedagent.OnlyScriptedEnding(err) {
		return processed, nil
	}
	if err != nil && errors.Is(err, scriptedagent.ErrStopped) {
		closed, closureErr := executions.target.stoppedByClosure(ctx, err)
		if closureErr != nil {
			return processed, errors.Join(err, closureErr)
		}
		if closed {
			return processed, nil
		}
	}
	return processed, err
}

func (target *target) claim(turn string) {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	target.claimed = turn
}

// stopPathLines are the only errors the execution worker joins for a live
// Turn that the legacy closure stopped, one line each in its message: the
// prompt's scriptedagent.ErrStopped, the Agent Turn fence that the stop's
// cancellation removed, and the stopped workspace's capture refused for
// that lost fence. The prompt's line is required; the others may be absent.
var (
	stoppedPromptLine = "prompt Agent Turn: " + scriptedagent.ErrStopped.Error()
	stopPathLines     = map[string]bool{
		stoppedPromptLine:                   true,
		store.ErrAgentTurnFenceLost.Error(): true,
		"capture stopped Agent Turn workspace: admit terminal workspace capture: " + store.ErrAgentTurnFenceLost.Error(): true,
	}
)

// stoppedByClosure reports whether err, the execution worker's error for
// the Turn it claimed in this ProcessNext, is the expected end of a live
// Turn that the legacy closure stopped, and nothing else. All of these must
// hold:
//
//   - err is the prompt's scriptedagent.ErrStopped and the lost Agent Turn
//     fence (store.ErrAgentTurnFenceLost), by errors.Is;
//   - err carries no other failure. The worker sanitizes its joined errors
//     into one opaque error that keeps errors.Is but does not unwrap, and
//     errors.Is cannot prove that nothing else was joined, so this rests on
//     the message, which renders one line per joined error: every line must
//     be one of stopPathLines, at most once each, with the prompt's line
//     present. A joined cleanup failure, for one, adds a line of its own;
//   - the scripted runtime recorded that the target, not an outside actor,
//     stopped that Turn's live prompt (Runtime.StoppedByTarget); and
//   - the Turn's Workflow is closed, and its closure barrier, the record the
//     closure stop worker acts on, names that Turn as its source and
//     records its Runtime Process stopped.
//
// A stop without a closure, a stop from outside, or a closure stop joined
// with any other failure fails the Step.
func (target *target) stoppedByClosure(ctx context.Context, err error) (bool, error) {
	if !errors.Is(err, scriptedagent.ErrStopped) || !errors.Is(err, store.ErrAgentTurnFenceLost) || !onlyStopPath(err.Error()) {
		return false, nil
	}
	target.mutex.Lock()
	turn := target.claimed
	target.mutex.Unlock()
	if turn == "" || !target.stops.StoppedByTarget(turn) {
		return false, nil
	}
	var closed bool
	if err := target.pool.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM workflow_closure_barriers barrier
    JOIN workflows workflow ON workflow.id = barrier.workflow_id
    WHERE barrier.source_turn_id = $1::uuid
      AND barrier.runtime_stopped_at IS NOT NULL
      AND workflow.closed_at IS NOT NULL
)`, turn).Scan(&closed); err != nil {
		return false, fmt.Errorf("legacytarget: read the closure of Agent Turn %s: %w", turn, err)
	}
	return closed, nil
}

// onlyStopPath reports whether every line of message is one of
// stopPathLines, at most once each, and the stopped prompt's line is one of
// them.
func onlyStopPath(message string) bool {
	seen := map[string]bool{}
	for _, line := range strings.Split(message, "\n") {
		if !stopPathLines[line] || seen[line] {
			return false
		}
		seen[line] = true
	}
	return seen[stoppedPromptLine]
}
