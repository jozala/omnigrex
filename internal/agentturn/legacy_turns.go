package agentturn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// ErrInvalidLegacyTurns rejects an incomplete legacy Agent Turn source.
var ErrInvalidLegacyTurns = errors.New("invalid legacy Agent Turn source")

// LegacyTurnStore claims legacy Agent Turns, reads their fenced execution
// context, and binds the execution platform to their leases.
type LegacyTurnStore interface {
	ClaimAndAcquireAgentTurn(context.Context, string, time.Duration, int) (store.AgentTurnLease, bool, error)
	GetAgentTurnExecutionContext(context.Context, store.AgentTurnLease) (store.AgentTurnExecutionContext, error)
	AgentTurnExecution(store.AgentTurnLease) (turnexecution.Turn, error)
}

// DefaultBranchResolver observes the current default branch with the selected Role credential.
type DefaultBranchResolver interface {
	ResolveDefaultBranch(context.Context, string, string, string) (githubapi.DefaultBranch, error)
}

// MCPRegistrar issues per-turn MCP authority bounded by the legacy Role Policy.
type MCPRegistrar interface {
	Register(legacyworkflow.Scope) (mcp.Registration, error)
}

// The legacy registrar issues the per-turn MCP authority whose lifecycle the
// platform Launcher manages.
var _ interface {
	MCPRegistrar
	turnexecution.CapabilityLifecycle
} = (*legacyworkflow.Registrar)(nil)

// LegacyLaunchInputs materializes the checked launch inputs of one legacy
// launch. LegacyLaunchMaterializer is the production implementation.
type LegacyLaunchInputs interface {
	Materialize(context.Context, LegacyLaunchMaterialization) (turnlaunch.Inputs, error)
}

// LegacyPrompts binds a prompt renderer to a legacy context refreshed after
// runtime readiness. LegacyPromptPreparer is the production implementation.
type LegacyPrompts interface {
	Refresh(context.Context, LegacyPromptRefresh) (turnexecution.PromptRenderer, error)
}

var (
	_ LegacyTurnStore               = (*store.Store)(nil)
	_ DefaultBranchResolver         = (*githubapi.APIClient)(nil)
	_ MCPRegistrar                  = (*legacyworkflow.Registrar)(nil)
	_ turnexecution.TurnSource      = (*LegacyTurns)(nil)
	_ turnexecution.LaunchHooks     = (*legacyLaunch)(nil)
	_ turnexecution.TurnApplication = (*legacyTurn)(nil)
)

// LegacyTurnsConfig is the legacy Workflow application of the execution
// platform: its durable source, Role credentials and policies, and the
// deployment's launch and prompt hooks.
type LegacyTurnsConfig struct {
	Store                LegacyTurnStore
	DeveloperCredentials RepositoryCredentialProvider
	ReviewerCredentials  RepositoryCredentialProvider
	DefaultBranch        DefaultBranchResolver
	PublicationRecovery  ExecutionPublicationRecovery
	Registrar            MCPRegistrar
	Policies             role.PolicyCatalog
	Materializer         LegacyLaunchInputs
	Prompts              LegacyPrompts
	GitRemoteBaseURL     string
}

// LegacyTurns is the legacy Workflow Agent Turn source of the execution
// platform. Each claim binds the platform to the PostgreSQL authority of the
// claimed lease and to the legacy application hooks of that Turn.
type LegacyTurns struct {
	store                LegacyTurnStore
	developerCredentials RepositoryCredentialProvider
	reviewerCredentials  RepositoryCredentialProvider
	defaultBranch        DefaultBranchResolver
	publicationRecovery  ExecutionPublicationRecovery
	registrar            MCPRegistrar
	policies             role.PolicyCatalog
	materializer         LegacyLaunchInputs
	prompts              LegacyPrompts
	gitRemoteBase        gitremote.BaseURL
}

// NewLegacyTurns validates the legacy application dependencies.
func NewLegacyTurns(config LegacyTurnsConfig) (*LegacyTurns, error) {
	if nilDependency(config.Store) || nilDependency(config.DeveloperCredentials) ||
		nilDependency(config.ReviewerCredentials) || nilDependency(config.DefaultBranch) ||
		nilDependency(config.PublicationRecovery) || nilDependency(config.Registrar) ||
		nilDependency(config.Materializer) || nilDependency(config.Prompts) {
		return nil, fmt.Errorf("%w: dependency is nil", ErrInvalidLegacyTurns)
	}
	remoteBase, err := gitremote.ParseBaseURL(config.GitRemoteBaseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: Git remote base URL", ErrInvalidLegacyTurns)
	}
	if len(config.Policies.Roles()) == 0 {
		return nil, fmt.Errorf("%w: Role policies", ErrInvalidLegacyTurns)
	}
	return &LegacyTurns{
		store: config.Store, developerCredentials: config.DeveloperCredentials,
		reviewerCredentials: config.ReviewerCredentials, defaultBranch: config.DefaultBranch,
		publicationRecovery: config.PublicationRecovery, registrar: config.Registrar,
		policies: config.Policies, materializer: config.Materializer, prompts: config.Prompts,
		gitRemoteBase: remoteBase,
	}, nil
}

// Claim atomically claims and acquires at most one legacy Agent Turn.
func (turns *LegacyTurns) Claim(ctx context.Context, owner string, leaseDuration time.Duration, concurrencyLimit int) (turnexecution.Claim, bool, error) {
	lease, acquired, err := turns.store.ClaimAndAcquireAgentTurn(ctx, owner, leaseDuration, concurrencyLimit)
	if err != nil || !acquired {
		return turnexecution.Claim{}, false, err
	}
	claim, err := turns.Bind(lease)
	if err != nil {
		return turnexecution.Claim{}, false, err
	}
	return claim, true, nil
}

// Bind binds the execution platform to one already acquired legacy Agent Turn lease.
func (turns *LegacyTurns) Bind(lease store.AgentTurnLease) (turnexecution.Claim, error) {
	turn, err := turns.store.AgentTurnExecution(lease)
	if err != nil {
		return turnexecution.Claim{}, err
	}
	return turnexecution.Claim{Turn: turn, Application: &legacyTurn{turns: turns, lease: lease}}, nil
}

// legacyTurn is the legacy application of one claimed Agent Turn. The
// execution worker uses it sequentially: it describes the Turn, checks its
// repository prerequisites, launches it, and refreshes its prompt.
type legacyTurn struct {
	turns     *LegacyTurns
	lease     store.AgentTurnLease
	execution store.AgentTurnExecutionContext
	refreshed *store.AgentTurnExecutionContext
}

func (turn *legacyTurn) Describe(ctx context.Context) (turnexecution.Description, error) {
	execution, err := turn.turns.store.GetAgentTurnExecutionContext(ctx, turn.lease)
	if err != nil {
		return turnexecution.Description{}, store.TurnExecutionError(err)
	}
	turn.execution = execution
	var profile struct {
		Model string `json:"model"`
	}
	entitled := json.Unmarshal(execution.Turn.AgentProfileConfig, &profile) == nil && strings.HasPrefix(profile.Model, "openai/")
	return turnexecution.Description{
		Attributes: executionAttributes(execution), Role: string(execution.Participant.Role),
		ProviderAuthEntitled: entitled,
	}, nil
}

// Prerequisites fetches a current launch credential for one phase at a time.
// Launch spans default-branch resolution, publication recovery, and Runtime
// Process launch with unbounded Git I/O between them, so each phase
// re-acquires instead of retaining a single snapshot: a cached token may have
// only minutes of lifetime left when the Turn starts. Outcome reconciliation
// acquires its own operation-scoped credentials later, so launch credentials
// are never retained for finalization.
func (turn *legacyTurn) Prerequisites(ctx context.Context, redact func(string)) (turnexecution.Repository, error) {
	repository, err := turn.prerequisites(ctx, redact)
	return repository, store.TurnExecutionError(err)
}

func (turn *legacyTurn) prerequisites(ctx context.Context, redact func(string)) (turnexecution.Repository, error) {
	execution := turn.execution
	turns := turn.turns
	var repositoryCredential string
	acquireLaunchCredential := func() error {
		policy, ok := turns.policies.Lookup(execution.Participant.Role)
		if !ok {
			return errors.New("Agent Turn has no Role policy")
		}
		var err error
		switch policy.RepositoryCredentialAuthority {
		case role.OrchestratorAuthority:
			repositoryCredential, err = turns.developerCredentials.RepositoryCredential(ctx, execution.Repository.Owner, execution.Repository.Name)
		case role.ReviewerAuthority:
			repositoryCredential, err = turns.reviewerCredentials.RepositoryCredential(ctx, execution.Repository.Owner, execution.Repository.Name)
		default:
			return errors.New("Agent Turn has an invalid repository credential authority")
		}
		redact(repositoryCredential)
		if err != nil {
			return fmt.Errorf("obtain Role repository credential: %w", err)
		}
		if strings.TrimSpace(repositoryCredential) == "" {
			return errors.New("Role repository credential is empty")
		}
		return nil
	}
	if err := acquireLaunchCredential(); err != nil {
		return turnexecution.Repository{}, err
	}
	// The pre-prompt acquisition below is a validation-only prerequisite
	// check: it preserves the existing early Reviewer-App availability gate
	// before launch without keeping the token for later authorization.
	policy, ok := turns.policies.Lookup(execution.Participant.Role)
	if !ok {
		return turnexecution.Repository{}, errors.New("Agent Turn has no Role policy")
	}
	if authority, granted := policy.CredentialAuthorityForTool(mcp.ToolSubmitReview); granted && authority == role.ReviewerAuthority {
		reviewerValidationCredential, validationErr := turns.reviewerCredentials.RepositoryCredential(ctx, execution.Repository.Owner, execution.Repository.Name)
		redact(reviewerValidationCredential)
		if validationErr != nil {
			return turnexecution.Repository{}, validationErr
		}
		if strings.TrimSpace(reviewerValidationCredential) == "" {
			return turnexecution.Repository{}, errors.New("Reviewer repository credential is empty")
		}
	}

	defaultBranch, err := turns.defaultBranch.ResolveDefaultBranch(ctx, repositoryCredential, execution.Repository.Owner, execution.Repository.Name)
	if err != nil {
		return turnexecution.Repository{}, fmt.Errorf("resolve repository default branch: %w", err)
	}
	repositoryURL, err := turns.gitRemoteBase.RepositoryURL(execution.Repository.Owner, execution.Repository.Name)
	if err != nil {
		return turnexecution.Repository{}, errors.New("construct secure repository URL: invalid repository identity")
	}
	if err := acquireLaunchCredential(); err != nil {
		return turnexecution.Repository{}, err
	}
	recoveryErr := turns.publicationRecovery.Recover(ctx, turn.lease, execution, repositoryURL, repositoryCredential, defaultBranch.Name)
	if errors.Is(recoveryErr, ErrPublicationConflict) {
		return turnexecution.Repository{}, fmt.Errorf("%w: %w", turnexecution.ErrPrerequisiteConflict, recoveryErr)
	}
	if recoveryErr != nil {
		return turnexecution.Repository{}, fmt.Errorf("verify in-progress Developer publication: %w", recoveryErr)
	}
	if err := acquireLaunchCredential(); err != nil {
		return turnexecution.Repository{}, err
	}
	return turnexecution.Repository{
		URL: repositoryURL, Credential: repositoryCredential,
		DefaultBranch: defaultBranch.Name, DefaultRevision: defaultBranch.CommitSHA,
		InitialBranch: fmt.Sprintf("omnigrex/issue-%d", execution.Issue.Number),
	}, nil
}

// Launch reads the Turn's durable intent under its fence, checks it against
// the claimed lease and the current Role Policy, and binds the launch hooks.
func (turn *legacyTurn) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	intent, err := turn.launch(ctx)
	return intent, store.TurnExecutionError(err)
}

func (turn *legacyTurn) launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	execution, err := turn.turns.store.GetAgentTurnExecutionContext(ctx, turn.lease)
	if err != nil {
		return turnexecution.LaunchIntent{}, fmt.Errorf("get fenced Agent Turn execution context: %w", err)
	}
	if err := validateExecutionBinding(execution, turn.lease); err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	rolePolicy, ok := turn.turns.policies.Lookup(execution.Participant.Role)
	if !ok {
		return turnexecution.LaunchIntent{}, fmt.Errorf("%w: Role policy", turnexecution.ErrRuntimeBinding)
	}
	participant := execution.Participant.ParticipantRuntimeBinding
	return turnexecution.LaunchIntent{
		Key: runtimeKey(execution),
		Runtime: runtimeprofile.Binding{
			Name: participant.RuntimeProfileName, Version: participant.RuntimeProfileVersion,
			ContentSHA256: participant.RuntimeProfileContentSHA256, Image: participant.RuntimeImageDigest,
		},
		SessionRuntime: runtimeprofile.Binding{
			Name: execution.Session.RuntimeProfileName, Version: execution.Session.RuntimeProfileVersion,
			ContentSHA256: execution.Session.RuntimeProfileContentSHA256, Image: execution.Session.RuntimeImageDigest,
		},
		Session:           execution.Session.SessionRecord(),
		TurnConfiguration: execution.Turn.TurnConfiguration,
		DiscardWorkspace:  rolePolicy.DiscardWorkspace,
		Hooks:             &legacyLaunch{turn: turn, execution: execution, policy: rolePolicy},
	}, nil
}

// CurrentSession reads the fenced execution context refreshed after runtime
// readiness; the following prompt refresh binds to it.
func (turn *legacyTurn) CurrentSession(ctx context.Context) (session.Record, error) {
	execution, err := turn.turns.store.GetAgentTurnExecutionContext(ctx, turn.lease)
	if err != nil {
		turn.refreshed = nil
		return session.Record{}, store.TurnExecutionError(err)
	}
	turn.refreshed = &execution
	return execution.Session.SessionRecord(), nil
}

// Refresh binds the legacy prompt renderer to the context read with the
// current Session and the revision resolved for the launch.
func (turn *legacyTurn) Refresh(ctx context.Context, request turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	if turn.refreshed == nil {
		return nil, errors.New("Agent Turn context was not refreshed after runtime readiness")
	}
	renderer, err := turn.turns.prompts.Refresh(ctx, LegacyPromptRefresh{Execution: *turn.refreshed, DefaultBranchSHA: request.DefaultRevision})
	return renderer, store.TurnExecutionError(err)
}

// legacyLaunch binds one launch to the legacy intent read for it.
type legacyLaunch struct {
	turn          *legacyTurn
	execution     store.AgentTurnExecutionContext
	policy        role.Policy
	branch        string
	headSHA       string
	pullRequest   *mcpgithub.PullRequestScope
	defaultBranch string
}

func (launch *legacyLaunch) Checkout(repository turnexecution.Repository) (string, error) {
	revision, branch, headSHA, pullRequest, err := checkoutSelection(launch.execution, repository, launch.policy)
	if err != nil {
		return "", err
	}
	launch.branch, launch.headSHA, launch.pullRequest, launch.defaultBranch = branch, headSHA, pullRequest, repository.DefaultBranch
	return revision, nil
}

func (launch *legacyLaunch) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	execution := launch.execution
	lease := launch.turn.lease
	lease.LeaseExpiresAt, lease.JobLease.Job.LeaseExpiresAt = expiresAt, &expiresAt
	grant := LegacyToolGrant(launch.policy)
	registration, err := launch.turn.turns.registrar.Register(legacyworkflow.Scope{
		Lease: lease, WorkflowID: execution.WorkflowID, Role: execution.Participant.Role,
		Repository: mcpgithub.RepositoryScope{ID: execution.Repository.ID, Owner: execution.Repository.Owner, Name: execution.Repository.Name},
		Issue:      mcpgithub.IssueScope{ID: execution.Issue.ID, Number: execution.Issue.Number}, PullRequest: launch.pullRequest,
		Branch: launch.branch, BranchExists: execution.Publication != nil || execution.ChangeProposal != nil,
		RecoveredPublication: execution.Publication != nil,
		DefaultBranch:        launch.defaultBranch, HeadSHA: launch.headSHA, AllowedTools: slices.Clone(grant),
		ExpiresAt: expiresAt,
	})
	return turnexecution.CapabilityRegistration{Registration: registration, Grant: grant}, err
}

// RepositoryCredential reacquires current repository authority of the Role.
func (launch *legacyLaunch) RepositoryCredential(ctx context.Context) (string, error) {
	var provider RepositoryCredentialProvider
	switch launch.policy.RepositoryCredentialAuthority {
	case role.OrchestratorAuthority:
		provider = launch.turn.turns.developerCredentials
	case role.ReviewerAuthority:
		provider = launch.turn.turns.reviewerCredentials
	default:
		return "", fmt.Errorf("%w: repository credential authority", turnexecution.ErrRuntimeBinding)
	}
	return provider.RepositoryCredential(ctx, launch.execution.Repository.Owner, launch.execution.Repository.Name)
}

func (launch *legacyLaunch) Materialize(ctx context.Context, request turnexecution.LaunchMaterialization) (turnlaunch.Inputs, error) {
	inputs, err := launch.turn.turns.materializer.Materialize(ctx, LegacyLaunchMaterialization{
		Execution: launch.execution, Grant: request.Grant, StepBudget: request.StepBudget,
	})
	return inputs, store.TurnExecutionError(err)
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
		return turnexecution.ErrRuntimeBinding
	}
	if execution.ChangeProposal == nil {
		if lease.ChangeProposalID != "" || lease.ExpectedHeadSHA != "" {
			return turnexecution.ErrRuntimeBinding
		}
		return nil
	}
	proposal := execution.ChangeProposal
	if proposal.ID == "" || proposal.ID != lease.ChangeProposalID || proposal.PullRequestID <= 0 || proposal.PullRequestNumber <= 0 ||
		proposal.HeadSHA == "" || proposal.HeadSHA != lease.ExpectedHeadSHA || proposal.HeadRef == "" {
		return turnexecution.ErrRuntimeBinding
	}
	return nil
}

func checkoutSelection(execution store.AgentTurnExecutionContext, repository turnexecution.Repository, policy role.Policy) (string, string, string, *mcpgithub.PullRequestScope, error) {
	if execution.ChangeProposal == nil {
		if policy.Role != execution.Participant.Role || policy.RequiresChangeProposal {
			return "", "", "", nil, fmt.Errorf("%w: Role requires a Change Proposal", turnexecution.ErrRuntimeBinding)
		}
		if publication := execution.Publication; publication != nil {
			if publication.HeadRef != repository.InitialBranch || publication.BaseRef != repository.DefaultBranch || publication.HeadSHA == "" ||
				(publication.PullRequestID == 0) != (publication.PullRequestNumber == 0) {
				return "", "", "", nil, fmt.Errorf("%w: in-progress publication", turnexecution.ErrRuntimeBinding)
			}
			var pullRequest *mcpgithub.PullRequestScope
			if publication.PullRequestID > 0 {
				pullRequest = &mcpgithub.PullRequestScope{ID: publication.PullRequestID, Number: publication.PullRequestNumber}
			}
			return publication.HeadSHA, publication.HeadRef, publication.HeadSHA, pullRequest, nil
		}
		if strings.TrimSpace(repository.InitialBranch) == "" {
			return "", "", "", nil, fmt.Errorf("%w: initial Developer branch", turnexecution.ErrRuntimeBinding)
		}
		return repository.DefaultRevision, repository.InitialBranch, repository.DefaultRevision, nil, nil
	}
	proposal := execution.ChangeProposal
	if proposal.BaseRef != repository.DefaultBranch {
		return "", "", "", nil, fmt.Errorf("%w: Pull Request base branch", turnexecution.ErrRuntimeBinding)
	}
	return proposal.HeadSHA, proposal.HeadRef, proposal.HeadSHA,
		&mcpgithub.PullRequestScope{ID: proposal.PullRequestID, Number: proposal.PullRequestNumber}, nil
}

func runtimeKey(context store.AgentTurnExecutionContext) execution.Key {
	return execution.Key{
		AssignmentID: context.Participant.ID, AgentSessionID: context.Session.ID,
		AgentTurnID: context.Turn.ID, ExecutionEpoch: context.Turn.ExecutionEpoch,
		RuntimeProfileName: context.Participant.RuntimeProfileName, RuntimeProfileVersion: context.Participant.RuntimeProfileVersion,
	}
}
