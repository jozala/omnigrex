package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestDeveloperListsOnlyItsFixedConcreteToolSetAfterInitialization(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	gateway := mcptest.NewTestGateway(t, now, durable, mcptest.FakeBackend{})
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	if response.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d, body = %s", response.Code, response.Body.String())
	}
	var payload struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	want := []string{
		"get_collaboration_record", "request_clarification", "assess_human_input", "resolve_clarification",
		"refresh_default_branch",
		"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads", "get_check_runs", "get_handoff",
		"get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs", "search_ci_job_logs",
		"publish_changes", "open_pr", "request_review", "comment_on_issue", "comment_on_pull_request", "report_blocked", "confirm_prior_terminal_intent",
	}
	got := make([]string, len(payload.Result.Tools))
	for index, tool := range payload.Result.Tools {
		got[index] = tool.Name
		if tool.Description == "" || tool.InputSchema["type"] != "object" || tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %q has non-concrete metadata: %#v", tool.Name, tool)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Developer tools = %v, want %v", got, want)
	}
	if durable.ValidationCount() != 3 {
		t.Fatalf("ValidateTurnFence calls = %d, want 3", durable.ValidationCount())
	}
}

func TestReadToolCallIsFencedScopedAndRecorded(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"number":12,"title":"Fix it"}`)}
	ledger := &mcptest.RecordingLedger{}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Ledger: ledger,
		Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x31}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":"read-1","method":"tools/call","params":{"name":"get_issue","arguments":{},"_meta":{"progressToken":17,"io.modelcontextprotocol/related-task":{"taskId":"task-1"}}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `\"number\":12`) {
		t.Fatalf("tools/call response = %d %s", response.Code, response.Body.String())
	}
	call := backend.SingleCall(t)
	if call.Name != mcp.ToolGetIssue || call.Class != mcp.ReadTool || mcpgithub.TurnScopeOf(call.Scope).WorkflowID != "workflow-1" ||
		call.Scope.AgentSessionID != "session-1" || call.Scope.ExecutionEpoch != 4 || mcpgithub.TurnScopeOf(call.Scope).Repository.ID != 9123 || mcpgithub.TurnScopeOf(call.Scope).Issue.Number != 12 {
		t.Fatalf("backend invocation = %#v", call)
	}
	if durable.ValidationCount() != 3 || ledger.Count() != 1 || len(ledger.Records[0].Result) == 0 || string(ledger.Records[0].Result) != `{"number":12,"title":"Fix it"}` {
		t.Fatalf("fence calls = %d, read records = %#v", durable.ValidationCount(), ledger.Records)
	}
}

func TestToolCallRejectsInvalidOrUnknownRequestMetadata(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"number":12}`)}
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)

	for _, params := range []string{
		`{"name":"get_issue","arguments":{},"_meta":null}`,
		`{"name":"get_issue","arguments":{},"unexpected":true}`,
	} {
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
			`{"jsonrpc":"2.0","id":"invalid-meta","method":"tools/call","params":`+params+`}`))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-32602`) {
			t.Errorf("tools/call params %s response = %d %s", params, response.Code, response.Body.String())
		}
	}
	if backend.Count() != 0 {
		t.Fatalf("invalid metadata reached backend %d times", backend.Count())
	}
}

func TestReadToolDoesNotReturnDataWhenLedgerRecordingFails(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"number":12,"secret":"dependency-secret"}`)}
	ledger := &mcptest.RecordingLedger{Err: errors.New("database-secret write failed")}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: backend, Ledger: ledger,
		Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x32}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":"read-ledger-failure","method":"tools/call","params":{"name":"get_issue","arguments":{}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) {
		t.Fatalf("tools/call response = %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "dependency-secret") || strings.Contains(response.Body.String(), "database-secret") {
		t.Fatalf("tools/call disclosed dependency data: %s", response.Body.String())
	}
	if backend.Count() != 1 || ledger.Count() != 1 {
		t.Fatalf("backend calls = %d, ledger calls = %d", backend.Count(), ledger.Count())
	}
}

func TestReviewerCannotCallDeveloperMutation(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	scope := mcptest.ValidScope(now)
	scope.Role = workflow.RoleReviewer
	scope.AllowedTools = mcptest.BuiltinRoleGrant(workflow.RoleReviewer)
	scope.Lease.AgentProfileConfig = json.RawMessage(`{"role":"REVIEWER","name":"review-specialist"}`)
	scope.Lease.ChangeProposalID = "proposal-1"
	scope.Lease.ExpectedHeadSHA = scope.HeadSHA
	scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"publish-1","message":"no"}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-32602`) {
		t.Fatalf("forbidden tools/call response = %d %s", response.Code, response.Body.String())
	}
	if durable.ValidationCount() != 3 || backend.Count() != 0 {
		t.Fatalf("forbidden call reached dependencies: fence = %d, backend = %d", durable.ValidationCount(), backend.Count())
	}
}

func TestMutationIsDurablySequencedAndSuccessfulRetryUsesCachedResult(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":42}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"issue-comment-42","body":"Implemented"}}}`

	first := httptest.NewRecorder()
	gateway.ServeHTTP(first, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
	second := httptest.NewRecorder()
	gateway.ServeHTTP(second, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
	if first.Code != http.StatusOK || second.Code != http.StatusOK || first.Body.String() != second.Body.String() || !strings.Contains(first.Body.String(), `\"comment_id\":42`) {
		t.Fatalf("mutation responses = (%d %s) and (%d %s)", first.Code, first.Body.String(), second.Code, second.Body.String())
	}
	if backend.Count() != 1 {
		t.Fatalf("backend calls = %d, want one", backend.Count())
	}
	call := backend.SingleCall(t)
	if call.Class != mcp.MutationTool || call.OperationID != mcptest.MutationID(1) || call.Mutation.ExternalService != "github" || call.Mutation.ExternalResourceID != "9123:456" {
		t.Fatalf("mutation invocation metadata = %#v", call)
	}
	if strings.Contains(call.OperationID, "issue-comment-42") {
		t.Fatalf("artifact operation identity %q contains caller-controlled idempotency key", call.OperationID)
	}
	reserved, started, completed, failed, unknown := durable.MutationCounts()
	if reserved != 2 || started != 1 || completed != 1 || failed != 0 || unknown != 0 {
		t.Fatalf("mutation lifecycle counts = reserve %d, start %d, complete %d, fail %d, unknown %d", reserved, started, completed, failed, unknown)
	}
}

func TestRevocationImmediatelyRejectsTheBearerWithoutDisclosingIt(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, mcptest.FakeBackend{})
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	bearer := registration.Server.Headers[0].Value
	if !gateway.Revoke(registration) {
		t.Fatal("Revoke() = false, want true")
	}

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), bearer) {
		t.Fatalf("revoked response = %d %q", response.Code, response.Body.String())
	}
	if gateway.Revoke(registration) {
		t.Fatal("second Revoke() = true, want false")
	}
}

func TestRevocationReleasesEachGrantExactlyOnceAfterAdmittedCallsDrain(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend := &releasingBackend{
		started: make(chan struct{}), executeRelease: make(chan struct{}), released: make(chan mcp.ToolScope, 1),
	}
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":25,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"release-after-drain","body":"Wait"}}}`
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	<-backend.started
	if !gateway.Revoke(registration) {
		t.Fatal("Revoke() = false, want true")
	}
	select {
	case scope := <-backend.released:
		t.Fatalf("ReleaseTurn(%#v) called before admitted mutation drained", scope)
	case <-time.After(50 * time.Millisecond):
	}

	close(backend.executeRelease)
	select {
	case scope := <-backend.released:
		if scope.AgentParticipantID != "assignment-1" || scope.AgentTurnID != "turn-1" || scope.ExecutionEpoch != 4 {
			t.Fatalf("ReleaseTurn scope = %#v", scope)
		}
	case <-time.After(time.Second):
		t.Fatal("ReleaseTurn was not called after drain")
	}
	<-handlerReturned
	for range 2 {
		if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
			t.Fatalf("CloseAndDrain() retry error = %v", err)
		}
	}
	if gateway.Revoke(registration) {
		t.Fatal("Revoke() after release = true, want false")
	}
	if got := backend.releaseCount(); got != 1 {
		t.Fatalf("ReleaseTurn calls = %d, want 1", got)
	}
}

func TestOverlappingSameSessionRegistrationsStaySerializedAndRetireTheirGate(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &serialBackend{entered: make(chan string, 2), releaseFirst: make(chan struct{})}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	first, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("first Register() error = %v", err)
	}
	secondScope := mcptest.ValidScope(now)
	secondScope.Lease.ID = "turn-2"
	secondScope.Lease.JobLease.AgentTurnID = "turn-2"
	secondScope.Lease.ExecutionEpoch = 5
	secondScope.Lease.JobLease.ExecutionEpoch = 5
	second, err := gateway.Register(secondScope)
	if err != nil {
		t.Fatalf("second Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, first)
	mcptest.Initialize(t, gateway, second)

	call := func(registration mcp.Registration, operationID string, done chan<- struct{}) {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":26,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":%q,"body":"comment"}}}`, operationID)
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		done <- struct{}{}
	}
	done := make(chan struct{}, 2)
	go call(first, "first-registration", done)
	if operationID := <-backend.entered; operationID != mcptest.MutationID(1) {
		t.Fatalf("first backend operation = %q", operationID)
	}
	go call(second, "second-registration", done)
	select {
	case operationID := <-backend.entered:
		t.Fatalf("operation %q entered while first registration was active", operationID)
	case <-time.After(50 * time.Millisecond):
	}

	firstDrained := make(chan error, 1)
	go func() { firstDrained <- gateway.CloseAndDrain(context.Background(), first) }()
	close(backend.releaseFirst)
	if operationID := <-backend.entered; operationID != mcptest.MutationID(2) {
		t.Fatalf("second backend operation = %q", operationID)
	}
	if err := <-firstDrained; err != nil {
		t.Fatalf("first CloseAndDrain() error = %v", err)
	}
	for range 2 {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("serialized mutation did not finish")
		}
	}
	if err := gateway.CloseAndDrain(context.Background(), second); err != nil {
		t.Fatalf("second CloseAndDrain() error = %v", err)
	}
	if got := reflect.ValueOf(gateway).Elem().FieldByName("gates").Len(); got != 0 {
		t.Fatalf("retained session gates = %d, want 0", got)
	}
}

func TestRegistrationChurnReturnsGatewayStateToBaseline(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	const registrationCount = 100
	backend := &releasingBackend{released: make(chan mcp.ToolScope, registrationCount)}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: backend,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	for index := 0; index < registrationCount; index++ {
		scope := mcptest.ValidScope(now)
		scope.Lease.ID = fmt.Sprintf("turn-%d", index)
		scope.Lease.JobLease.AgentTurnID = scope.Lease.ID
		scope.Lease.ExecutionEpoch = int64(index + 1)
		scope.Lease.JobLease.ExecutionEpoch = scope.Lease.ExecutionEpoch
		registration, err := gateway.Register(scope)
		if err != nil {
			t.Fatalf("Register(%d) error = %v", index, err)
		}
		if !gateway.Revoke(registration) {
			t.Fatalf("Revoke(%d) = false", index)
		}
	}
	value := reflect.ValueOf(gateway).Elem()
	if registrations := value.FieldByName("registrations").Len(); registrations != 0 {
		t.Fatalf("retained registrations = %d, want 0", registrations)
	}
	if gates := value.FieldByName("gates").Len(); gates != 0 {
		t.Fatalf("retained session gates = %d, want 0", gates)
	}
	if got := backend.releaseCount(); got != registrationCount {
		t.Fatalf("ReleaseTurn calls = %d, want %d", got, registrationCount)
	}
}

func TestAmbiguousBackendFailureIsMarkedUnknownWithoutExposingItsCause(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{Err: mcp.OutcomeUnknown(errors.New("upstream timeout with bearer super-secret"))}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"report_blocked","arguments":{"operation_id":"blocked-1","reason":"Cannot proceed"}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) || strings.Contains(response.Body.String(), "super-secret") {
		t.Fatalf("ambiguous mutation response = %d %s", response.Code, response.Body.String())
	}
	_, _, completed, failed, unknown := durable.MutationCounts()
	if completed != 0 || failed != 0 || unknown != 1 {
		t.Fatalf("ambiguous mutation states = complete %d, fail %d, unknown %d", completed, failed, unknown)
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v for durable UNKNOWN mutation", err)
	}
}

func TestAmbiguousReservationFailureDrainsUnresolvedWithoutStartingBackend(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{ReserveErr: errors.New("commit acknowledgement database-secret")}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":42}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":27,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"ambiguous-reservation","body":"comment"}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) || strings.Contains(response.Body.String(), "database-secret") {
		t.Fatalf("ambiguous reservation response = %d %s", response.Code, response.Body.String())
	}
	if backend.Count() != 0 {
		t.Fatalf("backend calls = %d, want zero", backend.Count())
	}
	if state := durable.MutationState("ambiguous-reservation"); state != store.MutationReserved {
		t.Fatalf("committed mutation state = %s, want %s", state, store.MutationReserved)
	}
	assertUnresolvedDrain(t, gateway, registration)
}

func TestAdmittedMutationContinuesAfterHTTPRequestCancellation(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{CompletionObserved: make(chan struct{}, 1)}
	backend := &blockingBackend{started: make(chan struct{}), release: make(chan struct{}), contextCanceled: make(chan bool, 1), observedContext: make(chan context.Context, 1)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	propagator := propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	parent := propagator.Extract(context.Background(), propagation.MapCarrier{
		"traceparent": "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01",
		"baggage":     "example=value",
	})
	ctx, cancel := context.WithCancel(parent)
	request := mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"detached-1","body":"Still execute"}}}`).WithContext(ctx)
	handlerReturned := make(chan struct{})
	go func() {
		gateway.ServeHTTP(httptest.NewRecorder(), request)
		close(handlerReturned)
	}()
	<-backend.started
	observed := <-backend.observedContext
	if trace.SpanContextFromContext(observed).TraceID() != trace.SpanContextFromContext(parent).TraceID() || baggage.FromContext(observed).Member("example").Value() != "value" {
		t.Fatal("admitted mutation lost request trace context or baggage")
	}
	cancel()
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("HTTP handler did not stop waiting after cancellation")
	}
	if len(recorder.Ended()) != 0 {
		t.Fatal("mutation span ended with HTTP handler")
	}
	close(backend.release)
	select {
	case canceled := <-backend.contextCanceled:
		if canceled {
			t.Fatal("admitted backend operation inherited HTTP cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("backend operation did not finish")
	}
	select {
	case <-durable.CompletionObserved:
	case <-time.After(time.Second):
		t.Fatal("admitted mutation was not completed durably")
	}
	deadline := time.After(time.Second)
	for len(recorder.Ended()) == 0 {
		select {
		case <-deadline:
			t.Fatal("mutation span never ended")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "mcp.tool.execute" || spans[0].Parent().SpanID() != trace.SpanContextFromContext(parent).SpanID() || spans[0].Status().Code == codes.Error {
		t.Fatalf("incorrect admitted operation span: %v", spans)
	}
}

func TestHTTP200MutationErrorsHaveOperationOutcomes(t *testing.T) {
	for _, test := range []struct {
		name    string
		cause   error
		outcome string
		status  codes.Code
	}{
		{"failure", errors.New("secret-database-error"), "failure", codes.Error},
		{"dependency deadline", context.DeadlineExceeded, "timeout", codes.Error},
		{"lost fence", store.ErrAgentTurnFenceLost, "cancelled", codes.Unset},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })
			now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
			gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{ReserveErr: test.cause}, mcptest.FakeBackend{})
			registration, err := gateway.Register(mcptest.ValidScope(now))
			if err != nil {
				t.Fatal(err)
			}
			mcptest.Initialize(t, gateway, registration)
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":27,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"observed-failure","body":"secret-prompt"}}}`))
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) {
				t.Fatalf("response: %d %s", response.Code, response.Body.String())
			}
			spans := recorder.Ended()
			if len(spans) != 1 || spans[0].Status().Code != test.status {
				t.Fatalf("spans: %v", spans)
			}
			found := false
			for _, attr := range spans[0].Attributes() {
				if string(attr.Key) == "outcome" && attr.Value.AsString() == test.outcome {
					found = true
				}
				if strings.Contains(attr.Value.Emit(), "secret-") {
					t.Fatal("secret leaked into span")
				}
			}
			if !found || len(spans[0].Events()) != 0 {
				t.Fatal("missing bounded outcome or unexpected error event")
			}
		})
	}
}

func TestMutationFenceLossCancelsBackendAndDrainsAsUnresolved(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{UnknownErr: errors.New("unknown database-secret")}
	backend := &cancelingBackend{started: make(chan struct{}), finished: make(chan struct{})}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		MutationFenceCheckInterval: 100 * time.Microsecond,
		Now:                        func() time.Time { return now },
		Random:                     bytes.NewReader(bytes.Repeat([]byte{0x35}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	scope := mcptest.ValidScope(now)
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"fence-loss","body":"Wait"}}}`
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	<-backend.started
	durable.SetValidateError(store.ErrAgentTurnFenceLost)

	select {
	case <-backend.finished:
	case <-time.After(time.Second):
		t.Fatal("lease loss did not cancel the active backend operation")
	}
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("fence-canceled mutation did not finish durable handling")
	}
	if !strings.Contains(response.Body.String(), "mutation durable state is unresolved") || strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("fence-canceled mutation response = %d %s", response.Code, response.Body.String())
	}
	validations := durable.ValidationLeasesSnapshot()
	if len(validations) < 5 || !reflect.DeepEqual(validations[len(validations)-1], scope.Lease) {
		t.Fatal("watcher did not validate the exact registered lease")
	}
	_, _, _, _, unknown := durable.MutationCounts()
	if unknown != 1 {
		t.Fatalf("MarkMutationUnknown calls = %d, want one", unknown)
	}
	assertUnresolvedDrain(t, gateway, registration)
}

func TestMutationLifecycleCancellationFinalizesUnknownAndDrains(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	lifecycleValue := &struct{ name string }{"lifecycle-value"}
	lifecycle, cancelLifecycle := context.WithCancel(context.WithValue(context.Background(), mcptest.LifecycleContextKey{}, lifecycleValue))
	durable := &mcptest.LegacyStore{UnknownObserved: make(chan mcptest.MutationContextObservation, 1)}
	backend := &cancelingBackend{started: make(chan struct{}), finished: make(chan struct{})}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		LifecycleContext: lifecycle, MutationFenceCheckInterval: time.Hour, MutationFinalizationTimeout: time.Second,
		Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x36}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"lifecycle-cancel","body":"Wait"}}}`
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	<-backend.started
	cancelLifecycle()
	select {
	case <-backend.finished:
	case <-time.After(time.Second):
		t.Fatal("lifecycle cancellation did not cancel the active backend operation")
	}
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("lifecycle-canceled mutation did not finish durable handling")
	}
	observation := <-durable.UnknownObserved
	if observation.ContextErr != nil || observation.Value != lifecycleValue || !observation.HasDeadline {
		t.Fatalf("UNKNOWN finalization context = error %v, value %#v, deadline %t", observation.ContextErr, observation.Value, observation.HasDeadline)
	}
	_, _, _, _, unknown := durable.MutationCounts()
	if unknown != 1 || durable.MutationState("lifecycle-cancel") != store.MutationUnknown {
		t.Fatalf("UNKNOWN transition = calls %d, state %s", unknown, durable.MutationState("lifecycle-cancel"))
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v", err)
	}
}

func TestMutationOperationDeadlineCancelsBlockedBackendAndPersistsUnknown(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{UnknownObserved: make(chan mcptest.MutationContextObservation, 1)}
	backend := &cancelingBackend{started: make(chan struct{}), finished: make(chan struct{})}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		MutationOperationTimeout: 50 * time.Millisecond, MutationFenceCheckInterval: time.Hour, MutationFinalizationTimeout: time.Second,
		Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x38}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":28,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"operation-deadline","body":"Wait"}}}`
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	select {
	case <-backend.started:
	case <-time.After(time.Second):
		t.Fatal("backend operation did not start")
	}
	select {
	case <-backend.finished:
	case <-time.After(time.Second):
		t.Fatal("operation deadline did not cancel the backend")
	}
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("deadline-canceled mutation did not finish")
	}
	observation := <-durable.UnknownObserved
	if observation.ContextErr != nil || !observation.HasDeadline {
		t.Fatalf("UNKNOWN finalization context = error %v, deadline %t", observation.ContextErr, observation.HasDeadline)
	}
	if state := durable.MutationState("operation-deadline"); state != store.MutationUnknown {
		t.Fatalf("deadline-canceled mutation state = %s, want %s", state, store.MutationUnknown)
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v", err)
	}
}

func TestCloseAndDrainCancelsBlockedMutationAndPersistsUnknown(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{UnknownObserved: make(chan mcptest.MutationContextObservation, 1)}
	backend := &cancelingBackend{started: make(chan struct{}), finished: make(chan struct{})}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		MutationOperationTimeout: time.Hour, MutationFenceCheckInterval: time.Hour, MutationFinalizationTimeout: time.Second,
		Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x39}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":29,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"drain-cancel","body":"Wait"}}}`
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	select {
	case <-backend.started:
	case <-time.After(time.Second):
		t.Fatal("backend operation did not start")
	}

	drainReturned := make(chan error, 1)
	go func() { drainReturned <- gateway.CloseAndDrain(context.Background(), registration) }()
	select {
	case err := <-drainReturned:
		if err != nil {
			t.Fatalf("CloseAndDrain() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("CloseAndDrain() did not cancel and drain the blocked mutation")
	}
	select {
	case <-backend.finished:
	default:
		t.Fatal("CloseAndDrain() returned before the backend observed cancellation")
	}
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("drain-canceled mutation handler did not finish")
	}
	observation := <-durable.UnknownObserved
	if observation.ContextErr != nil || !observation.HasDeadline {
		t.Fatalf("UNKNOWN finalization context = error %v, deadline %t", observation.ContextErr, observation.HasDeadline)
	}
	if state := durable.MutationState("drain-cancel"); state != store.MutationUnknown {
		t.Fatalf("drain-canceled mutation state = %s, want %s", state, store.MutationUnknown)
	}
}

func TestSuccessfulShortMutationStopsFenceWatcher(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":42}`)}
	const interval = 50 * time.Millisecond
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		MutationFenceCheckInterval: interval,
		Now:                        func() time.Time { return now },
		Random:                     bytes.NewReader(bytes.Repeat([]byte{0x37}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	body := `{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"short-success","body":"Done"}}}`
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"isError":true`) {
		t.Fatalf("mutation response = %d %s", response.Code, response.Body.String())
	}
	if got := durable.ValidationCount(); got != 4 {
		t.Fatalf("ValidateTurnFence calls at completion = %d, want 4", got)
	}
	time.Sleep(2 * interval)
	if got := durable.ValidationCount(); got != 4 {
		t.Fatalf("stopped watcher made later ValidateTurnFence calls: %d", got)
	}
}

func TestCloseAndDrainWaitsForNonCooperativeMutationAfterHTTPRequestCancellation(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{UnknownObserved: make(chan mcptest.MutationContextObservation, 1)}
	backend := &blockingBackend{started: make(chan struct{}), release: make(chan struct{}), contextCanceled: make(chan bool, 1)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	requestContext, cancelRequest := context.WithCancel(context.Background())
	request := mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"drain-detached","body":"Still execute"}}}`).WithContext(requestContext)
	handlerReturned := make(chan struct{})
	go func() {
		gateway.ServeHTTP(httptest.NewRecorder(), request)
		close(handlerReturned)
	}()
	<-backend.started
	cancelRequest()
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("HTTP handler did not stop waiting after cancellation")
	}

	drained := make(chan error, 1)
	go func() { drained <- gateway.CloseAndDrain(context.Background(), registration) }()
	select {
	case err := <-drained:
		t.Fatalf("CloseAndDrain() returned before durable completion: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(backend.release)
	select {
	case <-durable.UnknownObserved:
	case <-time.After(time.Second):
		t.Fatal("canceled mutation was not marked UNKNOWN durably")
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("CloseAndDrain() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("CloseAndDrain() did not return after durable UNKNOWN finalization")
	}
	if canceled := <-backend.contextCanceled; !canceled {
		t.Fatal("backend operation did not inherit drain cancellation")
	}
}

func TestCloseAndDrainRejectsPostCloseCallsAndIsIdempotent(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"number":12}`)}
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v", err)
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("second CloseAndDrain() error = %v", err)
	}

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("post-close tools/call response = %d %s", response.Code, response.Body.String())
	}
	if backend.Count() != 0 {
		t.Fatalf("post-close backend calls = %d, want zero", backend.Count())
	}
}

func TestCloseAndDrainTimeoutDoesNotReauthorizeRegistration(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend := &blockingBackend{started: make(chan struct{}), release: make(chan struct{}), contextCanceled: make(chan bool, 1)}
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"timed-drain","body":"Wait"}}}`
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	<-backend.started

	drainContext, cancelDrain := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelDrain()
	if err := gateway.CloseAndDrain(drainContext, registration); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseAndDrain() error = %v, want context.DeadlineExceeded", err)
	}
	assertUnauthorizedCall(t, gateway, registration)

	close(backend.release)
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("admitted mutation did not finish")
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() after completion error = %v", err)
	}
	assertUnauthorizedCall(t, gateway, registration)
}

func TestCloseAndDrainPreventsBackendStartAfterAdmissionClosesDuringReservation(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{
		ReserveStarted: make(chan struct{}), ReleaseReserve: make(chan struct{}),
		UnknownObserved: make(chan mcptest.MutationContextObservation, 1),
	}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":99}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	handlerReturned := make(chan struct{})
	go func() {
		body := `{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"closing-reservation","body":"Wait"}}}`
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		close(handlerReturned)
	}()
	<-durable.ReserveStarted

	drained := make(chan error, 1)
	go func() { drained <- gateway.CloseAndDrain(context.Background(), registration) }()
	select {
	case err := <-drained:
		t.Fatalf("CloseAndDrain() returned while durable reservation was in progress: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(durable.ReleaseReserve)
	select {
	case <-durable.UnknownObserved:
	case <-time.After(time.Second):
		t.Fatal("closed-admission reservation was not marked UNKNOWN")
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("CloseAndDrain() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("CloseAndDrain() did not return after durable UNKNOWN finalization")
	}
	select {
	case <-handlerReturned:
	case <-time.After(time.Second):
		t.Fatal("mutation handler did not return")
	}
	if !strings.Contains(response.Body.String(), `"isError":true`) {
		t.Fatalf("mutation response = %d %s", response.Code, response.Body.String())
	}
	if backend.Count() != 0 {
		t.Fatalf("backend calls after admission closed = %d, want zero", backend.Count())
	}
	reserved, started, completed, failed, unknown := durable.MutationCounts()
	if reserved != 1 || started != 1 || completed != 0 || failed != 0 || unknown != 1 {
		t.Fatalf("mutation lifecycle counts = reserve %d, start %d, complete %d, fail %d, unknown %d", reserved, started, completed, failed, unknown)
	}
}

func TestMutationsAreSerializedPerAgentSession(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &serialBackend{entered: make(chan string, 2), releaseFirst: make(chan struct{})}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	call := func(operationID string, done chan<- struct{}) {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":%q,"body":"comment"}}}`, operationID)
		gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		done <- struct{}{}
	}
	done := make(chan struct{}, 2)
	go call("first", done)
	if operationID := <-backend.entered; operationID != mcptest.MutationID(1) {
		t.Fatalf("first backend operation = %q", operationID)
	}
	go call("second", done)
	select {
	case operationID := <-backend.entered:
		t.Fatalf("operation %q entered while first mutation was active", operationID)
	case <-time.After(100 * time.Millisecond):
	}
	_, started, _, _, _ := durable.MutationCounts()
	if started != 1 {
		t.Fatalf("started mutations before release = %d, want 1", started)
	}
	close(backend.releaseFirst)
	if operationID := <-backend.entered; operationID != mcptest.MutationID(2) {
		t.Fatalf("second backend operation = %q", operationID)
	}
	for range 2 {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("serialized mutation did not finish")
		}
	}
}

func TestEveryListedOperationRevalidatesTheTurnFence(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)
	durable.SetValidateError(store.ErrAgentTurnFenceLost)

	requests := []string{
		`{"jsonrpc":"2.0","id":8,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`,
	}
	for _, body := range requests {
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "lease-secret") {
			t.Fatalf("stale fence response = %d %s", response.Code, response.Body.String())
		}
	}
	if durable.ValidationCount() != 4 || backend.Count() != 0 {
		t.Fatalf("stale fence calls = %d, backend calls = %d", durable.ValidationCount(), backend.Count())
	}
}

func TestTransportRejectsOriginAndInvalidContentNegotiation(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, mcptest.FakeBackend{})
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*http.Request)
		want   int
	}{
		{name: "Origin", mutate: func(request *http.Request) { request.Header.Set("Origin", "https://attacker.example") }, want: http.StatusForbidden},
		{name: "JSON not accepted", mutate: func(request *http.Request) { request.Header.Set("Accept", "application/json;q=0, text/event-stream") }, want: http.StatusNotAcceptable},
		{name: "event stream not accepted", mutate: func(request *http.Request) { request.Header.Set("Accept", "application/json, text/event-stream;q=0.0") }, want: http.StatusNotAcceptable},
		{name: "wrong content type", mutate: func(request *http.Request) { request.Header.Set("Content-Type", "text/plain") }, want: http.StatusUnsupportedMediaType},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
			test.mutate(request)
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d; body = %s", response.Code, test.want, response.Body.String())
			}
		})
	}
}

func TestTransportRejectsOversizedRequests(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
		MaxRequestBytes: 128, Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x44}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	oversized := mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"padding":"`+strings.Repeat("x", 256)+`"}}`)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, oversized)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized request status = %d, body = %s", response.Code, response.Body.String())
	}

}

func TestNewRejectsInvalidMutationFenceCheckInterval(t *testing.T) {
	const maximum = 365 * 24 * time.Hour
	for _, interval := range []time.Duration{-time.Second, time.Nanosecond, maximum + time.Microsecond} {
		_, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
			EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
			MutationFenceCheckInterval: interval,
		})
		if !errors.Is(err, mcp.ErrInvalidConfiguration) {
			t.Errorf("New() interval %s error = %v, want ErrInvalidConfiguration", interval, err)
		}
	}

	for _, interval := range []time.Duration{0, time.Microsecond, maximum} {
		if _, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
			EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
			MutationFenceCheckInterval: interval,
		}); err != nil {
			t.Errorf("New() interval %s error = %v", interval, err)
		}
	}
}

func TestNewRejectsInvalidMutationFinalizationTimeout(t *testing.T) {
	const maximum = 365 * 24 * time.Hour
	for _, timeout := range []time.Duration{-time.Second, time.Nanosecond, maximum + time.Microsecond} {
		_, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
			EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
			MutationFinalizationTimeout: timeout,
		})
		if !errors.Is(err, mcp.ErrInvalidConfiguration) {
			t.Errorf("New() timeout %s error = %v, want ErrInvalidConfiguration", timeout, err)
		}
	}

	for _, timeout := range []time.Duration{0, time.Microsecond, maximum} {
		if _, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
			EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
			MutationFinalizationTimeout: timeout,
		}); err != nil {
			t.Errorf("New() timeout %s error = %v", timeout, err)
		}
	}
}

func TestNewRejectsInvalidMutationOperationTimeout(t *testing.T) {
	const maximum = 365 * 24 * time.Hour
	for _, timeout := range []time.Duration{-time.Second, time.Nanosecond, maximum + time.Microsecond} {
		_, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
			EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
			MutationOperationTimeout: timeout,
		})
		if !errors.Is(err, mcp.ErrInvalidConfiguration) {
			t.Errorf("New() timeout %s error = %v, want ErrInvalidConfiguration", timeout, err)
		}
	}

	for _, timeout := range []time.Duration{0, time.Microsecond, maximum} {
		if _, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
			EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{},
			MutationOperationTimeout: timeout,
		}); err != nil {
			t.Errorf("New() timeout %s error = %v", timeout, err)
		}
	}
}

func TestRegisteredTokenIsAcceptedOnlyBeforeItsExpiry(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		current time.Time
		want    int
	}{
		{name: "before expiry", current: now.Add(30*time.Minute - time.Nanosecond), want: http.StatusOK},
		{name: "at expiry", current: now.Add(30 * time.Minute), want: http.StatusUnauthorized},
		{name: "after expiry", current: now.Add(30*time.Minute + time.Nanosecond), want: http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := now

			durable := &mcptest.LegacyStore{}
			gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
				EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: mcptest.FakeBackend{},
				Now: func() time.Time { return current }, Random: bytes.NewReader(bytes.Repeat([]byte{0x45}, 32)),
			})
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			registration, err := gateway.Register(mcptest.ValidScope(now))
			if err != nil {
				t.Fatalf("Register() error = %v", err)
			}

			current = test.current
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"omnigrex-pi","version":"1.0.4"}}}`))
			if response.Code != test.want {
				t.Fatalf("initialize status = %d, want %d; body = %s", response.Code, test.want, response.Body.String())
			}
			wantValidations := 1
			if test.want == http.StatusUnauthorized {
				wantValidations = 0
			}
			if durable.ValidationCount() != wantValidations {
				t.Fatalf("ValidateTurnFence calls = %d, want %d", durable.ValidationCount(), wantValidations)
			}
		})
	}
}

func TestRenewedRegistrationIsAcceptedPastItsOriginalExpiry(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	current := now
	durable := &mcptest.LegacyStore{}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: mcptest.FakeBackend{},
		Now: func() time.Time { return current }, Random: bytes.NewReader(bytes.Repeat([]byte{0x46}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if !gateway.Renew(registration, now.Add(2*time.Hour)) {
		t.Fatal("Renew() = false, want true")
	}

	current = now.Add(90 * time.Minute)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"omnigrex-pi","version":"1.0.4"}}}`))
	if response.Code != http.StatusOK {
		t.Fatalf("renewed initialize status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestRenewRejectsStaleRegistration(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	gateway := mcptest.NewTestGateway(t, now, &mcptest.LegacyStore{}, mcptest.FakeBackend{})
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if !gateway.Revoke(registration) {
		t.Fatal("Revoke() = false, want true")
	}
	if gateway.Renew(registration, now.Add(2*time.Hour)) {
		t.Fatal("Renew() = true for revoked registration")
	}
}

func TestInitializeRejectsTokenWhenStoreFenceIsStale(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{ValidateErr: errors.New("store-secret stale fence")}
	gateway := mcptest.NewTestGateway(t, now, durable, mcptest.FakeBackend{})
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"omnigrex-pi","version":"1.0.4"}}}`))
	if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "store-secret") {
		t.Fatalf("stale initialize response = %d, body = %s", response.Code, response.Body.String())
	}
	if durable.ValidationCount() != 1 {
		t.Fatalf("ValidateTurnFence calls = %d, want one", durable.ValidationCount())
	}
}

func TestKnownBackendMutationFailureIsDurablyFailed(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	backend := &mcptest.RecordingBackend{Err: errors.New("credential-bearing backend detail")}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"known-failure","body":"comment"}}}`))
	if !strings.Contains(response.Body.String(), `"isError":true`) || strings.Contains(response.Body.String(), "credential-bearing") {
		t.Fatalf("known failure response = %s", response.Body.String())
	}
	_, _, completed, failed, unknown := durable.MutationCounts()
	if completed != 0 || failed != 1 || unknown != 0 {
		t.Fatalf("known failure states = complete %d, fail %d, unknown %d", completed, failed, unknown)
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v for durable failed mutation", err)
	}
}

func TestKnownBackendPreconditionHasDurableFailureCode(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{}
	gateway := mcptest.NewTestGateway(t, now, durable, &mcptest.RecordingBackend{Err: mcp.ErrToolPrecondition})
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"precondition","body":"Update"}}}`))
	if durable.FailureReason() != "tool_precondition_failed" || !strings.Contains(response.Body.String(), "tool precondition failed") {
		t.Fatalf("backend precondition = %q, response %s", durable.FailureReason(), response.Body)
	}
}

func TestCachedFailureNeverReturnsUnrecognizedDurableErrorText(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{Mutations: map[string]store.MutationReservation{
		"comment_on_issue\x00historical": {
			ID: mcptest.MutationID(1), AgentTurnID: "turn-1", ExecutionEpoch: 4,
			OperationID: "historical", ToolName: mcp.ToolCommentOnIssue, State: store.MutationFailed,
			LastError: "github_request_rejected http_status=422 request_id=GH-123 credential-sentinel",
		},
	}}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":1}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"historical","body":"Update"}}}`))
	if !strings.Contains(response.Body.String(), "mutation previously failed") || strings.Contains(response.Body.String(), "credential-sentinel") || backend.Count() != 0 {
		t.Fatalf("unrecognized cached failure response = %s, backend calls %d", response.Body, backend.Count())
	}
}

func TestStartFailureIsUnresolvedWhenFailureTransitionCannotBeRecorded(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{
		StartErr: errors.New("start database-secret"),
		FailErr:  errors.New("fail database-secret"),
	}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":42}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"start-persistence-failure","body":"comment"}}}`))
	if !strings.Contains(response.Body.String(), `mutation durable state is unresolved`) || strings.Contains(response.Body.String(), "database-secret") {
		t.Fatalf("transition failure response = %s", response.Body.String())
	}
	if backend.Count() != 0 {
		t.Fatalf("backend calls = %d, want zero", backend.Count())
	}
	_, _, _, failed, _ := durable.MutationCounts()
	if failed != 1 {
		t.Fatalf("FailMutation calls = %d, want one", failed)
	}
	for call := 1; call <= 2; call++ {
		err := gateway.CloseAndDrain(context.Background(), registration)
		if !errors.Is(err, mcp.ErrMutationDrainUnresolved) || strings.Contains(err.Error(), "database-secret") {
			t.Fatalf("CloseAndDrain() call %d error = %v, want sanitized ErrMutationDrainUnresolved", call, err)
		}
	}
}

func TestAmbiguousMutationReportsUnresolvedDurableStateWhenMarkUnknownFails(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{UnknownErr: errors.New("unknown database-secret")}
	backend := &mcptest.RecordingBackend{Err: mcp.OutcomeUnknown(errors.New("backend-secret timeout"))}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"mark-unknown-failure","body":"comment"}}}`))
	if !strings.Contains(response.Body.String(), `mutation durable state is unresolved`) || strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("MarkMutationUnknown failure response = %s", response.Body.String())
	}
	_, _, _, _, unknown := durable.MutationCounts()
	if unknown != 1 {
		t.Fatalf("MarkMutationUnknown calls = %d, want one", unknown)
	}
	assertUnresolvedDrain(t, gateway, registration)
}

func TestKnownMutationFailureReportsUnresolvedDurableStateWhenFailTransitionFails(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{FailErr: errors.New("fail database-secret")}
	backend := &mcptest.RecordingBackend{Err: errors.New("backend-secret rejection")}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"fail-persistence-failure","body":"comment"}}}`))
	if !strings.Contains(response.Body.String(), `mutation durable state is unresolved`) || strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("FailMutation failure response = %s", response.Body.String())
	}
	_, _, _, failed, _ := durable.MutationCounts()
	if failed != 1 {
		t.Fatalf("FailMutation calls = %d, want one", failed)
	}
	assertUnresolvedDrain(t, gateway, registration)
}

func TestCompletionFailureReportsUnresolvedDurableStateWhenMarkUnknownAlsoFails(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{
		CompleteErr: errors.New("complete database-secret"),
		UnknownErr:  errors.New("unknown database-secret"),
	}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"comment_id":42}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"complete-mark-unknown-failure","body":"comment"}}}`))
	if !strings.Contains(response.Body.String(), `mutation durable state is unresolved`) || strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("completion transition failure response = %s", response.Body.String())
	}
	_, _, completed, _, unknown := durable.MutationCounts()
	if completed != 1 || unknown != 1 {
		t.Fatalf("transition calls = complete %d, unknown %d; want one each", completed, unknown)
	}
	assertUnresolvedDrain(t, gateway, registration)
}

func TestCloseAndDrainAggregatesUnresolvedStatusAcrossAdmittedMutations(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.LegacyStore{FailErr: errors.New("first transition database-secret")}
	backend := &mcptest.RecordingBackend{Err: errors.New("known backend failure")}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	for index := 1; index <= 2; index++ {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"aggregate-%d","body":"comment"}}}`, index, index)
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) {
			t.Fatalf("mutation %d response = %d %s", index, response.Code, response.Body.String())
		}
		if index == 1 {
			durable.SetFailError(nil)
		}
	}

	assertUnresolvedDrain(t, gateway, registration)
}

func TestRegistrationProvidesAuthenticatedPiMCPInitialization(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp",
		Store:       &mcptest.LegacyStore{},
		Backend:     mcptest.FakeBackend{},
		Now:         func() time.Time { return now },
		Random:      bytes.NewReader(bytes.Repeat([]byte{0x5a}, 32)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if registration.Server.Name != "omnigrex" || registration.Server.URL != "https://gateway.internal/mcp" {
		t.Fatalf("MCP server descriptor = %#v", registration.Server)
	}
	if len(registration.Server.Headers) != 1 || registration.Server.Headers[0].Name != "Authorization" || registration.Server.Headers[0].Value == "" {
		t.Fatalf("MCP Authorization header = %#v", registration.Server.Headers)
	}

	request := mcptest.RPCRequest(t, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"omnigrex-pi","version":"1.0.4"}}}`)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, body = %s", response.Code, response.Body.String())
	}
	var payload struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools struct {
					ListChanged bool `json:"listChanged"`
				} `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode initialize response: %v", err)
	}
	if payload.JSONRPC != "2.0" || payload.ID != 1 || payload.Result.ProtocolVersion != "2025-11-25" || payload.Result.ServerInfo.Name != "omnigrex" || payload.Result.Capabilities.Tools.ListChanged {
		t.Fatalf("initialize response = %#v", payload)
	}
}

func assertUnauthorizedCall(t *testing.T, gateway *mcptest.LegacyGateway, registration mcp.Registration) {
	t.Helper()
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("closed registration response = %d %s", response.Code, response.Body.String())
	}
}

func assertUnresolvedDrain(t *testing.T, gateway *mcptest.LegacyGateway, registration mcp.Registration) {
	t.Helper()
	err := gateway.CloseAndDrain(context.Background(), registration)
	if !errors.Is(err, mcp.ErrMutationDrainUnresolved) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("CloseAndDrain() error = %v, want sanitized ErrMutationDrainUnresolved", err)
	}
}

type blockingBackend struct {
	started         chan struct{}
	release         chan struct{}
	contextCanceled chan bool
	observedContext chan context.Context
}

type cancelingBackend struct {
	started  chan struct{}
	finished chan struct{}
}

func (backend *cancelingBackend) Execute(ctx context.Context, _ mcp.Invocation) (json.RawMessage, error) {
	close(backend.started)
	<-ctx.Done()
	close(backend.finished)
	return nil, ctx.Err()
}

func (backend *blockingBackend) Execute(ctx context.Context, _ mcp.Invocation) (json.RawMessage, error) {
	if backend.observedContext != nil {
		backend.observedContext <- ctx
	}
	close(backend.started)
	<-backend.release
	backend.contextCanceled <- ctx.Err() != nil
	return json.RawMessage(`{"comment_id":99}`), nil
}

type serialBackend struct {
	entered      chan string
	releaseFirst chan struct{}
}

type releasingBackend struct {
	mutex          sync.Mutex
	started        chan struct{}
	executeRelease chan struct{}
	released       chan mcp.ToolScope
	releases       int
}

func (backend *releasingBackend) Execute(_ context.Context, _ mcp.Invocation) (json.RawMessage, error) {
	if backend.started != nil {
		close(backend.started)
	}
	if backend.executeRelease != nil {
		<-backend.executeRelease
	}
	return json.RawMessage(`{"comment_id":99}`), nil
}

func (backend *releasingBackend) ReleaseTurn(scope mcp.ToolScope) {
	backend.mutex.Lock()
	backend.releases++
	backend.mutex.Unlock()
	backend.released <- scope
}

func (backend *releasingBackend) releaseCount() int {
	backend.mutex.Lock()
	defer backend.mutex.Unlock()
	return backend.releases
}

func (backend *serialBackend) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	backend.entered <- invocation.OperationID
	if invocation.OperationID == mcptest.MutationID(1) {
		<-backend.releaseFirst
	}
	return json.RawMessage(fmt.Sprintf(`{"operation_id":%q}`, invocation.OperationID)), nil
}
