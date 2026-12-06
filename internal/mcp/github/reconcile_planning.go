package github

import (
	"context"
	"encoding/json"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/store"
)

// PlanningStore is the planning checkpoint state that recovery reads and confirms.
type PlanningStore interface {
	ConfirmPlanningPublication(context.Context, string, string, collaboration.Source) error
	GetPlanningCheckpoint(context.Context, string, string) (collaboration.PlanningRevision, error)
}

func (reconciler *ProductionReconciler) reconcilePlanningCheckpoint(ctx context.Context, scope store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (MutationReconciliationResult, error) {
	if scope.Role != "PLANNER" || mutation.ExternalService != "omnigrex" || mutation.ExternalResourceID != scope.WorkflowID {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	ledger, ok := reconciler.clarifications.(PlanningStore)
	if !ok {
		return unresolvedReconciliation(), nil
	}
	if evidence, ok := ledger.(interface {
		ReconcilePlanningNonPublication(context.Context, string, string, string) (*collaboration.CheckpointNotApplied, error)
	}); ok {
		rejection, err := evidence.ReconcilePlanningNonPublication(ctx, scope.WorkflowID, mutation.AgentTurnID, mutation.ID)
		if err != nil {
			return unresolvedReconciliation(), err
		}
		if rejection != nil {
			var args struct {
				Content collaboration.PlanningContent `json:"content"`
			}
			if json.Unmarshal(mutation.Request, &args) != nil || rejection.OperationID != "P"+mutation.ID || rejection.TurnID != mutation.AgentTurnID || rejection.ParticipantID != scope.Turn.AgentParticipantID {
				return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
			}
			expected, _ := json.Marshal(args.Content)
			actual, _ := json.Marshal(rejection.Content)
			if string(expected) != string(actual) {
				return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
			}
			raw, err := collaboration.CheckpointNotAppliedResult(rejection)
			if err != nil {
				return unresolvedReconciliation(), err
			}
			return foundReconciliation(raw), nil
		}
	}
	r, err := ledger.GetPlanningCheckpoint(ctx, scope.WorkflowID, "P"+mutation.ID)
	if err != nil {
		return unresolvedReconciliation(), nil
	}
	var args struct {
		Content   collaboration.PlanningContent `json:"content"`
		Signature string                        `json:"signature"`
	}
	if json.Unmarshal(mutation.Request, &args) != nil || r.ParticipantID != scope.Turn.AgentParticipantID || r.TurnID != mutation.AgentTurnID {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	expected, _ := json.Marshal(args.Content)
	actual, _ := json.Marshal(r.Content)
	if string(expected) != string(actual) {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	publisher, err := reconciler.clarificationDelivery(scope, mutation)
	if err != nil {
		return MutationReconciliationResult{}, err
	}
	op := collaboration.Publication{WorkflowID: scope.WorkflowID, Publisher: publisher, Confirm: func(ctx context.Context, id string, source collaboration.Source) error {
		return ledger.ConfirmPlanningPublication(ctx, scope.WorkflowID, id, source)
	}}
	found, err := op.ReconcileCheckpoint(ctx, r, args.Signature)
	if err != nil || !found {
		return unresolvedReconciliation(), err
	}
	r, err = ledger.GetPlanningCheckpoint(ctx, scope.WorkflowID, r.ID)
	if err != nil {
		return unresolvedReconciliation(), err
	}
	raw, _ := collaboration.PlanningRevisionResult(r)
	return foundReconciliation(raw), nil
}

type completePlanningArguments struct {
	RevisionID string `json:"revision_id"`
	Commit     string `json:"repository_commit"`
	Evidence   string `json:"evidence"`
	Resolved   bool   `json:"material_decisions_resolved"`
}

func (reconciler *ProductionReconciler) reconcilePlanningCompletion(ctx context.Context, scope store.AgentTurnMutationReconciliationContext, mutation store.MutationReservation) (MutationReconciliationResult, error) {
	ledger, ok := reconciler.clarifications.(interface {
		GetPlanningValidation(context.Context, string, string) (collaboration.PlanRevalidation, error)
	})
	if !ok {
		return unresolvedReconciliation(), nil
	}
	v, err := ledger.GetPlanningValidation(ctx, scope.WorkflowID, mutation.AgentTurnID)
	if err != nil {
		return unresolvedReconciliation(), nil
	}
	var args completePlanningArguments
	if json.Unmarshal(mutation.Request, &args) != nil || !args.Resolved || v.SourceInvocationID != mutation.ID || v.ParticipantID != scope.Turn.AgentParticipantID || v.RevisionID != args.RevisionID || v.RepositoryCommit != args.Commit || v.Evidence != args.Evidence || scope.Role != "PLANNER" || mutation.ExternalService != "omnigrex" || mutation.ExternalResourceID != scope.WorkflowID {
		return MutationReconciliationResult{}, ErrInvalidMutationReconciliation
	}
	raw, _ := json.Marshal(map[string]any{"outcome": "PLANNING_READY", "revision_id": v.RevisionID, "repository_commit": v.RepositoryCommit})
	return foundReconciliation(raw), nil
}
