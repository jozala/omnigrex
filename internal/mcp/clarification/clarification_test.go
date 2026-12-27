package clarification_test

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
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

// A question round is published once the conversation holds it, whatever state
// GitHub is in (UI-Q41): the coordinator mirrors it afterwards.
func TestClarificationPublishesInOmnigrexBeforeReturningWaiting(t *testing.T) {
	for _, role := range []role.ID{role.Developer, role.Reviewer} {
		t.Run(string(role), func(t *testing.T) {
			ledger := &mcptest.ClarificationLedger{}
			unavailable := errors.New("GitHub is unavailable")
			backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{MutationErr: unavailable}, Credentials: &mcptest.Credentials{Err: unavailable}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, ledger)
			if err != nil {
				t.Fatal(err)
			}
			result, err := backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: mcptest.Bind(mcptest.ToolScope(role)), OperationID: mcptest.ReconciliationMutationID, Arguments: json.RawMessage(`{"operation_id":"ask1","questions":[{"id":"Q1","body":"Which compatibility policy?"}],"signature":"persisted-signature"}`)})
			if err != nil {
				t.Fatal(err)
			}
			if want := (collaboration.Source{Channel: "omnigrex", ID: ledger.Round.ID}); !ledger.Published || ledger.Source != want || !strings.Contains(string(result), "CLARIFICATION_WAIT") {
				t.Fatalf("published=%t source=%+v result=%s", ledger.Published, ledger.Source, result)
			}
		})
	}
}

// A round whose confirmation was lost is confirmed by recovery, without
// looking for it on GitHub, and by no other Work Item's reservation.
func TestClarificationLostConfirmationReconcilesWithoutGitHub(t *testing.T) {
	ledger := &mcptest.ClarificationLedger{ConfirmErr: errors.New("the store lost the connection")}
	credentials := &mcptest.Credentials{Err: errors.New("GitHub is unavailable")}
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{}, Credentials: credentials, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	request := json.RawMessage(`{"operation_id":"ask1","questions":[{"id":"Q1","body":"Which policy?"}],"signature":"persisted-signature"}`)
	_, err = backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), OperationID: mcptest.ReconciliationMutationID, Arguments: request})
	if !mcp.IsOutcomeUnknown(err) || ledger.Published {
		t.Fatalf("uncertain publication acted delivered: %t %v", ledger.Published, err)
	}
	reconciler, err := mcptest.NewRecoveryReconciler(mcptest.RecoveryReconcilerConfig{GitHub: &mcptest.ReconciliationGitHub{Err: credentials.Err}, Credentials: credentials, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	mutation := mcptest.ReconciliationMutation(mcp.ToolRequestClarification, string(request))
	mutation.Metadata = mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: "workflow-2"}
	if result, err := reconciler.Reconcile(context.Background(), mcptest.ReconciliationContext(), mutation); !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || ledger.Published {
		t.Fatalf("the reservation of another Work Item was accepted: %+v %v", result, err)
	}
	mutation.Metadata.ExternalResourceID = "workflow-1"
	result, err := reconciler.Reconcile(context.Background(), mcptest.ReconciliationContext(), mutation)
	if err != nil || result.Disposition != mcp.ReconciliationFound || !ledger.Published || !strings.Contains(string(result.Result), ledger.Round.ID) {
		t.Fatalf("recovery=%+v %v", result, err)
	}
}

// A lost confirmation is reconciled for a round with an introduction, options, and
// a recommendation as well, also when a question has an empty list of them,
// which the stored round leaves out; another text is another request.
func TestClarificationWithOptionsReconcilesAfterALostConfirmation(t *testing.T) {
	const request = `{"operation_id":"ask1","introduction":"Two choices.","questions":[` +
		`{"id":"Q1","body":"Which policy?","options":[{"id":"keep","label":"Keep it"},{"id":"drop","label":"Drop it"}],"recommended":"keep"},` +
		`{"id":"Q2","body":"Which file?","options":[]}],"signature":"persisted-signature"}`
	ledger := &mcptest.ClarificationLedger{ConfirmErr: errors.New("the store lost the connection")}
	credentials := &mcptest.Credentials{Err: errors.New("GitHub is unavailable")}
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{}, Credentials: credentials, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	_, err = backend.Execute(t.Context(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), OperationID: mcptest.ReconciliationMutationID, Arguments: json.RawMessage(request)})
	if !mcp.IsOutcomeUnknown(err) || ledger.Published || len(ledger.Round.Questions) != 2 {
		t.Fatalf("Execute() error = %v with the round %+v, want it reserved and its confirmation lost", err, ledger.Round)
	}
	// The ledger stores the round as JSON.
	stored, err := json.Marshal(ledger.Round)
	if err != nil {
		t.Fatal(err)
	}
	ledger.Round = collaboration.Round{}
	if err := json.Unmarshal(stored, &ledger.Round); err != nil {
		t.Fatal(err)
	}
	reconciler, err := mcptest.NewRecoveryReconciler(mcptest.RecoveryReconcilerConfig{GitHub: &mcptest.ReconciliationGitHub{Err: credentials.Err}, Credentials: credentials, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	reconcile := func(request string) (mcp.MutationReconciliation, error) {
		mutation := mcptest.ReconciliationMutation(mcp.ToolRequestClarification, request)
		mutation.Metadata = mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: "workflow-1"}
		return reconciler.Reconcile(t.Context(), mcptest.ReconciliationContext(), mutation)
	}
	for _, change := range [][2]string{{"Drop it", "Drop all"}, {`"recommended":"keep"`, `"recommended":"drop"`}, {"Two choices.", "Three choices."}} {
		if result, err := reconcile(strings.Replace(request, change[0], change[1], 1)); !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || ledger.Published {
			t.Errorf("Reconcile() with %s instead of %s = %+v, %v, want it invalid", change[1], change[0], result, err)
		}
	}
	if result, err := reconcile(request); err != nil || result.Disposition != mcp.ReconciliationFound || !ledger.Published {
		t.Errorf("Reconcile() = %+v, %v, want the reserved round found", result, err)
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
	ledger := &mcptest.ClarificationLedger{}
	publisher := &alternateClarificationPublisher{}
	// These are required by other backend tools, but must not be used by clarification.
	api := &mcptest.GitHub{}
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: api, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{}, ClarificationPublisher: publisher, Publications: &mcptest.ReconciliationPublications{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	request := json.RawMessage(`{"operation_id":"ask1","questions":[{"id":"Q1","body":"Policy?"}]}`)
	_, err = backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), OperationID: mcptest.ReconciliationMutationID, Arguments: request})
	if err != nil || !ledger.Published || ledger.Source.Channel != "web" {
		t.Fatal("alternate delivery was not used", ledger.Source, err)
	}
	ledger.Published = false
	reconciler, err := mcptest.NewRecoveryReconciler(mcptest.RecoveryReconcilerConfig{GitHub: api, Credentials: &mcptest.Credentials{}, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger, ClarificationPublisher: publisher})
	if err != nil {
		t.Fatal(err)
	}
	result, err := reconciler.Reconcile(context.Background(), mcptest.ReconciliationContext(), mcptest.ReconciliationMutation(mcp.ToolRequestClarification, string(request)))
	if err != nil || result.Disposition != mcp.ReconciliationFound || !ledger.Published || publisher.posts != 1 {
		t.Fatal(result, err)
	}
}

func TestCollaborationReadAdmitsNonzeroRecordAndChunkOffsets(t *testing.T) {
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, &mcptest.ClarificationLedger{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolGetCollaborationRecord, Class: mcp.ReadTool, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), Arguments: json.RawMessage(`{"collection":"human_input","index":1,"offset":4096}`)})
	if err != nil || !strings.Contains(string(result), "second record, second chunk") {
		t.Fatalf("pagination rejected: %s %v", result, err)
	}
}

func TestResolveClarificationForwardsOrchestratorReservationIdentity(t *testing.T) {
	ledger := &mcptest.ClarificationLedger{}
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	invocation := mcp.Invocation{Name: mcp.ToolResolveClarification, Class: mcp.MutationTool, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), OperationID: mcptest.ReconciliationMutationID, Arguments: json.RawMessage(`{"operation_id":"agent-label","round_id":"R1","resolutions":[{"question_id":"Q1","response_ids":["A1"],"explanation":"Explicit interpretation"}]}`)}
	if _, err := backend.Execute(context.Background(), invocation); err != nil {
		t.Fatal(err)
	}
	if ledger.ResolutionOperation != mcptest.ReconciliationMutationID {
		t.Fatal("caller label was used instead of durable reservation identity")
	}
	ledger.ResolutionOperation = ""
	invocation.Arguments = json.RawMessage(`{"operation_id":"empty","round_id":"R1","resolutions":[]}`)
	if _, err := backend.Execute(context.Background(), invocation); err == nil || ledger.ResolutionOperation != "" {
		t.Fatal("empty interpretation batch was admitted")
	}
}

func TestPlannerQuestionRoundsAreBoundedBeforePublication(t *testing.T) {
	policies := mcptest.Policies()
	for _, count := range []int{1, 5, 6} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ledger := &mcptest.ClarificationLedger{Limit: 5}
			api := &mcptest.GitHub{}
			backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: api, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Policies: policies, Publications: &mcptest.ReconciliationPublications{}}, ledger)
			if err != nil {
				t.Fatal(err)
			}
			questions := make([]collaboration.Question, count)
			for i := range questions {
				questions[i] = collaboration.Question{ID: fmt.Sprintf("Q%d", i+1), Body: "Which scope boundary should apply?"}
			}
			args, _ := json.Marshal(map[string]any{"operation_id": "ask", "questions": questions, "signature": "persisted-signature"})
			scope := mcptest.ToolScope(role.Planner)
			scope.PullRequest = nil
			scope.AgentProfileName, scope.RoleDisplayName = "planner", "Planner"
			result, err := backend.Execute(context.Background(), mcp.Invocation{Name: mcp.ToolRequestClarification, Class: mcp.MutationTool, Scope: mcptest.Bind(scope), OperationID: mcptest.ReconciliationMutationID, Arguments: args})
			if count > 5 {
				if err != nil || !collaboration.IsRequestRejection(result) || ledger.Round.ID != "" || ledger.Published {
					t.Fatalf("oversized round admitted: %+v %v", ledger, err)
				}
			} else if err != nil || !ledger.Published {
				t.Fatalf("bounded round rejected: %+v %v", ledger, err)
			}
		})
	}
}

type rejectingResolutionLedger struct {
	mcptest.ClarificationLedger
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
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	durable := &mcptest.Store{}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	call := func(operation, evidence string) string {
		t.Helper()
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"resolve_clarification","arguments":{"operation_id":"`+operation+`","round_id":"R1","resolutions":[{"question_id":"Q2","response_ids":`+evidence+`,"explanation":"human-secret-body"}]}}}`))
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
	_, _, completed, failed, uncertain := durable.MutationCounts()
	if completed != 2 || failed != 0 || uncertain != 2 {
		t.Fatal(completed, failed, uncertain)
	}
}

type rejectingRequestLedger struct {
	mcptest.ClarificationLedger
	err error
}

func (f *rejectingRequestLedger) RequestClarification(context.Context, string, string, []collaboration.Question, func(collaboration.Round) error) (collaboration.Round, error) {
	return collaboration.Round{}, f.err
}

func TestRequestGatewayKeepsUnknownErrorsMasked(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	ledger := &rejectingRequestLedger{}
	backend, err := mcptest.NewProviderBackend(mcpgithub.ProviderConfig{GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}}, ledger)
	if err != nil {
		t.Fatal(err)
	}
	durable := &mcptest.Store{}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	for i, cause := range []error{errors.New("dependency credential-secret"), mcp.OutcomeUnknown(&collaboration.RequestValidationError{Code: "duplicate_question", QuestionIndex: 2})} {
		ledger.err = cause
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"request_clarification","arguments":{"operation_id":"unknown-%d","questions":[{"id":"Q1","body":"Private body?"}]}}}`, i)))
		body := response.Body.String()
		if !strings.Contains(body, `"isError":true`) || strings.Contains(body, "credential-secret") || strings.Contains(body, "not_applied") {
			t.Fatal(body)
		}
	}
	_, _, completed, failed, unknown := durable.MutationCounts()
	if completed != 0 || failed != 0 || unknown != 2 {
		t.Fatal(completed, failed, unknown)
	}
}
