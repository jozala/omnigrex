package github_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

// Phase-two plan 6.4 (F1b) and the F1b decision on the retired-Role
// recovery exception: in-flight mutations of a Role removed from the Policy
// catalog stay reconcilable, so the recovery binding still supplies their
// grant through mcpgithub.RecoveryGrant, and the gateway still enforces it
// and fails closed. Only legacy-only tools leave the exception with the
// legacy coordinator.
//
// These tests and reconciler_test.go run on the neutral mcptest binding,
// which imports no legacy package. Assumed mcptest API, written before it
// exists:
//
//	// NewReconciler composes the GitHub and clarification capability groups
//	// behind a real mcp.Gateway, as production recovery does, over api and
//	// publications with developer-secret and reviewer-secret credentials.
//	func NewReconciler(t *testing.T, api mcpgithub.GitHubAPI, publications mcpgithub.PublicationReconciler) *Reconciler
//	// Reconcile rebuilds the credential-free recovery scope and ports of one
//	// recovered mutation from turn (an mcpgithub.Recovery in the scope's
//	// capability context, the mutation's PublicationRecord in its ports),
//	// supplies AllowedTools from mcpgithub.RecoveryGrant(role.BuiltinPolicyCatalog(), turn.Role),
//	// and dispatches through mcp.Gateway.ReconcileMutation. It never
//	// swallows mcp.ErrInvalidMutationReconciliation.
//	func (*Reconciler) Reconcile(context.Context, RecoveredTurn, mcpgithub.PublicationRecord) (mcp.MutationReconciliation, error)
//	// RecoveredTurn is the durable owner state of one fenced Turn that a
//	// recovery binding reads; OwnerID is the opaque owner correlation that
//	// operation markers carry ("workflow-1" in these fixtures).
//	type RecoveredTurn struct {
//		OwnerID         string
//		Role            role.ID
//		Repository      mcpgithub.RepositoryScope
//		Issue           mcpgithub.IssueScope
//		ChangeProposal  *RecoveredChangeProposal // ID, PullRequestID, PullRequestNumber, BaseRef, BaseSHA, HeadRef, HeadSHA
//		ReviewerActorID int64
//		Turn            RecoveredTurnPin         // ID, AgentParticipantID, AgentSessionID, ExecutionEpoch, ChangeProposalID, ExpectedHeadSHA
//	}
//	func ReconciliationContext() RecoveredTurn                                 // the unresolved Developer mutation's Turn
//	func ReconciliationMutation(tool, request string) mcpgithub.PublicationRecord // UNKNOWN, ExternalService github, ExpectedSHA HeadSHA
//
// ReconciliationMarker, ReconciliationMutationID, AdvancedHeadSHA, HeadSHA,
// ReconciliationGitHub, and ReconciliationPublications keep their meaning.

// legacyOnlyTools are the tools that leave with the legacy coordinator.
var legacyOnlyTools = []string{"report_blocked", "confirm_prior_terminal_intent", "complete_planning", "publish_plan_checkpoint"}

func TestRetiredRoleRecoveryGrantKeepsOnlySurvivingGitHubTools(t *testing.T) {
	grant := mcpgithub.RecoveryGrant(role.BuiltinPolicyCatalog(), role.ID("RETIRED_DEVELOPER"))
	for _, tool := range []string{
		mcp.ToolSubmitReview, mcp.ToolRefreshDefaultBranch, mcp.ToolPublishChanges, mcp.ToolOpenPR,
		mcp.ToolCommentOnIssue, mcp.ToolCommentOnPullRequest, mcp.ToolRequestReview,
	} {
		if !slices.Contains(grant, tool) {
			t.Errorf("retired-Role recovery grant %v lacks %s", grant, tool)
		}
	}
	for _, tool := range legacyOnlyTools {
		if slices.Contains(grant, tool) {
			t.Errorf("retired-Role recovery grant %v keeps legacy-only %s", grant, tool)
		}
	}
	if invalid := mcpgithub.RecoveryGrant(role.BuiltinPolicyCatalog(), role.ID("not a role")); len(invalid) != 0 {
		t.Errorf("recovery grant of an invalid Role = %v, want none", invalid)
	}
}

// A retired Role's handoff must still recover through the real gateway, or
// the review it requested would be lost.
func TestRetiredRoleRecoveryGrantStillReconcilesRequestReview(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = role.ID("RETIRED_DEVELOPER")
	reconciliation.ChangeProposal = nil
	reconciliation.Turn.ChangeProposalID = ""
	reconciliation.Turn.ExpectedHeadSHA = ""
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{{
		ID: 654, NodeID: "PR_654", Number: 23, Title: "Implement", Body: "Closes #12\n\n" + marker,
		HTMLURL: "https://github.test/acme/widgets/pull/23", Head: githubapi.PullRequestBranch{Ref: "omnigrex/issue-12", SHA: mcptest.HeadSHA},
		Base: githubapi.PullRequestBranch{Ref: "main", SHA: mcptest.HeadSHA},
	}}}
	mutation := mcptest.ReconciliationMutation(mcp.ToolRequestReview, `{"operation_id":"retired-review-request","summary":"Ready"}`)
	mutation.Metadata.ExternalService = "omnigrex"
	mutation.Metadata.ExternalResourceID = "9123:omnigrex/issue-12"

	result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
	if err != nil || result.Disposition != mcp.ReconciliationFound || !strings.Contains(string(result.Result), `"pull_request_id":654`) {
		t.Fatalf("Reconcile(retired request_review) = (%#v, %v), want FOUND", result, err)
	}
}

// The gateway enforces the recovered grant: a retired Role's mutation of a
// tool outside the exception, or of a legacy-only tool that no capability
// registers any more, is never dispatched to a hook.
func TestRetiredRoleRecoveryFailsClosedOutsideTheGrant(t *testing.T) {
	for _, tool := range append([]string{mcp.ToolRequestClarification}, legacyOnlyTools...) {
		t.Run(tool, func(t *testing.T) {
			reconciliation := mcptest.ReconciliationContext()
			reconciliation.Role = role.ID("RETIRED_DEVELOPER")
			api := &mcptest.ReconciliationGitHub{}
			mutation := mcptest.ReconciliationMutation(tool, `{"operation_id":"retired-outside-grant"}`)
			mutation.Metadata.ExternalService = "omnigrex"
			mutation.Metadata.ExternalResourceID = "owner-1"
			mutation.Metadata.ExpectedSHA = ""
			mutation.State = mcp.MutationSucceeded

			result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
			if !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || result.Disposition != "" {
				t.Fatalf("Reconcile(retired %s) = (%#v, %v), want ErrInvalidMutationReconciliation", tool, result, err)
			}
			if api.Credential != "" {
				t.Fatalf("Reconcile(retired %s) read GitHub with %q before the grant check", tool, api.Credential)
			}
		})
	}
}
