package agentturn_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// Effective MCP tool sets per Role before S2, pinned from the built-in Role
// Policy. The legacy grant compiler must supply exactly these sets explicitly
// so effective Agent tools stay unchanged while the gateway stops expanding
// an empty grant.
var legacyRoleToolGrants = map[workflow.Role][]string{
	workflow.RolePlanner: {
		"publish_plan_checkpoint", "complete_planning", "get_issue", "list_issue_comments", "get_pull_request",
		"list_pull_request_reviews", "list_review_threads", "get_check_runs", "get_check_run_diagnostics", "list_ci_runs",
		"get_ci_run", "get_ci_job_logs", "search_ci_job_logs", "refresh_default_branch", "comment_on_issue",
		"request_clarification", "resolve_clarification", "assess_human_input", "get_collaboration_record", "report_blocked",
	},
	workflow.RoleDeveloper: {
		"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads",
		"get_check_runs", "get_handoff", "get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs",
		"search_ci_job_logs", "refresh_default_branch", "publish_changes", "open_pr", "request_review",
		"confirm_prior_terminal_intent", "comment_on_issue", "comment_on_pull_request", "report_blocked",
		"request_clarification", "resolve_clarification", "assess_human_input", "get_collaboration_record",
	},
	workflow.RoleReviewer: {
		"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads",
		"get_check_runs", "get_handoff", "get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs",
		"search_ci_job_logs", "refresh_default_branch", "submit_review", "confirm_prior_terminal_intent",
		"comment_on_issue", "comment_on_pull_request", "report_blocked", "request_clarification",
		"resolve_clarification", "assess_human_input", "get_collaboration_record",
	},
}

func TestLauncherRegistersTheLegacyRoleGrantExplicitly(t *testing.T) {
	for _, roleID := range []workflow.Role{workflow.RolePlanner, workflow.RoleDeveloper, workflow.RoleReviewer} {
		t.Run(string(roleID), func(t *testing.T) {
			gateway := launchForGrant(t, roleID, role.PolicyCatalog{})
			assertExplicitGrant(t, gateway.scope.AllowedTools, legacyRoleToolGrants[roleID])
		})
	}
}

// The legacy compiler reads the launcher's current Role Policy, which is the
// upper bound at materialization; it must not substitute the built-in set.
func TestLauncherCompilesTheGrantFromTheConfiguredRolePolicy(t *testing.T) {
	builtin := role.BuiltinPolicyCatalog()
	policies := make([]role.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		if id == role.Developer {
			policy.MCPTools = []string{"get_issue", "comment_on_issue", "report_blocked"}
		}
		policies = append(policies, policy)
	}
	configured, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	gateway := launchForGrant(t, workflow.RoleDeveloper, configured)
	assertExplicitGrant(t, gateway.scope.AllowedTools, []string{"get_issue", "comment_on_issue", "report_blocked"})
}

func assertExplicitGrant(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) == 0 {
		t.Fatalf("Launch() registered an omitted or empty MCP grant %#v, want explicit Role grant %v", got, want)
	}
	sorted := slices.Sorted(slices.Values(got))
	if len(slices.Compact(slices.Clone(sorted))) != len(got) {
		t.Fatalf("Launch() registered duplicate tools: %v", got)
	}
	if expected := slices.Sorted(slices.Values(want)); !slices.Equal(sorted, expected) {
		t.Fatalf("Launch() registered tools %v, want exactly %v", sorted, expected)
	}
}

func launchForGrant(t *testing.T, roleID workflow.Role, policies role.PolicyCatalog) *runtimeGateway {
	t.Helper()
	operations := []string{}
	runtimeProfile := runtimeLauncherProfile(t)
	var proposal *store.AgentTurnChangeProposal
	if roleID == workflow.RoleReviewer {
		proposal = &store.AgentTurnChangeProposal{
			ID: "60000000-0000-4000-8000-000000000001", PullRequestID: 61, PullRequestNumber: 23,
			BaseRef: "trunk", BaseSHA: runtimeTestDefaultSHA, HeadRef: "omnigrex/issue-17", HeadSHA: runtimeTestPRHeadSHA,
		}
	}
	execution, lease := runtimeExecutionContext(t, runtimeProfile, roleID, proposal)
	if roleID == workflow.RolePlanner {
		config := json.RawMessage(`{"instructions":"Plan carefully.","model":"openai/gpt-5","name":"planner","path":".omnigrex/team/planner.md","permissions":{"bash":"allow","edit":"allow","read":"allow"},"role":"PLANNER","runtime":"pi-rpc/v2"}`)
		execution.Participant.AgentProfileName = "planner"
		execution.Turn.AgentProfileConfig = config
		execution.Turn.Stage = workflow.StagePlanning
		execution.Turn.Purpose = workflow.TurnPurposeInitialPlanning
		lease.AgentTurn = execution.Turn
	}
	gateway := &runtimeGateway{operations: &operations, registration: mcp.Registration{Server: agent.MCPEndpoint{
		Name: "omnigrex", URL: "http://mcp:8080/mcp",
		Headers: []agent.Header{{Name: "Authorization", Value: "Bearer mcp-secret"}},
	}}}
	launcher := runtimeLauncher(t, agentturn.LauncherConfig{
		Store:     &runtimeStore{operations: &operations, execution: execution},
		Registry:  &runtimeRegistry{operations: &operations, runtimeProfile: runtimeProfile},
		Workspace: &runtimeWorkspace{operations: &operations}, Gateway: gateway, Execution: &runtimeEngineFactory{operations: &operations},
		Policies: policies,
	})
	handle, err := launcher.Launch(context.Background(), agentturn.LaunchRequest{
		Lease: lease, LeaseDuration: time.Minute, RepositoryURL: "https://github.example/acme/widgets.git",
		DefaultBranchName: "trunk", DefaultBranchSHA: runtimeTestDefaultSHA, InitialFeatureBranch: "omnigrex/issue-17",
		RepositoryCredential: runtimeTestCredential, ProviderCredentialJSON: json.RawMessage(`{"openai":{"apiKey":"provider-secret"}}`),
	})
	if err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })
	if gateway.scope.Role != roleID {
		t.Fatalf("registered Role = %q, want %q", gateway.scope.Role, roleID)
	}
	return gateway
}
