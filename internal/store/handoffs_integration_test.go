//go:build integration

package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestHandoffPublicationRecoveryAndReadScope(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	fixture := seedAgentSession(t, pool, 105)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The builtin reducer allows one infrastructure failure; the seeded
	// Attempt must match it for the recovered settlement to apply.
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET infrastructure_failure_limit = 1 WHERE id = $1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	const base = "0123456789abcdef0123456789abcdef01234567"
	const head = "1123456789abcdef0123456789abcdef01234567"
	const summary = "Fixed the boundary case. go test ./... passed."
	api := &replayGatewayGitHub{head: head, branch: "omnigrex/issue-105", base: "main", commentErr: context.DeadlineExceeded}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: api, Credentials: replayGatewayCredentials{},
		Publisher: &replayGatewayPublisher{results: []workspace.PublicationResult{{Head: head, Changed: true}}},
		Workflow:  mcpgithub.LedgerWorkflowMutations{}, Handoffs: database,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, lease, execution := acquireReplayGatewayTurn(t, database, pool, fixture, store.AgentTurn{}, "handoff-recovery")
	gateway, registration := openReplayGateway(t, database, backend, replayGatewayScope(lease, execution, base))
	callReplayGatewayTool(t, gateway, registration, mcp.ToolPublishChanges, map[string]any{"operation_id": "publish"}, false)
	callReplayGatewayTool(t, gateway, registration, mcp.ToolOpenPR, map[string]any{"operation_id": "open", "title": "Changes", "body": "Summary"}, false)
	arguments := map[string]any{"operation_id": "handoff", "summary": summary}
	callReplayGatewayTool(t, gateway, registration, mcp.ToolRequestReview, arguments, true)
	callReplayGatewayTool(t, gateway, registration, mcp.ToolRequestReview, arguments, true)
	if got, err := database.GetReviewHandoff(ctx, execution.WorkflowID, execution.Repository.ID, 654, head); err != nil || got != nil {
		t.Fatalf("unconfirmed handoff became readable: %#v, %v", got, err)
	}
	mutations, err := database.ListUnsettledMutations(ctx, lease)
	if err != nil || len(mutations) != 1 {
		t.Fatalf("unsettled handoff ledger = %#v, %v", mutations, err)
	}
	mutation := mutations[0]
	if err := gateway.CloseAndDrain(ctx, registration); err != nil {
		t.Fatal(err)
	}
	// The prompt completed, but the lost handoff response leaves the closed
	// ledger unresolved, so the Turn is RECONCILING and cannot publish a
	// result that the successful handoff could be interpreted from.
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := database.PublishAgentTurnResult(ctx, lease, store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}); !errors.Is(err, store.ErrAgentTurnMutationsUnsettled) {
		t.Fatalf("unconfirmed publication admitted result publication: %v", err)
	}
	if mutation.State != store.MutationUnknown || mutation.ExternalService != "github" {
		t.Fatalf("handoff did not retain uncertain external effect: %#v", mutation)
	}
	// The execution hands the Turn to recovery, which stops the Runtime
	// Process and proves the lost handoff from the published comment.
	if _, err := database.BeginAgentTurnRecovery(ctx, lease); err != nil {
		t.Fatal(err)
	}
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "handoff-recovery-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	mutationLease := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, "handoff-recovery-mutations")
	reconciliation, err := database.GetAgentTurnMutationReconciliationContext(ctx, mutationLease)
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := database.ListAgentTurnMutationsForReconciliation(ctx, mutationLease)
	if err != nil {
		t.Fatal(err)
	}
	// Recovery also re-verifies the acknowledged publication; only the lost
	// handoff needs a recorded proof.
	var lost *store.MutationReservation
	for index := range candidates {
		if candidates[index].ID == mutation.ID {
			lost = &candidates[index]
		}
	}
	if lost == nil {
		t.Fatalf("recovery reconciliation candidates omit the lost handoff: %#v", candidates)
	}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult,
		GitHub: api, Credentials: replayGatewayCredentials{}, Publications: unusedHandoffPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	proof, err := reconciler.Reconcile(ctx, reconciliation, *lost)
	if err != nil || proof.Disposition != mcpgithub.ReconciliationFound {
		t.Fatalf("lost response was not recovered from the comment: %#v, %v", proof, err)
	}
	if _, err := database.ReconcileRecoveredMutation(ctx, mutationLease, mutation.ID, proof.Outcome); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, mutationLease); err != nil {
		t.Fatal(err)
	}
	api.mutex.Lock()
	commentCount := len(api.comments)
	api.mutex.Unlock()
	if commentCount != 1 {
		t.Fatalf("lost response/replay duplicated the comment: %d", commentCount)
	}
	recovery, err := completeConsumedRecovery(t, database, pool, ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil || recovery.Status != store.AgentTurnCorroborating {
		t.Fatalf("recovered handoff = (%#v, %v), want terminal corroboration", recovery, err)
	}
	// The verifier interprets the confirmed handoff from the recovered
	// evidence, exactly as the terminal corroboration worker does.
	verification, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.VerifyTerminalIntentJobKind, "handoff-verifier", time.Minute)
	if err != nil || verification == nil {
		t.Fatalf("claim recovered handoff verification = (%#v, %v)", verification, err)
	}
	pending, err := database.GetTerminalCorroborationContext(ctx, *verification)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, capture := integrationTerminalWorkspace(t, pool, lease, committedPublicationPaths(t), head, "developer-token")
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: database, GitHub: api, Workspace: workspaces, DeveloperCredentials: &integrationCredentialProvider{credential: "developer-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "installation-token"}})
	if err != nil {
		t.Fatal(err)
	}
	after, err := outcomes.ReconcileRecorded(ctx, agentturn.OutcomeReconciliation{
		Lease:                     store.AgentTurnLease{AgentTurn: pending.Execution.Turn, JobLease: store.JobLease{Job: store.Job{WorkflowID: pending.Checkpoint.WorkflowID}}},
		Execution:                 pending.Execution,
		PriorPublicationMutations: pending.PriorPublicationMutations,
		PromptResponse:            &agent.Outcome{Admitted: true, Status: agent.Completed},
		RepositoryCredential:      "developer-token", Capture: capture,
	}, pending.Mutations)
	if err != nil || after.Outcome != workflow.TurnOutcomeChangeProposalReady {
		t.Fatalf("confirmed publication cannot complete Stage: %#v, %v", after, err)
	}
	settled, err := database.SettleTerminalCorroboration(ctx, *verification, after)
	if err != nil || settled.Authority != store.AgentTurnSettlementRecovery || settled.RecoveryJobID != verification.ID ||
		settled.Disposition != workflow.DispositionApplied || settled.Reason != workflow.ReasonChangeProposalReady {
		t.Fatalf("recovered handoff settlement = (%#v, %v), want an applied RECOVERY change_proposal_ready", settled, err)
	}
	handoff, err := database.GetReviewHandoff(ctx, execution.WorkflowID, execution.Repository.ID, 654, head)
	if err != nil || handoff == nil || handoff.ID != mutation.ID || handoff.HeadSHA != head || handoff.Summary != summary || !handoff.PublicationConfirmed {
		t.Fatalf("completed handoff = %#v, %v", handoff, err)
	}
	for _, scope := range []struct {
		workflow string
		repo, pr int64
		head     string
	}{
		{"00000000-0000-4000-8000-000000000001", execution.Repository.ID, 654, head},
		{execution.WorkflowID, execution.Repository.ID + 1, 654, head},
		{execution.WorkflowID, execution.Repository.ID, 655, head},
		{execution.WorkflowID, execution.Repository.ID, 654, base},
	} {
		if got, err := database.GetReviewHandoff(ctx, scope.workflow, scope.repo, scope.pr, scope.head); err != nil || got != nil {
			t.Fatalf("handoff escaped its scope %#v: %#v, %v", scope, got, err)
		}
	}
}

type unusedHandoffPublications struct{}

func (unusedHandoffPublications) ReconcilePublication(context.Context, workspace.PublicationReconciliation) (workspace.PublicationReconciliationResult, error) {
	return workspace.PublicationReconciliationResult{}, errors.New("handoff reconciliation must not inspect publication workspaces")
}
