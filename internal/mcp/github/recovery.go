package github

import (
	"context"
	"encoding/json"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
)

// Recovery is the GitHub view of one fenced Turn execution that a recovery
// binding rebuilds from durable owner state to reconcile its mutations. The
// execution identity itself comes from the recovery ToolScope.
//
// WorkflowID and Role are the opaque owner correlation and Role identity that
// markers and credential selection use, as in Scope.
type Recovery struct {
	WorkflowID string
	Role       role.ID
	Repository RepositoryScope
	// WorkItem is the reference of the Work Item, as in Scope.
	WorkItem       string
	Issue          IssueScope
	ChangeProposal *RecoveredChangeProposal
	// TurnChangeProposalID and ExpectedHeadSHA are the Change Proposal and
	// starting head that the Turn was pinned to.
	TurnChangeProposalID string
	ExpectedHeadSHA      string
	// ReviewerActorID is the bootstrapped reviewer actor, or zero.
	ReviewerActorID int64
}

// RecoveredChangeProposal is the current Change Proposal of a recovered Turn.
type RecoveredChangeProposal struct {
	ID                string
	HeadRef           string
	BaseRef           string
	PullRequestID     int64
	PullRequestNumber int64
}

// Clone returns a copy that shares no mutable state with recovery.
func (recovery Recovery) Clone() Recovery {
	if recovery.ChangeProposal != nil {
		proposal := *recovery.ChangeProposal
		recovery.ChangeProposal = &proposal
	}
	return recovery
}

// RecoverySource is implemented by a recovery capability context that
// carries a GitHub Recovery.
type RecoverySource interface {
	GitHubRecovery() Recovery
}

// RecoveryOf returns the GitHub Recovery bound to a recovery scope.
func RecoveryOf(scope mcp.ToolScope) (Recovery, bool) {
	source, ok := scope.Context.(RecoverySource)
	if !ok {
		return Recovery{}, false
	}
	return source.GitHubRecovery(), true
}

// RecoveredMutationPorts returns the publication record of a reservation that
// recovery reconciles.
type RecoveredMutationPorts interface {
	RecoveredMutation(id string) (PublicationRecord, bool)
}

// reconciliationScope is the recovered Turn with its GitHub Recovery.
type reconciliationScope struct {
	Recovery
	Turn recoveredTurn
}

type recoveredTurn struct {
	ID                 string
	AgentParticipantID string
	AgentSessionID     string
	ExecutionEpoch     int64
	ChangeProposalID   string
	ExpectedHeadSHA    string
}

// recoveredMutation is one reservation with its publication record.
type recoveredMutation struct {
	ID                 string
	AgentTurnID        string
	ExecutionEpoch     int64
	InvocationNumber   int64
	OperationID        string
	ToolName           string
	Request            json.RawMessage
	State              mcp.MutationState
	ExternalService    string
	ExternalResourceID string
	ExpectedSHA        string
	ProposedSHA        string
	HistoryPublication bool
	Result             json.RawMessage
}

// recoveredInvocation binds a recovery invocation to its GitHub Recovery and
// the publication record of the reservation.
func recoveredInvocation(scope mcp.ToolScope, ports mcp.TurnPorts, reservation mcp.MutationReservation) (reconciliationScope, recoveredMutation, bool) {
	recovery, ok := RecoveryOf(scope)
	records, recorded := ports.(RecoveredMutationPorts)
	if !ok || !recorded {
		return reconciliationScope{}, recoveredMutation{}, false
	}
	record, found := records.RecoveredMutation(reservation.ID)
	if !found || record.ID != reservation.ID || record.Provenance != reservation.Provenance || record.ToolName != reservation.ToolName ||
		record.OperationID != reservation.OperationID || record.State != reservation.State || record.Metadata != reservation.Metadata {
		return reconciliationScope{}, recoveredMutation{}, false
	}
	return reconciliationScope{
		Recovery: recovery,
		Turn: recoveredTurn{
			ID: scope.AgentTurnID, AgentParticipantID: scope.AgentParticipantID, AgentSessionID: scope.AgentSessionID,
			ExecutionEpoch: scope.ExecutionEpoch, ChangeProposalID: recovery.TurnChangeProposalID, ExpectedHeadSHA: recovery.ExpectedHeadSHA,
		},
	}, recoveredMutation{
		ID: reservation.ID, AgentTurnID: reservation.Provenance.AgentTurnID, ExecutionEpoch: reservation.Provenance.ExecutionEpoch,
		InvocationNumber: record.InvocationNumber, OperationID: reservation.OperationID, ToolName: reservation.ToolName,
		Request: reservation.Arguments, State: reservation.State, ExternalService: reservation.Metadata.ExternalService,
		ExternalResourceID: reservation.Metadata.ExternalResourceID, ExpectedSHA: reservation.Metadata.ExpectedSHA,
		ProposedSHA: record.ProposedSHA, HistoryPublication: record.HistoryPublication, Result: reservation.Result,
	}, true
}

// ValidRecovery reports whether a recovery scope may reconcile the recorded
// reservation: its Role, current or retired, holds credential authority for
// the tool, the recovered Turn and Change Proposal are complete and
// consistent, the reservation belongs to the fenced execution, and its
// reserved request carries its operation identity. Recovery bindings check it
// before dispatching any tool; the GitHub tools check it again.
func ValidRecovery(policies role.PolicyCatalog, scope mcp.ToolScope, ports mcp.TurnPorts, reservation mcp.MutationReservation) bool {
	reconciliation, mutation, ok := recoveredInvocation(scope, ports, reservation)
	return ok && validReconciliation(policies, reconciliation, mutation)
}

func validReconciliation(policies role.PolicyCatalog, reconciliation reconciliationScope, mutation recoveredMutation) bool {
	if !validReconciliationScope(policies, reconciliation, mutation) {
		return false
	}
	callerOperationID, err := mcp.OperationIDArgument(mutation.Request)
	if err != nil || callerOperationID != mutation.OperationID {
		return false
	}
	_, err = githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: reconciliation.WorkflowID, AgentParticipantID: reconciliation.Turn.AgentParticipantID, OperationID: mutation.ID,
	})
	return err == nil
}

// ReconcileMutation implements mcp.MutationReconciler for the GitHub tools.
func (tool mutationTool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	return tool.provider.reconcileMutation(ctx, invocation, reservation)
}
