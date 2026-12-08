package mcptest

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

// Identities of the unresolved mutation fixture and of a head published after it.
const (
	ReconciliationMutationID = "10000000-0000-4000-8000-000000000001"
	AdvancedHeadSHA          = "2123456789abcdef0123456789abcdef01234567"
)

// RecoveryReconcilerConfig composes the legacy tools for mutation recovery.
type RecoveryReconcilerConfig struct {
	ClarificationPublisher collaboration.Publisher
	Clarifications         clarification.RecoveryLedger
	GitHub                 mcpgithub.GitHubAPI
	Credentials            mcpgithub.RepositoryCredentials
	Publications           mcpgithub.PublicationReconciler
	GitRemoteBaseURL       string
	Policies               role.PolicyCatalog
}

// NewRecoveryReconciler composes the legacy tools behind a gateway and binds
// legacy reservation reconciliation to their capability hooks.
func NewRecoveryReconciler(config RecoveryReconcilerConfig) (*legacyworkflow.Reconciler, error) {
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		ClarificationPublisher: config.ClarificationPublisher, GitHub: config.GitHub, Credentials: config.Credentials,
		Publisher: &Publisher{}, Publications: config.Publications, Workflow: mcpgithub.LedgerWorkflowMutations{},
		GitRemoteBaseURL: config.GitRemoteBaseURL, Policies: config.Policies,
	})
	if err != nil {
		return nil, err
	}
	capabilities, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: provider, Channel: provider})
	if err != nil {
		return nil, err
	}
	gateway, err := mcp.New(mcp.Config{EndpointURL: "https://gateway.internal/mcp", Capabilities: capabilities, TurnReleasers: []mcp.TurnReleaser{provider}})
	if err != nil {
		return nil, err
	}
	return legacyworkflow.NewReconciler(gateway, legacyworkflow.RecoveryConfig{Policies: config.Policies, Ledger: config.Clarifications})
}

// NewReconciler builds the production mutation reconciler over api and publications.
func NewReconciler(t *testing.T, api mcpgithub.GitHubAPI, publications mcpgithub.PublicationReconciler) *legacyworkflow.Reconciler {
	t.Helper()
	reconciler, err := NewRecoveryReconciler(RecoveryReconcilerConfig{
		GitHub: api, Credentials: &Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}, Publications: publications,
	})
	if err != nil {
		t.Fatalf("NewRecoveryReconciler() error = %v", err)
	}
	return reconciler
}

// ReconciliationContext is the durable context of one unresolved Developer mutation.
func ReconciliationContext() store.AgentTurnMutationReconciliationContext {
	return store.AgentTurnMutationReconciliationContext{
		WorkflowID: "workflow-1", Repository: store.AgentTurnRepository{ID: 9123, Owner: "acme", Name: "widgets"},
		Issue: store.AgentTurnIssue{ID: 456, Number: 12}, Role: workflow.RoleDeveloper,
		ChangeProposal: &store.AgentTurnChangeProposal{
			ID: "proposal-1", PullRequestID: 654, PullRequestNumber: 23, BaseRef: "main",
			BaseSHA: "1123456789abcdef0123456789abcdef01234567", HeadRef: "omnigrex/issue-12", HeadSHA: HeadSHA,
		},
		Turn: store.AgentTurn{
			AgentTurnSpec: store.AgentTurnSpec{ChangeProposalID: "proposal-1", ExpectedHeadSHA: HeadSHA},
			ID:            "turn-1", AgentParticipantID: "assignment-1", ExecutionEpoch: 4, CreatedAt: time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC),
		},
	}
}

// ReconciliationMutation is one unresolved mutation of ReconciliationContext.
func ReconciliationMutation(tool, request string) store.MutationReservation {
	var arguments struct {
		OperationID string `json:"operation_id"`
	}
	_ = json.Unmarshal([]byte(request), &arguments)
	return store.MutationReservation{
		ID: ReconciliationMutationID, AgentTurnID: "turn-1", ExecutionEpoch: 4, InvocationNumber: 1,
		OperationID: arguments.OperationID, ToolName: tool, Request: json.RawMessage(request), State: store.MutationUnknown,
		ExternalService: "github", ExpectedSHA: HeadSHA,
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

func (api *ReconciliationGitHub) GetCheckRuns(ctx context.Context, credential, owner, repository, head string) ([]githubapi.CheckRun, error) {
	return api.Backend().GetCheckRuns(ctx, credential, owner, repository, head)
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

// LegacyReconciler reconciles one legacy reservation, as *legacyworkflow.Reconciler does.
type LegacyReconciler interface {
	Reconcile(context.Context, store.AgentTurnMutationReconciliationContext, store.MutationReservation) (legacyworkflow.Reconciliation, error)
}

// NewRecoveryWorker composes the mutation recovery Worker over the legacy
// recovery jobs of durable and reconciles each claimed mutation through
// reconciler, with the durable context and record the binding read for it.
func NewRecoveryWorker(durable legacyworkflow.RecoveryStore, reconciler LegacyReconciler, config turnexecution.MutationRecoveryWorkerConfig) (*turnexecution.MutationRecoveryWorker, error) {
	recording := &recordingRecoveryStore{RecoveryStore: durable, mutations: map[string]store.MutationReservation{}}
	return turnexecution.NewMutationRecoveryWorker(legacyRecoveryJobs{legacyworkflow.RecoveryJobs(recording, legacyworkflow.RecoveryConfig{})},
		legacyReconcilerPort{store: recording, reconciler: reconciler}, config)
}

// legacyRecoveryJobs leaves recovery scope validation to the legacy
// reconciler, as the legacy recovery Worker did, so that test reconcilers
// see every mutation in invocation order.
type legacyRecoveryJobs struct {
	turnexecution.MutationReconciliationJobs
}

func (jobs legacyRecoveryJobs) ClaimMutationReconciliation(ctx context.Context, owner string, lease time.Duration) (turnexecution.MutationReconciliationJob, bool, error) {
	job, claimed, err := jobs.MutationReconciliationJobs.ClaimMutationReconciliation(ctx, owner, lease)
	if !claimed {
		return job, claimed, err
	}
	return legacyRecoveryJob{job}, claimed, err
}

type legacyRecoveryJob struct {
	turnexecution.MutationReconciliationJob
}

func (job legacyRecoveryJob) Recovery(ctx context.Context, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	recovery, err := job.MutationReconciliationJob.Recovery(ctx, reservation)
	if errors.Is(err, mcp.ErrInvalidMutationReconciliation) {
		return mcp.MutationRecovery{}, nil
	}
	return recovery, err
}

// recordingRecoveryStore remembers the reconciliation context and records that
// the recovery binding read last.
type recordingRecoveryStore struct {
	legacyworkflow.RecoveryStore
	mutex          sync.Mutex
	reconciliation store.AgentTurnMutationReconciliationContext
	mutations      map[string]store.MutationReservation
}

func (durable *recordingRecoveryStore) GetAgentTurnMutationReconciliationContext(ctx context.Context, lease store.JobLease) (store.AgentTurnMutationReconciliationContext, error) {
	reconciliation, err := durable.RecoveryStore.GetAgentTurnMutationReconciliationContext(ctx, lease)
	if err == nil {
		durable.mutex.Lock()
		durable.reconciliation = reconciliation
		durable.mutex.Unlock()
	}
	return reconciliation, err
}

func (durable *recordingRecoveryStore) ListAgentTurnMutationsForReconciliation(ctx context.Context, lease store.JobLease) ([]store.MutationReservation, error) {
	mutations, err := durable.RecoveryStore.ListAgentTurnMutationsForReconciliation(ctx, lease)
	durable.mutex.Lock()
	defer durable.mutex.Unlock()
	for _, mutation := range mutations {
		durable.mutations[mutation.ID] = mutation
	}
	return mutations, err
}

// legacyReconcilerPort reconciles through a legacy reconciler for the Worker.
type legacyReconcilerPort struct {
	store      *recordingRecoveryStore
	reconciler LegacyReconciler
}

func (port legacyReconcilerPort) ReconcileMutation(ctx context.Context, _ mcp.MutationRecovery, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	port.store.mutex.Lock()
	reconciliation, mutation := port.store.reconciliation, port.store.mutations[reservation.ID]
	port.store.mutex.Unlock()
	result, err := port.reconciler.Reconcile(ctx, reconciliation, mutation)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	return mcp.MutationReconciliation{Disposition: result.Disposition, Result: result.Outcome.Result, LastError: result.Outcome.LastError}, nil
}
