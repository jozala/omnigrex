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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestGatewayRestoresAncestorPublicationReplayForFreshOutcomeReconciliation(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	fixture := seedAgentSession(t, pool, 95)
	if _, err := pool.Exec(context.Background(), `UPDATE workflow_attempts SET infrastructure_failure_limit=1 WHERE id=$1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const (
		baseHead  = "0123456789abcdef0123456789abcdef01234567"
		firstHead = "1123456789abcdef0123456789abcdef01234567"
		finalHead = "2123456789abcdef0123456789abcdef01234567"
	)

	publisher := &replayGatewayPublisher{results: []workspace.PublicationResult{{Head: firstHead, Changed: true}, {Head: finalHead, Changed: true}}}
	github := &replayGatewayGitHub{head: finalHead, branch: "omnigrex/issue-95", base: "main"}
	workflowMutations := &replayGatewayWorkflow{}
	backend, err := mcp.NewProductionBackend(mcp.ProductionBackendConfig{
		GitHub: &publicationReadGitHub{github}, Credentials: replayGatewayCredentials{}, Publisher: publisher, Workflow: workflowMutations,
	})
	if err != nil {
		t.Fatal(err)
	}

	root, rootLease, rootExecution := acquireReplayGatewayTurn(t, database, pool, fixture, store.AgentTurn{}, "replay-root")
	rootGateway, rootRegistration := openReplayGateway(t, database, backend, replayGatewayScope(rootLease, rootExecution, baseHead))
	callReplayGatewayTool(t, rootGateway, rootRegistration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-1", "message": "First"}, false)
	callReplayGatewayTool(t, rootGateway, rootRegistration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-2", "message": "Second"}, false)
	callReplayGatewayTool(t, rootGateway, rootRegistration, mcp.ToolOpenPR, map[string]any{"operation_id": "open-1", "title": "Changes", "body": "Ready"}, false)
	if err := rootGateway.CloseAndDrain(ctx, rootRegistration); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, rootLease); err != nil {
		t.Fatal(err)
	}
	if err := database.FinalizeAgentTurn(ctx, rootLease, store.AgentTurnCompletion{Status: store.AgentTurnFailed, LastError: "Agent prompt failed"}); err != nil {
		t.Fatal(err)
	}

	_, retryLease, retryExecution := acquireReplayGatewayTurn(t, database, pool, fixture, root, "replay-retry")
	retryGateway, retryRegistration := openReplayGateway(t, database, backend, replayGatewayScope(retryLease, retryExecution, baseHead))
	callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-1", "message": "First"}, false)
	callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-2", "message": "Second"}, false)
	callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolOpenPR, map[string]any{"operation_id": "open-1", "title": "Changes", "body": "Ready"}, false)
	read := callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolGetCheckRuns, map[string]any{}, false)
	if !strings.Contains(read, finalHead) {
		t.Fatalf("acknowledged replay read = %s", read)
	}
	callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolRequestReview, map[string]any{"operation_id": "request-review-1", "summary": "Ready"}, false)
	callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolRequestReview, map[string]any{"operation_id": "request-review-1", "summary": "Ready"}, false)
	github.mutex.Lock()
	commentCount := len(github.comments)
	github.mutex.Unlock()
	if commentCount != 1 {
		t.Fatalf("replayed handoff published %d comments, want one", commentCount)
	}

	if publisher.callCount() != 2 || github.openCallCount() != 1 || workflowMutations.callCount() != 1 {
		t.Fatalf("external calls after replay = publishes %d, opens %d, review requests %d", publisher.callCount(), github.openCallCount(), workflowMutations.callCount())
	}
	if workflowMutations.last.HeadSHA != finalHead || workflowMutations.last.Scope.PullRequest == nil ||
		workflowMutations.last.Scope.PullRequest.ID != 654 || workflowMutations.last.Scope.PullRequest.Number != 23 {
		t.Fatalf("request_review restored scope = %#v", workflowMutations.last)
	}
	if err := retryGateway.CloseAndDrain(ctx, retryRegistration); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, retryLease); err != nil {
		t.Fatal(err)
	}
	ledger, err := listLiveTurnMutations(t, database, ctx, retryLease)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger) != 4 {
		t.Fatalf("retry ledger = %#v", ledger)
	}
	// Every read is recorded in the Turn's shared invocation sequence, so the
	// get_check_runs read between open_pr and request_review holds number 4.
	for index, number := range []int64{1, 2, 3, 5} {
		if ledger[index].InvocationNumber != number {
			t.Fatalf("retry ledger order = %#v", ledger)
		}
	}
	if ledger[0].ExpectedSHA != baseHead || ledger[1].ExpectedSHA != firstHead || ledger[2].ExpectedSHA != finalHead || ledger[3].ExpectedSHA != finalHead {
		t.Fatalf("authoritative replay heads = %#v", ledger)
	}

	paths := committedPublicationPaths(t)
	workspaces, capture := integrationTerminalWorkspace(t, pool, retryLease, paths, finalHead, "developer-token")
	reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: database, GitHub: github, Workspace: workspaces, DeveloperCredentials: &integrationCredentialProvider{credential: "developer-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "installation-token"}})
	if err != nil {
		t.Fatal(err)
	}
	observation, err := reconciler.Reconcile(ctx, agentturn.OutcomeReconciliation{
		Lease: retryLease, Delivery: liveResultDelivery(t, database, ctx, retryLease), Execution: retryExecution, PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed},
		RepositoryCredential: "developer-token", Capture: capture,
	})
	if err != nil {
		t.Fatal(err)
	}
	if observation.Outcome != workflow.TurnOutcomeChangeProposalReady || observation.Completion.Status != store.AgentTurnSucceeded ||
		observation.ChangeProposal == nil || observation.ChangeProposal.HeadSHA != finalHead || github.getCallCount() != 2 {
		t.Fatalf("fresh replay outcome = %#v, GitHub gets %d", observation, github.getCallCount())
	}
	settled, err := settleLiveTurn(t, database, ctx, retryLease, observation)
	if err != nil || settled.ChangeProposalID == "" || settled.State != workflow.StateReviewing {
		t.Fatalf("ancestor publication association = %#v, %v", settled, err)
	}

}

func TestGatewayMalformedAncestorReplayFailsClosedWithoutLedgerEvidence(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	fixture := seedAgentSession(t, pool, 96)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const head = "3123456789abcdef0123456789abcdef01234567"

	root, rootLease, rootExecution := acquireReplayGatewayTurn(t, database, pool, fixture, store.AgentTurn{}, "malformed-root")
	spec := store.MutationSpec{
		OperationID: "malformed-publish", ToolName: mcp.ToolPublishChanges,
		Request:         json.RawMessage(`{"message":"Publish","operation_id":"malformed-publish"}`),
		ExternalService: "git", ExternalResourceID: fmt.Sprintf("%d:%s", rootExecution.Repository.ID, "omnigrex/issue-96"), ExpectedSHA: head,
	}
	mutation, err := database.ReserveMutation(ctx, rootLease, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, rootLease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteMutation(ctx, rootLease, mutation.ID, json.RawMessage(`{"credential":"credential-sentinel"}`)); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, rootLease); err != nil {
		t.Fatal(err)
	}
	if err := database.FinalizeAgentTurn(ctx, rootLease, store.AgentTurnCompletion{Status: store.AgentTurnFailed, LastError: "prompt failed"}); err != nil {
		t.Fatal(err)
	}

	_, retryLease, retryExecution := acquireReplayGatewayTurn(t, database, pool, fixture, root, "malformed-retry")
	publisher := &replayGatewayPublisher{}
	backend, err := mcp.NewProductionBackend(mcp.ProductionBackendConfig{
		GitHub: &replayGatewayGitHub{}, Credentials: replayGatewayCredentials{}, Publisher: publisher, Workflow: &replayGatewayWorkflow{},
	})
	if err != nil {
		t.Fatal(err)
	}
	gateway, registration := openReplayGateway(t, database, backend, replayGatewayScope(retryLease, retryExecution, head))
	body := callReplayGatewayTool(t, gateway, registration, mcp.ToolPublishChanges, map[string]any{"operation_id": "malformed-publish", "message": "Publish"}, true)
	if strings.Contains(body, "credential-sentinel") || !strings.Contains(body, "cached mutation replay failed") || publisher.callCount() != 0 {
		t.Fatalf("malformed replay response = %s, publisher calls %d", body, publisher.callCount())
	}
	var replayRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tool_invocation_replays WHERE agent_turn_id = $1`, retryLease.ID).Scan(&replayRows); err != nil {
		t.Fatal(err)
	}
	if replayRows != 0 {
		t.Fatalf("malformed result produced %d replay ledger rows", replayRows)
	}
}

func acquireReplayGatewayTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, fixture agentFixture, retryOf store.AgentTurn, owner string) (store.AgentTurn, store.AgentTurnLease, store.AgentTurnExecutionContext) {
	t.Helper()
	spec := fixture.turnSpec()
	if retryOf.ID != "" {
		spec.Purpose = workflow.TurnPurposeRetry
		spec.RetryOfTurnID = retryOf.ID
	}
	turn, err := prepareFixtureAgentTurn(t, database, pool, context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, context.Background(), agentTurnExecutionJob(t, pool, context.Background(), turn), turn.ControlRevision, owner, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	execution, err := database.GetAgentTurnExecutionContext(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.OpenMutationAdmission(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	return turn, lease, execution
}

func replayGatewayScope(lease store.AgentTurnLease, execution store.AgentTurnExecutionContext, head string) legacyworkflow.Scope {
	return legacyworkflow.Scope{
		Lease: lease, WorkflowID: execution.WorkflowID, Role: workflow.RoleDeveloper,
		Repository: mcp.RepositoryScope{ID: execution.Repository.ID, Owner: execution.Repository.Owner, Name: execution.Repository.Name},
		Issue:      mcp.IssueScope{ID: execution.Issue.ID, Number: execution.Issue.Number},
		Branch:     "omnigrex/issue-" + fmt.Sprint(execution.Issue.Number), DefaultBranch: "main", HeadSHA: head,
		ExpiresAt: lease.LeaseExpiresAt.Add(-time.Second),
	}
}

// builtinRoleGrant compiles the explicit legacy grant the launcher registers:
// every tool in the scope Role's built-in Role Policy. These harnesses stand
// in for the launcher, so they supply the grant rather than rely on the
// gateway, which never expands an empty grant.
func builtinRoleGrant(t *testing.T, roleID workflow.Role) []string {
	t.Helper()
	policy, ok := role.BuiltinPolicyCatalog().Lookup(roleID)
	if !ok {
		t.Fatalf("built-in Role Policy %s missing", roleID)
	}
	return slices.Clone(policy.MCPTools)
}

func openReplayGateway(t *testing.T, database *store.Store, backend *mcp.ProductionBackend, scope legacyworkflow.Scope) (*mcp.Gateway, mcp.Registration) {
	t.Helper()
	return openLegacyGateway(t, database, backend, mcp.Config{
		Now: func() time.Time { return scope.Lease.CreatedAt.Add(time.Millisecond) }, MutationFenceCheckInterval: time.Hour,
		Random: bytes.NewReader(bytes.Repeat([]byte{byte(scope.Lease.ExecutionEpoch + 32)}, 64)),
	}, scope)
}

// openLegacyGateway composes the legacy Workflow tools over backend, binds the
// Turn's PostgreSQL ledger through the legacy registration path, and opens an
// initialized registration for the scope Role's built-in grant.
func openLegacyGateway(t *testing.T, database legacyworkflow.Store, backend mcp.Backend, config mcp.Config, scope legacyworkflow.Scope) (*mcp.Gateway, mcp.Registration) {
	t.Helper()
	scope.AllowedTools = builtinRoleGrant(t, scope.Role)
	var channel clarification.Channel = unavailableChannel{}
	if production, ok := backend.(*mcp.ProductionBackend); ok {
		channel = production
	}
	capabilities, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: backend, Channel: channel})
	if err != nil {
		t.Fatal(err)
	}
	config.Capabilities, config.EndpointURL = capabilities, "https://gateway.internal/mcp"
	if releaser, ok := backend.(mcp.TurnReleaser); ok {
		config.TurnReleasers = []mcp.TurnReleaser{releaser}
	}
	gateway, err := mcp.New(config)
	if err != nil {
		t.Fatal(err)
	}
	registrar, err := legacyworkflow.NewRegistrar(legacyworkflow.RegistrarConfig{Gateway: gateway, Store: database, Now: config.Now})
	if err != nil {
		t.Fatal(err)
	}
	registration, err := registrar.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	replayGatewayRPC(t, gateway, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"integration","version":"1"}}}`)
	replayGatewayRPC(t, gateway, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	return gateway, registration
}

// unavailableChannel composes fake GitHub backends that publish no collaboration messages.
type unavailableChannel struct{}

func (unavailableChannel) CollaborationPublisher(mcp.Invocation) collaboration.Publisher { return nil }

func (unavailableChannel) SignCollaborationArguments(mcp.Invocation) (json.RawMessage, error) {
	return nil, mcp.ErrToolDependency
}

func (unavailableChannel) CollaborationPublicationFailure(error) error { return mcp.ErrToolDependency }

func callReplayGatewayTool(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration, name string, arguments map[string]any, wantError bool) string {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": arguments})
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":%s}`, params)
	response := replayGatewayRPC(t, gateway, registration, mcp.ProtocolVersion, body)
	hasError := strings.Contains(response, `"isError":true`)
	if hasError != wantError {
		t.Fatalf("tools/call %s response = %s", name, response)
	}
	return response
}

func replayGatewayRPC(t *testing.T, gateway *mcp.Gateway, registration mcp.Registration, protocol, body string) string {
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

type replayGatewayCredentials struct{}

func (replayGatewayCredentials) DeveloperCredential(context.Context, mcp.RepositoryScope) (string, error) {
	return "developer-token", nil
}

func (replayGatewayCredentials) ReviewerCredential(context.Context, mcp.RepositoryScope) (string, error) {
	return "reviewer-token", nil
}

type replayGatewayPublisher struct {
	mutex   sync.Mutex
	results []workspace.PublicationResult
	calls   []workspace.Publication
}

func (publisher *replayGatewayPublisher) Publish(ctx context.Context, publication workspace.Publication) (workspace.PublicationResult, error) {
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

func (publisher *replayGatewayPublisher) callCount() int {
	publisher.mutex.Lock()
	defer publisher.mutex.Unlock()
	return len(publisher.calls)
}

type replayGatewayWorkflow struct {
	mutex sync.Mutex
	calls int
	last  mcp.RequestReviewMutation
}

func (workflowBackend *replayGatewayWorkflow) RequestReview(ctx context.Context, request mcp.RequestReviewMutation) (json.RawMessage, error) {
	workflowBackend.mutex.Lock()
	defer workflowBackend.mutex.Unlock()
	workflowBackend.calls++
	workflowBackend.last = request
	return mcp.LedgerWorkflowMutations{}.RequestReview(ctx, request)
}

func (workflowBackend *replayGatewayWorkflow) callCount() int {
	workflowBackend.mutex.Lock()
	defer workflowBackend.mutex.Unlock()
	return workflowBackend.calls
}

type replayGatewayGitHub struct {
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

func (github *replayGatewayGitHub) pullRequest() githubapi.PullRequest {
	return githubapi.PullRequest{
		ID: 654, NodeID: "PR_654", Number: 23, State: "open", HTMLURL: "https://github.com/owner/repo/pull/23",
		Title: github.title, Body: github.body,
		Head: githubapi.PullRequestBranch{Ref: github.branch, SHA: github.head, Label: "owner:" + github.branch},
		Base: githubapi.PullRequestBranch{Ref: github.base, SHA: "7123456789abcdef0123456789abcdef01234567", Label: "owner:" + github.base},
	}
}

func (*replayGatewayGitHub) GetIssue(context.Context, string, string, string, int) (githubapi.Issue, error) {
	return githubapi.Issue{}, errors.New("unexpected call")
}
func (github *replayGatewayGitHub) ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return append([]githubapi.IssueComment(nil), github.comments...), nil
}
func (github *replayGatewayGitHub) GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.getCalls++
	return github.pullRequest(), nil
}
func (github *replayGatewayGitHub) ListPullRequests(context.Context, string, string, string, githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return []githubapi.PullRequest{github.pullRequest()}, nil
}
func (*replayGatewayGitHub) ListPullRequestFiles(context.Context, string, string, string, int) ([]githubapi.PullRequestFile, error) {
	return nil, errors.New("unexpected call")
}
func (*replayGatewayGitHub) ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error) {
	return nil, errors.New("unexpected call")
}
func (*replayGatewayGitHub) ListReviewThreads(context.Context, string, string, string, int) ([]githubapi.ReviewThread, error) {
	return nil, errors.New("unexpected call")
}
func (*replayGatewayGitHub) GetCheckRuns(context.Context, string, string, string, string) ([]githubapi.CheckRun, error) {
	return nil, errors.New("unexpected call")
}
func (*replayGatewayGitHub) GetCheckRunDiagnostics(context.Context, string, string, string, int64, string, int64, string) (githubapi.CheckDiagnostics, error) {
	return githubapi.CheckDiagnostics{}, errors.New("unexpected call")
}
func (*replayGatewayGitHub) ListWorkflowRunsForHead(context.Context, string, string, string, string, string, int64) (githubapi.CIRunList, error) {
	return githubapi.CIRunList{}, errors.New("unexpected call")
}
func (*replayGatewayGitHub) GetWorkflowRun(context.Context, string, string, string, int64) (githubapi.CIRun, error) {
	return githubapi.CIRun{}, errors.New("unexpected call")
}
func (*replayGatewayGitHub) GetWorkflowRunDetail(context.Context, string, string, string, int64, int, string, int64, string) (githubapi.CIRunDetail, error) {
	return githubapi.CIRunDetail{}, errors.New("unexpected call")
}
func (*replayGatewayGitHub) GetCIJob(context.Context, string, string, string, int64) (githubapi.CIJob, error) {
	return githubapi.CIJob{}, errors.New("unexpected call")
}
func (*replayGatewayGitHub) GetCIJobLogExcerpt(context.Context, string, string, string, githubapi.JobScope, string, int, int64) (githubapi.CILogExcerpt, error) {
	return githubapi.CILogExcerpt{}, errors.New("unexpected call")
}
func (*replayGatewayGitHub) SearchCIJobLogs(context.Context, string, string, string, githubapi.JobScope, string, int, string, int64) (githubapi.CILogSearchResult, error) {
	return githubapi.CILogSearchResult{}, errors.New("unexpected call")
}
func (github *replayGatewayGitHub) OpenPullRequest(_ context.Context, _, _, _ string, request githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.openCalls++
	github.title = request.Title
	github.body = githubapi.JoinBodyParts(request.Body, fmt.Sprintf("Closes #%d", request.IssueNumber), request.Marker)
	return github.pullRequest(), nil
}
func (*replayGatewayGitHub) CreateIssueComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return githubapi.IssueComment{}, errors.New("unexpected call")
}
func (github *replayGatewayGitHub) CreatePullRequestComment(_ context.Context, _, _, _ string, _ int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	comment := githubapi.IssueComment{ID: int64(700 + len(github.comments)), NodeID: "IC_handoff", HTMLURL: "https://github.com/owner/repo/pull/23#issuecomment-700", Body: githubapi.JoinBodyParts(request.Body, request.Marker)}
	github.comments = append(github.comments, comment)
	return comment, github.commentErr
}
func (*replayGatewayGitHub) SubmitReview(context.Context, string, string, string, int, githubapi.ReviewRequest) (githubapi.Review, error) {
	return githubapi.Review{}, errors.New("unexpected call")
}
func (github *replayGatewayGitHub) openCallCount() int {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return github.openCalls
}
func (github *replayGatewayGitHub) getCallCount() int {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return github.getCalls
}

func TestGatewaySignedReviewerReviewReconcilesToWorkflowOutcome(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const head = "1111111111111111111111111111111111111111"
	_, lease, proposal := prepareOpenSettlementTurn(t, database, pool, ctx, 97, workflow.RoleReviewer, head)
	execution, err := database.GetAgentTurnExecutionContext(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	github := &signedReviewerGitHub{proposal: proposal, head: head}
	backend, err := mcp.NewProductionBackend(mcp.ProductionBackendConfig{
		GitHub: github, Credentials: replayGatewayCredentials{},
		Publisher: &replayGatewayPublisher{}, Workflow: &replayGatewayWorkflow{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := legacyworkflow.Scope{
		Lease: lease, WorkflowID: execution.WorkflowID, Role: workflow.RoleReviewer,
		Repository: mcp.RepositoryScope{ID: execution.Repository.ID, Owner: execution.Repository.Owner, Name: execution.Repository.Name},
		Issue:      mcp.IssueScope{ID: execution.Issue.ID, Number: execution.Issue.Number},
		PullRequest: &mcp.PullRequestScope{
			ID: proposal.PullRequestID, Number: proposal.PullRequestNumber,
		},
		Branch: proposal.HeadRef, DefaultBranch: proposal.BaseRef, HeadSHA: head,
		ExpiresAt: lease.LeaseExpiresAt.Add(-time.Second),
	}
	gateway, registration := openReplayGateway(t, database, backend, scope)
	response := callReplayGatewayTool(t, gateway, registration, mcp.ToolSubmitReview, map[string]any{
		"operation_id": "signed-review-1", "event": "REQUEST_CHANGES", "body": "Needs changes", "comments": []any{},
	}, false)
	if !strings.Contains(response, "CHANGES_REQUESTED") {
		t.Fatalf("submit_review response = %s, want CHANGES_REQUESTED result", response)
	}
	if err := gateway.CloseAndDrain(ctx, registration); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	ledger, err := listLiveTurnMutations(t, database, ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger) != 1 {
		t.Fatalf("reviewer ledger = %#v, want one terminal intent", ledger)
	}
	if !strings.Contains(string(ledger[0].Request), `"signature"`) {
		t.Fatalf("persisted submit_review request is missing server-owned signature: %s", ledger[0].Request)
	}
	if !strings.Contains(string(ledger[0].Request), "_By Omnigrex:") {
		t.Fatalf("persisted signature footer is missing participant identity: %s", ledger[0].Request)
	}
	reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: database, GitHub: github, Workspace: newIntegrationOutcomeWorkspace(t), DeveloperCredentials: &integrationCredentialProvider{credential: "installation-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "installation-token"}})
	if err != nil {
		t.Fatal(err)
	}
	observation, err := reconciler.Reconcile(ctx, agentturn.OutcomeReconciliation{
		Lease: lease, Delivery: liveResultDelivery(t, database, ctx, lease), Execution: execution, PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed},
		RepositoryCredential: "developer-token", ReviewerRepositoryCredential: "reviewer-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if observation.Outcome != workflow.TurnOutcomeChangesRequested || observation.Completion.Status != store.AgentTurnSucceeded ||
		observation.Review == nil || observation.Review.HeadSHA != head ||
		observation.AuthorizedReviewerActorID != 9702 || observation.ChangeProposal == nil {
		t.Fatalf("gateway-signed REQUEST_CHANGES outcome = %#v, want successful CHANGES_REQUESTED settlement", observation)
	}
	settled, err := settleLiveTurn(t, database, ctx, lease, observation)
	if err != nil {
		t.Fatalf("SettleAgentTurn() signed review error = %v", err)
	}
	if settled.State != workflow.StateDeveloping || settled.Reason != workflow.ReasonChangesRequested ||
		settled.TerminalStatus != store.AgentTurnSucceeded || settled.SuccessorJobID == "" {
		t.Fatalf("signed review settlement = %#v, want Developer successor", settled)
	}
	var reviewUsage, infrastructureFailures int
	var successorRole, successorPurpose string
	if err := pool.QueryRow(ctx, `
SELECT COALESCE((attempt.review_usage->>'review')::int, 0), attempt.infrastructure_failures,
       successor.payload->>'role', successor.payload->>'purpose'
FROM workflow_attempts AS attempt
JOIN jobs AS successor ON successor.id = $2
WHERE attempt.id = $1`, execution.Turn.WorkflowAttemptID, settled.SuccessorJobID).Scan(
		&reviewUsage, &infrastructureFailures, &successorRole, &successorPurpose); err != nil {
		t.Fatal(err)
	}
	if reviewUsage != 1 || infrastructureFailures != 0 ||
		successorRole != string(workflow.RoleDeveloper) || successorPurpose != string(workflow.TurnPurposeRequestedChanges) {
		t.Fatalf("signed review successor = review usage %d, infrastructure failures %d, %s/%s",
			reviewUsage, infrastructureFailures, successorRole, successorPurpose)
	}
}

type signedReviewerGitHub struct {
	mutex       sync.Mutex
	proposal    *store.AgentTurnSettlementChangeProposal
	head        string
	submitted   *githubapi.Review
	getCalls    int
	listCalls   int
	submitCalls int
}

func (github *signedReviewerGitHub) pullRequest() githubapi.PullRequest {
	return githubapi.PullRequest{
		ID: github.proposal.PullRequestID, NodeID: github.proposal.PullRequestNodeID,
		Number: int(github.proposal.PullRequestNumber), State: "open",
		HTMLURL: "https://github.com/owner/repo/pull/" + fmt.Sprint(github.proposal.PullRequestNumber),
		Head:    githubapi.PullRequestBranch{Ref: github.proposal.HeadRef, SHA: github.head, Label: "owner:" + github.proposal.HeadRef},
		Base:    githubapi.PullRequestBranch{Ref: github.proposal.BaseRef, SHA: github.proposal.BaseSHA, Label: "owner:" + github.proposal.BaseRef},
	}
}

func (github *signedReviewerGitHub) GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.getCalls++
	return github.pullRequest(), nil
}

func (github *signedReviewerGitHub) ListPullRequestFiles(context.Context, string, string, string, int) ([]githubapi.PullRequestFile, error) {
	return nil, nil
}

func (github *signedReviewerGitHub) SubmitReview(_ context.Context, _, _, _ string, _ int, request githubapi.ReviewRequest) (githubapi.Review, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.submitCalls++
	state := "APPROVED"
	if request.Event == githubapi.ReviewRequestChanges {
		state = "CHANGES_REQUESTED"
	}
	review := githubapi.Review{
		ID: 801, NodeID: "PRR_node", State: state, CommitID: request.CommitID,
		Body: request.Body, User: githubapi.User{ID: 9702},
		HTMLURL: "https://github.test/review/801",
	}
	github.submitted = &review
	return review, nil
}

func (github *signedReviewerGitHub) ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.listCalls++
	if github.submitted == nil {
		return nil, nil
	}
	return []githubapi.Review{*github.submitted}, nil
}

func (*signedReviewerGitHub) GetIssue(context.Context, string, string, string, int) (githubapi.Issue, error) {
	return githubapi.Issue{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error) {
	return nil, errors.New("unexpected call")
}

func (*signedReviewerGitHub) ListPullRequests(context.Context, string, string, string, githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	return nil, errors.New("unexpected call")
}

func (*signedReviewerGitHub) ListReviewThreads(context.Context, string, string, string, int) ([]githubapi.ReviewThread, error) {
	return nil, errors.New("unexpected call")
}

func (*signedReviewerGitHub) GetCheckRuns(context.Context, string, string, string, string) ([]githubapi.CheckRun, error) {
	return nil, errors.New("unexpected call")
}

func (*signedReviewerGitHub) GetCheckRunDiagnostics(context.Context, string, string, string, int64, string, int64, string) (githubapi.CheckDiagnostics, error) {
	return githubapi.CheckDiagnostics{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) ListWorkflowRunsForHead(context.Context, string, string, string, string, string, int64) (githubapi.CIRunList, error) {
	return githubapi.CIRunList{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) GetWorkflowRun(context.Context, string, string, string, int64) (githubapi.CIRun, error) {
	return githubapi.CIRun{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) GetWorkflowRunDetail(context.Context, string, string, string, int64, int, string, int64, string) (githubapi.CIRunDetail, error) {
	return githubapi.CIRunDetail{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) GetCIJob(context.Context, string, string, string, int64) (githubapi.CIJob, error) {
	return githubapi.CIJob{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) GetCIJobLogExcerpt(context.Context, string, string, string, githubapi.JobScope, string, int, int64) (githubapi.CILogExcerpt, error) {
	return githubapi.CILogExcerpt{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) SearchCIJobLogs(context.Context, string, string, string, githubapi.JobScope, string, int, string, int64) (githubapi.CILogSearchResult, error) {
	return githubapi.CILogSearchResult{}, errors.New("unexpected call")
}

func (github *signedReviewerGitHub) OpenPullRequest(context.Context, string, string, string, githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error) {
	return github.pullRequest(), errors.New("unexpected call")
}

func (*signedReviewerGitHub) CreateIssueComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return githubapi.IssueComment{}, errors.New("unexpected call")
}

func (*signedReviewerGitHub) CreatePullRequestComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return githubapi.IssueComment{}, errors.New("unexpected call")
}
