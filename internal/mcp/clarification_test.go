package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// Authority binds the fake to its test Turn as registration-bound ports.
func (*clarificationLedger) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (f *clarificationLedger) HasPendingHumanInput(context.Context, string, string) (bool, error) {
	return false, nil
}

type clarificationLedger struct {
	resolutionOperation string
	round               collaboration.Round
	limit               int
	published           bool
	source              collaboration.Source
}

func (f *clarificationLedger) RequestClarification(_ context.Context, id string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	if f.limit > 0 && len(questions) > f.limit {
		return collaboration.Round{}, &collaboration.RequestValidationError{Code: "question_limit_exceeded"}
	}
	round := collaboration.Round{Reference: "R1", ParticipantID: reconciliationContext().Turn.AgentParticipantID, TurnID: reconciliationContext().Turn.ID, ID: "R" + id, Questions: questions}
	if preflight != nil {
		if err := preflight(round); err != nil {
			return collaboration.Round{}, err
		}
	}
	f.round = round
	return f.round, nil
}
func (f *clarificationLedger) ConfirmClarificationPublication(_ context.Context, _, id string, source collaboration.Source) error {
	if id != f.round.ID || source.ID == "" {
		panic("incorrect publication correlation")
	}
	f.published = true
	f.source = source
	return nil
}
func (f *clarificationLedger) GetClarificationRound(context.Context, string, string) (collaboration.Round, error) {
	return f.round, nil
}
func (f *clarificationLedger) ResolveClarification(_ context.Context, operation, _ string, _ []collaboration.Resolution) error {
	f.resolutionOperation = operation
	return nil
}
func TestSignedClarificationPublishesBeforeReturningWaiting(t *testing.T) {
	for _, role := range []workflow.Role{workflow.RoleDeveloper, workflow.RoleReviewer} {
		t.Run(string(role), func(t *testing.T) {
			ledger := &clarificationLedger{}
			api := &backendGitHub{}
			backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: api, Credentials: &backendCredentials{developer: "developer-secret"}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}}, ledger)
			if err != nil {
				t.Fatal(err)
			}
			result, err := backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: productionToolScope(role), OperationID: reconciliationMutationID, Arguments: json.RawMessage(`{"operation_id":"ask1","questions":[{"id":"Q1","body":"Which compatibility policy?"}],"signature":"persisted-signature"}`)})
			if err != nil {
				t.Fatal(err)
			}
			if !ledger.published || !strings.Contains(string(result), "CLARIFICATION_WAIT") || !strings.Contains(api.issueCommentRequest.Body, "persisted-signature") || !strings.Contains(api.issueCommentRequest.Body, ledger.round.Reference) {
				t.Fatalf("publication=%+v result=%s", api.issueCommentRequest, result)
			}
		})
	}
}

type clarificationLostGitHub struct {
	*backendGitHub
	posted githubapi.IssueComment
	posts  int
	tamper bool
}

func (f *clarificationLostGitHub) CreateIssueComment(_ context.Context, _ string, _, _ string, _ int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	f.posts++
	f.posted = githubapi.IssueComment{ID: 701, NodeID: "IC_701", HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-701", Body: githubapi.JoinBodyParts(request.Body, request.Marker)}
	return githubapi.IssueComment{}, context.DeadlineExceeded
}
func (f *clarificationLostGitHub) ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error) {
	comment := f.posted
	if f.tamper {
		comment.Body += " changed"
	}
	return []githubapi.IssueComment{comment}, nil
}
func TestClarificationLostPublicationResponseReconcilesWithoutAnotherPost(t *testing.T) {
	ledger := &clarificationLedger{}
	api := &clarificationLostGitHub{backendGitHub: &backendGitHub{}}
	credentials := &backendCredentials{developer: "developer-secret"}
	backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: api, Credentials: credentials, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	request := json.RawMessage(`{"operation_id":"ask1","questions":[{"id":"Q1","body":"Which policy?"}],"signature":"persisted-signature"}`)
	_, err = backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: productionToolScope(workflow.RoleDeveloper), OperationID: reconciliationMutationID, Arguments: request})
	if !mcp.IsOutcomeUnknown(err) || ledger.published {
		t.Fatalf("uncertain publication acted delivered: %t %v", ledger.published, err)
	}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: api, Credentials: credentials, Publications: &reconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	mutation := reconciliationMutation(mcp.ToolRequestClarification, string(request))
	mutation.ExternalResourceID = "9123:456"
	api.tamper = true
	result, err := reconciler.Reconcile(context.Background(), reconciliationContext(), mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved || ledger.published {
		t.Fatalf("changed question was accepted: %+v %v", result, err)
	}
	api.tamper = false
	result, err = reconciler.Reconcile(context.Background(), reconciliationContext(), mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound || !ledger.published || api.posts != 1 || !strings.Contains(string(result.Outcome.Result), ledger.round.ID) {
		t.Fatalf("recovery=%+v %v posts=%d", result, err, api.posts)
	}
}

type alternateClarificationPublisher struct {
	source collaboration.Source
	posts  int
}

func (p *alternateClarificationPublisher) Validate(collaboration.PublicationMessage) error {
	return nil
}
func (p *alternateClarificationPublisher) Publish(context.Context, collaboration.PublicationMessage) (collaboration.Source, error) {
	p.posts++
	p.source = collaboration.Source{Channel: "web", ID: "question-view"}
	return p.source, nil
}
func (p *alternateClarificationPublisher) Reconcile(context.Context, collaboration.PublicationMessage) (collaboration.Source, bool, error) {
	return p.source, true, nil
}
func TestClarificationMCPUsesAlternatePublisherForExecutionAndRecovery(t *testing.T) {
	ledger := &clarificationLedger{}
	publisher := &alternateClarificationPublisher{}
	// These are required by other backend tools, but must not be used by clarification.
	api := &backendGitHub{}
	backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: api, Credentials: &backendCredentials{}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}, ClarificationPublisher: publisher}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	request := json.RawMessage(`{"operation_id":"ask1","questions":[{"id":"Q1","body":"Policy?"}]}`)
	_, err = backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: productionToolScope(workflow.RoleDeveloper), OperationID: reconciliationMutationID, Arguments: request})
	if err != nil || !ledger.published || ledger.source.Channel != "web" || api.issueCommentRequest.Body != "" {
		t.Fatal("alternate delivery touched GitHub", err)
	}
	ledger.published = false
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: api, Credentials: &backendCredentials{}, Publications: &reconciliationPublications{}, Clarifications: ledger, ClarificationPublisher: publisher})
	if err != nil {
		t.Fatal(err)
	}
	result, err := reconciler.Reconcile(context.Background(), reconciliationContext(), reconciliationMutation(mcp.ToolRequestClarification, string(request)))
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound || !ledger.published || publisher.posts != 1 {
		t.Fatal(result, err)
	}
}

func (f *clarificationLedger) GetCollaborationRecord(_ context.Context, _, _, _, collection string, index, offset int) (collaboration.RecordPage, error) {
	if collection != "human_input" || index != 1 || offset != 4096 {
		return collaboration.RecordPage{}, collaboration.ErrInvalid
	}
	return collaboration.RecordPage{Content: "second record, second chunk", Index: index, Total: 2}, nil
}
func TestCollaborationReadAdmitsNonzeroRecordAndChunkOffsets(t *testing.T) {
	backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}}, &clarificationLedger{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolGetCollaborationRecord, Class: mcp.ReadTool, Scope: productionToolScope(workflow.RoleDeveloper), Arguments: json.RawMessage(`{"collection":"human_input","index":1,"offset":4096}`)})
	if err != nil || !strings.Contains(string(result), "second record, second chunk") {
		t.Fatalf("pagination rejected: %s %v", result, err)
	}
}

func TestResolutionReconciliationMatchesIntentWithOrchestratorCoverage(t *testing.T) {
	resolution := collaboration.Resolution{QuestionID: "Q1", ResponseIDs: []string{"A3"}, Explanation: "The explicit correction governs"}
	actual := resolution
	actual.ConsideredResponseIDs = []string{"A2", "A3"}
	actual.OriginOperationID = reconciliationMutationID
	ledger := &clarificationLedger{round: collaboration.Round{ID: "R1", ParticipantID: "assignment-1", Resolutions: []collaboration.Resolution{actual}}}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publications: &reconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(map[string]any{"operation_id": "resolve", "round_id": "R1", "resolutions": []collaboration.Resolution{resolution}})
	scope := reconciliationContext()
	mutation := reconciliationMutation("resolve_clarification", string(request))
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = scope.WorkflowID
	result, err := reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
		t.Fatalf("derived coverage prevented exact intent recovery: %+v %v", result, err)
	}
	ledger.round.Resolutions[0].Explanation = "A different interpretation"
	result, err = reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
		t.Fatalf("different interpretation reconciled: %+v %v", result, err)
	}
}

func TestResolutionRecoveryDoesNotBorrowIdenticalHistoricalEffect(t *testing.T) {
	resolution := collaboration.Resolution{QuestionID: "Q1", ResponseIDs: []string{"A2"}, Explanation: "The explicit correction governs"}
	ledger := &clarificationLedger{round: collaboration.Round{ID: "R1", ParticipantID: "assignment-1", Resolutions: []collaboration.Resolution{resolution}}}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publications: &reconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(map[string]any{"operation_id": "cancelled-new-operation", "round_id": "R1", "resolutions": []collaboration.Resolution{resolution}})
	scope := reconciliationContext()
	mutation := reconciliationMutation("resolve_clarification", string(request))
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = scope.WorkflowID
	for _, origin := range []string{"", "00000000-0000-4000-8000-000000000111"} {
		ledger.round.Resolutions[0].OriginOperationID = origin
		result, err := reconciler.Reconcile(context.Background(), scope, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
			t.Fatalf("new operation with no effect borrowed historical origin %q: %+v %v", origin, result, err)
		}
	}
}

func TestResolveClarificationForwardsOrchestratorReservationIdentity(t *testing.T) {
	ledger := &clarificationLedger{}
	backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	invocation := mcp.Invocation{Name: mcp.ToolResolveClarification, Class: mcp.MutationTool, Scope: productionToolScope(workflow.RoleDeveloper), OperationID: reconciliationMutationID, Arguments: json.RawMessage(`{"operation_id":"agent-label","round_id":"R1","resolutions":[{"question_id":"Q1","response_ids":["A1"],"explanation":"Explicit interpretation"}]}`)}
	if _, err := backend.Execute(context.Background(), invocation); err != nil {
		t.Fatal(err)
	}
	if ledger.resolutionOperation != reconciliationMutationID {
		t.Fatal("caller label was used instead of durable reservation identity")
	}
	ledger.resolutionOperation = ""
	invocation.Arguments = json.RawMessage(`{"operation_id":"empty","round_id":"R1","resolutions":[]}`)
	if _, err := backend.Execute(context.Background(), invocation); err == nil || ledger.resolutionOperation != "" {
		t.Fatal("empty interpretation batch was admitted")
	}
}

func TestResolutionRecoveryRequiresCompleteScopedBatchProof(t *testing.T) {
	wanted := []collaboration.Resolution{{QuestionID: "Q1", ResponseIDs: []string{"A1"}, Explanation: "First"}, {QuestionID: "Q2", ResponseIDs: []string{"A2"}, Explanation: "Second"}}
	for _, scenario := range []string{"complete", "partial", "other participant", "other round", "different intent"} {
		t.Run(scenario, func(t *testing.T) {
			actual := append([]collaboration.Resolution(nil), wanted...)
			for i := range actual {
				actual[i].OriginOperationID = reconciliationMutationID
			}
			round := collaboration.Round{ID: "R1", ParticipantID: "assignment-1", Resolutions: actual}
			switch scenario {
			case "partial":
				round.Resolutions[1].OriginOperationID = "other"
			case "other participant":
				round.ParticipantID = "other"
			case "other round":
				round.ID = "R2"
			case "different intent":
				round.Resolutions[1].Explanation = "Different"
			}
			ledger := &clarificationLedger{round: round}
			reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publications: &reconciliationPublications{}, Clarifications: ledger})
			if err != nil {
				t.Fatal(err)
			}
			request, _ := json.Marshal(map[string]any{"operation_id": "resolve", "round_id": "R1", "resolutions": wanted})
			scope := reconciliationContext()
			mutation := reconciliationMutation("resolve_clarification", string(request))
			mutation.ExternalService = "omnigrex"
			mutation.ExternalResourceID = scope.WorkflowID
			result, err := reconciler.Reconcile(context.Background(), scope, mutation)
			expected := mcpgithub.ReconciliationUnresolved
			if scenario == "complete" {
				expected = mcpgithub.ReconciliationFound
			}
			if err != nil || result.Disposition != expected {
				t.Fatalf("batch proof = %+v %v; want %s", result, err, expected)
			}
		})
	}
}

func TestPlannerQuestionRoundsAreBoundedBeforePublication(t *testing.T) {
	policies, err := role.NewBuiltinPolicyCatalog([]role.ID{role.Planner})
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{1, 5, 6} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ledger := &clarificationLedger{limit: 5}
			api := &backendGitHub{}
			backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: api, Credentials: &backendCredentials{developer: "developer-secret"}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}, Policies: policies}, ledger)
			if err != nil {
				t.Fatal(err)
			}
			questions := make([]collaboration.Question, count)
			for i := range questions {
				questions[i] = collaboration.Question{ID: fmt.Sprintf("Q%d", i+1), Body: "Which scope boundary should apply?"}
			}
			args, _ := json.Marshal(map[string]any{"operation_id": "ask", "questions": questions, "signature": "persisted-signature"})
			scope := productionToolScope(role.Planner)
			scope.PullRequest = nil
			scope.AgentProfileName, scope.RoleDisplayName = "planner", "Planner"
			result, err := backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: scope, OperationID: reconciliationMutationID, Arguments: args})
			if count > 5 {
				if err != nil || !collaboration.IsRequestRejection(result) || ledger.round.ID != "" || ledger.published {
					t.Fatalf("oversized round admitted: %+v %v", ledger, err)
				}
			} else if err != nil || !ledger.published {
				t.Fatalf("bounded round rejected: %+v %v", ledger, err)
			}
		})
	}
}

func (f *clarificationLedger) SaveCollaborationArtifact(_ context.Context, id string, artifact collaboration.RenderedPublication) error {
	f.round.Artifact = &artifact
	return nil
}

type rejectingResolutionLedger struct {
	clarificationLedger
	calls int
	err   error
}

func (f *rejectingResolutionLedger) ResolveClarification(_ context.Context, _, _ string, resolutions []collaboration.Resolution) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	if len(resolutions[0].ResponseIDs) > 1 {
		return &collaboration.ResolutionValidationError{Code: "response_not_valid_for_question", ResolutionIndex: 1, ResponseIndex: 1}
	}
	return nil
}
func TestResolutionGatewayRejectionReplayAndCorrectedRequest(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	ledger := &rejectingResolutionLedger{}
	backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	durable := &fakeStore{}
	gateway := newTestGateway(t, now, durable, backend)
	scope := validScope(now)
	scope.HeadSHA = productionHeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	initialize(t, gateway, registration)
	call := func(operation, evidence string) string {
		t.Helper()
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, rpcRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"resolve_clarification","arguments":{"operation_id":"`+operation+`","round_id":"R1","resolutions":[{"question_id":"Q2","response_ids":`+evidence+`,"explanation":"human-secret-body"}]}}}`))
		return response.Body.String()
	}
	first := call("bad", `["old","current"]`)
	replay := call("bad", `["old","current"]`)
	if first != replay || strings.Contains(first, `"isError":true`) || !strings.Contains(first, `\"recorded\":false`) || !strings.Contains(first, "response_not_valid_for_question") || strings.Contains(first, "human-secret-body") || ledger.calls != 1 {
		t.Fatalf("rejection/replay = %s / %s calls=%d", first, replay, ledger.calls)
	}
	corrected := call("corrected", `["current"]`)
	if !strings.Contains(corrected, `\"recorded\":true`) || ledger.calls != 2 {
		t.Fatal(corrected, ledger.calls)
	}
	ledger.err = errors.New("dependency credential-secret")
	unknown := call("uncertain", `["current"]`)
	if !strings.Contains(unknown, `"isError":true`) || strings.Contains(unknown, "credential-secret") || strings.Contains(unknown, "not_applied") {
		t.Fatal(unknown)
	}
	ledger.err = mcp.OutcomeUnknown(&collaboration.ResolutionValidationError{Code: "response_not_valid_for_question"})
	wrappedUnknown := call("uncertain-validation", `["current"]`)
	if !strings.Contains(wrappedUnknown, `"isError":true`) || strings.Contains(wrappedUnknown, "not_applied") {
		t.Fatal("uncertainty lost to validation classification", wrappedUnknown)
	}
	_, _, completed, failed, uncertain := durable.mutationCounts()
	if completed != 2 || failed != 0 || uncertain != 2 {
		t.Fatal(completed, failed, uncertain)
	}
}

type durableRejectionLedger struct {
	clarificationLedger
	rejection *collaboration.ResolutionValidationError
}

func (f *durableRejectionLedger) GetResolutionRejection(_ context.Context, _, participant, operation string) (*collaboration.ResolutionValidationError, error) {
	if participant != reconciliationContext().Turn.AgentParticipantID || operation != reconciliationMutationID {
		return nil, nil
	}
	return f.rejection, nil
}
func TestResolutionRecoveryUsesExactDurableRejectionNotHistoryAbsence(t *testing.T) {
	ledger := &durableRejectionLedger{rejection: &collaboration.ResolutionValidationError{Code: "response_not_valid_for_question", ResolutionIndex: 2, ResponseIndex: 1}}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publications: &reconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	mutation := reconciliationMutation(mcp.ToolResolveClarification, `{"operation_id":"resolve-rejection","round_id":"R1","resolutions":[{"question_id":"Q1","response_ids":["A1"],"explanation":"Explicit"}]}`)
	scope := reconciliationContext()
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = scope.WorkflowID
	result, err := reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound || !strings.Contains(string(result.Outcome.Result), `"recorded":false`) || strings.Contains(string(result.Outcome.Result), "origin_operation_id") {
		t.Fatal(result, err)
	}
	ledger.rejection = nil
	result, err = reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
		t.Fatal("absence converted to rejection", result, err)
	}
}

type rejectingRequestLedger struct {
	clarificationLedger
	err error
}

func (f *rejectingRequestLedger) RequestClarification(context.Context, string, []collaboration.Question, func(collaboration.Round) error) (collaboration.Round, error) {
	return collaboration.Round{}, f.err
}

func TestRequestGatewayKeepsUnknownErrorsMasked(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	ledger := &rejectingRequestLedger{}
	backend, err := newLegacyToolBackend(mcpgithub.ProviderConfig{GitHub: &backendGitHub{}, Credentials: &backendCredentials{}, Publisher: &backendPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	durable := &fakeStore{}
	gateway := newTestGateway(t, now, durable, backend)
	scope := validScope(now)
	scope.HeadSHA = productionHeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	initialize(t, gateway, registration)
	for i, cause := range []error{errors.New("dependency credential-secret"), mcp.OutcomeUnknown(&collaboration.RequestValidationError{Code: "duplicate_question", QuestionIndex: 2})} {
		ledger.err = cause
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, rpcRequest(t, registration, mcp.ProtocolVersion, fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"request_clarification","arguments":{"operation_id":"unknown-%d","questions":[{"id":"Q1","body":"Private body?"}]}}}`, i)))
		body := response.Body.String()
		if !strings.Contains(body, `"isError":true`) || strings.Contains(body, "credential-secret") || strings.Contains(body, "not_applied") {
			t.Fatal(body)
		}
	}
	_, _, completed, failed, unknown := durable.mutationCounts()
	if completed != 0 || failed != 0 || unknown != 2 {
		t.Fatal(completed, failed, unknown)
	}
}
