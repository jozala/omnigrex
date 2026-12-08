package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

func TestRequestReviewWaitsForConfirmedCommentPublication(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	api := &handoffGitHub{GitHub: &mcptest.GitHub{}, started: started, release: release}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := mcptest.Direct(t, backend).Execute(ctx, handoffInvocation())
		if err == nil && !strings.Contains(string(result), `"outcome":"REVIEW_REQUESTED"`) {
			err = errors.New("missing successful handoff outcome")
		}
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("publication did not start")
	}
	select {
	case err := <-done:
		t.Fatalf("handoff completed before comment publication: %v", err)
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(api.posted.Body, mcptest.HeadSHA) || !strings.Contains(api.posted.Body, "go test ./...: passed") ||
		!strings.Contains(api.posted.Body, "persisted-signature") || !strings.Contains(api.posted.Body, mcptest.ReconciliationMutationID) {
		t.Fatalf("handoff lacks exact head, evidence, reserved signature, or operation identity: %s", api.posted.Body)
	}
}

func TestRequestReviewLostResponseRequiresExactPublicationEvidence(t *testing.T) {
	api := &handoffGitHub{GitHub: &mcptest.GitHub{}, afterPost: context.DeadlineExceeded}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	invocation := handoffInvocation()
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !mcp.IsOutcomeUnknown(err) {
		t.Fatalf("lost comment response = %v, want uncertain effect", err)
	}
	mutation := mcptest.ReconciliationMutation(mcp.ToolRequestReview, string(invocation.Arguments))
	mutation.OperationID = "handoff-1"
	mutation.Metadata.ExternalResourceID = "9123:" + mcpgithub.TurnScopeOf(invocation.Scope).Branch
	mutation.Metadata.ExpectedSHA = mcptest.HeadSHA
	for _, test := range []struct {
		name     string
		comments []githubapi.IssueComment
		want     mcp.ReconciliationDisposition
	}{
		{"exact published comment", []githubapi.IssueComment{api.posted}, mcp.ReconciliationFound},
		{"PR alone is insufficient", nil, mcp.ReconciliationUnresolved},
		{"duplicate marker", []githubapi.IssueComment{api.posted, api.posted}, mcp.ReconciliationUnresolved},
		{"altered summary", []githubapi.IssueComment{{ID: 702, NodeID: "IC_702", HTMLURL: api.posted.HTMLURL, Body: strings.Replace(api.posted.Body, "passed", "failed", 1)}}, mcp.ReconciliationUnresolved},
	} {
		t.Run(test.name, func(t *testing.T) {
			observations := &mcptest.ReconciliationGitHub{IssueComments: test.comments}
			reconciler := mcptest.NewReconciler(t, observations, &mcptest.ReconciliationPublications{})
			for _, returning := range []bool{false, true} {
				scope := mcptest.ReconciliationContext()
				if returning {
					// The new published head differs from the Turn's starting head.
					scope.Turn.ExpectedHeadSHA = mcptest.AdvancedHeadSHA
				}
				result, err := reconciler.Reconcile(context.Background(), scope, mutation)
				if err != nil || result.Disposition != test.want {
					t.Fatalf("returning=%t: reconciliation = %#v, %v", returning, result, err)
				}
				if test.want == mcp.ReconciliationFound && !strings.Contains(string(result.Result), mcptest.HeadSHA) {
					t.Fatal("recovery lost the published head")
				}
			}
		})
	}
}

func TestRequestReviewRejectedPublicationCannotSucceed(t *testing.T) {
	api := &mcptest.GitHub{MutationErr: &githubapi.PermissionError{APIError: &githubapi.APIError{StatusCode: 403}}}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := mcptest.Direct(t, backend).Execute(context.Background(), handoffInvocation())
	if err == nil || result != nil {
		t.Fatalf("rejected publication returned handoff success: %s, %v", result, err)
	}
}

func TestGetHandoffUsesOnlyTheAuthorizedScope(t *testing.T) {
	reader := &handoffReader{}
	credentials := &mcptest.Credentials{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: credentials, Publisher: &mcptest.Publisher{},
		Workflow: mcpgithub.LedgerWorkflowMutations{}, Handoffs: reader,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []role.ID{role.Developer, role.Reviewer} {
		scope := mcptest.ToolScope(role)
		result, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{Name: mcp.ToolGetHandoff, Scope: mcptest.Bind(scope), Class: mcp.ReadTool, Arguments: json.RawMessage(`{}`)})
		if err != nil || string(result) != "null" || reader.workflow != scope.WorkflowID || reader.repo != scope.Repository.ID || reader.pr != scope.PullRequest.ID || reader.head != scope.HeadSHA {
			t.Fatalf("get_handoff = %s, %v, scope %#v", result, err, reader)
		}
	}
	if credentials.DeveloperCalls != 0 || credentials.ReviewerCalls != 0 {
		t.Fatal("internal handoff read acquired external credentials")
	}
}

func handoffInvocation() mcp.Invocation {
	return mcp.Invocation{
		Name: mcp.ToolRequestReview, Class: mcp.MutationTool, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)),
		OperationID: mcptest.ReconciliationMutationID,
		Arguments:   json.RawMessage(`{"operation_id":"handoff-1","summary":"Fixed the regression. go test ./...: passed","signature":"persisted-signature"}`),
	}
}

type handoffGitHub struct {
	*mcptest.GitHub
	started   chan struct{}
	release   chan struct{}
	afterPost error
	posted    githubapi.IssueComment
}

func (api *handoffGitHub) CreatePullRequestComment(ctx context.Context, credential, owner, repository string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	if api.started != nil {
		close(api.started)
		select {
		case <-api.release:
		case <-ctx.Done():
			return githubapi.IssueComment{}, ctx.Err()
		}
	}
	comment, err := api.GitHub.CreatePullRequestComment(ctx, credential, owner, repository, number, request)
	api.posted = comment
	if api.afterPost != nil {
		return githubapi.IssueComment{}, api.afterPost
	}
	return comment, err
}

type handoffReader struct {
	workflow, head string
	repo, pr       int64
}

func (reader *handoffReader) GetReviewHandoff(_ context.Context, workflow string, repo, pr int64, head string) (*mcpgithub.ReviewHandoff, error) {
	reader.workflow, reader.repo, reader.pr, reader.head = workflow, repo, pr, head
	return nil, nil
}
