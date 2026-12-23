package mcptest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/workspace"
)

// Identities of the unresolved mutation fixture and of a head published after it.
const (
	ReconciliationMutationID = "10000000-0000-4000-8000-000000000001"
	AdvancedHeadSHA          = "2123456789abcdef0123456789abcdef01234567"
)

// RecoveredTurn is the durable owner state of one fenced Turn that a
// recovery binding reads. OwnerID is the opaque owner correlation that
// operation markers carry.
type RecoveredTurn struct {
	OwnerID         string
	Role            role.ID
	Repository      mcpgithub.RepositoryScope
	WorkItem        string
	Issue           mcpgithub.IssueScope
	ChangeProposal  *RecoveredChangeProposal
	ReviewerActorID int64
	Turn            RecoveredTurnPin
}

// RecoveredChangeProposal is the current Change Proposal of a recovered Turn.
type RecoveredChangeProposal struct {
	ID                string
	PullRequestID     int64
	PullRequestNumber int64
	BaseRef           string
	BaseSHA           string
	HeadRef           string
	HeadSHA           string
}

// RecoveredTurnPin is the fenced execution of a recovered Turn and the
// Change Proposal head it was pinned to.
type RecoveredTurnPin struct {
	ID                 string
	AgentParticipantID string
	AgentSessionID     string
	ExecutionEpoch     int64
	ChangeProposalID   string
	ExpectedHeadSHA    string
}

// RecoveryReconcilerConfig composes the tool groups for mutation recovery.
type RecoveryReconcilerConfig struct {
	ClarificationPublisher collaboration.Publisher
	Clarifications         clarification.RecoveryLedger
	GitHub                 mcpgithub.GitHubAPI
	Credentials            mcpgithub.RepositoryCredentials
	Publications           mcpgithub.PublicationReconciler
	GitRemoteBaseURL       string
	Policies               role.PolicyCatalog
}

// Reconciler reconciles recovered mutations through the capability hooks of
// the composed tool groups behind a real gateway, as production recovery does.
type Reconciler struct {
	gateway  *mcp.Gateway
	policies role.PolicyCatalog
	ledger   clarification.RecoveryLedger
	// Conversation takes the messages of the comments and the reviews it
	// finds, or nil to keep none.
	Conversation mcpgithub.ConversationPorts
}

// NewRecoveryReconciler composes the GitHub and clarification groups behind
// a gateway and binds recovery to their capability hooks.
func NewRecoveryReconciler(config RecoveryReconcilerConfig) (*Reconciler, error) {
	if len(config.Policies.Roles()) == 0 {
		config.Policies = Policies()
	}
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		ClarificationPublisher: config.ClarificationPublisher, GitHub: config.GitHub, Credentials: config.Credentials,
		Publisher: &Publisher{}, Publications: config.Publications,
		GitRemoteBaseURL: config.GitRemoteBaseURL, Policies: config.Policies,
	})
	if err != nil {
		return nil, err
	}
	capabilities, err := Capabilities(provider)
	if err != nil {
		return nil, err
	}
	gateway, err := mcp.New(mcp.Config{EndpointURL: "https://gateway.internal/mcp", Capabilities: capabilities, TurnReleasers: []mcp.TurnReleaser{provider}})
	if err != nil {
		return nil, err
	}
	return &Reconciler{gateway: gateway, policies: config.Policies, ledger: config.Clarifications}, nil
}

// NewReconciler composes the GitHub and clarification capability groups
// behind a real gateway over api and publications with developer-secret and
// reviewer-secret credentials.
func NewReconciler(t *testing.T, api mcpgithub.GitHubAPI, publications mcpgithub.PublicationReconciler) *Reconciler {
	t.Helper()
	reconciler, err := NewRecoveryReconciler(RecoveryReconcilerConfig{
		GitHub: api, Credentials: &Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}, Publications: publications,
	})
	if err != nil {
		t.Fatalf("NewRecoveryReconciler() error = %v", err)
	}
	return reconciler
}

// Reconcile rebuilds the credential-free recovery scope and ports of one
// recovered mutation, supplies the Role's recovery grant, and dispatches
// through the gateway. It returns every gateway error unchanged.
func (reconciler *Reconciler) Reconcile(ctx context.Context, turn RecoveredTurn, record mcpgithub.PublicationRecord) (mcp.MutationReconciliation, error) {
	recovered := mcpgithub.Recovery{
		WorkflowID: turn.OwnerID, Role: turn.Role, Repository: turn.Repository, WorkItem: turn.WorkItem, Issue: turn.Issue,
		TurnChangeProposalID: turn.Turn.ChangeProposalID, ExpectedHeadSHA: turn.Turn.ExpectedHeadSHA, ReviewerActorID: turn.ReviewerActorID,
	}
	if proposal := turn.ChangeProposal; proposal != nil {
		recovered.ChangeProposal = &mcpgithub.RecoveredChangeProposal{
			ID: proposal.ID, HeadRef: proposal.HeadRef, BaseRef: proposal.BaseRef,
			PullRequestID: proposal.PullRequestID, PullRequestNumber: proposal.PullRequestNumber,
		}
	}
	// Reconciliation reads durable external state only, so the recovered
	// scope carries no Runtime Profile identity.
	key := execution.Key{
		AssignmentID: turn.Turn.AgentParticipantID, AgentSessionID: turn.Turn.AgentSessionID, AgentTurnID: turn.Turn.ID, ExecutionEpoch: turn.Turn.ExecutionEpoch,
	}
	return reconciler.gateway.ReconcileMutation(ctx, mcp.MutationRecovery{
		Scope: mcp.ToolScope{
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			Correlation: Correlation(turn.OwnerID, turn.Role), Context: RecoveryContext{GitHub: recovered},
		},
		Ports:        recoveryPorts{authority: execution.TurnAuthority{Key: key}, ledger: reconciler.ledger, record: record, conversation: reconciler.Conversation},
		AllowedTools: mcpgithub.RecoveryGrant(reconciler.policies, turn.Role),
	}, record.MutationReservation)
}

// RecoveryContext is the capability context of one recovered Turn: its
// GitHub Recovery, which also carries the owner correlation that the
// clarification group reads.
type RecoveryContext struct {
	GitHub mcpgithub.Recovery
}

// CloneCapabilityContext implements mcp.CapabilityContext.
func (context RecoveryContext) CloneCapabilityContext() mcp.CapabilityContext {
	return RecoveryContext{GitHub: context.GitHub.Clone()}
}

// GitHubRecovery implements mcpgithub.RecoverySource.
func (context RecoveryContext) GitHubRecovery() mcpgithub.Recovery { return context.GitHub.Clone() }

// ClarificationScope implements clarification.ScopeSource.
func (context RecoveryContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.GitHub.WorkflowID, HeadSHA: context.GitHub.ExpectedHeadSHA}
}

// recoveryPorts are the application ports of one recovered Turn execution.
type recoveryPorts struct {
	authority execution.TurnAuthority
	ledger    clarification.RecoveryLedger
	record    mcpgithub.PublicationRecord
	// conversation is Reconciler.Conversation.
	conversation mcpgithub.ConversationPorts
}

var (
	_ mcpgithub.RecoveredMutationPorts = recoveryPorts{}
	_ clarification.RecoveryPorts      = recoveryPorts{}
	_ mcpgithub.ConversationPorts      = recoveryPorts{}
)

func (ports recoveryPorts) Authority() execution.TurnAuthority { return ports.authority }

func (ports recoveryPorts) RecordMessage(ctx context.Context, operation, text string, pullRequest int64) error {
	if ports.conversation == nil {
		return nil
	}
	return ports.conversation.RecordMessage(ctx, operation, text, pullRequest)
}

func (ports recoveryPorts) RecordNativeReview(ctx context.Context, operation string, review githubapi.ReviewRequest, pullRequest int64) error {
	if ports.conversation == nil {
		return nil
	}
	return ports.conversation.RecordNativeReview(ctx, operation, review, pullRequest)
}

func (ports recoveryPorts) CollaborationLedger() clarification.RecoveryLedger { return ports.ledger }

func (ports recoveryPorts) RecoveredMutation(id string) (mcpgithub.PublicationRecord, bool) {
	return ports.record, ports.record.ID == id
}

// ReconciliationContext is the recovered Turn of one unresolved Developer mutation.
func ReconciliationContext() RecoveredTurn {
	return RecoveredTurn{
		OwnerID: "workflow-1", Role: role.Developer,
		Repository: mcpgithub.RepositoryScope{ID: 9123, Owner: "acme", Name: "widgets"},
		WorkItem:   "W-7",
		Issue:      mcpgithub.IssueScope{ID: 456, Number: 12},
		ChangeProposal: &RecoveredChangeProposal{
			ID: "proposal-1", PullRequestID: 654, PullRequestNumber: 23, BaseRef: "main",
			BaseSHA: "1123456789abcdef0123456789abcdef01234567", HeadRef: "omnigrex/w-7", HeadSHA: HeadSHA,
		},
		Turn: RecoveredTurnPin{
			ID: "turn-1", AgentParticipantID: "assignment-1", ExecutionEpoch: 4, ChangeProposalID: "proposal-1", ExpectedHeadSHA: HeadSHA,
		},
	}
}

// ReconciliationMutation is one unresolved mutation of ReconciliationContext.
func ReconciliationMutation(tool, request string) mcpgithub.PublicationRecord {
	var arguments struct {
		OperationID string `json:"operation_id"`
	}
	_ = json.Unmarshal([]byte(request), &arguments)
	return mcpgithub.PublicationRecord{
		MutationReservation: mcp.MutationReservation{
			ID: ReconciliationMutationID, Provenance: mcp.MutationProvenance{AgentTurnID: "turn-1", ExecutionEpoch: 4},
			OperationID: arguments.OperationID, ToolName: tool, Arguments: json.RawMessage(request), State: mcp.MutationUnknown,
			Metadata: mcp.MutationMetadata{ExternalService: "github", ExpectedSHA: HeadSHA},
		},
		InvocationNumber: 1,
	}
}

// ReconciliationMarker renders the operation marker of ReconciliationContext.
func ReconciliationMarker(t *testing.T, operationID string) string {
	t.Helper()
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: operationID})
	if err != nil {
		t.Fatal(err)
	}
	return marker
}

// ReconciliationGitHub serves the GitHub history that reconciliation inspects.
type ReconciliationGitHub struct {
	*GitHub
	PullRequests     []githubapi.PullRequest
	IssueComments    []githubapi.IssueComment
	Reviews          []githubapi.Review
	Threads          []githubapi.ReviewThread
	Err              error
	Credential       string
	IssueNumber      int
	ReviewNumber     int
	PullRequestQuery githubapi.ListPullRequestsRequest
}

func (api *ReconciliationGitHub) Backend() *GitHub {
	if api.GitHub == nil {
		api.GitHub = &GitHub{}
	}
	return api.GitHub
}

func (api *ReconciliationGitHub) GetIssue(ctx context.Context, credential, owner, repository string, number int) (githubapi.Issue, error) {
	return api.Backend().GetIssue(ctx, credential, owner, repository, number)
}

func (api *ReconciliationGitHub) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	return api.Backend().GetPullRequest(ctx, credential, owner, repository, number)
}

func (api *ReconciliationGitHub) ListPullRequests(_ context.Context, credential, _, _ string, request githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	api.Credential, api.PullRequestQuery = credential, request
	return api.PullRequests, api.Err
}

func (api *ReconciliationGitHub) ListPullRequestFiles(ctx context.Context, credential, owner, repository string, number int) ([]githubapi.PullRequestFile, error) {
	return api.Backend().ListPullRequestFiles(ctx, credential, owner, repository, number)
}

func (api *ReconciliationGitHub) ListIssueComments(_ context.Context, credential, _, _ string, number int) ([]githubapi.IssueComment, error) {
	api.Credential, api.IssueNumber = credential, number
	return api.IssueComments, api.Err
}

func (api *ReconciliationGitHub) ListPullRequestReviews(_ context.Context, credential, _, _ string, number int) ([]githubapi.Review, error) {
	api.Credential, api.ReviewNumber = credential, number
	return api.Reviews, api.Err
}

func (api *ReconciliationGitHub) ListReviewThreads(ctx context.Context, credential, owner, repository string, number int) ([]githubapi.ReviewThread, error) {
	if api.Threads != nil {
		api.Credential = credential
		return api.Threads, api.Err
	}
	return api.Backend().ListReviewThreads(ctx, credential, owner, repository, number)
}

func (api *ReconciliationGitHub) GetCheckRuns(ctx context.Context, credential, owner, repository string, repositoryID int64, head string) ([]githubapi.CheckRun, error) {
	return api.Backend().GetCheckRuns(ctx, credential, owner, repository, repositoryID, head)
}

func (api *ReconciliationGitHub) OpenPullRequest(ctx context.Context, credential, owner, repository string, request githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error) {
	return api.Backend().OpenPullRequest(ctx, credential, owner, repository, request)
}

func (api *ReconciliationGitHub) CreateIssueComment(ctx context.Context, credential, owner, repository string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return api.Backend().CreateIssueComment(ctx, credential, owner, repository, number, request)
}

func (api *ReconciliationGitHub) CreatePullRequestComment(ctx context.Context, credential, owner, repository string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return api.Backend().CreatePullRequestComment(ctx, credential, owner, repository, number, request)
}

func (api *ReconciliationGitHub) SubmitReview(ctx context.Context, credential, owner, repository string, number int, request githubapi.ReviewRequest) (githubapi.Review, error) {
	return api.Backend().SubmitReview(ctx, credential, owner, repository, number, request)
}

// ReconciliationPublications records the branch publication reconciliation
// input and returns a configured result.
type ReconciliationPublications struct {
	Input  workspace.PublicationReconciliation
	Result workspace.PublicationReconciliationResult
	Err    error
}

func (publications *ReconciliationPublications) ReconcilePublication(_ context.Context, input workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error) {
	publications.Input = input
	return publications.Result, publications.Err
}
