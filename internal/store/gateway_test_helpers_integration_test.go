//go:build integration

package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/mcp/toolset"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
)

// gatewayTurn is one acquired fixture Turn with the binding TurnSource gives
// its claimed execution.
type gatewayTurn struct {
	store.AgentTurn
	Lease     store.AgentTurnLease
	Turn      turnexecution.Turn
	Execution store.TurnExecution
}

// acquireGatewayTurn admits, claims, and binds one Turn in the fixture
// Session, and opens its mutation admission as a launched Runtime Process
// does.
func acquireGatewayTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, fixture agentFixture, owner string) gatewayTurn {
	t.Helper()
	ctx := context.Background()
	admitted, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, admitted), admitted.ControlRevision, owner, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	bound := bindGatewayTurn(t, database, lease)
	if err := bound.Turn.OpenMutationAdmission(ctx); err != nil {
		t.Fatal(err)
	}
	return bound
}

// bindGatewayTurn binds an acquired lease as TurnSource binds a claim.
func bindGatewayTurn(t *testing.T, database *store.Store, lease store.AgentTurnLease) gatewayTurn {
	t.Helper()
	claimed, execution, err := database.BindTurnExecution(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	return gatewayTurn{AgentTurn: lease.AgentTurn, Lease: lease, Turn: claimed, Execution: execution}
}

// gatewayScope is the GitHub scope a coordinator registers for one fixture
// Turn, with the built-in grant of its Role.
type gatewayScope struct {
	Turn          gatewayTurn
	Role          role.ID
	Repository    mcpgithub.RepositoryScope
	Issue         mcpgithub.IssueScope
	PullRequest   *mcpgithub.PullRequestScope
	Branch        string
	DefaultBranch string
	HeadSHA       string
	ExpiresAt     time.Time
}

// fixtureGatewayScope is the Developer scope of turn on the fixture
// repository and Issue.
func fixtureGatewayScope(turn gatewayTurn, head string) gatewayScope {
	return gatewayScope{
		Turn: turn, Role: role.Developer,
		Repository: mcpgithub.RepositoryScope{ID: 9123, Owner: "owner", Name: "repo"},
		Issue:      mcpgithub.IssueScope{ID: 456, Number: 12},
		Branch:     "omnigrex/issue-12", DefaultBranch: "main", HeadSHA: head,
		ExpiresAt: turn.Lease.LeaseExpiresAt.Add(-time.Second),
	}
}

// openGateway serves the production tool set of backend over the real
// gateway and opens an initialized registration bound to the Turn's
// PostgreSQL ledger and ports.
func openGateway(t *testing.T, backend *mcpgithub.Provider, scope gatewayScope) (*mcp.Gateway, mcp.Registration) {
	t.Helper()
	capabilities, err := toolset.Capabilities(backend)
	if err != nil {
		t.Fatal(err)
	}
	createdAt := scope.Turn.CreatedAt
	gateway, err := mcp.New(mcp.Config{
		Capabilities: capabilities, EndpointURL: "https://gateway.internal/mcp",
		Now: func() time.Time { return createdAt.Add(time.Millisecond) }, MutationFenceCheckInterval: time.Hour,
		Random:        bytes.NewReader(bytes.Repeat([]byte{byte(scope.Turn.ExecutionEpoch + 32)}, 64)),
		TurnReleasers: []mcp.TurnReleaser{backend},
	})
	if err != nil {
		t.Fatal(err)
	}
	var pullRequest *mcpgithub.PullRequestScope
	if scope.PullRequest != nil {
		clone := *scope.PullRequest
		pullRequest = &clone
	}
	ownerID := scope.Turn.Execution.Owner.ID
	displayName := ""
	if metadata, ok := role.BuiltinCatalog().Lookup(scope.Role); ok {
		displayName = metadata.DisplayName
	}
	registration, err := gateway.Register(mcp.TokenScope{
		Ledger: scope.Turn.Execution.Ledger, Ports: scope.Turn.Execution.Ports,
		AllowedTools: mcptest.BuiltinRoleGrant(scope.Role), ExpiresAt: scope.ExpiresAt,
		Correlation: mcptest.Correlation(ownerID, scope.Role),
		Context: mcptest.Context{GitHub: mcpgithub.Scope{
			WorkflowID: ownerID, Role: scope.Role, AgentProfileName: string(scope.Role), RoleDisplayName: displayName, Repository: scope.Repository, Issue: scope.Issue, PullRequest: pullRequest,
			Branch: scope.Branch, DefaultBranch: scope.DefaultBranch, HeadSHA: scope.HeadSHA, TurnCreatedAt: createdAt,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	gatewayRPC(t, gateway, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"integration","version":"1"}}}`)
	gatewayRPC(t, gateway, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	return gateway, registration
}

func callGatewayTool(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration, name string, arguments map[string]any, wantError bool) string {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": arguments})
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":%s}`, params)
	response := gatewayRPC(t, gateway, registration, mcp.ProtocolVersion, body)
	hasError := strings.Contains(response, `"isError":true`)
	if hasError != wantError {
		t.Fatalf("tools/call %s response = %s", name, response)
	}
	return response
}

func gatewayRPC(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration, protocol, body string) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, registration.Server.URL, strings.NewReader(body))
	request.Header.Set("Authorization", registration.Server.Headers[0].Value)
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	if protocol != "" {
		request.Header.Set("MCP-Protocol-Version", protocol)
	}
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, request)
	if response.Code != http.StatusOK && response.Code != http.StatusAccepted {
		t.Fatalf("MCP response = %d %s", response.Code, response.Body.String())
	}
	return response.Body.String()
}

type gatewayCredentials struct{}

func (gatewayCredentials) DeveloperCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return "developer-token", nil
}

func (gatewayCredentials) ReviewerCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return "reviewer-token", nil
}

type gatewayPublisher struct {
	mutex   sync.Mutex
	results []workspace.PublicationResult
	calls   []workspace.Publication
}

func (publisher *gatewayPublisher) Publish(ctx context.Context, publication workspace.Publication) (workspace.PublicationResult, error) {
	publisher.mutex.Lock()
	defer publisher.mutex.Unlock()
	publisher.calls = append(publisher.calls, publication)
	if len(publisher.results) == 0 {
		return workspace.PublicationResult{}, errors.New("unexpected publish")
	}
	result := publisher.results[0]
	publisher.results = publisher.results[1:]
	if result.Changed && publication.RecordProposedTip != nil {
		if err := publication.RecordProposedTip(ctx, result.Head); err != nil {
			return workspace.PublicationResult{}, err
		}
	}
	return result, nil
}

func (publisher *gatewayPublisher) callCount() int {
	publisher.mutex.Lock()
	defer publisher.mutex.Unlock()
	return len(publisher.calls)
}

type gatewayWorkflow struct {
	mutex sync.Mutex
	calls int
	last  mcpgithub.RequestReviewMutation
}

func (workflowBackend *gatewayWorkflow) RequestReview(ctx context.Context, request mcpgithub.RequestReviewMutation) (json.RawMessage, error) {
	workflowBackend.mutex.Lock()
	defer workflowBackend.mutex.Unlock()
	workflowBackend.calls++
	workflowBackend.last = request
	return mcpgithub.LedgerWorkflowMutations{}.RequestReview(ctx, request)
}

func (workflowBackend *gatewayWorkflow) callCount() int {
	workflowBackend.mutex.Lock()
	defer workflowBackend.mutex.Unlock()
	return workflowBackend.calls
}

type gatewayGitHub struct {
	mutex      sync.Mutex
	head       string
	branch     string
	base       string
	title      string
	body       string
	openCalls  int
	getCalls   int
	comments   []githubapi.IssueComment
	commentErr error
}

func (github *gatewayGitHub) pullRequest() githubapi.PullRequest {
	return githubapi.PullRequest{
		ID: 654, NodeID: "PR_654", Number: 23, State: "open", HTMLURL: "https://github.com/owner/repo/pull/23",
		Title: github.title, Body: github.body,
		Head: githubapi.PullRequestBranch{Ref: github.branch, SHA: github.head, Label: "owner:" + github.branch},
		Base: githubapi.PullRequestBranch{Ref: github.base, SHA: "7123456789abcdef0123456789abcdef01234567", Label: "owner:" + github.base},
	}
}

func (*gatewayGitHub) GetIssue(context.Context, string, string, string, int) (githubapi.Issue, error) {
	return githubapi.Issue{}, errors.New("unexpected call")
}
func (github *gatewayGitHub) ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return append([]githubapi.IssueComment(nil), github.comments...), nil
}
func (github *gatewayGitHub) GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.getCalls++
	return github.pullRequest(), nil
}
func (github *gatewayGitHub) ListPullRequests(context.Context, string, string, string, githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return []githubapi.PullRequest{github.pullRequest()}, nil
}
func (*gatewayGitHub) ListPullRequestFiles(context.Context, string, string, string, int) ([]githubapi.PullRequestFile, error) {
	return nil, errors.New("unexpected call")
}
func (*gatewayGitHub) ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error) {
	return nil, errors.New("unexpected call")
}
func (*gatewayGitHub) ListReviewThreads(context.Context, string, string, string, int) ([]githubapi.ReviewThread, error) {
	return nil, errors.New("unexpected call")
}
func (*gatewayGitHub) GetCheckRuns(context.Context, string, string, string, string) ([]githubapi.CheckRun, error) {
	return nil, errors.New("unexpected call")
}
func (*gatewayGitHub) GetCheckRunDiagnostics(context.Context, string, string, string, int64, string, int64, string) (githubapi.CheckDiagnostics, error) {
	return githubapi.CheckDiagnostics{}, errors.New("unexpected call")
}
func (*gatewayGitHub) ListWorkflowRunsForHead(context.Context, string, string, string, string, string, int64) (githubapi.CIRunList, error) {
	return githubapi.CIRunList{}, errors.New("unexpected call")
}
func (*gatewayGitHub) GetWorkflowRun(context.Context, string, string, string, int64) (githubapi.CIRun, error) {
	return githubapi.CIRun{}, errors.New("unexpected call")
}
func (*gatewayGitHub) GetWorkflowRunDetail(context.Context, string, string, string, int64, int, string, int64, string) (githubapi.CIRunDetail, error) {
	return githubapi.CIRunDetail{}, errors.New("unexpected call")
}
func (*gatewayGitHub) GetCIJob(context.Context, string, string, string, int64) (githubapi.CIJob, error) {
	return githubapi.CIJob{}, errors.New("unexpected call")
}
func (*gatewayGitHub) GetCIJobLogExcerpt(context.Context, string, string, string, githubapi.JobScope, string, int, int64) (githubapi.CILogExcerpt, error) {
	return githubapi.CILogExcerpt{}, errors.New("unexpected call")
}
func (*gatewayGitHub) SearchCIJobLogs(context.Context, string, string, string, githubapi.JobScope, string, int, string, int64) (githubapi.CILogSearchResult, error) {
	return githubapi.CILogSearchResult{}, errors.New("unexpected call")
}
func (github *gatewayGitHub) OpenPullRequest(_ context.Context, _, _, _ string, request githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.openCalls++
	github.title = request.Title
	github.body = githubapi.JoinBodyParts(request.Body, fmt.Sprintf("Closes #%d", request.IssueNumber), request.Marker)
	return github.pullRequest(), nil
}
func (*gatewayGitHub) CreateIssueComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return githubapi.IssueComment{}, errors.New("unexpected call")
}
func (github *gatewayGitHub) CreatePullRequestComment(_ context.Context, _, _, _ string, _ int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	comment := githubapi.IssueComment{ID: int64(700 + len(github.comments)), NodeID: "IC_handoff", HTMLURL: "https://github.com/owner/repo/pull/23#issuecomment-700", Body: githubapi.JoinBodyParts(request.Body, request.Marker)}
	github.comments = append(github.comments, comment)
	return comment, github.commentErr
}
func (*gatewayGitHub) SubmitReview(context.Context, string, string, string, int, githubapi.ReviewRequest) (githubapi.Review, error) {
	return githubapi.Review{}, errors.New("unexpected call")
}
func (github *gatewayGitHub) openCallCount() int {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return github.openCalls
}
func (github *gatewayGitHub) getCallCount() int {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return github.getCalls
}

// gatewayRecoveries rebuilds each recovered execution on the fixture GitHub
// scope and reconciles its mutations through the composed recovery gateway,
// as a coordinator's recovery binding does.
type gatewayRecoveries struct {
	reconciler *mcptest.Reconciler
	role       role.ID
	mutex      sync.Mutex
	owners     map[string]string
}

func (recoveries *gatewayRecoveries) Recovery(_ context.Context, recovered store.RecoveredExecution, _ mcp.MutationReservation) (mcp.MutationRecovery, error) {
	recoveries.mutex.Lock()
	defer recoveries.mutex.Unlock()
	if recoveries.owners == nil {
		recoveries.owners = map[string]string{}
	}
	recoveries.owners[recovered.Key.AgentTurnID] = recovered.Owner.ID
	return mcp.MutationRecovery{Scope: mcp.ToolScope{
		AgentParticipantID: recovered.Key.AssignmentID, AgentSessionID: recovered.Key.AgentSessionID,
		AgentTurnID: recovered.Key.AgentTurnID, ExecutionEpoch: recovered.Key.ExecutionEpoch,
	}}, nil
}

func (recoveries *gatewayRecoveries) ReconcileMutation(ctx context.Context, recovery mcp.MutationRecovery, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	recoveries.mutex.Lock()
	ownerID := recoveries.owners[recovery.Scope.AgentTurnID]
	recoveries.mutex.Unlock()
	return recoveries.reconciler.Reconcile(ctx, mcptest.RecoveredTurn{
		OwnerID: ownerID, Role: recoveries.role,
		Repository: mcpgithub.RepositoryScope{ID: 9123, Owner: "owner", Name: "repo"}, Issue: mcpgithub.IssueScope{ID: 456, Number: 12},
		Turn: mcptest.RecoveredTurnPin{
			ID: recovery.Scope.AgentTurnID, AgentParticipantID: recovery.Scope.AgentParticipantID,
			AgentSessionID: recovery.Scope.AgentSessionID, ExecutionEpoch: recovery.Scope.ExecutionEpoch,
		},
	}, mcpgithub.PublicationRecord{MutationReservation: reservation})
}

// newGatewayRecoveryWorker is the production mutation recovery Worker over
// the store's reconciliation jobs and a composed recovery gateway.
func newGatewayRecoveryWorker(t *testing.T, database *store.Store, reconciler *mcptest.Reconciler, owner string) *turnexecution.MutationRecoveryWorker {
	t.Helper()
	recoveries := &gatewayRecoveries{reconciler: reconciler, role: role.Developer}
	worker, err := turnexecution.NewMutationRecoveryWorker(database.MutationReconciliationJobs(recoveries), recoveries, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: owner, LeaseDuration: time.Minute, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

// unusedPublications fails any publication read a recovery must not make.
type unusedPublications struct{}

func (unusedPublications) ReconcilePublication(context.Context, workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error) {
	return workspace.PublicationReconciliationResult{}, errors.New("unexpected publication read")
}
