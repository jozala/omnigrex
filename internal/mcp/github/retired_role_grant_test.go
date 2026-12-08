package github_test

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The gateway enforces the recovered tool grant and fails closed, so the
// recovery binding must rebuild the grant of a Role removed from the Policy
// catalog from the retired-Role recovery exception. A retired Role's
// report_blocked must still recover, or its Human Handoff would be lost.
func TestRetiredRoleRecoveryGrantStillReconcilesReportBlocked(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = workflow.Role("RETIRED_DEVELOPER")
	mutation := mcptest.ReconciliationMutation(mcp.ToolReportBlocked, `{"operation_id":"caller-blocked","reason":"Unavailable","details":"External dependency"}`)
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = "workflow-1"
	mutation.ExpectedSHA = ""
	mutation.State = store.MutationSucceeded

	reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{})
	result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
	if err != nil || result.Disposition != mcp.ReconciliationFound ||
		string(result.Outcome.Result) != `{"outcome":"BLOCKED","reason":"Unavailable","details":"External dependency"}` {
		t.Fatalf("Reconcile(retired report_blocked) = (%#v, %v), want FOUND", result, err)
	}
}
