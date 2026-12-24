package coordinator

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// RecoveredTurn is a Turn execution of the coordinator that lost its
// authority, as the execution platform persisted it: the submitted Turn
// request and the execution key. Publication is the platform's persisted
// publication evidence of the reservation being reconciled, which the
// provider's MCP tools reconcile from and the coordinator passes through
// unread; a binding that has none leaves it nil, and those tools then
// refuse to reconcile.
type RecoveredTurn struct {
	Request     turnexecution.TurnRequest
	Key         execution.Key
	Publication mcp.PublishedMutation
}

// Recovery rebuilds the credential-free mutation recovery scope of a
// recovered Turn for reservation, from what the platform persisted and never
// from a live registration: the recovered execution's identity, the
// recovery ports, which read the coordinator's record of the Turn's
// activation, and, through the provider (Provider.Recovery), the provider's
// recovery context of the Turn's Work Item and of the Change Proposal the
// Turn worked on at its pinned head, if any, the provider's ports around
// the coordinator's, which return the reservation's publication evidence,
// and the recovery grant of the Turn's Role. A request that is not a
// coordinator Turn, a Session that is not the Session of the activation's
// Participant, a reservation of another execution, or a reservation of one
// of the provider's tools that its recovered scope does not admit is
// refused.
func (coordinator *Coordinator) Recovery(ctx context.Context, recovered RecoveredTurn, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	turn, err := DecodeTurn(recovered.Request.Intent)
	if err != nil {
		return mcp.MutationRecovery{}, fmt.Errorf("%w: %w", mcp.ErrInvalidMutationReconciliation, err)
	}
	key := recovered.Key
	if !turn.requests(recovered.Request.ID) || recovered.Request.SessionID != key.AgentSessionID ||
		reservation.Provenance.AgentTurnID != key.AgentTurnID || reservation.Provenance.ExecutionEpoch != key.ExecutionEpoch {
		return mcp.MutationRecovery{}, fmt.Errorf("%w: the reservation is not of the recovered Turn %s", mcp.ErrInvalidMutationReconciliation, recovered.Request.ID)
	}
	state, err := coordinator.turnActivation(ctx, turn)
	if err != nil {
		return mcp.MutationRecovery{}, err
	}
	// Only the Session of the Participant that the activation names held
	// the Turn (Q22): a request and key of another Participant's Session,
	// even consistent ones, recover nothing.
	participant, found := state.item.Participant(turn.Profile)
	if !found || participant.ID != state.activation.Participant || participant.ID != key.AssignmentID || participant.SessionID != key.AgentSessionID {
		return mcp.MutationRecovery{}, fmt.Errorf("%w: the recovered Session is not the Session of the Participant of activation %s", mcp.ErrInvalidMutationReconciliation, turn.Activation)
	}
	var proposal json.RawMessage
	var head string
	if turn.ChangeProposal != nil {
		proposal, head = turn.ChangeProposal.Reference, turn.ChangeProposal.Head
	}
	recovery, err := coordinator.config.Provider.Recovery(integration.TurnRecovery{
		WorkItem: coordinator.turnReference(turn, state.item), ClosesIssue: state.definition.ClosesOnMerge(), ChangeProposal: proposal, Head: head, Role: turn.Role, Policies: coordinator.config.Policies,
		Scope: mcp.ToolScope{
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			Correlation: mcp.Correlation{
				Owner:  mcp.Label{Key: "work_item", Value: turn.WorkItem},
				Labels: []mcp.Label{{Key: "role", Value: string(turn.Role)}},
			},
		},
		// Reconciliation reads durable state only, so the recovered
		// authority carries no Runtime Profile identity.
		Ports: recoveryPorts{
			authority: execution.TurnAuthority{Key: execution.Key{
				AssignmentID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			}},
			coordinator: coordinator, turn: turn, requestID: recovered.Request.ID,
		},
		Publication: recovered.Publication, Reservation: reservation,
	})
	if err != nil {
		return mcp.MutationRecovery{}, fmt.Errorf("recover Turn %s: %w", recovered.Request.ID, err)
	}
	return recovery, nil
}

// recoveryPorts are the coordinator's ports of a recovered Turn
// (integration.RecoveryPorts). They read what the Turn recorded, and record
// nothing but, in the conversation, what the Turn is found to have said: the
// execution lost its authority.
type recoveryPorts struct {
	authority   execution.TurnAuthority
	coordinator *Coordinator
	turn        Turn
	requestID   string
}

var _ integration.RecoveryPorts = recoveryPorts{}

// CollaborationLedger is the Work Item collaboration that the clarification
// group reconciles a recovered mutation against.
func (ports recoveryPorts) CollaborationLedger() clarification.RecoveryLedger {
	return collaborationLedger{Collaboration: ports.coordinator.config.Repositories.Collaboration, coordinator: ports.coordinator, turn: ports.turn}
}

// collaborationLedger is the collaboration repository as the clarification
// group's recovery ledger, with every optional ledger.
type collaborationLedger struct {
	repository.Collaboration
	coordinator *Coordinator
	turn        Turn
}

var (
	_ clarification.RequestRejectionLedger    = collaborationLedger{}
	_ clarification.NonPublicationLedger      = collaborationLedger{}
	_ clarification.ResolutionRejectionLedger = collaborationLedger{}
	_ clarification.AssessmentEffectLedger    = collaborationLedger{}
)

func (ledger collaborationLedger) ConfirmClarificationPublication(ctx context.Context, workItem, round string, source collaboration.Source) error {
	return ledger.coordinator.confirmQuestions(ctx, ledger.turn, workItem, round, source)
}

func (ports recoveryPorts) Authority() execution.TurnAuthority { return ports.authority }

// CompleteStage refuses: a recovered execution declares nothing.
func (recoveryPorts) CompleteStage(context.Context, completestage.Request, definition.Evidence) (definition.Declaration, error) {
	return definition.Declaration{}, fmt.Errorf("a recovered Turn declares no outcome: %w", execution.ErrAuthorityLost)
}

func (ports recoveryPorts) Recorded(ctx context.Context) (completestage.Recorded, bool, error) {
	return ports.coordinator.recorded(ctx, ports.turn, ports.requestID)
}
