package legacyworkflow

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
)

// PlanningLedger is the planning checkpoint state that recovery reads and confirms.
type PlanningLedger interface {
	ConfirmPlanningPublication(context.Context, string, string, collaboration.Source) error
	GetPlanningCheckpoint(context.Context, string, string) (collaboration.PlanningRevision, error)
}

// PlanningNonPublicationLedger reads the durable non-application of a
// planning checkpoint that its stopped and fenced Turn never published.
type PlanningNonPublicationLedger interface {
	ReconcilePlanningNonPublication(context.Context, string, string, string) (*collaboration.CheckpointNotApplied, error)
}

// PlanningValidationLedger reads the planning validation that a Turn recorded.
type PlanningValidationLedger interface {
	GetPlanningValidation(context.Context, string, string) (collaboration.PlanRevalidation, error)
}

func foundReconciliation(result json.RawMessage) mcp.MutationReconciliation {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: result}
}

func unresolvedReconciliation() mcp.MutationReconciliation {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}
}

// ReconcileMutation implements mcp.MutationReconciler: it finds the exact
// published planning pair of the reservation, or its durable non-application.
func (tool planningCheckpointTool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	scope, ok := mcpgithub.RecoveryOf(invocation.Scope)
	if !ok || scope.Role != role.Planner || reservation.Metadata.ExternalService != "omnigrex" || reservation.Metadata.ExternalResourceID != scope.WorkflowID {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	ledger, ok := clarification.RecoveryLedgerOf(invocation).(PlanningLedger)
	if !ok {
		return unresolvedReconciliation(), nil
	}
	participant, turn := invocation.Scope.AgentParticipantID, reservation.Provenance.AgentTurnID
	if evidence, ok := ledger.(PlanningNonPublicationLedger); ok {
		rejection, err := evidence.ReconcilePlanningNonPublication(ctx, scope.WorkflowID, turn, reservation.ID)
		if err != nil {
			return unresolvedReconciliation(), err
		}
		if rejection != nil {
			var args struct {
				Content collaboration.PlanningContent `json:"content"`
			}
			if json.Unmarshal(reservation.Arguments, &args) != nil || rejection.OperationID != "P"+reservation.ID || rejection.TurnID != turn || rejection.ParticipantID != participant {
				return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
			}
			expected, _ := json.Marshal(args.Content)
			actual, _ := json.Marshal(rejection.Content)
			if string(expected) != string(actual) {
				return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
			}
			raw, err := collaboration.CheckpointNotAppliedResult(rejection)
			if err != nil {
				return unresolvedReconciliation(), err
			}
			return foundReconciliation(raw), nil
		}
	}
	r, err := ledger.GetPlanningCheckpoint(ctx, scope.WorkflowID, "P"+reservation.ID)
	if err != nil {
		return unresolvedReconciliation(), nil
	}
	var args struct {
		Content   collaboration.PlanningContent `json:"content"`
		Signature string                        `json:"signature"`
	}
	if json.Unmarshal(reservation.Arguments, &args) != nil || r.ParticipantID != participant || r.TurnID != turn {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	expected, _ := json.Marshal(args.Content)
	actual, _ := json.Marshal(r.Content)
	if string(expected) != string(actual) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	publisher, err := tool.channel.RecoveryCollaborationPublisher(invocation, reservation)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	op := collaboration.Publication{WorkflowID: scope.WorkflowID, Publisher: publisher, Confirm: func(ctx context.Context, id string, source collaboration.Source) error {
		return ledger.ConfirmPlanningPublication(ctx, scope.WorkflowID, id, source)
	}}
	published, err := op.ReconcileCheckpoint(ctx, r, args.Signature)
	if err != nil || !published {
		return unresolvedReconciliation(), err
	}
	r, err = ledger.GetPlanningCheckpoint(ctx, scope.WorkflowID, r.ID)
	if err != nil {
		return unresolvedReconciliation(), err
	}
	raw, _ := collaboration.PlanningRevisionResult(r)
	return foundReconciliation(raw), nil
}

// ReconcileMutation implements mcp.MutationReconciler: only the operation's
// own recorded planning validation proves it.
func (completePlanningTool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	scope, ok := mcpgithub.RecoveryOf(invocation.Scope)
	if !ok {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	ledger, ok := clarification.RecoveryLedgerOf(invocation).(PlanningValidationLedger)
	if !ok {
		return unresolvedReconciliation(), nil
	}
	v, err := ledger.GetPlanningValidation(ctx, scope.WorkflowID, reservation.Provenance.AgentTurnID)
	if err != nil {
		return unresolvedReconciliation(), nil
	}
	var args struct {
		RevisionID string `json:"revision_id"`
		Commit     string `json:"repository_commit"`
		Evidence   string `json:"evidence"`
		Resolved   bool   `json:"material_decisions_resolved"`
	}
	if json.Unmarshal(reservation.Arguments, &args) != nil || !args.Resolved || v.SourceInvocationID != reservation.ID || v.ParticipantID != invocation.Scope.AgentParticipantID ||
		v.RevisionID != args.RevisionID || v.RepositoryCommit != args.Commit || v.Evidence != args.Evidence || scope.Role != role.Planner ||
		reservation.Metadata.ExternalService != "omnigrex" || reservation.Metadata.ExternalResourceID != scope.WorkflowID {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	raw, _ := json.Marshal(map[string]any{"outcome": "PLANNING_READY", "revision_id": v.RevisionID, "repository_commit": v.RepositoryCommit})
	return foundReconciliation(raw), nil
}

// ReconcileMutation implements mcp.MutationReconciler: the durable request
// alone determines the blocking result, which recovery rebuilds exactly as
// live execution returned it.
func (reportBlockedTool) ReconcileMutation(_ context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	scope, ok := mcpgithub.RecoveryOf(invocation.Scope)
	metadata := reservation.Metadata
	if !ok || metadata.ExternalService != "omnigrex" || metadata.ExternalResourceID != scope.WorkflowID || metadata.ExpectedSHA != "" {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	var request json.RawMessage
	if !decodePersistedRequest(reservation.Arguments, &request) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	result, err := ReportBlockedResult(request)
	if err != nil {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	return foundReconciliation(result), nil
}

// ReconcileMutation implements mcp.MutationReconciler. A prior-intent
// confirmation leaves no external artifact that a durable read could find,
// so recovery rejects its reservation as unreconcilable instead of retrying
// it as unresolved.
func (confirmPriorIntentTool) ReconcileMutation(context.Context, mcp.Invocation, mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
}

func decodePersistedRequest(raw json.RawMessage, target any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	return decoder.Decode(target) == nil && decoder.Decode(&struct{}{}) == io.EOF
}
