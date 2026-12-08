package legacyworkflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestConfirmPriorReviewerIntentDoesNotSubmitDuplicateGitHubReview(t *testing.T) {
	const sourceID = "10000000-0000-4000-8000-000000000031"
	api := &mcptest.GitHub{ListedReviews: []githubapi.Review{{
		ID: 333, NodeID: "PRR_prior", State: "APPROVED", CommitID: mcptest.HeadSHA,
		User: githubapi.User{ID: 444},
	}}}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	reader := &mcptest.PriorIntentReader{Source: store.MutationReservation{
		ID: sourceID, ToolName: mcp.ToolSubmitReview, OperationID: "original-review",
		Request:         json.RawMessage(`{"operation_id":"original-review","event":"APPROVE","body":"Ready","comments":[]}`),
		Result:          json.RawMessage(`{"review_id":333,"node_id":"PRR_prior","state":"APPROVED","commit_id":"` + mcptest.HeadSHA + `","actor_id":444,"html_url":"https://github.test/review"}`),
		ExternalService: "github", ExternalResourceID: "9123:654", ExpectedSHA: mcptest.HeadSHA,
	}}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: api, Credentials: credentials, Publisher: &mcptest.Publisher{},
		Workflow:     &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	invocation := mcp.Invocation{
		Name: mcp.ToolConfirmPriorTerminalIntent, Class: mcp.MutationTool, Ports: reader,
		Scope: mcptest.Bind(mcptest.ToolScope(workflow.RoleReviewer)), OperationID: "confirm-review",
		Arguments: json.RawMessage(`{"operation_id":"confirm-review","source_invocation_id":"` + sourceID + `"}`),
	}
	result, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation)
	if err != nil || !strings.Contains(string(result), `"source_invocation_id":"`+sourceID+`"`) ||
		api.ReviewCalls != 0 || reader.Calls != 1 || credentials.ReviewerCalls != 1 {
		t.Fatalf("confirm prior review = (%s, %v), submissions %d, source reads %d, Reviewer credentials %d",
			result, err, api.ReviewCalls, reader.Calls, credentials.ReviewerCalls)
	}
	api.CurrentHead = strings.Repeat("f", 40)
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolPrecondition) || api.ReviewCalls != 0 {
		t.Fatalf("stale prior review confirmation = %v, submissions %d", err, api.ReviewCalls)
	}
	reader.Err = errors.New("database unavailable")
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolDependency) {
		t.Fatalf("unavailable source lookup = %v, want retryable dependency error", err)
	}
	reader.Err = store.ErrMutationOperationConflict
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("definitely unrelated source = %v, want precondition", err)
	}
	reader.Err = nil
	api.CurrentHead = ""
	api.ListedReviews = []githubapi.Review{}
	if result, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); err != nil || !json.Valid(result) || api.ReviewCalls != 0 {
		t.Fatalf("temporarily unlisted source review = (%s, %v), submissions %d", result, err, api.ReviewCalls)
	}
	api.ListedReviews = []githubapi.Review{{
		ID: 333, NodeID: "conflicting-review", State: "APPROVED", CommitID: mcptest.HeadSHA,
		User: githubapi.User{ID: 444},
	}}
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolPrecondition) || api.ReviewCalls != 0 {
		t.Fatalf("conflicting listed review = %v, submissions %d", err, api.ReviewCalls)
	}
}

func TestConfirmPriorDeveloperIntentUsesVerifiedSourcePRWithoutNewTurnPRScope(t *testing.T) {
	const sourceID = "10000000-0000-4000-8000-000000000032"
	api := &mcptest.GitHub{}
	reader := &mcptest.PriorIntentReader{Source: store.MutationReservation{
		ID: sourceID, ToolName: mcp.ToolRequestReview, OperationID: "original-handoff",
		Request:         json.RawMessage(`{"operation_id":"original-handoff","summary":"Ready"}`),
		Result:          json.RawMessage(`{"outcome":"REVIEW_REQUESTED","pull_request_id":654,"pull_request_number":23,"head_sha":"` + mcptest.HeadSHA + `"}`),
		ExternalService: "omnigrex", ExternalResourceID: "9123:omnigrex/issue-12", ExpectedSHA: mcptest.HeadSHA,
	}}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: api, Credentials: credentials, Publisher: &mcptest.Publisher{},
		Workflow:     &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(workflow.RoleDeveloper)
	scope.PullRequest = nil // The retry's scope need not inherit the old PR binding.
	invocation := mcp.Invocation{
		Name: mcp.ToolConfirmPriorTerminalIntent, Class: mcp.MutationTool, Ports: reader,
		Scope: mcptest.Bind(scope), OperationID: "confirm-developer",
		Arguments: json.RawMessage(`{"operation_id":"confirm-developer","source_invocation_id":"` + sourceID + `"}`),
	}
	if result, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); err != nil || !json.Valid(result) ||
		credentials.DeveloperCalls != 1 || api.ReviewCalls != 0 {
		t.Fatalf("confirm original Developer PR = (%s, %v), credentials %d, reviews %d",
			result, err, credentials.DeveloperCalls, api.ReviewCalls)
	}
	reader.Source.Result = json.RawMessage(`{"outcome":"REVIEW_REQUESTED","pull_request_id":655,"pull_request_number":23,"head_sha":"` + mcptest.HeadSHA + `"}`)
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("wrong original PR identity confirmation error = %v", err)
	}
}
