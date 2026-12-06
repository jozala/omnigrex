package github_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
)

func TestResolutionReconciliationMatchesIntentWithOrchestratorCoverage(t *testing.T) {
	resolution := collaboration.Resolution{QuestionID: "Q1", ResponseIDs: []string{"A3"}, Explanation: "The explicit correction governs"}
	actual := resolution
	actual.ConsideredResponseIDs = []string{"A2", "A3"}
	actual.OriginOperationID = mcptest.ReconciliationMutationID
	ledger := &mcptest.ClarificationLedger{Round: collaboration.Round{ID: "R1", ParticipantID: "assignment-1", Resolutions: []collaboration.Resolution{actual}}}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(map[string]any{"operation_id": "resolve", "round_id": "R1", "resolutions": []collaboration.Resolution{resolution}})
	scope := mcptest.ReconciliationContext()
	mutation := mcptest.ReconciliationMutation("resolve_clarification", string(request))
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = scope.WorkflowID
	result, err := reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
		t.Fatalf("derived coverage prevented exact intent recovery: %+v %v", result, err)
	}
	ledger.Round.Resolutions[0].Explanation = "A different interpretation"
	result, err = reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
		t.Fatalf("different interpretation reconciled: %+v %v", result, err)
	}
}

func TestResolutionRecoveryDoesNotBorrowIdenticalHistoricalEffect(t *testing.T) {
	resolution := collaboration.Resolution{QuestionID: "Q1", ResponseIDs: []string{"A2"}, Explanation: "The explicit correction governs"}
	ledger := &mcptest.ClarificationLedger{Round: collaboration.Round{ID: "R1", ParticipantID: "assignment-1", Resolutions: []collaboration.Resolution{resolution}}}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(map[string]any{"operation_id": "cancelled-new-operation", "round_id": "R1", "resolutions": []collaboration.Resolution{resolution}})
	scope := mcptest.ReconciliationContext()
	mutation := mcptest.ReconciliationMutation("resolve_clarification", string(request))
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = scope.WorkflowID
	for _, origin := range []string{"", "00000000-0000-4000-8000-000000000111"} {
		ledger.Round.Resolutions[0].OriginOperationID = origin
		result, err := reconciler.Reconcile(context.Background(), scope, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
			t.Fatalf("new operation with no effect borrowed historical origin %q: %+v %v", origin, result, err)
		}
	}
}

func TestResolutionRecoveryRequiresCompleteScopedBatchProof(t *testing.T) {
	wanted := []collaboration.Resolution{{QuestionID: "Q1", ResponseIDs: []string{"A1"}, Explanation: "First"}, {QuestionID: "Q2", ResponseIDs: []string{"A2"}, Explanation: "Second"}}
	for _, scenario := range []string{"complete", "partial", "other participant", "other round", "different intent"} {
		t.Run(scenario, func(t *testing.T) {
			actual := append([]collaboration.Resolution(nil), wanted...)
			for i := range actual {
				actual[i].OriginOperationID = mcptest.ReconciliationMutationID
			}
			round := collaboration.Round{ID: "R1", ParticipantID: "assignment-1", Resolutions: actual}
			switch scenario {
			case "partial":
				round.Resolutions[1].OriginOperationID = "other"
			case "other participant":
				round.ParticipantID = "other"
			case "other round":
				round.ID = "R2"
			case "different intent":
				round.Resolutions[1].Explanation = "Different"
			}
			ledger := &mcptest.ClarificationLedger{Round: round}
			reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger})
			if err != nil {
				t.Fatal(err)
			}
			request, _ := json.Marshal(map[string]any{"operation_id": "resolve", "round_id": "R1", "resolutions": wanted})
			scope := mcptest.ReconciliationContext()
			mutation := mcptest.ReconciliationMutation("resolve_clarification", string(request))
			mutation.ExternalService = "omnigrex"
			mutation.ExternalResourceID = scope.WorkflowID
			result, err := reconciler.Reconcile(context.Background(), scope, mutation)
			expected := mcpgithub.ReconciliationUnresolved
			if scenario == "complete" {
				expected = mcpgithub.ReconciliationFound
			}
			if err != nil || result.Disposition != expected {
				t.Fatalf("batch proof = %+v %v; want %s", result, err, expected)
			}
		})
	}
}

type durableRejectionLedger struct {
	mcptest.ClarificationLedger
	rejection *collaboration.ResolutionValidationError
}

func (f *durableRejectionLedger) GetResolutionRejection(_ context.Context, _, participant, operation string) (*collaboration.ResolutionValidationError, error) {
	if participant != mcptest.ReconciliationContext().Turn.AgentParticipantID || operation != mcptest.ReconciliationMutationID {
		return nil, nil
	}
	return f.rejection, nil
}

func TestResolutionRecoveryUsesExactDurableRejectionNotHistoryAbsence(t *testing.T) {
	ledger := &durableRejectionLedger{rejection: &collaboration.ResolutionValidationError{Code: "response_not_valid_for_question", ResolutionIndex: 2, ResponseIndex: 1}}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publications: &mcptest.ReconciliationPublications{}, Clarifications: ledger})
	if err != nil {
		t.Fatal(err)
	}
	mutation := mcptest.ReconciliationMutation(mcp.ToolResolveClarification, `{"operation_id":"resolve-rejection","round_id":"R1","resolutions":[{"question_id":"Q1","response_ids":["A1"],"explanation":"Explicit"}]}`)
	scope := mcptest.ReconciliationContext()
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = scope.WorkflowID
	result, err := reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound || !strings.Contains(string(result.Outcome.Result), `"recorded":false`) || strings.Contains(string(result.Outcome.Result), "origin_operation_id") {
		t.Fatal(result, err)
	}
	ledger.rejection = nil
	result, err = reconciler.Reconcile(context.Background(), scope, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
		t.Fatal("absence converted to rejection", result, err)
	}
}
