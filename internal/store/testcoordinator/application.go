//go:build integration

package testcoordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/profilelaunch"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// intent is the coordinator's own Turn request intent: everything launch,
// prompt, and recovery need beyond the owner's repository.
type intent struct {
	Profile          string            `json:"agent_profile"`
	Role             role.ID           `json:"role"`
	Purpose          string            `json:"purpose"`
	StepBudget       *stepbudget.Limit `json:"step_budget,omitempty"`
	DiscardWorkspace bool              `json:"discard_workspace"`
	ChangeProposal   *changeProposal   `json:"change_proposal,omitempty"`
	SubmittedAt      time.Time         `json:"submitted_at"`
}

// changeProposal is the Change Proposal a Turn is pinned to: the Pull
// Request recorded by the owner's succeeded open_pr, identified by that
// mutation, at the head the Turn starts from.
type changeProposal struct {
	ID                string `json:"id"`
	PullRequestID     int64  `json:"pull_request_id"`
	PullRequestNumber int64  `json:"pull_request_number"`
	BaseRef           string `json:"base_ref"`
	HeadRef           string `json:"head_ref"`
	HeadSHA           string `json:"head_sha"`
}

func decodeIntent(request turnexecution.TurnRequest) (intent, error) {
	var decoded intent
	if request.Route != Route || json.Unmarshal(request.Intent, &decoded) != nil || decoded.Profile == "" || decoded.Purpose == "" ||
		!role.ValidID(decoded.Role) || decoded.SubmittedAt.IsZero() {
		return intent{}, fmt.Errorf("%w: not a test coordinator Turn request", turnexecution.ErrRuntimeBinding)
	}
	return decoded, nil
}

// Bind implements store.TurnApplications: the trusted launch and prompt
// hooks of one claimed Turn of an owner this coordinator serves.
func (coordinator *Coordinator) Bind(claimed store.TurnExecution) (turnexecution.TurnApplication, error) {
	owner, err := coordinator.platform.owner(claimed.Owner)
	if err != nil {
		return nil, err
	}
	decoded, err := decodeIntent(claimed.Request)
	if err != nil {
		return nil, err
	}
	policy, ok := owner.platform.policies.Lookup(decoded.Role)
	if !ok {
		return nil, fmt.Errorf("%w: Role policy", turnexecution.ErrRuntimeBinding)
	}
	return &application{coordinator: owner, claimed: claimed, intent: decoded, policy: policy}, nil
}

// application is the trusted application side of one claimed Turn.
type application struct {
	coordinator *Coordinator
	claimed     store.TurnExecution
	intent      intent
	policy      role.Policy
}

func (application *application) Describe(context.Context) (turnexecution.Description, error) {
	return turnexecution.Description{Role: string(application.intent.Role)}, nil
}

// Prerequisites returns the owner's repository with the Role's repository
// credential, its default branch and revision, and the Issue branch.
func (application *application) Prerequisites(_ context.Context, redact func(string)) (turnexecution.Repository, error) {
	credential, err := application.coordinator.platform.credential(application.policy.RepositoryCredentialAuthority)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	redact(credential)
	repository := application.coordinator.repository
	return turnexecution.Repository{
		URL: repository.URL, Credential: credential, DefaultBranch: repository.DefaultBranch,
		DefaultRevision: repository.DefaultRevision, InitialBranch: repository.branch(),
	}, nil
}

// Launch loads the Turn's Agent Profile and the repository Turn
// configuration, and binds the launch hooks to them.
func (application *application) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	snapshot, err := application.coordinator.profiles(ctx)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	agentProfile, ok := snapshot.Profile(agentprofile.Name(application.intent.Profile))
	if !ok || agentProfile.Role() != application.intent.Role {
		return turnexecution.LaunchIntent{}, fmt.Errorf("%w: Agent Profile", turnexecution.ErrRuntimeBinding)
	}
	configuration := snapshot.TurnConfiguration()
	budget := stepbudget.Resolve(application.intent.StepBudget, stepbudget.Limit{})
	configuration.StepBudget = &budget
	encoded, err := json.Marshal(configuration)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	record, err := application.claimed.Session(ctx)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	return turnexecution.LaunchIntent{
		Key: application.claimed.Key, Runtime: application.claimed.Runtime, SessionRuntime: application.claimed.Runtime,
		Session: record, TurnConfiguration: encoded, DiscardWorkspace: application.intent.DiscardWorkspace,
		Hooks: &launch{application: application, profile: agentProfile},
	}, nil
}

func (application *application) CurrentSession(ctx context.Context) (session.Record, error) {
	return application.claimed.Session(ctx)
}

// Refresh freezes the owner's human input batch for this Turn and binds the
// renderer to its bounded collaboration projection.
func (application *application) Refresh(ctx context.Context, refresh turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	key := application.claimed.Key
	projection, err := application.coordinator.platform.config.Store.PrepareCollaboration(ctx, application.coordinator.owner, key.AssignmentID, key.AgentTurnID)
	if err != nil {
		return nil, fmt.Errorf("prepare collaboration: %w", err)
	}
	prompt := envelope{
		SchemaVersion: 2, AgentTurnID: key.AgentTurnID, AgentSessionID: key.AgentSessionID, AgentParticipantID: key.AssignmentID,
		TriggeringEvent: triggeringEvent{Role: application.intent.Role, TurnPurpose: application.intent.Purpose},
		IssueNumber:     application.coordinator.repository.IssueNumber, CurrentHeadSHA: refresh.DefaultRevision,
		PullRequestContext: pullRequestContext{Status: "none"},
		HumanInput:         projection["human_input"], ClarificationHistory: projection["clarification_history"],
		CollaborationProjection: projection["collaboration_projection"],
	}
	if proposal := application.intent.ChangeProposal; proposal != nil {
		number := proposal.PullRequestNumber
		prompt.CurrentHeadSHA = proposal.HeadSHA
		prompt.PullRequestContext = pullRequestContext{Status: "available", Number: &number}
		prompt.PullRequestNumber = &number
	}
	content, err := json.Marshal(prompt)
	if err != nil {
		return nil, err
	}
	return renderer(content), nil
}

// envelope is the prompt that agent/pi/qualification/turn.mjs reads.
type envelope struct {
	SchemaVersion           int                `json:"schema_version"`
	AgentTurnID             string             `json:"agent_turn_id"`
	AgentSessionID          string             `json:"agent_session_id"`
	AgentParticipantID      string             `json:"agent_participant_id"`
	TriggeringEvent         triggeringEvent    `json:"triggering_event"`
	IssueNumber             int64              `json:"issue_number"`
	CurrentHeadSHA          string             `json:"current_head_sha"`
	PullRequestContext      pullRequestContext `json:"pull_request_context"`
	PullRequestNumber       *int64             `json:"pull_request_number,omitempty"`
	HumanInput              json.RawMessage    `json:"human_input,omitempty"`
	ClarificationHistory    json.RawMessage    `json:"clarification_history,omitempty"`
	CollaborationProjection json.RawMessage    `json:"collaboration_projection,omitempty"`
}

type triggeringEvent struct {
	Role        role.ID `json:"role"`
	TurnPurpose string  `json:"turn_purpose"`
}

type pullRequestContext struct {
	Status string `json:"status"`
	Number *int64 `json:"number,omitempty"`
}

type renderer []byte

func (content renderer) Render() (string, error) { return string(content), nil }

// launch binds the hooks of one launch to the Agent Profile loaded for it
// and to the revision its workspace is prepared at.
type launch struct {
	application *application
	profile     agentprofile.Profile
	revision    string
}

// Checkout selects the pinned Change Proposal head, or the default revision
// before a Change Proposal exists.
func (launch *launch) Checkout(repository turnexecution.Repository) (string, error) {
	launch.revision = repository.DefaultRevision
	if proposal := launch.application.intent.ChangeProposal; proposal != nil {
		if proposal.BaseRef != repository.DefaultBranch {
			return "", fmt.Errorf("%w: Pull Request base branch", turnexecution.ErrRuntimeBinding)
		}
		launch.revision = proposal.HeadSHA
	}
	return launch.revision, nil
}

// RegisterCapabilities registers the request's grant, checked against the
// Role Policy, under the execution's ledger and the GitHub scope of the
// owner's Issue and the pinned Change Proposal.
func (launch *launch) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	application := launch.application
	grant, err := application.grant(application.claimed.Request.Capabilities)
	if err != nil {
		return turnexecution.CapabilityRegistration{}, err
	}
	if launch.revision == "" {
		return turnexecution.CapabilityRegistration{}, errors.New("capabilities registered before checkout")
	}
	platform := application.coordinator.platform
	repository := application.coordinator.repository
	scope := mcpgithub.Scope{
		WorkflowID: application.coordinator.owner.ID, Role: application.intent.Role, AgentProfileName: application.intent.Profile,
		Repository: mcpgithub.RepositoryScope{ID: repository.ID, Owner: repository.Owner, Name: repository.Name},
		Issue:      mcpgithub.IssueScope{ID: repository.IssueID, Number: repository.IssueNumber},
		Branch:     repository.branch(), DefaultBranch: repository.DefaultBranch, HeadSHA: launch.revision,
		TurnCreatedAt: application.intent.SubmittedAt,
	}
	if metadata, ok := role.BuiltinCatalog().Lookup(application.intent.Role); ok {
		scope.RoleDisplayName = metadata.DisplayName
	}
	if proposal := application.intent.ChangeProposal; proposal != nil {
		scope.PullRequest = &mcpgithub.PullRequestScope{ID: proposal.PullRequestID, Number: proposal.PullRequestNumber}
		scope.Branch, scope.BranchExists = proposal.HeadRef, true
	}
	registration, err := platform.gateway.Register(mcp.TokenScope{
		Ledger: application.claimed.Ledger, Ports: application.claimed.Ports, AllowedTools: grant, ExpiresAt: expiresAt,
		Correlation: mcptest.Correlation(application.coordinator.owner.ID, application.intent.Role),
		Context:     mcptest.Context{GitHub: scope},
	})
	if err != nil {
		return turnexecution.CapabilityRegistration{}, err
	}
	platform.record(registration)
	return turnexecution.CapabilityRegistration{Registration: registration, Grant: grant}, nil
}

// RepositoryCredential reacquires the Role's repository credential.
func (launch *launch) RepositoryCredential(context.Context) (string, error) {
	return launch.application.coordinator.platform.credential(launch.application.policy.RepositoryCredentialAuthority)
}

// Materialize composes the Agent Profile's launch inputs under the Role
// Policy with the registered grant and the step budget prepared with the
// Turn.
func (launch *launch) Materialize(_ context.Context, materialization turnexecution.LaunchMaterialization) (turnlaunch.Inputs, error) {
	application := launch.application
	grant, err := application.grant(materialization.Grant)
	if err != nil {
		return turnlaunch.Inputs{}, err
	}
	inputs, err := profilelaunch.ProfileInputs(launch.profile, application.policy, agentinstructions.Operator{}, agentinstructions.Stage{
		ID: string(Route), Role: application.policy.Role, Purpose: application.intent.Purpose,
	})
	if err != nil {
		return turnlaunch.Inputs{}, err
	}
	inputs.StepBudget = materialization.StepBudget
	inputs.MCPTools = grant
	return inputs, nil
}

// grant checks a capability grant against the Role Policy.
func (application *application) grant(tools []string) ([]string, error) {
	if len(tools) == 0 {
		return nil, fmt.Errorf("%w: empty MCP capability grant", turnexecution.ErrRuntimeBinding)
	}
	for _, tool := range tools {
		if !slices.Contains(application.policy.MCPTools, tool) {
			return nil, fmt.Errorf("%w: MCP capability grant exceeds the Role Policy", turnexecution.ErrRuntimeBinding)
		}
	}
	return slices.Clone(tools), nil
}
