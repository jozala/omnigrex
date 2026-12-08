//go:build integration

package store_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestGatewayReadsDurablePublishedHeadWithoutRebindingAuthority(t *testing.T) {
	for _, existingPR := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing_PR_%t", existingPR), func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			fixture := seedAgentSession(t, pool, 115)
			turn := acquireGatewayTurn(t, database, pool, fixture, "publication-reads")
			lease := turn.Lease
			const base = "0123456789abcdef0123456789abcdef01234567"
			const first = "1123456789abcdef0123456789abcdef01234567"
			const final = "2123456789abcdef0123456789abcdef01234567"
			publisher := &gatewayPublisher{results: []workspace.PublicationResult{{Head: first, Changed: true}, {Head: final, Changed: true}}}
			api := &publicationReadGitHub{gatewayGitHub: &gatewayGitHub{head: base, branch: "omnigrex/issue-12", base: "main"}}
			handoffs := &publicationHandoffReader{}
			newBackend := func() *mcpgithub.Provider {
				backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: mcptest.HandoffPolicies(), GitHub: api, Credentials: gatewayCredentials{}, Publisher: publisher, Workflow: &gatewayWorkflow{}, Handoffs: handoffs, Publications: &mcptest.ReconciliationPublications{}})
				if err != nil {
					t.Fatal(err)
				}
				return backend
			}
			backend := newBackend()
			scope := fixtureGatewayScope(turn, base)
			if existingPR {
				scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
			}
			gateway, registration := openGateway(t, backend, scope)
			for _, name := range []string{mcp.ToolGetPullRequest, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetHandoff} {
				response := callGatewayTool(t, gateway, registration, name, map[string]any{}, false)
				if !existingPR && !strings.Contains(response, "no_pr_target") {
					t.Fatal(response)
				}
			}
			callGatewayTool(t, gateway, registration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-1"}, false)
			api.head = first
			assertHead := func(name, head string, args map[string]any) {
				t.Helper()
				response := callGatewayTool(t, gateway, registration, name, args, false)
				if !strings.Contains(response, head) {
					t.Fatalf("%s did not identify queried head %s: %s", name, head, response)
				}
			}
			assertHead(mcp.ToolGetCheckRuns, first, map[string]any{})
			if !existingPR {
				callGatewayTool(t, gateway, registration, mcp.ToolOpenPR, map[string]any{"operation_id": "open", "title": "Changes", "body": "Ready"}, false)
			}
			assertHead(mcp.ToolGetPullRequest, first, map[string]any{})
			callGatewayTool(t, gateway, registration, mcp.ToolGetHandoff, map[string]any{}, false)
			if handoffs.head != first || handoffs.pr != 654 || handoffs.repo != scope.Repository.ID || handoffs.owner != fixture.owner.ID {
				t.Fatalf("handoff target: %+v", handoffs)
			}
			// Duplicate mutation delivery must not duplicate read evidence or move its target.
			callGatewayTool(t, gateway, registration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-1"}, false)
			callGatewayTool(t, gateway, registration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish-2"}, false)
			api.head = final
			assertHead(mcp.ToolGetCheckRuns, final, map[string]any{})
			assertHead(mcp.ToolGetPullRequest, final, map[string]any{})
			callGatewayTool(t, gateway, registration, mcp.ToolGetHandoff, map[string]any{}, false)
			if handoffs.head != final || handoffs.pr != 654 || handoffs.repo != scope.Repository.ID || handoffs.owner != fixture.owner.ID {
				t.Fatalf("handoff target: %+v", handoffs)
			}
			// A new backend and registration must reconstruct reads from PostgreSQL,
			// without replaying any mutation or depending on the publication maps.
			if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
				t.Fatal(err)
			}
			gateway, registration = openGateway(t, newBackend(), scope)
			assertHead(mcp.ToolGetPullRequest, final, map[string]any{})
			callGatewayTool(t, gateway, registration, mcp.ToolGetHandoff, map[string]any{}, false)
			if handoffs.head != final || handoffs.pr != 654 || handoffs.repo != scope.Repository.ID || handoffs.owner != fixture.owner.ID {
				t.Fatalf("handoff target: %+v", handoffs)
			}
			assertHead(mcp.ToolGetCheckRuns, final, map[string]any{})
			assertHead(mcp.ToolListCIRuns, final, map[string]any{})
			assertHead(mcp.ToolGetCheckRunDiagnostics, final, map[string]any{"check_run_id": 501})
			assertHead(mcp.ToolGetCIRun, final, map[string]any{"run_id": 601})
			assertHead(mcp.ToolGetCIJobLogs, final, map[string]any{"job_id": 701})
			assertHead(mcp.ToolSearchCIJobLogs, final, map[string]any{"job_id": 701, "query": "FAIL"})
			callGatewayTool(t, gateway, registration, mcp.ToolGetCIJobLogs, map[string]any{"job_id": 901}, true)
			callGatewayTool(t, gateway, registration, mcp.ToolSearchCIJobLogs, map[string]any{"job_id": 901, "query": "FAIL"}, true)
			assertHead(mcp.ToolListPullRequestReviews, final, map[string]any{})
			assertHead(mcp.ToolListReviewThreads, final, map[string]any{})
			// The authority and expected-head fence remain the starting snapshot.
			if scope.HeadSHA != base || !existingPR && scope.PullRequest != nil {
				t.Fatalf("starting scope changed: %#v", scope)
			}
			wantEvidence := 3
			if existingPR {
				wantEvidence = 2
			}
			evidence, err := database.ListAgentTurnPublicationReads(context.Background(), lease)
			if err != nil || len(evidence) != wantEvidence {
				t.Fatalf("evidence = %#v, %v", evidence, err)
			}
			badLease := lease
			badLease.ExecutionEpoch++
			if _, err := database.ListAgentTurnPublicationReads(context.Background(), badLease); err == nil {
				t.Fatal("accepted another epoch")
			}
			// An unrelated external tip cannot replace the published read target.
			api.head = "3123456789abcdef0123456789abcdef01234567"
			callGatewayTool(t, gateway, registration, mcp.ToolGetPullRequest, map[string]any{}, true)
			callGatewayTool(t, gateway, registration, mcp.ToolListReviewThreads, map[string]any{}, true)
			if publisher.callCount() != 2 {
				t.Fatalf("publish calls = %d", publisher.callCount())
			}
		})
	}
}

type publicationReadGitHub struct{ *gatewayGitHub }

func (api *publicationReadGitHub) GetCheckRuns(_ context.Context, _, _, _, head string) ([]githubapi.CheckRun, error) {
	return []githubapi.CheckRun{{ID: 501, HeadSHA: head}}, nil
}
func (api *publicationReadGitHub) ListWorkflowRunsForHead(_ context.Context, _, _, _, head, _ string, _ int64) (githubapi.CIRunList, error) {
	return githubapi.CIRunList{HeadSHA: head}, nil
}
func (api *publicationReadGitHub) GetCheckRunDiagnostics(_ context.Context, _, _, _ string, id int64, _ string, _ int64, head string) (githubapi.CheckDiagnostics, error) {
	return githubapi.CheckDiagnostics{CheckID: id, HeadSHA: head}, nil
}
func (api *publicationReadGitHub) GetWorkflowRun(_ context.Context, _, _, _ string, id int64) (githubapi.CIRun, error) {
	return githubapi.CIRun{ID: id, HeadSHA: api.head, RunAttempt: 1}, nil
}
func (api *publicationReadGitHub) GetWorkflowRunDetail(_ context.Context, _, _, _ string, id int64, attempt int, _ string, _ int64, head string) (githubapi.CIRunDetail, error) {
	return githubapi.CIRunDetail{Run: githubapi.CIRun{ID: id, HeadSHA: head, RunAttempt: attempt}}, nil
}
func (api *publicationReadGitHub) ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error) {
	return []githubapi.Review{}, nil
}
func (api *publicationReadGitHub) ListReviewThreads(context.Context, string, string, string, int) ([]githubapi.ReviewThread, error) {
	return []githubapi.ReviewThread{}, nil
}

func (api *publicationReadGitHub) GetCIJob(_ context.Context, _, _, _ string, id int64) (githubapi.CIJob, error) {
	head := api.head
	if id == 901 {
		head = "0123456789abcdef0123456789abcdef01234567"
	}
	return githubapi.CIJob{ID: id, RunID: 601, RunAttempt: 1, HeadSHA: head, Status: "completed"}, nil
}
func (api *publicationReadGitHub) GetCIJobLogExcerpt(_ context.Context, _, _, _ string, scope githubapi.JobScope, _ string, _ int, _ int64) (githubapi.CILogExcerpt, error) {
	return githubapi.CILogExcerpt{HeadSHA: scope.HeadSHA, JobID: scope.ID}, nil
}
func (api *publicationReadGitHub) SearchCIJobLogs(_ context.Context, _, _, _ string, scope githubapi.JobScope, query string, _ int, _ string, _ int64) (githubapi.CILogSearchResult, error) {
	return githubapi.CILogSearchResult{HeadSHA: scope.HeadSHA, JobID: scope.ID, Query: query}, nil
}

// Observe the exact handoff lookup key across publication and reconstruction.
type publicationHandoffReader struct {
	owner, head string
	repo, pr    int64
}

func (r *publicationHandoffReader) GetReviewHandoff(_ context.Context, owner string, repo, pr int64, head string) (*mcpgithub.ReviewHandoff, error) {
	r.owner, r.repo, r.pr, r.head = owner, repo, pr, head
	return nil, nil
}
