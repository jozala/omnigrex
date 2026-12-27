// Package memorytarget is the unit-tier memory target of the phase-two
// scenario driver. It is test support and never imported by production code.
//
// The target composes the real webhook Handler over an in-memory
// deduplicating inbox, the memory bindings of the execution platform
// (internal/turnexecution/memory) on the scenario clock, the real Launcher
// and ExecutionWorker over the scripted runtime, the platform's maintenance
// workers (expired-execution recovery and the stale Runtime Process stop
// worker) as production composes them, and the real generic MCP gateway with
// the GitHub capability group over the fake GitHub, whose workspace
// publications are the App bot's pushes to the fake, followed by the
// coordinator's own capabilities. It has no coordinator of
// its own and never mutates GitHub itself: the coordinator arrives through
// Config and acts only through Ports.
package memorytarget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/repoenvironment"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

const gatewayURL = "https://mcp.scenario.test/mcp"

// Ports are everything a coordinator on the memory target acts through.
type Ports struct {
	// Turns submits and cancels Turn requests; the target records the
	// admission of every newly accepted request.
	Turns turnexecution.TurnRequests
	// Results delivers published Turn results.
	Results turnexecution.ResultDeliveries
	// Exhaustions are the exhaustion notices of the Turn requests' Jobs.
	Exhaustions turnexecution.Exhaustions
	// ProvisionSession provisions an Agent Session owner record.
	ProvisionSession func(memory.Session) error
	// Runtime is the scripted runtime's Runtime Profile binding for Sessions.
	Runtime runtimeprofile.Binding
	// Environment is the scripted runtime's Runtime Profile binding for
	// Sessions of a repository environment, which the runtime resolves.
	Environment func(repoenvironment.Definition) (runtimeprofile.Binding, error)
	// Gateway is the MCP gateway that registers each Turn's grant.
	Gateway *mcp.Gateway
	// GitHub is the API client of the fake GitHub.
	GitHub *githubapi.APIClient
	// Credential mints an installation token of the App slug for the
	// repository with repositoryID, or for all when that is 0.
	Credential func(ctx context.Context, app string, repositoryID int64) (string, error)
	// Installed lists the repositories that the Developer App is installed on.
	Installed func(ctx context.Context) (githubapi.InstalledRepositories, error)
	// Now is the scenario clock.
	Now func() time.Time
	// Deployment is the Run's deployment configuration.
	Deployment scenario.Deployment
	// ProviderCredential is the model provider credential bundle that the
	// execution worker hands every Turn, which the coordinator leaves out
	// of agent text (LL3).
	ProviderCredential json.RawMessage
}

// Coordinator is the coordinator seam of the memory target. It receives every
// newly inserted inbox delivery in arrival order, binds the trusted hooks of
// claimed Turns, contributes its own workers, describes each accepted Turn
// request as an Admission, and binds the intent vocabulary to its tools.
type Coordinator interface {
	memory.Applications
	HandleDelivery(context.Context, webhook.Delivery) error
	Workers() []scenario.Worker
	Admission(turnexecution.TurnRequest) (scenario.Admission, error)
	Intents() scriptedagent.Binding
}

// Config configures the memory target: the registered result routes, the
// coordinator constructor, the Role Policy that the GitHub capability group
// enforces, and the coordinator's own capabilities, which the gateway
// composes after the GitHub group.
type Config struct {
	Routes      []turnexecution.ResultRoute
	Coordinator func(Ports) (Coordinator, error)
	// Policies is the Role Policy of the GitHub capability group. It is
	// required.
	Policies role.PolicyCatalog
	// Capabilities optionally composes coordinator-owned tools that observe
	// GitHub through the target's GitHub capability provider.
	Capabilities func(*mcpgithub.Provider) ([]mcp.Capability, error)
}

// New returns the factory of memory targets with config.
func New(config Config) scenario.TargetFactory {
	return func(environment scenario.Environment) (scenario.Target, error) {
		return newTarget(config, environment)
	}
}

type target struct {
	handler     *webhook.Handler
	inbox       *inbox
	platform    *memory.Platform
	coordinator Coordinator
	intents     scriptedagent.Binding
	workers     []scenario.Worker

	mutex      sync.Mutex
	admissions []scenario.Admission
	// cancelled are the Agent Turns whose cancellation the platform
	// accepted.
	cancelled map[string]bool
	profiles  map[string]string
}

// agentEvents gives what the platform observes of its Turns to the coordinator of
// target, if that takes them.
type agentEvents struct{ target *target }

func (events agentEvents) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	if taking, takes := events.target.coordinator.(interface{ AgentEvents() agentevent.Sink }); takes {
		return taking.AgentEvents().Emit(ctx, event)
	}
	return nil
}

func newTarget(config Config, environment scenario.Environment) (*target, error) {
	if config.Coordinator == nil {
		return nil, errors.New("memorytarget: a coordinator constructor is required")
	}
	client, err := githubapi.NewAPIClient(environment.GitHub.Client(), environment.GitHub.URL())
	if err != nil {
		return nil, fmt.Errorf("memorytarget: GitHub API client: %w", err)
	}
	apps := appCredentials{github: environment.GitHub, client: client}
	publisher, err := fakegithub.NewPublisher(environment.GitHub)
	if err != nil {
		return nil, fmt.Errorf("memorytarget: workspace publisher: %w", err)
	}
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: client, Credentials: apps, Publisher: publisher,
		Publications: publisher, Policies: config.Policies,
		Snapshots: environment.Agent, Installer: environment.Agent,
	})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: GitHub capability provider: %w", err)
	}
	capabilities := provider.Capabilities()
	if config.Capabilities != nil {
		own, err := config.Capabilities(provider)
		if err != nil {
			return nil, fmt.Errorf("memorytarget: coordinator capabilities: %w", err)
		}
		capabilities = append(capabilities, own...)
	}
	gateway, err := mcp.New(mcp.Config{
		Capabilities: capabilities, TurnReleasers: []mcp.TurnReleaser{provider},
		EndpointURL: gatewayURL, Now: environment.Clock.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: MCP gateway: %w", err)
	}

	built := &target{inbox: &inbox{seen: map[string]bool{}}, profiles: map[string]string{}, cancelled: map[string]bool{}}
	built.platform, err = memory.New(memory.Config{Routes: config.Routes, Applications: applications{target: built}, Now: environment.Clock.Now})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: execution platform: %w", err)
	}
	runtime, err := environment.Agent.Runtime(scriptedagent.RuntimeConfig{Gateway: gateway, Intents: built.bindIntent, Profile: built.profileOf, Cancelled: built.cancelledTurn})
	if err != nil {
		return nil, err
	}
	launcher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: runtime, Workspace: runtime, Gateway: gateway, Execution: runtime, States: runtime, MemoryBytes: 1 << 30,
		AgentAdapters: map[string]turnexecution.TurnAdapter{runtime.AdapterReference(): runtime},
	})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: Launcher: %w", err)
	}
	executions, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: built.platform, Launcher: launcher, Workspace: runtime, AgentEventSink: agentEvents{target: built},
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: "scenario-execution-worker", LeaseDuration: 10 * time.Minute, HeartbeatInterval: time.Minute,
		IdlePollInterval: time.Second, TurnTimeout: time.Minute, CleanupTimeout: 30 * time.Second, ConcurrencyLimit: environment.Deployment.TurnConcurrencyLimit(),
		ProviderCredentialJSON: scenario.ProviderCredential,
	})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: execution worker: %w", err)
	}
	maintenance, err := maintenanceWorkers(built.platform, runtime)
	if err != nil {
		return nil, err
	}

	coordinator, err := config.Coordinator(Ports{
		Turns: admittingRequests{target: built}, Results: built.platform, Exhaustions: built.platform, ProvisionSession: built.platform.ProvisionSession,
		Runtime: runtime.Binding(), Environment: runtime.WithEnvironment, Gateway: gateway, GitHub: client, Credential: apps.token, Installed: apps.installed, Now: environment.Clock.Now,
		Deployment: environment.Deployment, ProviderCredential: scenario.ProviderCredential,
	})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: coordinator: %w", err)
	}
	if coordinator == nil || coordinator.Intents() == nil {
		return nil, errors.New("memorytarget: the coordinator and its intent binding are required")
	}
	built.coordinator, built.intents = coordinator, coordinator.Intents()
	built.handler, err = webhook.NewHandler(environment.WebhookSecret, built.inbox, nil)
	if err != nil {
		return nil, fmt.Errorf("memorytarget: webhook handler: %w", err)
	}
	built.workers = []scenario.Worker{scenario.WorkerFunc(built.processDelivery)}
	for range environment.Deployment.TurnConcurrencyLimit() {
		built.workers = append(built.workers, scenario.RunsTurns(scriptedEndings{executions}))
	}
	built.workers = append(append(built.workers, maintenance...), coordinator.Workers()...)
	return built, nil
}

func (target *target) Webhooks() http.Handler { return target.handler }

func (target *target) Receipts() []scenario.Receipt { return target.inbox.decisions() }

func (target *target) Workers() []scenario.Worker { return slices.Clone(target.workers) }

func (target *target) Admissions() []scenario.Admission {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	return slices.Clone(target.admissions)
}

// AdvanceClock shifts nothing: the memory platform reads the scenario clock
// itself.
func (target *target) AdvanceClock(time.Duration) error { return nil }

// Close releases nothing: every resource of the target is in memory.
func (target *target) Close() error { return nil }

// processDelivery hands the next newly inserted inbox delivery to the
// coordinator.
func (target *target) processDelivery(ctx context.Context) (bool, error) {
	delivery, found := target.inbox.next()
	if !found {
		return false, nil
	}
	if err := target.coordinator.HandleDelivery(ctx, delivery); err != nil {
		return true, fmt.Errorf("memorytarget: coordinator delivery %s (%s.%s): %w", delivery.DeliveryID, delivery.EventName, delivery.Action, err)
	}
	return true, nil
}

func (target *target) bindIntent(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
	return target.intents(turn, intent)
}

// profileOf resolves the Agent Profile of an admitted Turn.
func (target *target) profileOf(key execution.Key) (string, error) {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	profile, found := target.profiles[key.AgentTurnID]
	if !found {
		return "", fmt.Errorf("memorytarget: Turn %s has no admission", key.AgentTurnID)
	}
	return profile, nil
}

// applications binds claimed Turns to the coordinator constructed after the
// platform.
type applications struct{ target *target }

func (bound applications) Bind(claimed memory.Execution) (turnexecution.TurnApplication, error) {
	return bound.target.coordinator.Bind(claimed)
}

// admittingRequests is the coordinator's Turn request port. It records the
// coordinator's description of every newly accepted request.
type admittingRequests struct{ target *target }

func (requests admittingRequests) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	target := requests.target
	acceptance, err := target.platform.Submit(ctx, request)
	if err != nil || acceptance.Existing {
		return acceptance, err
	}
	admission, err := target.coordinator.Admission(request)
	if err == nil && admission.Profile == "" {
		err = errors.New("no Agent Profile")
	}
	if err != nil {
		return acceptance, fmt.Errorf("memorytarget: describe accepted Turn request %s: %w", request.ID, err)
	}
	target.mutex.Lock()
	defer target.mutex.Unlock()
	target.admissions = append(target.admissions, admission)
	target.profiles[acceptance.AgentTurnID] = admission.Profile
	return acceptance, nil
}

// Cancel requests the cancellation of a Turn request from the platform and
// records the Agent Turn it names, whose live prompt then observes it
// (cancelledTurn).
func (requests admittingRequests) Cancel(ctx context.Context, requestID string) (turnexecution.TurnCancellation, error) {
	cancellation, err := requests.target.platform.Cancel(ctx, requestID)
	if err == nil && cancellation.AgentTurnID != "" {
		requests.target.mutex.Lock()
		requests.target.cancelled[cancellation.AgentTurnID] = true
		requests.target.mutex.Unlock()
	}
	return cancellation, err
}

// cancelledTurn reports whether the platform accepted a cancellation
// request for the Agent Turn of key: what the execution worker's lease
// heartbeat observes (scriptedagent.RuntimeConfig.Cancelled).
func (target *target) cancelledTurn(_ context.Context, key execution.Key) (bool, error) {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	return target.cancelled[key.AgentTurnID], nil
}

// maintenanceWorkers are the platform's expired-execution recovery and stale
// Runtime Process stop workers over the memory platform and the scripted
// runtime, composed as cmd/omnigrex composes them. Each ProcessNext recovers
// or stops at most one execution.
func maintenanceWorkers(platform *memory.Platform, runtime *scriptedagent.Runtime) ([]scenario.Worker, error) {
	monitor, err := turnexecution.NewMonitor(platform, turnexecution.MonitorOptions{PollInterval: time.Second, MaxRecoveriesPerPoll: 1})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: expired Agent Turn monitor: %w", err)
	}
	stops, err := turnexecution.NewStopWorker(platform, runtime, runtime, turnexecution.StopWorkerConfig{
		ClaimOwner: "scenario-stop-worker", LeaseDuration: 10 * time.Minute, HeartbeatInterval: time.Minute,
		IdlePollInterval: time.Second, CleanupRetryInterval: time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("memorytarget: stale Runtime Process stop worker: %w", err)
	}
	recoverExpired := scenario.WorkerFunc(func(ctx context.Context) (bool, error) {
		recovered, err := monitor.Reconcile(ctx)
		return recovered != 0, err
	})
	return []scenario.Worker{recoverExpired, scriptedStopFailures{stops}}, nil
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
// says, such as a hung agent, ends the worker's ProcessNext with exactly that
// scripted ending, which is no target failure; any other error, even one
// joined with the ending, reaches Step.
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

// Reads observes the real memory ledger, independently of gateway responses.
func (target *target) Reads() []mcp.ReadEvidence { return target.platform.Reads() }
