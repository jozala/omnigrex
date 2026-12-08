//go:build integration

// Package testcoordinator is the test-only coordinator that drives the Pi
// gates on the real execution platform and PostgreSQL. Its owner is not a
// Workflow: it provisions one Participant and Agent Session per Agent
// Profile, submits explicitly requested Turns, binds their launch and prompt
// hooks, composes the real MCP gateway with the GitHub and clarification
// capability groups and complete_stage, rebuilds mutation recovery scopes,
// and consumes published results. Every fact it needs after a restart is read from the
// Store or from the Turn request it submitted, so a coordinator reattached to
// the same owner continues without coordinator tables.
//
// It is test support: production code never imports it.
package testcoordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
)

// OwnerKind is the platform owner kind of every test coordinator owner.
const OwnerKind = "test"

// Route is the result route of every test coordinator Turn. The gate
// registers it in store.Config.ResultRoutes.
const Route turnexecution.ResultRoute = "TEST_COORDINATOR"

// identityNamespace derives the deterministic Participant and Session
// identities of (owner, Agent Profile).
var identityNamespace = uuid.MustParse("6f0d3c5e-8a51-4f8e-9a4f-1c2b7d9e0a63")

// Config composes one coordinator owner over the Store and the deployment's
// workspaces and execution backend.
type Config struct {
	Store *store.Store
	// Owner is zero to provision a new owner of kind OwnerKind, or the
	// owner to reattach after a restart.
	Owner      store.Owner
	Repository Repository
	// Runtime is the Participants' immutable Runtime Profile binding.
	Runtime profile.Profile
	// Profiles loads the Agent Profiles and the repository Turn
	// configuration at Repository.DefaultRevision.
	Profiles *agentprofile.Loader
	// Credentials is the repository credential of each Role: the Developer
	// credential serves the orchestrator authority and the Reviewer
	// credential the reviewer authority, as in mcpgithub.RepositoryCredentials.
	Credentials map[role.ID]string
	GitHub      mcpgithub.GitHubAPI
	// Workspaces is the publisher, snapshot source, and publication
	// reconciler of the GitHub group.
	Workspaces *workspace.Lifecycle
	Installer  execution.SnapshotInstaller
	// EndpointURL is the MCP endpoint advertised in registrations.
	EndpointURL      string
	LifecycleContext context.Context
	// Now is the MCP authority clock.
	Now func() time.Time
}

// Repository is the repository and Work Item Issue of one owner.
type Repository struct {
	ID                             int64
	Owner, Name, URL               string
	DefaultBranch, DefaultRevision string
	IssueID, IssueNumber           int64
}

func (repository Repository) valid() bool {
	return repository.ID > 0 && repository.Owner != "" && repository.Name != "" && repository.URL != "" &&
		mcpgithub.ValidBranchResourceName(repository.DefaultBranch) && publication.Revision(repository.DefaultRevision) &&
		repository.IssueID > 0 && repository.IssueNumber > 0
}

// branch is the Issue branch of a Developer's first publication.
func (repository Repository) branch() string {
	return fmt.Sprintf("omnigrex/issue-%d", repository.IssueNumber)
}

// Participant is the one Participant and Agent Session of (owner, Agent
// Profile).
type Participant struct {
	ID, SessionID, Profile string
	Role                   role.ID
}

// Turn is one explicitly requested Agent Turn of a Participant.
type Turn struct {
	Participant Participant
	// Purpose is rendered as triggering_event.turn_purpose.
	Purpose string
	// StepBudget is nil for an unbounded Turn.
	StepBudget       *stepbudget.Limit
	DiscardWorkspace bool
	// ChangeProposalOwner is the owner whose Change Proposal the Turn is
	// pinned to; zero for this owner's. The main-loop Reviewer reviews the
	// Change Proposal that the configurable coordinator's Developer opened,
	// until V2 composes review Stages.
	ChangeProposalOwner store.Owner
}

// platform is the composition shared by every owner of one coordinator:
// the gateway, the trusted bindings, and the registrations issued.
type platform struct {
	config   Config
	policies role.PolicyCatalog
	gateway  *mcp.Gateway

	mutex         sync.Mutex
	owners        map[string]Repository
	registrations []mcp.Registration
	tokens        []string
}

// Coordinator is one owner of the test coordinator.
type Coordinator struct {
	platform   *platform
	owner      store.Owner
	repository Repository
}

// clarificationTools are the clarification group, which the test
// coordinator composes for the Pi paths it still drives, until V6 moves
// clarification to the configurable coordinator.
var clarificationTools = []string{
	mcp.ToolRequestClarification, mcp.ToolResolveClarification, mcp.ToolAssessHumanInput, mcp.ToolGetCollaborationRecord,
}

// servingPolicies is the Role Policy the gateway serves: the built-in one,
// which the configurable coordinator of the same gate grants, with the
// handoff tools of the test coordinator's Turns and the clarification group
// for every Role.
func servingPolicies() (role.PolicyCatalog, error) {
	return policiesOf(func(tools []string) []string { return append(tools, clarificationTools...) })
}

// testPolicies is the Role Policy of the test coordinator's own Turns: the
// serving one without complete_stage, whose ports only the configurable
// coordinator implements.
func testPolicies() (role.PolicyCatalog, error) {
	return policiesOf(func(tools []string) []string {
		return append(slices.DeleteFunc(tools, func(tool string) bool { return tool == completestage.ToolName }), clarificationTools...)
	})
}

// policiesOf is the built-in Role Policy with each Role's handoff tools,
// which the test coordinator consumes (mcpgithub.HandoffTools), and then its
// tools changed.
func policiesOf(change func([]string) []string) (role.PolicyCatalog, error) {
	builtin := role.BuiltinPolicyCatalog()
	policies := make([]role.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		policy.MCPTools = change(append(slices.Clone(policy.MCPTools), mcpgithub.HandoffTools(id)...))
		policies = append(policies, policy)
	}
	return role.NewPolicyCatalog(builtin.Roles(), policies)
}

// New composes the gateway and attaches the configured owner, provisioning a
// new one when Config.Owner is zero.
func New(config Config) (*Coordinator, error) {
	if config.Store == nil || config.Profiles == nil || config.GitHub == nil || config.Workspaces == nil ||
		config.Installer == nil || strings.TrimSpace(config.EndpointURL) == "" || !config.Repository.valid() {
		return nil, errors.New("test coordinator configuration is incomplete")
	}
	for _, roleID := range []role.ID{role.Developer, role.Reviewer} {
		if strings.TrimSpace(config.Credentials[roleID]) == "" {
			return nil, fmt.Errorf("test coordinator has no %s repository credential", roleID)
		}
	}
	if config.LifecycleContext == nil {
		config.LifecycleContext = context.Background()
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	policies, err := testPolicies()
	if err != nil {
		return nil, err
	}
	serving, err := servingPolicies()
	if err != nil {
		return nil, err
	}
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: config.GitHub, Credentials: credentials(config.Credentials),
		Publisher: config.Workspaces, Snapshots: config.Workspaces, Publications: config.Workspaces, Installer: config.Installer,
		Workflow: mcpgithub.LedgerWorkflowMutations{}, Handoffs: config.Store, Policies: serving,
	})
	if err != nil {
		return nil, fmt.Errorf("compose GitHub capability group: %w", err)
	}
	capabilities, err := mcptest.Capabilities(provider)
	if err != nil {
		return nil, fmt.Errorf("compose capability groups: %w", err)
	}
	completion, err := completestage.New(provider)
	if err != nil {
		return nil, fmt.Errorf("compose complete_stage: %w", err)
	}
	capabilities = append(capabilities, completion)
	gateway, err := mcp.New(mcp.Config{
		EndpointURL: config.EndpointURL, Capabilities: capabilities, TurnReleasers: []mcp.TurnReleaser{provider},
		LifecycleContext: config.LifecycleContext, MutationFinalizationTimeout: 30 * time.Second, Now: config.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("compose MCP gateway: %w", err)
	}
	shared := &platform{config: config, policies: policies, gateway: gateway, owners: make(map[string]Repository)}
	owner := config.Owner
	if owner == (store.Owner{}) {
		owner = store.Owner{Kind: OwnerKind, ID: uuid.NewString()}
	}
	return shared.attach(config.LifecycleContext, owner, config.Repository)
}

// attach opens the owner's Work Item collaboration and serves the owner
// through the shared bindings.
func (shared *platform) attach(ctx context.Context, owner store.Owner, repository Repository) (*Coordinator, error) {
	if owner.Kind != OwnerKind || !owner.Valid() || !repository.valid() {
		return nil, store.ErrInvalidOwner
	}
	if err := shared.config.Store.OpenWorkItemCollaboration(ctx, owner, store.WorkItemIssue{
		RepositoryID: repository.ID, IssueID: repository.IssueID, IssueNumber: repository.IssueNumber,
	}); err != nil {
		return nil, fmt.Errorf("open owner collaboration: %w", err)
	}
	shared.mutex.Lock()
	shared.owners[owner.ID] = repository
	shared.mutex.Unlock()
	return &Coordinator{platform: shared, owner: owner, repository: repository}, nil
}

// owner returns the coordinator of an owner that these bindings serve.
func (shared *platform) owner(owner store.Owner) (*Coordinator, error) {
	shared.mutex.Lock()
	repository, ok := shared.owners[owner.ID]
	shared.mutex.Unlock()
	if !ok || owner.Kind != OwnerKind {
		return nil, fmt.Errorf("%w: owner is not served by this test coordinator", store.ErrInvalidOwner)
	}
	return &Coordinator{platform: shared, owner: owner, repository: repository}, nil
}

// Owner is the coordinator's platform owner.
func (coordinator *Coordinator) Owner() store.Owner { return coordinator.owner }

// AddOwner provisions another owner for repository, served by the same
// gateway, Bind, Recovery, and Route. Tokens of either lists every
// registration in issue order.
func (coordinator *Coordinator) AddOwner(ctx context.Context, repository Repository) (*Coordinator, error) {
	return coordinator.platform.attach(ctx, store.Owner{Kind: OwnerKind, ID: uuid.NewString()}, repository)
}

// Gateway is the real MCP gateway of the GitHub and clarification groups
// and complete_stage. The configurable coordinator of the same gate
// registers its Turns on it, so one MCP endpoint serves both coordinators.
func (coordinator *Coordinator) Gateway() *mcp.Gateway { return coordinator.platform.gateway }

// Participant returns the one Participant of (owner, Agent Profile),
// provisioning it and its Agent Session on first use. Its identities derive
// from the owner and the Agent Profile name, so provisioning again after a
// restart is idempotent.
func (coordinator *Coordinator) Participant(ctx context.Context, agentProfile string) (Participant, error) {
	snapshot, err := coordinator.profiles(ctx)
	if err != nil {
		return Participant{}, err
	}
	loaded, ok := snapshot.Profile(agentprofile.Name(agentProfile))
	if !ok {
		return Participant{}, fmt.Errorf("Agent Profile %q is not in the repository", agentProfile)
	}
	participant := coordinator.participant(agentProfile, loaded.Role())
	// The binding's canonical contract is recorded before any Participant
	// holds it, so its protected state resolves after a Catalog change.
	if err := coordinator.platform.config.Store.RecordRuntimeProfileContract(ctx, coordinator.platform.config.Runtime); err != nil {
		return Participant{}, fmt.Errorf("record Runtime Profile contract of Agent Profile %q: %w", agentProfile, err)
	}
	if err := coordinator.platform.config.Store.ProvisionAgentSession(ctx, store.AgentSessionProvision{
		Owner: coordinator.owner, ParticipantID: participant.ID, SessionID: participant.SessionID,
		Runtime: coordinator.platform.config.Runtime.Binding(),
	}); err != nil {
		return Participant{}, fmt.Errorf("provision Participant of Agent Profile %q: %w", agentProfile, err)
	}
	return participant, nil
}

func (coordinator *Coordinator) participant(agentProfile string, roleID role.ID) Participant {
	identity := coordinator.owner.Kind + "/" + coordinator.owner.ID + "/" + agentProfile
	return Participant{
		ID:        uuid.NewSHA1(identityNamespace, []byte(identity+"/participant")).String(),
		SessionID: uuid.NewSHA1(identityNamespace, []byte(identity+"/session")).String(),
		Profile:   agentProfile, Role: roleID,
	}
}

// profiles loads the repository's Agent Profiles and Turn configuration.
func (coordinator *Coordinator) profiles(ctx context.Context) (agentprofile.Snapshot, error) {
	credential, err := coordinator.platform.credential(role.OrchestratorAuthority)
	if err != nil {
		return agentprofile.Snapshot{}, err
	}
	repository := coordinator.repository
	snapshot, err := coordinator.platform.config.Profiles.Load(ctx, credential, repository.Owner, repository.Name)
	if err != nil {
		return agentprofile.Snapshot{}, fmt.Errorf("load Agent Profiles: %w", err)
	}
	return snapshot, nil
}

// Submit requests one Turn of the Participant on Route with the Role
// Policy's capability grant. The request intent pins the owner's current
// Change Proposal, so launch and recovery read only the submitted request.
func (coordinator *Coordinator) Submit(ctx context.Context, turn Turn) (turnexecution.TurnAcceptance, error) {
	participant := turn.Participant
	if participant != coordinator.participant(participant.Profile, participant.Role) || strings.TrimSpace(turn.Purpose) == "" {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: Participant is not this owner's", turnexecution.ErrTurnRequestInvalid)
	}
	policy, ok := coordinator.platform.policies.Lookup(participant.Role)
	if !ok {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: Role has no policy", turnexecution.ErrTurnRequestInvalid)
	}
	proposalOwner := coordinator.owner
	if turn.ChangeProposalOwner != (store.Owner{}) {
		proposalOwner = turn.ChangeProposalOwner
	}
	proposal, err := coordinator.changeProposal(ctx, proposalOwner)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	if policy.RequiresChangeProposal && proposal == nil {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: Role requires a Change Proposal", turnexecution.ErrTurnRequestInvalid)
	}
	encoded, err := json.Marshal(intent{
		Profile: participant.Profile, Role: participant.Role, Purpose: turn.Purpose, StepBudget: turn.StepBudget,
		DiscardWorkspace: turn.DiscardWorkspace, ChangeProposal: proposal, SubmittedAt: time.Now().UTC(),
	})
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	return coordinator.platform.config.Store.TurnRequests().Submit(ctx, turnexecution.TurnRequest{
		ID: uuid.NewString(), SessionID: participant.SessionID, Intent: encoded, Capabilities: policy.MCPTools, Route: Route,
	})
}

// changeProposal is owner's current Change Proposal: the Pull Request of
// its latest succeeded open_pr at the head of the latest succeeded
// publication of its branch, or nil before one was opened.
func (coordinator *Coordinator) changeProposal(ctx context.Context, owner store.Owner) (*changeProposal, error) {
	mutations, err := coordinator.platform.config.Store.OwnerSucceededMutations(ctx, owner, mcp.ToolOpenPR, mcp.ToolPublishChanges)
	if err != nil {
		return nil, err
	}
	var proposal *changeProposal
	for _, mutation := range mutations {
		switch mutation.ToolName {
		case mcp.ToolOpenPR:
			opened, err := publication.DecodeOpenResult(mutation.Result)
			if err != nil {
				return nil, fmt.Errorf("read the owner's Change Proposal: %w", err)
			}
			proposal = &changeProposal{
				ID: mutation.ID, PullRequestID: opened.PullRequestID, PullRequestNumber: opened.Number,
				BaseRef: opened.BaseRef, HeadRef: opened.HeadRef, HeadSHA: opened.HeadSHA,
			}
		case mcp.ToolPublishChanges:
			var published struct {
				Head   string `json:"head"`
				Branch string `json:"branch"`
			}
			if err := json.Unmarshal(mutation.Result, &published); err != nil || !publication.Revision(published.Head) {
				return nil, errors.New("read the owner's Change Proposal: invalid publication result")
			}
			if proposal != nil && published.Branch == proposal.HeadRef {
				proposal.HeadSHA = published.Head
			}
		}
	}
	return proposal, nil
}

// Deliver claims, records, and acknowledges the next published result on
// Route; false when none is pending.
func (coordinator *Coordinator) Deliver(ctx context.Context) (turnexecution.PublishedResult, bool, error) {
	delivery, claimed, err := coordinator.platform.config.Store.ResultDeliveries().ClaimResult(ctx, Route, "test-coordinator", time.Minute)
	if err != nil || !claimed {
		return turnexecution.PublishedResult{}, false, err
	}
	result := delivery.Result()
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "test-coordinator:" + result.AgentTurnID}); err != nil {
		return turnexecution.PublishedResult{}, false, fmt.Errorf("acknowledge Turn result: %w", err)
	}
	return result, true, nil
}

// Collaboration reads the owner's collaboration state.
func (coordinator *Coordinator) Collaboration(ctx context.Context) (collaboration.State, error) {
	return coordinator.platform.config.Store.GetCollaboration(ctx, coordinator.owner.ID)
}

// UpdateCollaboration rewrites the owner's collaboration state. It only
// seeds already-delivered fixture history.
func (coordinator *Coordinator) UpdateCollaboration(ctx context.Context, change func(*collaboration.State)) error {
	return coordinator.platform.config.Store.UpdateCollaboration(ctx, coordinator.owner, func(state *collaboration.State) error {
		change(state)
		return nil
	})
}

// Answer admits one authorized human answer to the clarification round
// target into the owner's collaboration and returns its response identity.
func (coordinator *Coordinator) Answer(ctx context.Context, target, body string) (string, error) {
	receipt, err := coordinator.platform.config.Store.AdmitHumanInput(ctx, webhook.HumanInput{
		WorkItemID: coordinator.owner.ID, Command: collaboration.Command{Kind: "answer", Target: target, Body: body},
		Actor:  collaboration.Actor{ID: "test-maintainer", Name: "Test maintainer"},
		Source: collaboration.Source{Channel: "test-coordinator", ID: uuid.NewString()}, Authorized: true, At: time.Now().UTC(),
	})
	if err != nil {
		return "", err
	}
	if receipt.ResponseID == "" {
		return "", fmt.Errorf("answer rejected: %s", receipt.Feedback)
	}
	return receipt.ResponseID, nil
}

// Tokens are the bearer tokens of every MCP registration issued, in issue
// order.
func (coordinator *Coordinator) Tokens() []string {
	coordinator.platform.mutex.Lock()
	defer coordinator.platform.mutex.Unlock()
	return append([]string(nil), coordinator.platform.tokens...)
}

// RevokeAll revokes every MCP registration issued, as a stopped process
// loses them.
func (coordinator *Coordinator) RevokeAll() {
	coordinator.platform.mutex.Lock()
	registrations := append([]mcp.Registration(nil), coordinator.platform.registrations...)
	coordinator.platform.mutex.Unlock()
	for _, registration := range registrations {
		coordinator.platform.gateway.Revoke(registration)
	}
}

// record keeps a registration and its bearer token for RevokeAll and Tokens.
func (shared *platform) record(registration mcp.Registration) {
	shared.mutex.Lock()
	defer shared.mutex.Unlock()
	shared.registrations = append(shared.registrations, registration)
	for _, header := range registration.Server.Headers {
		if token, ok := strings.CutPrefix(header.Value, "Bearer "); ok {
			shared.tokens = append(shared.tokens, token)
		}
	}
}

// credential is the repository credential of one credential authority.
func (shared *platform) credential(authority role.CredentialAuthority) (string, error) {
	switch authority {
	case role.OrchestratorAuthority:
		return shared.config.Credentials[role.Developer], nil
	case role.ReviewerAuthority:
		return shared.config.Credentials[role.Reviewer], nil
	}
	return "", fmt.Errorf("%w: repository credential authority", turnexecution.ErrRuntimeBinding)
}

// credentials serves the GitHub group the Role credentials of Config.
type credentials map[role.ID]string

func (configured credentials) DeveloperCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return configured[role.Developer], nil
}

func (configured credentials) ReviewerCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return configured[role.Reviewer], nil
}

// ExpireExecution expires every lease of the execution's authority chain in
// PostgreSQL, as a lost process would leave it: the run job and its attempt,
// the Turn, and the Session slot.
func ExpireExecution(ctx context.Context, pool *pgxpool.Pool, key execution.Key) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	expired, err := tx.Exec(ctx, `UPDATE agent_turns SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE id = $1 AND execution_epoch = $2 AND lease_expires_at IS NOT NULL`, key.AgentTurnID, key.ExecutionEpoch)
	if err != nil {
		return fmt.Errorf("expire Agent Turn lease: %w", err)
	}
	if expired.RowsAffected() != 1 {
		return errors.New("expire Agent Turn lease: the execution holds no lease")
	}
	for _, statement := range []string{
		`UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE kind = '` + store.RunAgentTurnJobKind + `' AND agent_turn_id = $1 AND execution_epoch = $2 AND status = 'LEASED'`,
		`UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE status = 'LEASED' AND job_id IN (SELECT id FROM jobs WHERE kind = '` + store.RunAgentTurnJobKind + `' AND agent_turn_id = $1 AND execution_epoch = $2)`,
		`UPDATE agent_turn_slots SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE agent_turn_id = $1 AND execution_epoch = $2`,
	} {
		if _, err := tx.Exec(ctx, statement, key.AgentTurnID, key.ExecutionEpoch); err != nil {
			return fmt.Errorf("expire execution lease: %w", err)
		}
	}
	return tx.Commit(ctx)
}
