package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/doctor"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/retention"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	"github.com/jozala/omnigrex/internal/runtime/pi"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/server"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
)

var version = "dev"

const (
	startupMaximumPasses           = 100
	startupMaximumRuntimeProcesses = 100_000
	startupMaximumRecoveries       = 100_000
	// The installed repositories are listed when Omnigrex starts and when GitHub
	// tells of a change, and again after this interval, for a webhook that was
	// lost. After a failure, also one that a page caused, they are listed again sooner.
	repositoryListInterval = time.Hour
	repositoryListRetry    = time.Minute
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			os.Exit(healthcheck())
		case "doctor":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			os.Exit(runDoctorCommand(ctx, os.Args[2:], os.Getenv, os.Stdout, os.Stderr, doctor.Production{OpenDatabase: openDoctorDatabase}.Run, os.LookupEnv))
		case "image-maintenance":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			os.Exit(runImageMaintenance(ctx, os.Args[2:], os.Getenv, os.Stdout, os.Stderr, productionImageInventory, os.LookupEnv))
		case "state":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			os.Exit(runStateCommand(ctx, os.Args[2:], os.Getenv, os.Stdin, os.Stdout, os.Stderr, os.LookupEnv))
		case "auth":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			os.Exit(runAuthCommand(ctx, os.Args[2:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
		case "workflow-schema":
			os.Exit(runWorkflowSchema(os.Args[2:], os.Stdout, os.Stderr))
		case "pi-diagnostic":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			os.Exit(runPiDiagnostic(ctx, os.Args[2:], os.Stdout, os.Stderr))
		default:
			_, _ = fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
			os.Exit(2)
		}
	}

	logger := slog.New(telemetry.NewLogHandler(slog.NewJSONHandler(os.Stdout, nil)))
	slog.SetDefault(logger)
	settings, err := config.Load(os.Getenv, os.LookupEnv)
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("omnigrex starting", "version", version)
	if err := run(ctx, settings, logger); err != nil {
		logger.Error("omnigrex stopped", "error", err)
		os.Exit(1)
	}
	logger.Info("omnigrex stopped")
}

type doctorExecutor func(context.Context, config.Config, doctor.Repository) ([]doctor.Result, error)

func runDoctorCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, execute doctorExecutor, lookup ...func(string) (string, bool)) int {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	repositoryValue := flags.String("repository", "", "repository to validate in OWNER/REPOSITORY form")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "doctor does not accept positional arguments")
		return 2
	}
	repository, err := doctor.ParseRepository(*repositoryValue)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	settings, err := config.Load(getenv, lookup...)
	if err != nil {
		problems := []error{err}
		var validation *config.ValidationError
		if errors.As(err, &validation) {
			problems = validation.Problems()
		}
		for _, problem := range problems {
			_, _ = fmt.Fprintf(stdout, "FAIL configuration: %v\n", problem)
		}
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "PASS configuration")
	results, err := execute(ctx, settings, repository)
	if err != nil {
		_, _ = fmt.Fprintf(stdout, "FAIL doctor: %v\n", err)
		return 1
	}
	failed := false
	for _, result := range results {
		if result.Err != nil {
			failed = true
			_, _ = fmt.Fprintf(stdout, "FAIL %s: %v\n", result.Name, result.Err)
			continue
		}
		if result.Notice != "" {
			_, _ = fmt.Fprintf(stdout, "PASS %s: %s\n", result.Name, result.Notice)
			continue
		}
		_, _ = fmt.Fprintf(stdout, "PASS %s\n", result.Name)
	}
	if failed {
		return 1
	}
	return 0
}

// openDoctorDatabase binds doctor's read-only database port to PostgreSQL.
func openDoctorDatabase(ctx context.Context, databaseURL, passwordFile string) (doctor.Database, error) {
	database, err := store.OpenReadOnly(ctx, databaseURL, passwordFile)
	if err != nil {
		return nil, err
	}
	return database, nil
}

func run(ctx context.Context, settings config.Config, logger *slog.Logger) error {
	shutdownTelemetry, err := telemetry.Init(ctx, version)
	if err != nil {
		return fmt.Errorf("initialize telemetry: %w", err)
	}
	closeDatabase := func() {}
	unregisterObservations := func() {}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), settings.ShutdownTimeout)
		defer cancel()
		if err := shutdownTelemetry(shutdownCtx); err != nil {
			logger.Error("shut down telemetry", "failure_category", "export_failed")
		}
		unregisterObservations()
		closeDatabase()
	}()
	roleCatalog := role.BuiltinCatalog()
	rolePolicies := role.BuiltinPolicyCatalog()
	// A misconfigured operator guidance directory fails startup; the
	// configurable coordinator composes the guidance into launch
	// instructions.
	operatorInstructions, err := agentinstructions.Load(settings.AgentInstructionsDir, rolePolicies)
	if err != nil {
		return fmt.Errorf("configure operator agent instructions: %w", err)
	}
	remoteBase, err := gitremote.ParseBaseURL(settings.GitRemoteBaseURL)
	if err != nil {
		return fmt.Errorf("configure the Git remote base: %w", err)
	}
	resultRoute := store.AgentTurnResultRoute(coordinator.ResultRoute)
	startupCtx, startupCancel := context.WithTimeout(ctx, settings.ReadinessTimeout)
	database, err := store.Open(startupCtx, settings.DatabaseURL, settings.DatabasePasswordSecretFile, store.Config{
		ResultRoutes: []store.AgentTurnResultRoute{resultRoute},
	})
	startupCancel()
	if err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	closeDatabase = database.Close
	// The configurable coordinator consumes the results of its route, the
	// only one registered: a database holding admitted Turns or pending
	// results on any other route is refused before any worker starts;
	// pending work is never remapped.
	routeCtx, routeCancel := context.WithTimeout(ctx, settings.ReadinessTimeout)
	err = database.ValidateAgentTurnResultRoutes(routeCtx, resultRoute)
	routeCancel()
	if err != nil {
		return fmt.Errorf("validate Agent Turn result routes: %w", err)
	}
	unregisterObservations, err = telemetry.RegisterStateObserver(database.ObserveDurableState)
	if err != nil {
		unregisterObservations = func() {}
		return errors.New("register durable telemetry observations")
	}
	profiles, err := settings.RuntimeProfiles()
	if err != nil {
		return fmt.Errorf("configure Runtime Profiles: %w", err)
	}
	// Check all installation history before runtime recovery, webhook serving, or
	// Worker admission.
	historyCtx, cancelHistory := context.WithTimeout(ctx, settings.ReadinessTimeout)
	err = database.CheckPendingRuntimeProfileCompatibility(historyCtx, profiles[0])
	cancelHistory()
	if err != nil {
		return fmt.Errorf("validate installation runtime history: %w", err)
	}
	githubServices, err := configureGitHub(settings, database, logger)
	if err != nil {
		return err
	}
	if err := importRuntimeProfileCompatibilityResults(ctx, database, settings.RuntimeProfileCompatibilityResultsFile, composition.StateBinding(settings).Family, profiles...); err != nil {
		return fmt.Errorf("import Runtime Profile compatibility results: %w", err)
	}
	registry, err := runtimeprofile.NewRegistry(profiles...)
	if err != nil {
		return fmt.Errorf("configure Runtime Profile Registry: %w", err)
	}
	runtimeRegistry := runtimeprofile.Resolver{Catalog: registry.Catalog, Source: database}
	developerRepositoryCredentials, err := githubapi.NewRepositoryInstallationCredentialProvider(
		githubServices.developerSigner, githubServices.api, githubapi.DeveloperAppPermissions(), nil,
	)
	if err != nil {
		return fmt.Errorf("configure Developer repository credentials: %w", err)
	}
	reviewerRepositoryCredentials, err := githubapi.NewRepositoryInstallationCredentialProvider(
		githubServices.reviewerSigner, githubServices.api, githubapi.ReviewerAppPermissions(), nil,
	)
	if err != nil {
		return fmt.Errorf("configure Reviewer repository credentials: %w", err)
	}
	backend, err := composition.NewBackend(ctx, settings, profiles[0], database, database)
	if err != nil {
		return fmt.Errorf("configure execution backend: %w", err)
	}
	defer func() { _ = backend.Close() }()
	workspaces, err := workspace.New(workspace.Options{
		WorkspaceRoot: settings.WorkspaceRoot, PublicationRoot: settings.WorkspaceRoot, MiseRoot: settings.MiseRoot,
		CaptureRoot: settings.WorkspaceCaptureRoot, CaptureSource: backend.Workspaces,
		CaptureLedger: database, StorageWriter: database.WithParticipantStorageWriter,
	})
	if err != nil {
		return fmt.Errorf("configure Participant workspaces: %w", err)
	}
	githubProvider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub:           githubServices.api,
		Snapshots:        workspaces,
		Installer:        backend.Snapshots,
		Credentials:      githubServices.roleCredentials(developerRepositoryCredentials, reviewerRepositoryCredentials),
		Publisher:        workspaces,
		Publications:     workspaces,
		GitRemoteBaseURL: settings.GitRemoteBaseURL,
		Policies:         rolePolicies,
		RoleCatalog:      roleCatalog,
	})
	if err != nil {
		return fmt.Errorf("configure GitHub capability provider: %w", err)
	}
	var subscription *providerauth.Manager
	var runtimeCredentials mcp.RuntimeCredentialProvider
	var subscriptionAccess turnexecution.SubscriptionAccess
	if settings.OpenAIAuthMode == "subscription" {
		subscription, err = providerauth.New(settings.ProviderAuthRoot)
		if err != nil {
			return err
		}
		defer subscription.Close()
		runtimeCredentials, subscriptionAccess = subscription, subscription
	}
	toolCapabilities, err := githubprovider.Capabilities(githubProvider)
	if err != nil {
		return fmt.Errorf("compose MCP tools: %w", err)
	}
	toolGateway, err := mcp.New(mcp.Config{
		Capabilities: toolCapabilities, TurnReleasers: []mcp.TurnReleaser{githubProvider},
		ProviderAuth: runtimeCredentials,
		EndpointURL:  settings.MCPEndpointURL, Logger: logger,
		LifecycleContext: ctx, MutationFinalizationTimeout: settings.AgentTurnExecutionCleanupTimeout,
		MutationOperationTimeout: settings.MCPMutationOperationTimeout,
	})
	if err != nil {
		return fmt.Errorf("configure MCP Tool Gateway: %w", err)
	}
	integration, err := githubprovider.New(githubServices.withAppLogins(githubprovider.Config{
		GitHub: githubServices.api, Credential: developerRepositoryCredentials.RepositoryCredential, Installed: githubServices.installedRepositories,
		Deliveries: githubServices.inbox, RemoteBase: remoteBase, UIAddress: settings.UIURL,
		CollaborationOff: settings.GitHubCollaborationOff,
	}))
	if err != nil {
		return fmt.Errorf("configure the GitHub provider: %w", err)
	}
	var providerCredentialJSON json.RawMessage
	if subscription != nil {
		providerCredentialJSON, err = providerauth.SubscriptionBundle(settings.ProviderCredentialsFile)
	} else {
		providerCredentialJSON, err = readNonemptyJSONObject(settings.ProviderCredentialsFile)
	}
	if err != nil {
		return fmt.Errorf("read provider credentials: %w", err)
	}
	// The bytes are zeroed once the execution Worker holds its copy, and on
	// every return before.
	defer zeroBytes(providerCredentialJSON)
	configurable, err := coordinator.New(coordinator.Config{
		Repositories: database.CoordinatorRepositories(), Policies: rolePolicies, Roles: roleCatalog,
		Provider: integration, CollaborationOff: settings.GitHubCollaborationOff,
		Sessions: database.CoordinatorSessions(profiles[0]),
		Turns:    database.TurnRequests(), Results: database.ResultDeliveries(), Exhaustions: database.Exhaustions(), Route: coordinator.ResultRoute,
		Gateway: toolGateway, Operator: operatorInstructions,
		StepBudget: settings.AgentMaxSteps, PathEnvironmentAllowlist: settings.AgentPathEnvironmentAllowlist,
		InfrastructureRetryLimit: settings.InfrastructureRetryLimit,
		Retention:                database.CoordinatorRetention(), ParticipantRetention: settings.ParticipantRetentionDuration,
		Now: time.Now, Logger: logger, Telemetry: telemetry.Coordinator{},
		// The coordinator leaves the provider credentials, which every agent
		// holds, and the subscription's credentials out of the agent text it
		// logs and passes on by default (LL3).
		Redact: turnexecution.AgentTextRedactor(providerCredentialJSON, subscription),
	})
	if err != nil {
		return fmt.Errorf("configure the configurable coordinator: %w", err)
	}
	executions := store.CoordinatorExecutions{Coordinator: configurable}
	webhookProcessor, err := githubServices.processor(integration.Intake(configurable))
	if err != nil {
		return err
	}
	mutationRecoveryWorker, err := turnexecution.NewMutationRecoveryWorker(database.MutationReconciliationJobs(executions), toolGateway, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner:        githubServices.claimOwner + ":reconcile-agent-turn-mutations",
		LeaseDuration:     settings.AgentTurnPreparationLeaseDuration,
		HeartbeatInterval: settings.AgentTurnPreparationHeartbeatInterval,
		IdlePollInterval:  settings.AgentTurnPreparationPollInterval,
		RetryDelay:        settings.AgentTurnPreparationRetryDelay,
		OnError: func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "reconcile Agent Turn mutations", "error", err)
		},
	})
	if err != nil {
		return fmt.Errorf("configure Agent Turn mutation recovery Worker: %w", err)
	}
	retainedState := backend.States
	if err := database.BindExecutionBackend(ctx, retainedState.Binding()); err != nil {
		return fmt.Errorf("bind execution backend: %w", err)
	}
	profileAvailability, err := runtimeprofile.NewAvailabilityChecker(database, runtimeRegistry, backend.Images)
	if err != nil {
		return fmt.Errorf("configure protected Runtime Profile availability: %w", err)
	}
	startupReconciler, err := turnexecution.NewReconciler(database.ExecutionRecovery(), backend.Recovery, backend.Recovery, backend.Recovery, turnexecution.ReconcilerOptions{
		MaxPasses: startupMaximumPasses, MaxRuntimeProcesses: startupMaximumRuntimeProcesses,
		MaxRecoveries: startupMaximumRecoveries,
	})
	if err != nil {
		return fmt.Errorf("configure startup reconciliation: %w", err)
	}
	expiredTurnMonitor, err := turnexecution.NewMonitor(database.ExecutionRecovery(), turnexecution.MonitorOptions{
		PollInterval: settings.AgentTurnPreparationPollInterval, MaxRecoveriesPerPoll: startupMaximumRecoveries,
		OnError: func(err error) { logger.Error("reconcile expired Agent Turns", "error", err) },
	})
	if err != nil {
		return fmt.Errorf("configure expired Agent Turn monitor: %w", err)
	}
	runtimeStopWorker, err := turnexecution.NewStopWorker(database, backend.Cleaner, workspaces, turnexecution.StopWorkerConfig{
		ClaimOwner:           githubServices.claimOwner + ":stop-stale-runtime",
		LeaseDuration:        settings.AgentTurnPreparationLeaseDuration,
		HeartbeatInterval:    settings.AgentTurnPreparationHeartbeatInterval,
		IdlePollInterval:     settings.AgentTurnPreparationPollInterval,
		CleanupRetryInterval: settings.AgentTurnPreparationRetryDelay,
		OnError: func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "stop stale Runtime Process", "error", err)
		},
	})
	if err != nil {
		return fmt.Errorf("configure stale Runtime Process stop Worker: %w", err)
	}
	runtimeLauncher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: runtimeRegistry, Workspace: workspaces, Gateway: toolGateway, States: retainedState,
		Execution:                backend.Factory,
		MemoryBytes:              settings.AgentTurnMemoryBytes,
		PathEnvironmentAllowlist: settings.AgentPathEnvironmentAllowlist,
		AgentAdapters:            map[string]turnexecution.TurnAdapter{"pi-rpc/v2": pi.TurnAdapter{StartupTimeout: settings.PiStartupTimeout}},
	})
	if err != nil {
		return fmt.Errorf("configure Runtime Process Launcher: %w", err)
	}
	executionWorker, executionWorkerErr := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns:          database.TurnSource(executions),
		Subscription:   subscriptionAccess,
		Launcher:       runtimeLauncher,
		Workspace:      workspaces,
		AgentEventSink: agentEventSinks{loggingAgentEventSink{logger: logger}, configurable.AgentEvents()},
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: githubServices.claimOwner + ":execute-agent-turn", LeaseDuration: settings.AgentTurnExecutionLeaseDuration,
		HeartbeatInterval: settings.AgentTurnExecutionHeartbeatInterval, IdlePollInterval: settings.AgentTurnExecutionPollInterval,
		TurnTimeout: settings.AgentTurnExecutionTurnTimeout, CleanupTimeout: settings.AgentTurnExecutionCleanupTimeout,
		ConcurrencyLimit: settings.AgentTurnConcurrencyLimit, ProviderCredentialJSON: providerCredentialJSON,
		OnError: func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "execute Agent Turn", "error", err)
		},
	})
	zeroBytes(providerCredentialJSON)
	if executionWorkerErr != nil {
		return fmt.Errorf("configure Agent Turn execution Worker: %w", executionWorkerErr)
	}
	retentionWorker, err := retention.NewWorker(database.ParticipantCollections(), retention.NewStorageCleaner(workspaces, retention.NewToolPathCleaner(retention.StateCleaner{Source: database, States: retainedState}, workspaces)), retention.WorkerConfig{
		ClaimOwner:    githubServices.claimOwner + ":collect-retained-participants",
		LeaseDuration: settings.WorkflowEffectLeaseDuration, HeartbeatInterval: settings.WorkflowEffectHeartbeatInterval,
		IdlePollInterval: settings.WorkflowEffectPollInterval, RetryDelay: settings.WorkflowEffectRetryDelay,
		OnError: func(err error) { logger.Error("collect retained Participants", "error", err) },
	})
	if err != nil {
		return fmt.Errorf("configure Participant retention Worker: %w", err)
	}
	toolCacheMonitor, err := workspace.NewToolCacheMonitor(workspaces, workspace.ToolCacheMonitorConfig{
		StateRoot:      settings.RuntimeStateRoot,
		ThresholdBytes: settings.AssignmentToolCacheWarningBytes,
		PollInterval:   settings.AssignmentToolCachePollInterval,
		Logger:         logger,
		OnError:        func(err error) { logger.Error("monitor Agent Participant tool cache", "error", err) },
	})
	if err != nil {
		return fmt.Errorf("configure Agent Participant tool cache monitor: %w", err)
	}

	qualificationCtx, qualificationCancel := context.WithTimeout(ctx, settings.ReadinessTimeout)
	for _, profile := range profiles {
		if err := composition.CheckConfiguredRepositoryEnvironment(qualificationCtx, profile, settings); err != nil {
			qualificationCancel()
			return fmt.Errorf("qualify configured Runtime Profile: %w", err)
		}
	}
	qualificationCancel()
	reconciliation, err := prepareStartup(ctx, settings.ReadinessTimeout, profileAvailability, startupReconciler)
	if err != nil {
		return err
	}
	logger.Info("startup reconciliation complete",
		"passes", reconciliation.Passes,
		"recovered_agent_turns", reconciliation.RecoveredAgentTurns,
		"removed_runtime_identities", reconciliation.RemovedRuntimeIdentities,
		"removed_malformed_processes", reconciliation.RemovedMalformedProcesses,
	)

	readiness := combinedReadiness(settings.ReadinessTimeout, database.Ready, backend.Check,
		profileAvailability.Check, retainedState.Check, func(ctx context.Context) error {
			for _, profile := range profiles {
				contract := profile.Contract()
				if err := backend.Images.Available(ctx, contract.Image, contract.Platform); err != nil {
					return err
				}
				if err := database.CheckPendingRuntimeProfileCompatibility(ctx, profile); err != nil {
					return err
				}
			}
			return nil
		})
	return runServices(ctx,
		func(ctx context.Context) error {
			if subscription == nil {
				<-ctx.Done()
				return nil
			}
			return subscription.Run(ctx)
		},
		func(ctx context.Context) error {
			if subscription == nil {
				<-ctx.Done()
				return nil
			}
			return subscription.ServeAdmin(ctx, settings.ProviderAuthRoot)
		},
		func(ctx context.Context) error {
			return server.Run(ctx, settings.HTTPAddr, settings.ShutdownTimeout, logger, readiness, githubServices.webhookHandler)
		},
		func(ctx context.Context) error {
			return server.RunHandler(ctx, settings.MCPAddr, settings.ShutdownTimeout, logger, "mcp", toolGateway)
		},
		func(ctx context.Context) error {
			return serveUI(ctx, settings, logger, uiHandler(settings, configurable, logger))
		},
		webhookProcessor.Run,
		consumeResults(configurable.ConsumeResult, settings.WorkflowEffectPollInterval, settings.WorkflowEffectRetryDelay, func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "consume Agent Turn result", "error", err)
		}),
		consumeResults(configurable.ProcessEffects, settings.WorkflowEffectPollInterval, settings.WorkflowEffectRetryDelay, func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "run Work Item effect", "error", err)
		}),
		consumeResults(configurable.ReportExhaustions, settings.WorkflowEffectPollInterval, settings.WorkflowEffectRetryDelay, func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "publish safety report", "error", err)
		}),
		consumeResults(configurable.Mirror, settings.WorkflowEffectPollInterval, settings.WorkflowEffectRetryDelay, func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "mirror to the Linked Issue", "error", err)
		}),
		consumeResults(func(ctx context.Context) (bool, error) {
			return false, configurable.FindRepositoriesAgain(ctx, repositoryListInterval)
		}, repositoryListRetry, repositoryListRetry, func(err error) {
			logger.ErrorContext(telemetry.ErrorContext(ctx, err), "find the installed repositories; what could not be listed stays as it was", "error", err)
		}),
		executionWorker.Run,
		runtimeStopWorker.Run,
		mutationRecoveryWorker.Run,
		expiredTurnMonitor.Run,
		retentionWorker.Run,
		toolCacheMonitor.Run,
	)
}

// agentEventSinks gives every event to each of its sinks.
type agentEventSinks []agentevent.Sink

func (sinks agentEventSinks) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	var failures []error
	for _, sink := range sinks {
		failures = append(failures, sink.Emit(ctx, event))
	}
	return errors.Join(failures...)
}

type loggingAgentEventSink struct {
	logger *slog.Logger
}

func (sink loggingAgentEventSink) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	if sink.logger == nil {
		return nil
	}
	if event.Metadata.StepBudget != nil {
		sink.logger.InfoContext(ctx, "Agent Turn step budget", "agent_participant_id", event.AssignmentID, "agent_session_id", event.AgentSessionID, "agent_turn_id", event.TurnID, "execution_epoch", event.ExecutionEpoch, "control_revision", event.ControlRevision, "limit", event.Metadata.StepBudget.Limit.String(), "used", event.Metadata.StepBudget.Used, "responses", event.Metadata.StepBudget.Responses, "summary_only", event.Metadata.StepBudget.Summary, "budget_stopped", event.Metadata.StepBudget.Stopped, "observation_complete", event.Metadata.StepBudget.Complete)
		return nil
	}
	if event.Metadata.ToolCallID == "" {
		level := slog.LevelDebug
		if event.Metadata.FailureClass != "" {
			level = slog.LevelWarn
		}
		sink.logger.Log(ctx, level, "Agent Session observation", "workflow_id", event.WorkflowID, "retry_of_turn_id", event.RetryOfTurnID, "agent_participant_id", event.AssignmentID, "agent_session_id", event.AgentSessionID, "agent_turn_id", event.TurnID, "execution_epoch", event.ExecutionEpoch, "control_revision", event.ControlRevision, "kind", event.Kind, "status", event.Metadata.Status, "failure_class", event.Metadata.FailureClass, "runtime", event.Metadata.Runtime)
		return nil
	}
	level := slog.LevelDebug
	message := "Agent tool update"
	failureClass := event.Metadata.FailureClass
	if event.Metadata.Status == "failed" && strings.HasPrefix(event.Metadata.ToolName, "omnigrex_") {
		level = slog.LevelWarn
		message = "Agent MCP tool failed"
		if failureClass == "" {
			failureClass = "unclassified"
		}
	}
	sink.logger.Log(ctx, level, message,
		"assignment_id", event.AssignmentID,
		"agent_session_id", event.AgentSessionID,
		"agent_turn_id", event.TurnID,
		"execution_epoch", event.ExecutionEpoch,
		"control_revision", event.ControlRevision,
		"kind", event.Kind,
		"tool_call_id", event.Metadata.ToolCallID,
		"tool_name", event.Metadata.ToolName,
		"status", event.Metadata.Status,
		"failure_class", failureClass,
	)
	return nil
}

type protectedBindingChecker interface {
	CheckBindings(context.Context) error
}

type startupTurnReconciler interface {
	Reconcile(context.Context) (turnexecution.ReconciliationResult, error)
}

func prepareStartup(ctx context.Context, timeout time.Duration, bindings protectedBindingChecker, reconciler startupTurnReconciler) (turnexecution.ReconciliationResult, error) {
	startupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := bindings.CheckBindings(startupCtx); err != nil {
		return turnexecution.ReconciliationResult{}, fmt.Errorf("validate protected Runtime Profile bindings during startup: %w", err)
	}
	result, err := reconciler.Reconcile(startupCtx)
	if err != nil {
		return result, fmt.Errorf("reconcile durable runtime state during startup: %w", err)
	}
	return result, nil
}

func combinedReadiness(timeout time.Duration, checks ...func(context.Context) error) server.ReadinessFunc {
	return func(ctx context.Context) error {
		probeCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		results := make([]error, 0, len(checks))
		for _, check := range checks {
			results = append(results, check(probeCtx))
		}
		return errors.Join(results...)
	}
}

type roleRepositoryCredentials struct {
	developer *githubapi.RepositoryInstallationCredentialProvider
	reviewer  *githubapi.RepositoryInstallationCredentialProvider
	// reviewerLogin resolves the Reviewer App's bot login.
	reviewerLogin func(context.Context) (string, error)
}

func (credentials roleRepositoryCredentials) DeveloperCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return credentials.developer.RepositoryCredential(ctx, repository.Owner, repository.Name, repository.ID)
}

func (credentials roleRepositoryCredentials) ReviewerCredential(ctx context.Context, repository mcpgithub.RepositoryScope) (string, error) {
	return credentials.reviewer.RepositoryCredential(ctx, repository.Owner, repository.Name, repository.ID)
}

func (credentials roleRepositoryCredentials) ReviewerLogin(ctx context.Context) (string, error) {
	return credentials.reviewerLogin(ctx)
}

type configuredGitHub struct {
	api             *githubapi.APIClient
	developerSigner *githubapi.AppJWTSigner
	reviewerSigner  *githubapi.AppJWTSigner
	// developer and reviewer resolve the bot logins of the Developer and
	// Reviewer Apps, each from its own App identity.
	developer *appLogin
	reviewer  *appLogin
	// accounts are the GitHub accounts that Omnigrex works for.
	accounts       githubapi.Accounts
	inbox          store.WebhookInbox
	webhookHandler *webhook.Handler
	// processor composes the webhook Processor over the inbox once the
	// coordinator that consumes its events exists.
	processor  func(webhook.Coordinator) (*webhook.Processor, error)
	claimOwner string
}

func configureGitHub(settings config.Config, database *store.Store, logger *slog.Logger) (*configuredGitHub, error) {
	developerKey, err := os.ReadFile(settings.GitHubDeveloperPrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("read Developer GitHub App private key: %w", err)
	}
	developerSigner, err := githubapi.NewAppJWTSigner(settings.GitHubDeveloperAppID, developerKey, nil)
	if err != nil {
		return nil, fmt.Errorf("configure Developer GitHub App: %w", err)
	}
	reviewerKey, err := os.ReadFile(settings.GitHubReviewerPrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("read Reviewer GitHub App private key: %w", err)
	}
	reviewerSigner, err := githubapi.NewAppJWTSigner(settings.GitHubReviewerAppID, reviewerKey, nil)
	if err != nil {
		return nil, fmt.Errorf("configure Reviewer GitHub App: %w", err)
	}
	if developerSigner.PublicKeyFingerprint() == reviewerSigner.PublicKeyFingerprint() {
		return nil, errors.New("Developer and Reviewer GitHub Apps must use distinct private keys")
	}
	api, err := githubapi.NewAPIClient(&http.Client{Timeout: 15 * time.Second, Transport: otelhttp.NewTransport(http.DefaultTransport)}, settings.GitHubAPIURL)
	if err != nil {
		return nil, fmt.Errorf("configure GitHub API: %w", err)
	}
	webhookSecret, err := readSecret(settings.GitHubWebhookSecretFile)
	if err != nil {
		return nil, fmt.Errorf("read GitHub webhook secret: %w", err)
	}
	inbox := database.WebhookInbox()
	handler, err := webhook.NewHandler(webhookSecret, webhook.AccountInbox{Inbox: inbox, Accounts: settings.GitHubAccounts}, func(err error) {
		logger.Error("handle GitHub webhook delivery", "error", err)
	})
	if err != nil {
		return nil, fmt.Errorf("configure GitHub webhook handler: %w", err)
	}
	claimOwner, err := os.Hostname()
	if err != nil {
		return nil, fmt.Errorf("identify webhook processor: %w", err)
	}
	collaborationCredentials, err := githubapi.NewRepositoryInstallationCredentialProvider(developerSigner, api, githubapi.DeveloperAppPermissions(), nil)
	if err != nil {
		return nil, fmt.Errorf("configure collaboration credentials: %w", err)
	}
	processor := func(consumer webhook.Coordinator) (*webhook.Processor, error) {
		collaboration := &webhook.IssueCollaboration{Store: database.CoordinatorRepositories().Collaboration, API: api, Credentials: collaborationCredentials}
		// The GitHub provider's intake decides, through the configurable
		// coordinator, which trigger commands are its own; any other
		// /omnigrex command gets the collaboration feedback.
		if triggers, ok := consumer.(webhook.TriggerCommands); ok {
			collaboration.Triggers = triggers
		}
		if conversation, ok := consumer.(webhook.Conversation); ok {
			collaboration.Conversation = conversation
		}
		processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
			Coordinator:      consumer,
			Collaboration:    collaboration,
			ClaimOwner:       claimOwner,
			LeaseDuration:    settings.WebhookLeaseDuration,
			IdlePollInterval: settings.WebhookPollInterval,
			RetryDelay:       settings.WorkflowEffectRetryDelay,
			OnError: func(err error) {
				logger.ErrorContext(telemetry.ErrorContext(context.Background(), err), "process GitHub webhook delivery", "error", err)
			},
		})
		if err != nil {
			return nil, fmt.Errorf("configure GitHub webhook processor: %w", err)
		}
		return processor, nil
	}
	return &configuredGitHub{
		api: api, developerSigner: developerSigner, reviewerSigner: reviewerSigner,
		developer: &appLogin{api: api, signer: developerSigner}, reviewer: &appLogin{api: api, signer: reviewerSigner},
		accounts: settings.GitHubAccounts,
		inbox:    inbox, webhookHandler: handler, processor: processor, claimOwner: claimOwner,
	}, nil
}

// roleCredentials are the credentials of the GitHub tools with the login of
// the App that submits the reviews.
func (github *configuredGitHub) roleCredentials(developer, reviewer *githubapi.RepositoryInstallationCredentialProvider) roleRepositoryCredentials {
	return roleRepositoryCredentials{developer: developer, reviewer: reviewer, reviewerLogin: github.reviewer.resolve}
}

// installedRepositories lists the repositories that the Developer App is
// installed on, of the accounts that Omnigrex works for.
func (github *configuredGitHub) installedRepositories(ctx context.Context) (githubapi.InstalledRepositories, error) {
	appJWT, err := github.developerSigner.AppJWT(ctx)
	if err != nil {
		return githubapi.InstalledRepositories{}, fmt.Errorf("create the Developer App JWT: %w", err)
	}
	return github.api.InstalledRepositories(ctx, appJWT, github.accounts)
}

// withAppLogins returns config with the bot logins of the Omnigrex Apps
// that the GitHub provider takes: Apps, the logins of both Apps, whose
// events never trigger, and DeveloperLogin, the Developer App's; each
// resolved from that App's own identity.
func (github *configuredGitHub) withAppLogins(config githubprovider.Config) githubprovider.Config {
	config.Apps = appLogins{github.developer, github.reviewer}.resolve
	config.DeveloperLogin = github.developer.resolve
	return config
}

func readSecret(path string) ([]byte, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	secret := strings.TrimRight(string(contents), "\r\n")
	if secret == "" {
		return nil, errors.New("secret is empty")
	}
	return []byte(secret), nil
}

func readNonemptyJSONObject(path string) (json.RawMessage, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(contents, &object); err != nil || len(object) == 0 {
		zeroBytes(contents)
		for key, value := range object {
			zeroBytes(value)
			delete(object, key)
		}
		return nil, errors.New("file must contain a nonempty JSON object")
	}
	for key, value := range object {
		zeroBytes(value)
		delete(object, key)
	}
	return json.RawMessage(contents), nil
}

type runtimeProfileCompatibilityImporter interface {
	ImportRuntimeProfileCompatibilityResults(context.Context, runtimeprofile.CompatibilityResultsFile) error
}

func importRuntimeProfileCompatibilityResults(ctx context.Context, importer runtimeProfileCompatibilityImporter, filePath, backend string, targets ...runtimeprofile.Profile) error {
	if filePath == "" {
		return nil
	}
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open compatibility results file: %w", err)
	}
	defer file.Close()
	results, err := runtimeprofile.DecodeCompatibilityResultsFile(file)
	if err != nil {
		return err
	}
	if err := results.ValidateDeployment(backend, 1, targets...); err != nil {
		return err
	}
	if err := importer.ImportRuntimeProfileCompatibilityResults(ctx, results); err != nil {
		return err
	}
	return nil
}

func zeroBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

func runServices(ctx context.Context, services ...func(context.Context) error) error {
	serviceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errorsFound := make(chan error, len(services))
	for _, service := range services {
		go func() { errorsFound <- service(serviceCtx) }()
	}

	first := <-errorsFound
	cancel()
	results := []error{serviceError(first)}
	for range len(services) - 1 {
		results = append(results, serviceError(<-errorsFound))
	}
	return errors.Join(results...)
}

func serviceError(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// healthcheckClient waits longer than the readiness handler may take with the
// configured timeout, so that it receives the handler's own answer.
func healthcheckClient(configuredTimeout string) (*http.Client, error) {
	readinessTimeout, err := config.LoadReadinessTimeout(configuredTimeout)
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: readinessTimeout + config.HealthcheckResponseAllowance}, nil
}

func healthcheck() int {
	url := os.Getenv("OMNIGREX_HEALTHCHECK_URL")
	if url == "" {
		url = "http://127.0.0.1:8080/healthz"
	}

	client, err := healthcheckClient(os.Getenv("OMNIGREX_READINESS_TIMEOUT"))
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	response, err := client.Get(url)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(os.Stderr, "healthcheck returned %s\n", response.Status)
		return 1
	}
	return 0
}
