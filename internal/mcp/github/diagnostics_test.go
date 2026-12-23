package github_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

func TestProductionReadDiagnosticsAcrossSanitization(t *testing.T) {
	for _, test := range []struct {
		name, code, stage string
		credentialError   error
		mismatch          bool
	}{
		{"credential cancel", "canceled", "credential_acquisition", context.Canceled, false},
		{"credential deadline", "deadline_exceeded", "credential_acquisition", context.DeadlineExceeded, false},
		{"scoped Pull Request", "read_precondition_failed", "scoped_identity_validation", nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := &diagnosticGitHub{pullRequestID: 999}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: role.BuiltinPolicyCatalog(), GitHub: api,
				Credentials: &mcptest.Credentials{Developer: "credential-sentinel", Err: test.credentialError}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}})
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			gateway, registration := mcptest.DiagnosticGateway(t, backend, &mcptest.Store{}, nil, &logs)
			gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, mcptest.DiagnosticPullRequestCall))
			entries := mcptest.DiagnosticEntries(t, &logs)
			if len(entries) != 1 || entries[0]["failure_code"] != test.code || entries[0]["failure_stage"] != test.stage {
				t.Fatalf("entries=%v", entries)
			}
			if _, ok := entries[0]["github_http_status"]; ok {
				t.Fatalf("unknown status: %v", entries)
			}
			if test.mismatch {
				if entries[0]["failure_reason"] != "identity_mismatch" {
					t.Fatalf("mismatch: %v", entries)
				}
				scope := mcptest.ToolScope(role.Developer)
				scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
				_, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{Name: mcp.ToolGetPullRequest, Class: mcp.ReadTool, Scope: mcptest.Bind(scope), Arguments: json.RawMessage(`{}`)})
				if !errors.Is(err, mcp.ErrToolPrecondition) {
					t.Fatalf("lost precondition: %v", err)
				}
			} else if len(api.Calls) != 0 {
				t.Fatalf("credential failure reached API")
			}
		})
	}
}

func TestSuccessfulGitHubResponseFailureReachesGateway(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-GitHub-Request-Id", "A41A:2AF0FB:6AAAD0:6A71D9:6ABC2962")
		_, _ = io.WriteString(w, `{"data":{"repository":{"id":"R_1","name":"private-sentinel","owner":{"login":"acme"}}}}`)
	}))
	defer server.Close()
	api, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: role.BuiltinPolicyCatalog(), GitHub: scopedPullRequestGitHub{APIClient: api},
		Credentials: &mcptest.Credentials{Developer: "credential-sentinel"}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	gateway, registration := mcptest.DiagnosticGateway(t, backend, &mcptest.Store{}, nil, &logs)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // The fixture backend below still returns its actual independent validation failure.
	_, failure := api.ListReviewThreads(context.Background(), "credential-sentinel", "acme", "widgets", 23)
	if failure == nil {
		t.Fatal("expected fixture failure")
	}
	request := mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, strings.Replace(mcptest.DiagnosticPullRequestCall, mcp.ToolGetPullRequest, mcp.ToolListReviewThreads, 1))
	gateway.ServeHTTP(httptest.NewRecorder(), request)
	entries := mcptest.DiagnosticEntries(t, &logs)
	if len(entries) != 1 || entries[0]["failure_code"] != "github_invalid_response" || entries[0]["github_http_status"] != float64(200) || entries[0]["failure_reason"] != "identity_mismatch" || entries[0]["validation_field"] != "repository.name" {
		t.Fatalf("entries=%v", entries)
	}
	// A canceled request context is not evidence that this backend validation error was cancellation.
	logs.Reset()
	stub, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: role.BuiltinPolicyCatalog(), GitHub: &diagnosticGitHub{pullRequestError: failure},
		Credentials: &mcptest.Credentials{Developer: "credential-sentinel"}, Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{}})
	if err != nil {
		t.Fatal(err)
	}
	gateway, registration = mcptest.DiagnosticGateway(t, stub, &mcptest.Store{}, nil, &logs)
	gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, mcptest.DiagnosticPullRequestCall).WithContext(ctx))
	entries = mcptest.DiagnosticEntries(t, &logs)
	if len(entries) != 1 || entries[0]["failure_code"] != "github_invalid_response" {
		t.Fatalf("context replaced actual error: %v", entries)
	}
}

// scopedPullRequestGitHub serves the scoped Pull Request, so the read of its
// review threads reaches the API client.
type scopedPullRequestGitHub struct{ *githubapi.APIClient }

func (scopedPullRequestGitHub) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	return new(mcptest.GitHub).GetPullRequest(ctx, credential, owner, repository, number)
}

type diagnosticGitHub struct {
	mcptest.GitHub
	pullRequestID    int64
	pullRequestError error
}

func (api *diagnosticGitHub) GetPullRequest(_ context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	api.Record(mcp.ToolGetPullRequest, credential, owner, repository, number, "")
	return githubapi.PullRequest{ID: api.pullRequestID, Number: number}, api.pullRequestError
}
