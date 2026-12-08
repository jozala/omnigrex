//go:build integration

package testcoordinator

import (
	"context"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
)

// Recovery implements store.MutationRecoveries: the credential-free recovery
// scope of one fenced execution of an owner this coordinator serves, rebuilt
// from the submitted Turn request and the reservation's persisted
// publication evidence, with the recovery grant of the Participant's Role.
func (coordinator *Coordinator) Recovery(ctx context.Context, recovered store.RecoveredExecution, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	owner, err := coordinator.platform.owner(recovered.Owner)
	if err != nil {
		return mcp.MutationRecovery{}, err
	}
	decoded, err := decodeIntent(recovered.Request)
	if err != nil {
		return mcp.MutationRecovery{}, err
	}
	mutation, err := owner.platform.config.Store.ExecutionMutation(ctx, recovered.Key, reservation.ID)
	if err != nil {
		return mcp.MutationRecovery{}, err
	}
	repository := owner.repository
	scope := mcpgithub.Recovery{
		WorkflowID: owner.owner.ID, Role: decoded.Role,
		Repository: mcpgithub.RepositoryScope{ID: repository.ID, Owner: repository.Owner, Name: repository.Name},
		Issue:      mcpgithub.IssueScope{ID: repository.IssueID, Number: repository.IssueNumber},
	}
	if proposal := decoded.ChangeProposal; proposal != nil {
		scope.ChangeProposal = &mcpgithub.RecoveredChangeProposal{
			ID: proposal.ID, HeadRef: proposal.HeadRef, BaseRef: proposal.BaseRef,
			PullRequestID: proposal.PullRequestID, PullRequestNumber: proposal.PullRequestNumber,
		}
		scope.TurnChangeProposalID, scope.ExpectedHeadSHA = proposal.ID, proposal.HeadSHA
	}
	// Reconciliation reads durable external state only, so the recovered
	// scope carries no Runtime Profile identity.
	key := execution.Key{
		AssignmentID: recovered.Key.AssignmentID, AgentSessionID: recovered.Key.AgentSessionID,
		AgentTurnID: recovered.Key.AgentTurnID, ExecutionEpoch: recovered.Key.ExecutionEpoch,
	}
	recovery := mcp.MutationRecovery{
		Scope: mcp.ToolScope{
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			Correlation: mcptest.Correlation(owner.owner.ID, decoded.Role), Context: mcptest.RecoveryContext{GitHub: scope},
		},
		Ports: recoveryPorts{
			authority: execution.TurnAuthority{Key: key}, ledger: owner.platform.config.Store,
			record: mcpgithub.PublicationRecord{
				MutationReservation: mcp.MutationReservation{
					ID: mutation.ID, Provenance: mcp.MutationProvenance{AgentTurnID: mutation.AgentTurnID, ExecutionEpoch: mutation.ExecutionEpoch},
					OperationID: mutation.OperationID, ToolName: mutation.ToolName, Arguments: mutation.Request,
					Metadata: mcp.MutationMetadata{ExternalService: mutation.ExternalService, ExternalResourceID: mutation.ExternalResourceID, ExpectedSHA: mutation.ExpectedSHA},
					State:    mcp.MutationState(mutation.State), Result: mutation.Result, LastError: mutation.LastError,
				},
				InvocationNumber: mutation.InvocationNumber, ProposedSHA: mutation.ProposedSHA, HistoryPublication: mutation.HistoryPublication,
			},
		},
		AllowedTools: mcpgithub.RecoveryGrant(owner.platform.policies, decoded.Role),
	}
	if !mcpgithub.ValidRecovery(owner.platform.policies, recovery.Scope, recovery.Ports, reservation) {
		return mcp.MutationRecovery{}, mcp.ErrInvalidMutationReconciliation
	}
	return recovery, nil
}

// recoveryPorts are the application ports of one recovered Turn execution:
// the owner-keyed collaboration ledger and the publication evidence of the
// reconciled reservation.
type recoveryPorts struct {
	authority execution.TurnAuthority
	ledger    clarification.RecoveryLedger
	record    mcpgithub.PublicationRecord
}

var (
	_ mcpgithub.RecoveredMutationPorts = recoveryPorts{}
	_ clarification.RecoveryPorts      = recoveryPorts{}
)

func (ports recoveryPorts) Authority() execution.TurnAuthority { return ports.authority }

func (ports recoveryPorts) CollaborationLedger() clarification.RecoveryLedger { return ports.ledger }

func (ports recoveryPorts) RecoveredMutation(id string) (mcpgithub.PublicationRecord, bool) {
	return ports.record, ports.record.ID == id
}
