package clarification

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
)

// RecoveryPorts exposes the durable collaboration ledger that recovery
// reconciles the group's mutations against. A recovery binding without a
// ledger leaves those mutations unresolved. The ledger's optional
// capabilities are the *Ledger interfaces below, asserted on it.
type RecoveryPorts interface {
	CollaborationLedger() RecoveryLedger
}

// RecoveryLedger reads and confirms durable collaboration state keyed by the Work Item owner.
type RecoveryLedger interface {
	HasPendingHumanInput(ctx context.Context, workflowID, participant string) (bool, error)
	ConfirmClarificationPublication(ctx context.Context, workflowID, roundID string, source collaboration.Source) error
	GetClarificationRound(ctx context.Context, workflowID, roundID string) (collaboration.Round, error)
}

// RequestRejectionLedger reads the durable admission rejection of a clarification request.
type RequestRejectionLedger interface {
	GetRequestRejection(ctx context.Context, workflowID, participant, turn string, epoch int64, operationID string) (*collaboration.RequestValidationError, error)
}

// PlanConfirmationLedger reports whether the Turn's participant awaits plan confirmation.
type PlanConfirmationLedger interface {
	IsAwaitingPlanConfirmation(ctx context.Context, workflowID, participant string) (bool, error)
}

// NonPublicationLedger proves that a clarification round was never published
// before its Turn was stopped and fenced.
type NonPublicationLedger interface {
	ReconcileClarificationNonPublication(ctx context.Context, workflowID, turn, operationID string) (bool, error)
}

// ResolutionRejectionLedger reads the durable rejection of a clarification resolution.
type ResolutionRejectionLedger interface {
	GetResolutionRejection(ctx context.Context, workflowID, participant, operationID string) (*collaboration.ResolutionValidationError, error)
}

// AssessmentEffectLedger reports whether an assessment operation's exact effect was recorded.
type AssessmentEffectLedger interface {
	HasHumanInputAssessmentEffect(ctx context.Context, workflowID, operationID, participant string, assessments []collaboration.Assessment) (bool, error)
}

// recoveryOwner is the Work Item that owns the recovered Turn's collaboration
// records. Recovery has no question revision.
func recoveryOwner(scope mcp.ToolScope) (string, bool) {
	source, ok := scope.Context.(ScopeSource)
	if !ok {
		return "", false
	}
	owner := source.ClarificationScope().WorkflowID
	return owner, owner != ""
}

// RecoveryLedgerOf returns the collaboration ledger bound to a recovery
// invocation, or nil.
func RecoveryLedgerOf(invocation mcp.Invocation) RecoveryLedger {
	ports, ok := invocation.Ports.(RecoveryPorts)
	if !ok {
		return nil
	}
	return ports.CollaborationLedger()
}

func found(result json.RawMessage) mcp.MutationReconciliation {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: result}
}

func unresolved() mcp.MutationReconciliation {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}
}

// ReconcileMutation implements mcp.MutationReconciler: it finds the exact
// clarification round of the reservation, or proves its definite
// non-publication.
func (tool requestTool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	workflowID, owned := recoveryOwner(invocation.Scope)
	if !owned {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	ledger := RecoveryLedgerOf(invocation)
	if ledger == nil {
		return unresolved(), nil
	}
	participant, turn, epoch := invocation.Scope.AgentParticipantID, reservation.Provenance.AgentTurnID, reservation.Provenance.ExecutionEpoch
	var args struct {
		Introduction string                   `json:"introduction"`
		Questions    []collaboration.Question `json:"questions"`
	}
	if json.Unmarshal(reservation.Arguments, &args) != nil {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	if rejections, ok := ledger.(RequestRejectionLedger); ok {
		rejection, err := rejections.GetRequestRejection(ctx, workflowID, participant, turn, epoch, reservation.ID)
		if err != nil {
			return unresolved(), err
		}
		if rejection != nil {
			raw, err := collaboration.RequestRejectionResult(rejection)
			if err != nil {
				return unresolved(), err
			}
			return found(raw), nil
		}
	}
	if len(args.Questions) == 0 {
		pending, err := ledger.HasPendingHumanInput(ctx, workflowID, participant)
		if err != nil {
			return unresolved(), err
		}
		if !pending {
			if confirmations, ok := ledger.(PlanConfirmationLedger); ok {
				pending, err = confirmations.IsAwaitingPlanConfirmation(ctx, workflowID, participant)
			}
		}
		if err != nil || !pending {
			return unresolved(), err
		}
		raw, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": ""})
		return found(raw), nil
	}
	if evidence, ok := ledger.(NonPublicationLedger); ok {
		absent, err := evidence.ReconcileClarificationNonPublication(ctx, workflowID, turn, reservation.ID)
		if err != nil {
			return unresolved(), err
		}
		if absent {
			return mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "Recovery proved clarification was not published before the stopped and fenced Turn; a fresh operation may retry."}, nil
		}
	}
	round, err := ledger.GetClarificationRound(ctx, workflowID, "R"+reservation.ID)
	if err != nil {
		return unresolved(), nil
	}
	if round.ParticipantID != participant || round.TurnID != turn || !reflect.DeepEqual(round.Questions, args.Questions) || round.Introduction != args.Introduction {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	var request struct {
		Signature string `json:"signature"`
	}
	if json.Unmarshal(reservation.Arguments, &request) != nil {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	publisher, err := tool.channel.RecoveryCollaborationPublisher(invocation, reservation)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	operation := collaboration.Publication{WorkflowID: workflowID, Publisher: publisher, Confirm: func(ctx context.Context, id string, source collaboration.Source) error {
		return ledger.ConfirmClarificationPublication(ctx, workflowID, id, source)
	}}
	published, err := operation.Reconcile(ctx, round, request.Signature)
	if err != nil || !published {
		return unresolved(), err
	}
	raw, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": round.ID, "reference": round.Reference})
	return found(raw), nil
}

// ReconcileMutation implements mcp.MutationReconciler: only the reservation's
// own attributed resolution effect, or its durable rejection, proves it.
func (resolveTool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	workflowID, owned := recoveryOwner(invocation.Scope)
	if !owned {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	ledger := RecoveryLedgerOf(invocation)
	if ledger == nil || reservation.Metadata.ExternalService != "omnigrex" || reservation.Metadata.ExternalResourceID != workflowID {
		return unresolved(), nil
	}
	participant := invocation.Scope.AgentParticipantID
	var request struct {
		RoundID     string                     `json:"round_id"`
		Resolutions []collaboration.Resolution `json:"resolutions"`
	}
	if json.Unmarshal(reservation.Arguments, &request) != nil || len(request.Resolutions) == 0 {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	if rejections, ok := ledger.(ResolutionRejectionLedger); ok {
		rejection, err := rejections.GetResolutionRejection(ctx, workflowID, participant, reservation.ID)
		if err != nil {
			return unresolved(), err
		}
		if rejection != nil {
			raw, err := collaboration.ResolutionRejectionResult(rejection)
			if err != nil {
				return unresolved(), err
			}
			return found(raw), nil
		}
	}
	round, err := ledger.GetClarificationRound(ctx, workflowID, request.RoundID)
	if err != nil || round.ID != request.RoundID || round.ParticipantID != participant {
		return unresolved(), nil
	}
	// Legacy unattributed or content-identical historical entries cannot prove
	// this reservation's effect, including after cancellation before application.
	if !round.HasResolutionEffect(reservation.ID, request.Resolutions) {
		return unresolved(), nil
	}
	raw, _ := json.Marshal(map[string]any{"round_id": request.RoundID, "recorded": true})
	return found(raw), nil
}

// ReconcileMutation implements mcp.MutationReconciler: only the operation's
// exact recorded assessments prove it.
func (assessTool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	workflowID, owned := recoveryOwner(invocation.Scope)
	if !owned {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	ledger, ok := RecoveryLedgerOf(invocation).(AssessmentEffectLedger)
	if !ok || reservation.Metadata.ExternalService != "omnigrex" || reservation.Metadata.ExternalResourceID != workflowID {
		return unresolved(), nil
	}
	var args struct {
		Assessments []collaboration.Assessment `json:"assessments"`
	}
	if json.Unmarshal(reservation.Arguments, &args) != nil || len(args.Assessments) == 0 {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidMutationReconciliation
	}
	recorded, err := ledger.HasHumanInputAssessmentEffect(ctx, workflowID, reservation.ID, invocation.Scope.AgentParticipantID, args.Assessments)
	if err != nil || !recorded {
		return unresolved(), err
	}
	raw, _ := json.Marshal(map[string]any{"recorded": true})
	return found(raw), nil
}
