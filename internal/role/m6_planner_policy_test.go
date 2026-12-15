package role_test

// M6 slice P1, planner-role-policy-grants-clarification-and-no-publication
// (M6-Q7, M6 plan section 3.3): the exact tool list of the PLANNER Role
// Policy is no effect a scenario observes, so this unit test checks it; the
// scenario of the same name checks the grant through the MCP gateway
// (internal/scenario/configurabletarget/m6_p1_test.go).

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestPlannerRolePolicyGrantsClarificationAndNoPublication(t *testing.T) {
	policy, found := role.BuiltinPolicyCatalog().Lookup(role.Planner)
	if !found {
		t.Fatal("the built-in Role Policy has no PLANNER")
	}
	// It keeps its read and CI tools, refresh_default_branch,
	// comment_on_issue, and complete_stage.
	kept := []string{
		"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads", "get_check_runs",
		"get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs", "search_ci_job_logs",
		"refresh_default_branch", "comment_on_issue", "complete_stage",
	}
	for _, tool := range append(kept, clarificationTools...) {
		if authority, granted := policy.CredentialAuthorityForTool(tool); !granted || authority != role.OrchestratorAuthority {
			t.Errorf("the PLANNER Role Policy does not grant %s with the orchestrator authority", tool)
		}
	}
	for _, tool := range []string{"publish_changes", "open_pr", "submit_review"} {
		if slices.Contains(policy.MCPTools, tool) {
			t.Errorf("the PLANNER Role Policy grants %s", tool)
		}
	}
	// File edits in a disposable workspace.
	if !policy.AllowFileEdits || !policy.DiscardWorkspace || policy.RequiresChangeProposal {
		t.Errorf("PLANNER policy %+v, want file edits in a discarded workspace without a Change Proposal", policy)
	}
}
