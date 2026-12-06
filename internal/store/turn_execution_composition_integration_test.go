//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// The integration tests compose the technical execution platform with the
// legacy Agent Turn source and the PostgreSQL bindings exactly as production
// composition does.

// integrationGateway issues legacy per-turn MCP authority and manages its lifecycle.
type integrationGateway interface {
	agentturn.MCPRegistrar
	turnexecution.CapabilityLifecycle
}

// integrationLaunchConfig is a platform Launcher and the legacy source's
// launch dependencies.
type integrationLaunchConfig struct {
	Store                    *store.Store
	Registry                 turnexecution.RuntimeBindingResolver
	Workspace                turnexecution.RuntimeWorkspace
	Gateway                  integrationGateway
	Execution                execution.Factory
	States                   execution.RetainedState
	DeveloperCredentials     agentturn.RepositoryCredentialProvider
	ReviewerCredentials      agentturn.RepositoryCredentialProvider
	MemoryBytes              int64
	Policies                 role.PolicyCatalog
	PathEnvironmentAllowlist []string
	Materializer             agentturn.LegacyLaunchInputs
	AgentAdapters            map[string]turnexecution.TurnAdapter
	// Worker-only legacy prerequisites; launch tests leave them unset.
	DefaultBranch       agentturn.DefaultBranchResolver
	PublicationRecovery agentturn.ExecutionPublicationRecovery
	Prompts             agentturn.LegacyPrompts
	GitRemoteBaseURL    string
}

// integrationLauncher launches claimed legacy Agent Turn leases.
type integrationLauncher struct {
	*turnexecution.Launcher
	turns *agentturn.LegacyTurns
}

// integrationLaunchRequest is one legacy launch: the claimed lease and its
// checked repository prerequisites.
type integrationLaunchRequest struct {
	Lease                  store.AgentTurnLease
	LeaseDuration          time.Duration
	RepositoryURL          string
	DefaultBranchName      string
	DefaultBranchSHA       string
	InitialFeatureBranch   string
	RepositoryCredential   string
	ProviderCredentialJSON json.RawMessage
	Stderr                 io.Writer
}

func newIntegrationLauncher(t *testing.T, config integrationLaunchConfig) *integrationLauncher {
	t.Helper()
	launcher, err := turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: config.Registry, Workspace: config.Workspace, Gateway: config.Gateway, Execution: config.Execution,
		States: config.States, MemoryBytes: config.MemoryBytes,
		PathEnvironmentAllowlist: config.PathEnvironmentAllowlist, AgentAdapters: config.AgentAdapters,
	})
	if err != nil {
		t.Fatal(err)
	}
	policies := config.Policies
	if len(policies.Roles()) == 0 {
		policies = role.BuiltinPolicyCatalog()
	}
	var defaultBranch agentturn.DefaultBranchResolver = unusedIntegrationPrerequisites{}
	if config.DefaultBranch != nil {
		defaultBranch = config.DefaultBranch
	}
	var recovery agentturn.ExecutionPublicationRecovery = unusedIntegrationPrerequisites{}
	if config.PublicationRecovery != nil {
		recovery = config.PublicationRecovery
	}
	var prompts agentturn.LegacyPrompts = unusedIntegrationPrerequisites{}
	if config.Prompts != nil {
		prompts = config.Prompts
	}
	turns, err := agentturn.NewLegacyTurns(agentturn.LegacyTurnsConfig{
		Store: config.Store, DeveloperCredentials: config.DeveloperCredentials, ReviewerCredentials: config.ReviewerCredentials,
		DefaultBranch: defaultBranch, PublicationRecovery: recovery, Registrar: config.Gateway, Policies: policies,
		Materializer: config.Materializer, Prompts: prompts, GitRemoteBaseURL: config.GitRemoteBaseURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &integrationLauncher{Launcher: launcher, turns: turns}
}

// Launch binds the platform to the claimed lease's PostgreSQL authority and
// legacy application and launches it.
func (launcher *integrationLauncher) Launch(ctx context.Context, request integrationLaunchRequest) (*turnexecution.RuntimeHandle, error) {
	claim, err := launcher.turns.Bind(request.Lease)
	if err != nil {
		return nil, err
	}
	return launcher.Launcher.Launch(ctx, turnexecution.LaunchRequest{
		Turn: claim.Turn, Application: claim.Application, LeaseDuration: request.LeaseDuration,
		Repository: turnexecution.Repository{
			URL: request.RepositoryURL, Credential: request.RepositoryCredential,
			DefaultBranch: request.DefaultBranchName, DefaultRevision: request.DefaultBranchSHA,
			InitialBranch: request.InitialFeatureBranch,
		},
		ProviderCredentialJSON: request.ProviderCredentialJSON, Stderr: request.Stderr,
	})
}

// unusedIntegrationPrerequisites fills the legacy source's worker-only hooks
// in launch tests, which supply repository prerequisites directly.
type unusedIntegrationPrerequisites struct{}

func (unusedIntegrationPrerequisites) ResolveDefaultBranch(context.Context, string, string, string) (githubapi.DefaultBranch, error) {
	return githubapi.DefaultBranch{}, errors.New("launch tests resolve no default branch")
}

func (unusedIntegrationPrerequisites) Recover(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error {
	return errors.New("launch tests recover no publication")
}

func (unusedIntegrationPrerequisites) Refresh(context.Context, agentturn.LegacyPromptRefresh) (turnexecution.PromptRenderer, error) {
	return nil, errors.New("launch tests prepare no prompt")
}
