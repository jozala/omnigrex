package legacyworkflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// Scope is the legacy per-Turn authority: the fenced Agent Turn lease, the
// Workflow Role, and the GitHub resource scope of the Turn.
type Scope struct {
	Lease                store.AgentTurnLease
	WorkflowID           string
	Role                 workflow.Role
	Repository           mcpgithub.RepositoryScope
	Issue                mcpgithub.IssueScope
	PullRequest          *mcpgithub.PullRequestScope
	Branch               string
	BranchExists         bool
	RecoveredPublication bool
	DefaultBranch        string
	HeadSHA              string
	AllowedTools         []string
	ExpiresAt            time.Time
}

func (Scope) String() string   { return "legacy MCP token scope" }
func (Scope) GoString() string { return "legacyworkflow.Scope{<authority redacted>}" }

// RegistrarConfig composes the legacy registration path.
type RegistrarConfig struct {
	Gateway     *mcp.Gateway
	Store       Store
	Policies    role.PolicyCatalog
	RoleCatalog role.Catalog
	Now         func() time.Time
}

// Registrar validates legacy Turn scopes, bounds each explicit grant by the
// Role Policy, binds the Turn's ledger, and registers it with the generic
// gateway. The generic gateway never sees the Role Policy or the Profile.
type Registrar struct {
	gateway     *mcp.Gateway
	store       Store
	policies    role.PolicyCatalog
	roleCatalog role.Catalog
	now         func() time.Time
}

// NewRegistrar validates that every Role Policy tool is a known legacy tool.
func NewRegistrar(config RegistrarConfig) (*Registrar, error) {
	if config.Gateway == nil || config.Store == nil {
		return nil, fmt.Errorf("%w: legacy registrar", mcp.ErrInvalidConfiguration)
	}
	if len(config.Policies.Roles()) == 0 {
		config.Policies = role.BuiltinPolicyCatalog()
	}
	if len(config.RoleCatalog.IDs()) == 0 {
		config.RoleCatalog = role.BuiltinCatalog()
	}
	for _, roleID := range config.Policies.Roles() {
		policy, ok := config.Policies.Lookup(roleID)
		if !ok {
			return nil, fmt.Errorf("%w: Role Policy Catalog", mcp.ErrInvalidConfiguration)
		}
		for _, name := range policy.MCPTools {
			if !slices.Contains(advertisementOrder, name) {
				return nil, fmt.Errorf("%w: unknown policy tool %q", mcp.ErrInvalidConfiguration, name)
			}
		}
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Registrar{gateway: config.Gateway, store: config.Store, policies: config.Policies, roleCatalog: config.RoleCatalog, now: config.Now}, nil
}

// Register issues a token for exactly the explicit grant after bounding it by
// the Role Policy. A grant naming a tool outside the Role Policy is rejected
// closed and no token is issued.
func (registrar *Registrar) Register(scope Scope) (mcp.Registration, error) {
	policy, ok := registrar.policies.Lookup(scope.Role)
	if !ok {
		return mcp.Registration{}, fmt.Errorf("%w: token scope Role policy", mcp.ErrInvalidConfiguration)
	}
	if err := validateScope(policy, scope); err != nil {
		return mcp.Registration{}, err
	}
	if !registrar.now().Before(scope.Lease.LeaseExpiresAt) {
		return mcp.Registration{}, fmt.Errorf("%w: expired token scope", mcp.ErrInvalidConfiguration)
	}
	for _, name := range scope.AllowedTools {
		if !slices.Contains(policy.MCPTools, name) {
			return mcp.Registration{}, fmt.Errorf("%w: tool authorization", mcp.ErrInvalidConfiguration)
		}
	}
	ledger, err := NewLedger(registrar.store, scope.Lease)
	if err != nil {
		return mcp.Registration{}, err
	}
	var profile struct {
		Name  string `json:"name"`
		Model string `json:"model"`
	}
	_ = json.Unmarshal(scope.Lease.AgentProfileConfig, &profile)
	displayName := ""
	if metadata, ok := registrar.roleCatalog.Lookup(scope.Role); ok {
		displayName = metadata.DisplayName
	}
	var pullRequest *mcpgithub.PullRequestScope
	if scope.PullRequest != nil {
		clone := *scope.PullRequest
		pullRequest = &clone
	}
	return registrar.gateway.Register(mcp.TokenScope{
		Ledger: ledger, Ports: ledger.ports(), AllowedTools: slices.Clone(scope.AllowedTools), ExpiresAt: scope.ExpiresAt,
		ProviderAuthEntitled: strings.HasPrefix(profile.Model, "openai/"),
		Correlation:          Correlation(scope.WorkflowID, scope.Role, string(scope.Lease.Stage)),
		Context: Context{GitHub: mcpgithub.Scope{
			WorkflowID: scope.WorkflowID, Role: scope.Role, AgentProfileName: profile.Name, RoleDisplayName: displayName,
			Repository: scope.Repository, Issue: scope.Issue, PullRequest: pullRequest,
			Branch: scope.Branch, BranchExists: scope.BranchExists, RecoveredPublication: scope.RecoveredPublication,
			DefaultBranch: scope.DefaultBranch, HeadSHA: scope.HeadSHA, TurnCreatedAt: scope.Lease.CreatedAt,
		}},
	})
}

// Renew extends one live registration to the renewed durable lease expiration.
func (registrar *Registrar) Renew(registration mcp.Registration, expiresAt time.Time) bool {
	return registrar.gateway.Renew(registration, expiresAt)
}

// CloseAndDrain revokes a registration and waits for its admitted mutations to settle durably.
func (registrar *Registrar) CloseAndDrain(ctx context.Context, registration mcp.Registration) error {
	return registrar.gateway.CloseAndDrain(ctx, registration)
}

// Drain revokes a registration and waits for its admitted mutations to finish without cancelling them.
func (registrar *Registrar) Drain(ctx context.Context, registration mcp.Registration) error {
	return registrar.gateway.Drain(ctx, registration)
}

// Revoke removes a registration immediately.
func (registrar *Registrar) Revoke(registration mcp.Registration) bool {
	return registrar.gateway.Revoke(registration)
}

func validateScope(policy role.Policy, scope Scope) error {
	lease := scope.Lease
	var profile struct {
		Role workflow.Role `json:"role"`
	}
	if json.Unmarshal(lease.AgentProfileConfig, &profile) != nil || profile.Role != scope.Role {
		return fmt.Errorf("%w: Role does not match Agent Turn", mcp.ErrInvalidConfiguration)
	}
	if scope.WorkflowID == "" || scope.WorkflowID != lease.JobLease.WorkflowID ||
		lease.ID == "" || lease.JobLease.AgentTurnID != lease.ID || lease.AgentSessionID == "" ||
		lease.JobLease.AgentSessionID != lease.AgentSessionID || lease.AgentParticipantID == "" ||
		lease.JobLease.AgentParticipantID != lease.AgentParticipantID || lease.ExecutionEpoch <= 0 ||
		lease.JobLease.ExecutionEpoch != lease.ExecutionEpoch || lease.OwnerID == "" || lease.OwnerToken == "" ||
		scope.Repository.ID <= 0 || strings.TrimSpace(scope.Repository.Owner) == "" || strings.TrimSpace(scope.Repository.Name) == "" ||
		scope.Issue.ID <= 0 || scope.Issue.Number <= 0 || scope.ExpiresAt.IsZero() ||
		lease.LeaseExpiresAt.IsZero() || scope.ExpiresAt.After(lease.LeaseExpiresAt) || policy.Role != scope.Role {
		return fmt.Errorf("%w: token scope", mcp.ErrInvalidConfiguration)
	}
	if scope.PullRequest != nil && (scope.PullRequest.ID <= 0 || scope.PullRequest.Number <= 0) {
		return fmt.Errorf("%w: Pull Request scope", mcp.ErrInvalidConfiguration)
	}
	if policy.RequiresChangeProposal && scope.PullRequest == nil {
		return fmt.Errorf("%w: Role requires Pull Request scope", mcp.ErrInvalidConfiguration)
	}
	if policy.RequiresChangeProposal && (lease.ChangeProposalID == "" || lease.ExpectedHeadSHA == "") {
		return fmt.Errorf("%w: Role Agent Turn has no Change Proposal", mcp.ErrInvalidConfiguration)
	}
	if !mcpgithub.ValidBranchResourceName(scope.Branch) || !mcpgithub.ValidBranchResourceName(scope.DefaultBranch) || strings.TrimSpace(scope.HeadSHA) == "" {
		return fmt.Errorf("%w: repository revision scope", mcp.ErrInvalidConfiguration)
	}
	if lease.CreatedAt.IsZero() {
		return fmt.Errorf("%w: Agent Turn creation time", mcp.ErrInvalidConfiguration)
	}
	if lease.ExpectedHeadSHA != "" && lease.ExpectedHeadSHA != scope.HeadSHA {
		return fmt.Errorf("%w: head does not match Agent Turn", mcp.ErrInvalidConfiguration)
	}
	if lease.ChangeProposalID != "" && scope.PullRequest == nil {
		return fmt.Errorf("%w: missing Pull Request scope", mcp.ErrInvalidConfiguration)
	}
	return nil
}
