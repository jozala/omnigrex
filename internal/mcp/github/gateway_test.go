package github_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestReviewThreadReadFailureLogsSafeDiagnosticWithoutDisclosingGitHubError(t *testing.T) {
	const requestID = "A41A:2AF0FB:6AAAD0:6A71D9:6ABC2962"
	for _, test := range []struct {
		name, wantCode, wantStage, wantStatus, wantRequestID string
		err                                                  error
		credentialErr                                        error
		ledgerErr                                            error
	}{
		{
			name: "response validation", wantCode: "github_invalid_response", wantStage: "review_comments_validation", wantRequestID: `,"github_request_id":"` + requestID + `"`,
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewCommentsValidation, RequestID: requestID, Cause: fmt.Errorf("%w: private-review-text", githubapi.ErrInvalidAPIResponse)},
		},
		{
			name: "untrusted validation request ID", wantCode: "github_invalid_response", wantStage: "review_threads_validation",
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsValidation, RequestID: "private-review-text!", Cause: githubapi.ErrInvalidAPIResponse},
		},
		{
			name: "GitHub rejection", wantCode: "github_request_rejected", wantStage: "review_threads_query", wantStatus: `,"github_http_status":403`, wantRequestID: `,"github_request_id":"` + requestID + `"`,
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.APIError{StatusCode: 403, RequestID: requestID, Message: "private-review-text", Path: "/private-path"}},
		},
		{
			name: "GraphQL response errors", wantCode: "github_graphql_errors_or_no_data", wantStage: "review_threads_query",
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: fmt.Errorf("%w: %w: private-review-text", githubapi.ErrInvalidAPIResponse, githubapi.ErrGraphQLQueryFailed)},
		},
		{
			name: "untrusted request ID", wantCode: "github_request_rejected", wantStage: "review_threads_query", wantStatus: `,"github_http_status":403`,
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.APIError{StatusCode: 403, RequestID: "private-review-text!", Message: "private-review-text"}},
		},
		{
			name: "valid-character review text in request ID", wantCode: "github_request_rejected", wantStage: "review_threads_query", wantStatus: `,"github_http_status":403`,
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.APIError{StatusCode: 403, RequestID: "private-review-text", Message: "private-review-text"}},
		},
		{
			name: "GraphQL request ID", wantCode: "github_graphql_errors_or_no_data", wantStage: "review_threads_query", wantRequestID: `,"github_request_id":"` + requestID + `"`,
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.GraphQLQueryError{RequestID: requestID}},
		},
		{
			name: "untrusted GraphQL request ID", wantCode: "github_graphql_errors_or_no_data", wantStage: "review_threads_query",
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.GraphQLQueryError{RequestID: "private-review-text!"}},
		},
		{
			name: "valid-character review text in GraphQL request ID", wantCode: "github_graphql_errors_or_no_data", wantStage: "review_threads_query",
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.GraphQLQueryError{RequestID: "private-review-text"}},
		},
		{
			name: "credential acquisition", wantCode: "credential_unavailable", wantStage: "credential_acquisition",
			credentialErr: errors.New("private-review-text credential error"),
		},
		{
			name: "read and recording failure", wantCode: "github_request_rejected", wantStage: "review_threads_query", wantStatus: `,"github_http_status":403`, wantRequestID: `,"github_request_id":"` + requestID + `"`,
			err:       &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.APIError{StatusCode: 403, RequestID: requestID, Message: "private-review-text"}},
			ledgerErr: errors.New("private-review-text ledger error"),
		},
		{
			name: "redacted server rejection", wantCode: "github_request_rejected", wantStage: "review_threads_query", wantStatus: `,"github_http_status":502`, wantRequestID: `,"github_request_id":"` + requestID + `"`,
			err: &githubapi.ReviewThreadReadError{Stage: githubapi.ReviewThreadsQuery, Cause: &githubapi.TransientError{Cause: &githubapi.APIError{StatusCode: 502, RequestID: requestID, Message: "private-review-text"}}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
			api := &mcptest.GitHub{ReadErr: test.err}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				Policies: mcptest.HandoffPolicies(),
				GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret", Err: test.credentialErr},
				Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
				Publications: &mcptest.ReconciliationPublications{},
			})
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			ledger := &mcptest.RecordingLedger{Err: test.ledgerErr}
			gateway, err := mcptest.NewGateway(mcptest.Config{
				EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.Store{}, Backend: backend, Ledger: ledger,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
				Now:    func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x32}, 32)),
			})
			if err != nil {
				t.Fatal(err)
			}
			scope := mcptest.ValidScope(now)
			scope.HeadSHA = mcptest.HeadSHA
			scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
			registration, err := gateway.Register(scope)
			if err != nil {
				t.Fatal(err)
			}
			mcptest.Initialize(t, gateway, registration)
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":"read-threads","method":"tools/call","params":{"name":"list_review_threads","arguments":{}}}`))
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) || ledger.Count() != 1 || ledger.Records[0].LastError != "read tool failed" {
				t.Fatalf("read result = %d %s, ledger = %#v", response.Code, response.Body.String(), ledger.Records)
			}
			for _, want := range []string{`"msg":"MCP read failed"`, `"workflow_id":"workflow-1"`, `"agent_turn_id":"turn-1"`, `"execution_epoch":4`, `"tool_name":"list_review_threads"`, `"failure_code":"` + test.wantCode + `"`, `"failure_stage":"` + test.wantStage + `"`, test.wantStatus, test.wantRequestID} {
				if want != "" && !strings.Contains(logs.String(), want) {
					t.Errorf("log missing %s: %s", want, logs.String())
				}
			}
			if test.ledgerErr != nil && (!strings.Contains(logs.String(), `"failure_code":"read_recording_failed"`) || strings.Count(logs.String(), `"msg":"MCP read failed"`) != 2) {
				t.Errorf("read and recording diagnostics = %s, want both failures", logs.String())
			}
			if test.credentialErr != nil && len(api.Calls) != 0 {
				t.Errorf("credential failure made GitHub API calls: %#v", api.Calls)
			}
			for _, secret := range []string{"private-review-text", "private-path", "developer-secret", "lease-secret"} {
				if strings.Contains(logs.String()+response.Body.String()+ledger.Records[0].LastError, secret) {
					t.Errorf("failure disclosed %s", secret)
				}
			}
		})
	}
}

func TestScopedPullRequestMismatchLogsReadPreconditionFailure(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies:    mcptest.HandoffPolicies(),
		GitHub:      &mcptest.GitHub{CurrentHead: mcptest.AdvancedHeadSHA},
		Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher:   &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	gateway, err := mcptest.NewGateway(mcptest.Config{
		EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.Store{}, Backend: backend,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
		Now:    func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x32}, 32)),
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":"read-pr","method":"tools/call","params":{"name":"get_pull_request","arguments":{}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) || !strings.Contains(logs.String(), `"failure_code":"read_precondition_failed"`) || strings.Contains(logs.String(), "developer-secret") {
		t.Fatalf("response = %d %s; logs = %s", response.Code, response.Body.String(), logs.String())
	}
}

func TestSameTurnMutationsCanShareCallerOperationIDAndUseLatestPublishedHead(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	firstHead := "1123456789abcdef0123456789abcdef01234567"
	secondHead := "2123456789abcdef0123456789abcdef01234567"
	durable := &mcptest.Store{}
	api := &mcptest.GitHub{OpenHead: secondHead, CurrentHead: secondHead}
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{
		{Head: firstHead, Changed: true},
		{Head: secondHead, Changed: true},
	}}
	production, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies:     mcptest.HandoffPolicies(),
		GitHub:       api,
		Credentials:  &mcptest.Credentials{Developer: "developer-secret"},
		Publisher:    publisher,
		Workflow:     &mcptest.Workflow{RequestReviewResult: json.RawMessage(`{"handoff_id":"review-handoff"}`)},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	gateway := mcptest.NewTestGateway(t, now, durable, production)
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	requests := []string{
		`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"publish-1","message":"First"}}}`,
		`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"shared","message":"Second"}}}`,
		`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"publish-1","message":"First"}}}`,
		`{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"open_pr","arguments":{"operation_id":"shared","title":"Changes","body":"Ready"}}}`,
		`{"jsonrpc":"2.0","id":24,"method":"tools/call","params":{"name":"request_review","arguments":{"operation_id":"shared","summary":"Ready"}}}`,
	}
	for _, body := range requests {
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"isError":true`) {
			t.Fatalf("mutation response = %d %s", response.Code, response.Body.String())
		}
	}

	specs := durable.MutationSpecs()
	if len(specs) != 5 {
		t.Fatalf("mutation reservations = %#v", specs)
	}
	wantHeads := []string{mcptest.HeadSHA, firstHead, mcptest.HeadSHA, secondHead, secondHead}
	for index, want := range wantHeads {
		if specs[index].Metadata.ExpectedSHA != want {
			t.Errorf("reservation %d ExpectedSHA = %q, want %q", index+1, specs[index].Metadata.ExpectedSHA, want)
		}
	}
	durable.Mutex.Lock()
	firstProposed := durable.Mutations["publish_changes\x00publish-1"].ProposedSHA
	secondProposed := durable.Mutations["publish_changes\x00shared"].ProposedSHA
	durable.Mutex.Unlock()
	if firstProposed != firstHead || secondProposed != secondHead {
		t.Fatalf("durable proposed publication tips = (%q, %q), want (%q, %q)", firstProposed, secondProposed, firstHead, secondHead)
	}
	if specs[4].Metadata.ExternalService != "github" || specs[4].Metadata.ExternalResourceID != "9123:omnigrex/issue-12" {
		t.Fatalf("request_review reservation metadata = %#v", specs[4])
	}
	if specs[3].Metadata.ExternalService != "github" || specs[3].Metadata.ExternalResourceID != "9123:omnigrex/issue-12:main" {
		t.Fatalf("open_pr reservation metadata = %#v", specs[3])
	}
	for index, spec := range specs {
		if got, want := strings.Contains(string(spec.Arguments), `"signature"`), spec.ToolName == mcp.ToolRequestReview; got != want {
			t.Errorf("reservation %d (%s) signature present = %t, want %t", index+1, spec.ToolName, got, want)
		}
	}
	wantMarker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: mcptest.MutationID(3)})
	if err != nil {
		t.Fatal(err)
	}
	if api.OpenRequest.Marker != wantMarker || strings.Contains(api.OpenRequest.Marker, "shared") {
		t.Fatalf("open Pull Request marker = %q, want reservation identity only", api.OpenRequest.Marker)
	}
	for index, want := range []string{"First", "Second"} {
		var request struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(specs[index].Arguments, &request); err != nil || request.Message != want {
			t.Fatalf("reserved publication %d audit summary = %q, %v; want %q", index+1, request.Message, err, want)
		}
	}
}

func TestOversizedCommentBodyReturnsExplicitLengthError(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.Store{}
	backend := &mcptest.RecordingBackend{}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	mcptest.Initialize(t, gateway, registration)

	oversized, err := json.Marshal(map[string]string{"operation_id": "too-long", "body": strings.Repeat("x", 70000)})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":30,"method":"tools/call","params":{"name":"comment_on_issue","arguments":%s}}`, oversized)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) ||
		!strings.Contains(response.Body.String(), "exceeds GitHub limit") {
		t.Fatalf("oversized tools/call response = %d %s", response.Code, response.Body.String())
	}
	if backend.Count() != 0 || len(durable.MutationSpecs()) != 0 {
		t.Fatalf("oversized body reached dependencies: backend = %d, reservations = %d", backend.Count(), len(durable.MutationSpecs()))
	}
}

func TestPublicationHeadConflictHasDurableAndSafeDiagnosis(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.Store{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{Err: fmt.Errorf("%w: credential-bearing git output", &workspace.UnexpectedHeadError{
			Expected: mcptest.HeadSHA, Actual: mcptest.AdvancedHeadSHA, Branch: "refs/heads/omnigrex/issue-12",
		})},
		Workflow:     &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	gateway, err := mcptest.NewGateway(mcptest.Config{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: func() time.Time { return now },
		Random: bytes.NewReader(bytes.Repeat([]byte{0x21}, 32)),
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"publish-conflict","message":"Publish"}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "publication remote head mismatch") ||
		!strings.Contains(response.Body.String(), mcptest.HeadSHA) || !strings.Contains(response.Body.String(), mcptest.AdvancedHeadSHA) ||
		!strings.Contains(durable.FailureReason(), "publication_remote_head_mismatch") ||
		!strings.Contains(durable.FailureReason(), "expected_sha="+mcptest.HeadSHA) ||
		!strings.Contains(durable.FailureReason(), "observed_sha="+mcptest.AdvancedHeadSHA) ||
		!strings.Contains(logs.String(), `"failure_code":"publication_remote_head_mismatch"`) ||
		!strings.Contains(logs.String(), `"operation_id":"publish-conflict"`) {
		t.Fatalf("publication failure = %s, durable %q, log %s", response.Body, durable.FailureReason(), logs.String())
	}
	if strings.Contains(response.Body.String()+durable.FailureReason()+logs.String(), "credential-bearing") ||
		strings.Contains(response.Body.String()+durable.FailureReason()+logs.String(), "developer-secret") {
		t.Fatal("publication failure exposed backend output or credential")
	}
	replayed := httptest.NewRecorder()
	gateway.ServeHTTP(replayed, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"publish-conflict","message":"Publish"}}}`))
	_, started, _, failed, _ := durable.MutationCounts()
	if !strings.Contains(replayed.Body.String(), "publication remote head mismatch") ||
		!strings.Contains(replayed.Body.String(), "expected_sha="+mcptest.HeadSHA) ||
		!strings.Contains(replayed.Body.String(), "observed_sha="+mcptest.AdvancedHeadSHA) || started != 1 || failed != 1 {
		t.Fatalf("cached publication failure = %s, starts %d, failures %d", replayed.Body, started, failed)
	}
}

func TestGitHubRejectionExposesOnlySafeStatusAndRequestID(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.Store{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies:    mcptest.HandoffPolicies(),
		GitHub:      &mcptest.GitHub{MutationErr: &githubapi.APIError{StatusCode: 422, RequestID: "GH-123", Message: "credential-bearing GitHub detail"}},
		Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher:   &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	gateway, err := mcptest.NewGateway(mcptest.Config{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: func() time.Time { return now },
		Random: bytes.NewReader(bytes.Repeat([]byte{0x22}, 32)),
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"open_pr","arguments":{"operation_id":"open-1","title":"Fix","body":"Ready"}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "GitHub rejected the mutation") ||
		!strings.Contains(response.Body.String(), "http_status=422") || !strings.Contains(response.Body.String(), "GH-123") ||
		!strings.Contains(durable.FailureReason(), "github_request_rejected") ||
		!strings.Contains(durable.FailureReason(), "http_status=422") ||
		!strings.Contains(durable.FailureReason(), "request_id=GH-123") ||
		!strings.Contains(logs.String(), `"github_http_status":422`) || !strings.Contains(logs.String(), `"github_request_id":"GH-123"`) {
		t.Fatalf("GitHub rejection = %s, durable %q, log %s", response.Body, durable.FailureReason(), logs.String())
	}
	if strings.Contains(response.Body.String()+durable.FailureReason()+logs.String(), "credential-bearing") ||
		strings.Contains(response.Body.String()+durable.FailureReason()+logs.String(), "developer-secret") {
		t.Fatal("GitHub rejection exposed raw response or credential")
	}
	replayed := httptest.NewRecorder()
	gateway.ServeHTTP(replayed, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"open_pr","arguments":{"operation_id":"open-1","title":"Fix","body":"Ready"}}}`))
	_, started, _, failed, _ := durable.MutationCounts()
	if !strings.Contains(replayed.Body.String(), "GitHub rejected the mutation") ||
		!strings.Contains(replayed.Body.String(), "http_status=422") || !strings.Contains(replayed.Body.String(), "GH-123") ||
		started != 1 || failed != 1 {
		t.Fatalf("cached GitHub rejection = %s, starts %d, failures %d", replayed.Body, started, failed)
	}
}

func TestReviewHeadObservationFailureRetainsSafeGitHubDiagnostics(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name string
		err  error
		want int
	}{
		{name: "not found", err: &githubapi.APIError{StatusCode: 404, RequestID: "GH-READ-1", Message: "credential-bearing GitHub detail"}, want: 404},
		{name: "permission wrapper", err: &githubapi.PermissionError{APIError: &githubapi.APIError{StatusCode: 403, RequestID: "GH-READ-1", Message: "credential-bearing GitHub detail"}}, want: 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			durable := &mcptest.Store{}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				Policies: mcptest.HandoffPolicies(),
				GitHub:   &mcptest.GitHub{ReadErr: test.err}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
				Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
				Publications: &mcptest.ReconciliationPublications{},
			})
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			gateway, err := mcptest.NewGateway(mcptest.Config{
				EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: func() time.Time { return now },
				Random: bytes.NewReader(bytes.Repeat([]byte{0x23}, 32)),
			})
			if err != nil {
				t.Fatal(err)
			}
			scope := mcptest.ValidScope(now)
			scope.HeadSHA = mcptest.HeadSHA
			scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
			registration, err := gateway.Register(scope)
			if err != nil {
				t.Fatal(err)
			}
			mcptest.Initialize(t, gateway, registration)
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion,
				`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"request_review","arguments":{"operation_id":"review-1","summary":"Ready"}}}`))
			wantStatus := fmt.Sprintf("http_status=%d", test.want)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "could not verify the Pull Request head") ||
				!strings.Contains(response.Body.String(), wantStatus) || !strings.Contains(response.Body.String(), "GH-READ-1") ||
				!strings.Contains(durable.FailureReason(), "github_observation_unavailable") ||
				!strings.Contains(durable.FailureReason(), wantStatus) || !strings.Contains(durable.FailureReason(), "request_id=GH-READ-1") ||
				!strings.Contains(logs.String(), `"github_http_status":`+fmt.Sprint(test.want)) ||
				!strings.Contains(logs.String(), `"github_request_id":"GH-READ-1"`) {
				t.Fatalf("review head read failure = %s, durable %q, log %s", response.Body, durable.FailureReason(), logs.String())
			}
			if strings.Contains(response.Body.String()+durable.FailureReason()+logs.String(), "credential-bearing") ||
				strings.Contains(response.Body.String()+durable.FailureReason()+logs.String(), "developer-secret") {
				t.Fatal("GitHub read failure exposed raw response or credential")
			}
		})
	}
}

func TestPRAbsenceIsRecordedAndRecordingFailureFailsClosed(t *testing.T) {
	for _, failRecording := range []bool{false, true} {
		t.Run(fmt.Sprint(failRecording), func(t *testing.T) {
			now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
			api := &mcptest.GitHub{}
			credentials := &mcptest.Credentials{}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: mcptest.HandoffPolicies(), GitHub: api, Credentials: credentials, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{}, Publications: &mcptest.ReconciliationPublications{}})
			if err != nil {
				t.Fatal(err)
			}
			ledger := &mcptest.RecordingLedger{}
			if failRecording {
				ledger.Err = errors.New("private recording failure")
			}
			gateway, err := mcptest.NewGateway(mcptest.Config{EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.Store{}, Backend: backend, Ledger: ledger, Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x32}, 32))})
			if err != nil {
				t.Fatal(err)
			}
			scope := mcptest.ValidScope(now)
			scope.HeadSHA = mcptest.HeadSHA
			registration, err := gateway.Register(scope)
			if err != nil {
				t.Fatal(err)
			}
			mcptest.Initialize(t, gateway, registration)
			for _, name := range []string{mcp.ToolGetPullRequest, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetHandoff} {
				response := httptest.NewRecorder()
				gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, name)))
				body := response.Body.String()
				if strings.Contains(body, `"isError":true`) != failRecording || !failRecording && !strings.Contains(body, "no_pr_target") {
					t.Fatal(body)
				}
			}
			if ledger.Count() != 4 {
				t.Fatal("missing read records")
			}
			for _, record := range ledger.Records {
				if !(len(record.Result) != 0) || string(record.Result) != `{"status":"no_pr_target"}` {
					t.Fatal(record)
				}
			}
			if credentials.DeveloperCalls != 0 || len(api.Calls) != 0 {
				t.Fatal("unnecessary upstream lookup")
			}
		})
	}
}

func TestMissingPublicationEvidenceNeverBecomesAbsence(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: mcptest.HandoffPolicies(), GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{}, Publications: &mcptest.ReconciliationPublications{}})
	if err != nil {
		t.Fatal(err)
	}
	durable := &mcptest.Store{PublicationErr: errors.New("ledger unavailable")}
	ledger := &mcptest.RecordingLedger{}
	gateway, err := mcptest.NewGateway(mcptest.Config{EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Ledger: ledger, Now: func() time.Time { return now }, Random: bytes.NewReader(bytes.Repeat([]byte{0x32}, 32))})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ValidScope(now)
	scope.HeadSHA = mcptest.HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	for _, name := range []string{mcp.ToolGetPullRequest, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetHandoff} {
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, name)))
		if !strings.Contains(response.Body.String(), `"isError":true`) || strings.Contains(response.Body.String(), "no_pr_target") {
			t.Fatal(response.Body.String())
		}
	}
	for _, record := range ledger.Records {
		if len(record.Result) != 0 {
			t.Fatal("ledger failure recorded as success")
		}
	}
}
