// Package postgrestarget is the integration-tier PostgreSQL target of the
// phase-two scenario driver for the configurable coordinator (V1 PostgreSQL
// part). It is test support and never imported by production code.
//
// The target composes the configurable coordinator as cmd/omnigrex composes
// it, on a real PostgreSQL database of its own from the postgrestest
// harness: the coordinator's repositories bound to PostgreSQL
// (store.CoordinatorRepositories), the webhook Handler and Processor over
// the durable inbox, the coordinator's result route registered and
// validated, the execution worker over the PostgreSQL Turn source, the
// coordinator's result consumer, the GitHub capability group and
// complete_stage behind the real gateway, mutation recovery through the
// coordinator's recovery scopes, expired-Turn recovery, and the stale
// Runtime Process stop worker. Every component is built with its production
// constructor, and the coordinator reaches the platform through the
// production Store bindings: its Participants' Agent Sessions are provisioned
// by store.CoordinatorSessions, and its claimed Turns and recovered mutations
// are bound by store.CoordinatorExecutions, with their owner checks and the
// persisted publication evidence of each recovered reservation.
//
// Only the edges differ, as on the memory target: the scripted agent's
// Runtime replaces Pi and the execution backend, the fake GitHub replaces
// GitHub through the real API client, and the shared fakegithub.Publisher is
// the Git remote of publications. A test that needs to place a fault at an
// edge, or to read what the production bindings were handed, builds the
// target with NewProbed (probe.go). Each ProcessNext of a worker handles at
// most one item, so stepping is deterministic. PostgreSQL decides leases and
// deadlines with its own clock; AdvanceClock moves every persisted time back
// instead (see databaseClock).
//
// Expected PostgreSQL API, written before it exists:
//
//	// CoordinatorRepositories binds the configurable coordinator's
//	// repositories to the Store's database.
//	func (*store.Store) CoordinatorRepositories() repository.Repositories
//
//	// The durable webhook inbox completes the deliveries whose events the
//	// coordinator accepted: store.WebhookInbox gains
//	// coordinator.Deliveries.
//	CompleteDelivery(ctx context.Context, deliveryID, claimToken string) error
//
//	// The coordinator's result route and its recovery scopes.
//	const coordinator.ResultRoute turnexecution.ResultRoute
//	func (*coordinator.Coordinator) Recovery(ctx context.Context, recovered coordinator.RecoveredTurn, reservation mcp.MutationReservation) (mcp.MutationRecovery, error)
package postgrestarget

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/coordinator"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/migrations"
	"github.com/jozala/omnigrex/internal/store/postgrestest"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	gatewayURL = "https://mcp.scenario.test/mcp"
	claimOwner = "scenario-postgres"
	// leaseDuration and heartbeatInterval bound every worker lease. Leases
	// never expire while a step holds them, and none is held between steps.
	leaseDuration     = 10 * time.Minute
	heartbeatInterval = time.Minute
	pollInterval      = time.Second
	// retryDelay delays the retry of failed work past any Step: a failure is
	// visible in the effects instead of being retried at once.
	retryDelay = time.Minute
)

// executionBackend is the retained-state binding of the scripted execution
// backend, which retains no state.
var executionBackend = execution.BackendBinding{Family: "scripted", Version: 1, Namespace: "scenario"}

// providerCredential is the provider credential bundle of every Turn; the
// scripted agent never uses it.
var providerCredential = scenario.ProviderCredential

// shared is the PostgreSQL server of the test binary; Main removes it.
var shared postgrestest.Shared

// Main runs the tests of a package that uses the PostgreSQL target and
// removes the shared PostgreSQL server afterwards. Call it from TestMain.
func Main(m *testing.M) int {
	code := m.Run()
	if err := shared.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "postgrestarget: remove the shared PostgreSQL server: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// New returns the factory of PostgreSQL targets of test t, recording their
// webhook intake in observed. Each target gets its own database, a copy of
// one template migrated per test binary, dropped when t ends.
func New(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
	t.Helper()
	return factory(t, observed, &Probe{})
}

func factory(t testing.TB, observed *configurabletarget.Intake, probe *Probe) scenario.TargetFactory {
	return func(environment scenario.Environment) (scenario.Target, error) {
		passwordFile := filepath.Join(t.TempDir(), "database-password")
		if err := os.WriteFile(passwordFile, []byte(postgrestest.Password), 0o600); err != nil {
			return nil, err
		}
		databaseURL := shared.PreparedDatabase(t, migrate)
		built, err := newTarget(t.Context(), environment, databaseURL, passwordFile, observed, probe)
		if err != nil {
			return nil, err
		}
		probe.attach(built)
		return built, nil
	}
}

// clockShift is shiftStatements of the template database, whose schema every
// target copies. migrate sets it before the first copy exists.
var clockShift []string

// migrate brings the template database of every target to the bundled
// schema once, so targets copy it instead of each running the migrations;
// store.Open still checks the copy's migration history.
func migrate(ctx context.Context, databaseURL string) error {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("postgrestarget: open the template database: %w", err)
	}
	defer pool.Close()
	if err := migrations.Run(ctx, pool); err != nil {
		return fmt.Errorf("postgrestarget: migrate the template database: %w", err)
	}
	clockShift, err = shiftStatements(ctx, pool)
	return err
}

type target struct {
	database *store.Store
	// pool is a direct connection pool to the target's database, for the
	// clock shift.
	pool  *pgxpool.Pool
	clock *databaseClock
	// github is the fake GitHub, whose comment times live in the
	// coordinator's clock and move back with the persisted times.
	github  *fakegithub.Server
	adapter *configurabletarget.Adapter
	runtime *scriptedagent.Runtime
	handler http.Handler
	workers []scenario.Worker

	mutex      sync.Mutex
	receipts   []scenario.Receipt
	admissions []scenario.Admission
	profiles   map[string]string
}

func newTarget(ctx context.Context, environment scenario.Environment, databaseURL, passwordFile string, observed *configurabletarget.Intake, probe *Probe) (built *target, err error) {
	routes := []store.AgentTurnResultRoute{store.AgentTurnResultRoute(coordinator.ResultRoute)}
	database, err := store.Open(ctx, databaseURL, passwordFile, store.Config{ResultRoutes: routes})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: open the database: %w", err)
	}
	built = &target{database: database, profiles: map[string]string{}}
	defer func() {
		if err != nil {
			_ = built.Close()
		}
	}()
	if built.pool, err = pgxpool.New(ctx, databaseURL); err != nil {
		return nil, fmt.Errorf("postgrestarget: open the database pool: %w", err)
	}
	built.clock = &databaseClock{pool: built.pool, shift: clockShift}
	// The coordinator records times, such as a Human Handoff's handoff_at,
	// with the real time of this process, which AdvanceClock then moves
	// back with every persisted time. Comments carry times of the same
	// clock, so a comment compares with a recorded time as on GitHub; both
	// are read on this host, so the database's clock never takes part.
	built.github = environment.GitHub
	built.github.UseCommentClock(platformNow)
	if err := database.ValidateAgentTurnResultRoutes(ctx, routes...); err != nil {
		return nil, fmt.Errorf("postgrestarget: validate Agent Turn result routes: %w", err)
	}

	policies, err := configurabletarget.Policies()
	if err != nil {
		return nil, err
	}
	api, err := githubapi.NewAPIClient(faultyGitHub{doer: environment.GitHub.Client(), probe: probe}, environment.GitHub.URL())
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: GitHub API client: %w", err)
	}
	apps := appCredentials{github: environment.GitHub, client: api}
	publisher, err := fakegithub.NewPublisher(environment.GitHub)
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: workspace publisher: %w", err)
	}

	// The scripted runtime issues tool calls through the gateway, whose GitHub
	// group publishes through the runtime's workspaces.
	var gateway *mcp.Gateway
	runtime, err := environment.Agent.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) { gateway.ServeHTTP(response, request) }),
		Intents: built.bindIntent, Profile: built.profileOf, Cancelled: built.cancelledTurn,
	})
	if err != nil {
		return nil, err
	}
	built.runtime = runtime
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: api, Credentials: apps, Publisher: runtime.Publishing(publisher), Publications: remotePublications{Publisher: publisher, github: environment.GitHub},
		Policies: policies, RoleCatalog: role.BuiltinCatalog(),
	})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: GitHub capability provider: %w", err)
	}
	own, err := configurabletarget.Capabilities(provider)
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: coordinator capabilities: %w", err)
	}
	gateway, err = mcp.New(mcp.Config{
		Capabilities: append(provider.Capabilities(), own...), TurnReleasers: []mcp.TurnReleaser{provider}, EndpointURL: gatewayURL,
		LifecycleContext: ctx, MutationFinalizationTimeout: 10 * time.Second, MutationOperationTimeout: 2 * time.Hour,
	})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: MCP gateway: %w", err)
	}

	scriptedProfile, err := runtime.ResolveBinding(runtime.Binding())
	if err != nil {
		return nil, err
	}
	if err := database.RecordRuntimeProfileContract(ctx, scriptedProfile); err != nil {
		return nil, fmt.Errorf("postgrestarget: record the scripted Runtime Profile contract: %w", err)
	}
	registry, err := runtimeprofile.NewRegistry(scriptedProfile)
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: Runtime Profile Registry: %w", err)
	}
	runtimeRegistry := runtimeprofile.Resolver{Catalog: registry.Catalog, Source: database}
	if err := database.BindExecutionBackend(ctx, executionBackend); err != nil {
		return nil, fmt.Errorf("postgrestarget: bind the execution backend: %w", err)
	}

	inbox := database.WebhookInbox()
	repositories := database.CoordinatorRepositories()
	repositories.WorkItems = faultyWorkItems{WorkItems: repositories.WorkItems, probe: probe}
	repositories.Collaboration = probe.wrapped(repositories.Collaboration)
	repositories.StartedWorkItems = faultyStartedWorkItems{StartedWorkItems: repositories.StartedWorkItems, probe: probe}
	built.adapter, err = configurabletarget.NewAdapter(configurabletarget.Platform{
		Repositories: repositories, Inbox: inbox,
		Sessions: database.CoordinatorSessions(scriptedProfile), Retention: faultyRetention{Retention: database.CoordinatorRetention(), probe: probe},
		Turns: admittingRequests{TurnRequests: database.TurnRequests(), target: built}, Results: database.ResultDeliveries(),
		Exhaustions: database.Exhaustions(), Route: coordinator.ResultRoute, Gateway: gateway, GitHub: api, Credential: apps.token, Installed: apps.installed,
		Now: platformNow, Deployment: environment.Deployment, ProviderCredential: providerCredential,
	}, observed)
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: coordinator: %w", err)
	}
	bindings := observedExecutions{target: built, probe: probe}

	launcher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: runtimeRegistry, Workspace: runtime, Gateway: gateway, States: runtime, Execution: runtime,
		MemoryBytes: 512 << 20, AgentAdapters: map[string]turnexecution.TurnAdapter{runtime.AdapterReference(): runtime},
	})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: Runtime Process Launcher: %w", err)
	}
	executions, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: database.TurnSource(bindings), Launcher: launcher, Workspace: runtime, AgentEventSink: built.adapter.AgentEvents(),
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: claimOwner + ":execute-agent-turn", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, TurnTimeout: time.Hour, CleanupTimeout: 10 * time.Second, ConcurrencyLimit: environment.Deployment.TurnConcurrencyLimit(),
		ProviderCredentialJSON: providerCredential,
	})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: Agent Turn execution worker: %w", err)
	}
	mutationRecovery, err := turnexecution.NewMutationRecoveryWorker(database.MutationReconciliationJobs(bindings), gateway, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: claimOwner + ":reconcile-agent-turn-mutations", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, RetryDelay: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: mutation recovery worker: %w", err)
	}
	expiredTurns, err := turnexecution.NewMonitor(database.ExecutionRecovery(), turnexecution.MonitorOptions{PollInterval: pollInterval, MaxRecoveriesPerPoll: 1})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: expired Agent Turn monitor: %w", err)
	}
	staleStops, err := turnexecution.NewStopWorker(database, runtime, runtime, turnexecution.StopWorkerConfig{
		ClaimOwner: claimOwner + ":stop-stale-runtime", LeaseDuration: leaseDuration, HeartbeatInterval: heartbeatInterval,
		IdlePollInterval: pollInterval, CleanupRetryInterval: retryDelay,
	})
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: stale Runtime Process stop worker: %w", err)
	}
	built.handler, err = webhook.NewHandler(environment.WebhookSecret, receivingInbox{DeliveryInbox: inbox, target: built}, nil)
	if err != nil {
		return nil, fmt.Errorf("postgrestarget: webhook handler: %w", err)
	}
	built.workers = built.adapter.Workers()[:1:1]
	for range environment.Deployment.TurnConcurrencyLimit() {
		built.workers = append(built.workers, scenario.RunsTurns(scriptedEndings{worker: executions}))
	}
	built.workers = append(built.workers, built.adapter.Workers()[1:]...)
	built.workers = append(built.workers, scriptedStopFailures{staleStops}, mutationRecovery, scenario.WorkerFunc(func(ctx context.Context) (bool, error) {
		recovered, err := expiredTurns.Reconcile(ctx)
		return recovered != 0, err
	}))
	return built, nil
}

// executions is the production binding of the claimed Turns and recovered
// mutations to the coordinator that runs now (configurabletarget.Intake.Restart).
func (target *target) executions() store.CoordinatorExecutions {
	return store.CoordinatorExecutions{Coordinator: target.adapter.Coordinator()}
}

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

// AdvanceClock moves every persisted time of the database back by d, and
// the time of every comment of the fake GitHub with them. See
// databaseClock.
func (target *target) AdvanceClock(d time.Duration) error {
	if err := target.clock.advance(context.Background(), d); err != nil {
		return err
	}
	target.github.ShiftCommentTimes(d)
	return nil
}

// ShiftsStoredTimes reports that AdvanceClock moves the stored times back
// (scenario.StoredTimeShifter).
func (target *target) ShiftsStoredTimes() bool { return true }

// platformNow is the coordinator's clock: the real time.
func platformNow() time.Time { return time.Now() }

// Close closes the database connections; the database itself is dropped
// when the test ends.
func (target *target) Close() error {
	if target.pool != nil {
		target.pool.Close()
	}
	target.database.Close()
	return nil
}

func (target *target) bindIntent(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
	return target.adapter.Intents()(turn, intent)
}

// profileOf resolves the Agent Profile of an admitted Turn.
func (target *target) profileOf(key execution.Key) (string, error) {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	profile, found := target.profiles[key.AgentTurnID]
	if !found {
		return "", fmt.Errorf("postgrestarget: Turn %s has no admission", key.AgentTurnID)
	}
	return profile, nil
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

// admittingRequests is the coordinator's Turn request port. It records the
// coordinator's description of every newly accepted request.
type admittingRequests struct {
	turnexecution.TurnRequests
	target *target
}

// cancelledTurn reports whether the platform recorded a cancellation request
// for the Agent Turn of key, as the execution worker's lease heartbeat reads
// it (scriptedagent.RuntimeConfig.Cancelled).
func (target *target) cancelledTurn(ctx context.Context, key execution.Key) (bool, error) {
	var cancelled bool
	err := target.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turn_requests WHERE agent_turn_id = $1 AND cancellation_requested_at IS NOT NULL)`, key.AgentTurnID).Scan(&cancelled)
	return cancelled, err
}

func (requests admittingRequests) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	target := requests.target
	acceptance, err := requests.TurnRequests.Submit(ctx, request)
	if err != nil || acceptance.Existing {
		return acceptance, err
	}
	admission, err := target.adapter.Admission(request)
	if err == nil && admission.Profile == "" {
		err = fmt.Errorf("no Agent Profile")
	}
	if err != nil {
		return acceptance, fmt.Errorf("postgrestarget: describe accepted Turn request %s: %w", request.ID, err)
	}
	target.mutex.Lock()
	defer target.mutex.Unlock()
	target.admissions = append(target.admissions, admission)
	target.profiles[acceptance.AgentTurnID] = admission.Profile
	return acceptance, nil
}

// scriptedStopFailures is the stale Runtime Process stop worker. A stop
// that failed only because the scenario fails the runtime's stops
// (scriptedagent.Agent.FailRuntimeStops), which the worker acknowledged for
// a retry, is no target failure; any other error reaches Step.
type scriptedStopFailures struct{ worker scenario.Worker }

func (stops scriptedStopFailures) ProcessNext(ctx context.Context) (bool, error) {
	processed, err := stops.worker.ProcessNext(ctx)
	if scriptedagent.OnlyScriptedStopFailure(err) {
		return processed, nil
	}
	return processed, err
}

// scriptedEndings is the execution worker. A Turn that ends as its script
// says, such as a hung agent, ends the worker's ProcessNext with exactly
// that scripted ending, which is no target failure; any other error, even
// one joined with the ending, reaches Step.
type scriptedEndings struct {
	worker *turnexecution.ExecutionWorker
}

func (executions scriptedEndings) ProcessNext(ctx context.Context) (bool, error) {
	processed, err := executions.worker.ProcessNext(ctx)
	if scriptedagent.OnlyScriptedEnding(err) {
		return processed, nil
	}
	return processed, err
}

// appCredentials mints installation tokens of the scenario Apps from the
// fake GitHub. It grants DeveloperApp credentials to the Developer
// repository authority and ReviewerApp credentials to the Reviewer one.
type appCredentials struct {
	github *fakegithub.Server
	client *githubapi.APIClient
}

func (apps appCredentials) token(ctx context.Context, slug string, repositoryID int64) (string, error) {
	var repositoryIDs []int64
	if repositoryID != 0 {
		repositoryIDs = []int64{repositoryID}
	}
	app, found := apps.github.App(slug)
	if !found {
		return "", fmt.Errorf("postgrestarget: unknown App %q", slug)
	}
	minted, err := apps.client.CreateInstallationToken(ctx, apps.github.AppJWT(slug), app.InstallationID, repositoryIDs...)
	if err != nil {
		return "", err
	}
	return minted.Token, nil
}

func (apps appCredentials) installed(ctx context.Context) (githubapi.InstalledRepositories, error) {
	return apps.client.InstalledRepositories(ctx, apps.github.AppJWT(scenario.DeveloperApp), nil)
}

func (apps appCredentials) DeveloperCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return apps.repositoryToken(ctx, repository, scenario.DeveloperApp)
}

func (apps appCredentials) ReviewerCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return apps.repositoryToken(ctx, repository, scenario.ReviewerApp)
}

func (appCredentials) ReviewerLogin(context.Context) (string, error) {
	return scenario.ReviewerApp + "[bot]", nil
}

// repositoryToken mints a token only for a repository of the fake GitHub.
func (apps appCredentials) repositoryToken(ctx context.Context, repository mcpgithub.RepositoryScope, slug string) (string, error) {
	if !apps.github.HasRepository(repository.Owner, repository.Name) {
		return "", fmt.Errorf("postgrestarget: no installation on repository %s/%s", repository.Owner, repository.Name)
	}
	return apps.token(ctx, slug, repository.ID)
}
