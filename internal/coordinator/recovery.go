package coordinator

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// RecoveredTurn is a Turn execution of the coordinator that lost its
// authority, as the execution platform persisted it: the submitted Turn
// request and the execution key. Publication is the platform's persisted
// publication evidence of the reservation being reconciled, which the GitHub
// tools reconcile from; a binding that has none leaves it nil, and the
// GitHub tools then refuse to reconcile.
type RecoveredTurn struct {
	Request     turnexecution.TurnRequest
	Key         execution.Key
	Publication *mcpgithub.PublicationRecord
}

// Recovery rebuilds the credential-free mutation recovery scope of a
// recovered Turn for reservation, from what the platform persisted and never
// from a live registration: the scope with the Turn's GitHub context (its
// Work Item as WorkflowID, Role, repository, and Issue, and the Change
// Proposal the Turn worked on at its pinned head, if any, so that a
// submit_review reconciles against it), the recovery ports,
// which read the coordinator's record of the Turn's activation and return
// the reservation's publication evidence, and the recovery grant of the
// Turn's Role. A request that is not a coordinator Turn, a Session that is
// not the Session of the activation's Participant, a reservation of another
// execution, or a GitHub tool's reservation that
// mcpgithub.ValidRecovery does not admit is refused.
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
	github := mcpgithub.Recovery{
		WorkflowID: turn.WorkItem, Role: turn.Role,
		Repository: mcpgithub.RepositoryScope{ID: turn.Repository.ID, Owner: turn.Repository.Owner, Name: turn.Repository.Name},
		Issue:      mcpgithub.IssueScope{ID: turn.Issue.ID, Number: turn.Issue.Number},
	}
	if proposal := turn.ChangeProposal; proposal != nil {
		// The Turn's intent pins the Change Proposal's identity and head
		// with the head and base branches its request froze, those of the
		// association or of the read that adopted the Pull Request (V7 r2
		// M9), so a recovered mutation reconciles against the branches the
		// Turn worked on. A Change Proposal whose refs were never read heads
		// Omnigrex's branch of the Issue, as concernsChangeProposal reads
		// it, and has no base to reconcile an open_pr against. The Reviewer
		// App's actor ID is not known to the coordinator: the review's
		// operation marker, which names the Work Item, the Participant, and
		// the operation, binds it to the Turn.
		id := strconv.FormatInt(proposal.ID, 10)
		head := proposal.HeadRef
		if head == "" {
			head = turn.branch()
		}
		github.ChangeProposal = &mcpgithub.RecoveredChangeProposal{
			ID: id, HeadRef: head, BaseRef: proposal.BaseRef, PullRequestID: proposal.ID, PullRequestNumber: proposal.Number,
		}
		github.TurnChangeProposalID, github.ExpectedHeadSHA = id, proposal.Head
	}
	recovery := mcp.MutationRecovery{
		Scope: mcp.ToolScope{
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			Correlation: mcp.Correlation{
				Owner:  mcp.Label{Key: "work_item", Value: turn.WorkItem},
				Labels: []mcp.Label{{Key: "role", Value: string(turn.Role)}},
			},
			Context: recoveryContext{github: github},
		},
		// Reconciliation reads durable state only, so the recovered
		// authority carries no Runtime Profile identity.
		Ports: recoveryPorts{
			authority: execution.TurnAuthority{Key: execution.Key{
				AssignmentID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			}},
			coordinator: coordinator, turn: turn, requestID: recovered.Request.ID, publication: recovered.Publication,
		},
		AllowedTools: mcpgithub.RecoveryGrant(coordinator.config.Policies, turn.Role),
	}
	// The recovered scope must be complete and consistent for a GitHub
	// tool's reservation before the tool reconciles it, and the GitHub
	// tools check it again; complete_stage checks its own reservation
	// against the Work Item it names, and the clarification group its
	// reservations against the Work Item's collaboration.
	if !ownReconciliation(reservation.ToolName) && !mcpgithub.ValidRecovery(coordinator.config.Policies, recovery.Scope, recovery.Ports, reservation) {
		return mcp.MutationRecovery{}, fmt.Errorf("%w: the recovery scope of Turn %s does not admit the reservation", mcp.ErrInvalidMutationReconciliation, recovered.Request.ID)
	}
	return recovery, nil
}

// ownReconciliation reports whether a tool reconciles its reservations
// against the coordinator's own records rather than GitHub: complete_stage
// and the mutations of the clarification group.
func ownReconciliation(tool string) bool {
	switch tool {
	case completestage.ToolName, mcp.ToolRequestClarification, mcp.ToolResolveClarification, mcp.ToolAssessHumanInput:
		return true
	}
	return false
}

// recoveryContext is the capability context of a recovered Turn: its GitHub
// Recovery, whose Work Item owns the Turn's collaboration records.
type recoveryContext struct{ github mcpgithub.Recovery }

func (context recoveryContext) CloneCapabilityContext() mcp.CapabilityContext {
	return recoveryContext{github: context.github.Clone()}
}

func (context recoveryContext) GitHubRecovery() mcpgithub.Recovery { return context.github.Clone() }

// ClarificationScope names the Work Item that owns the recovered Turn's
// collaboration records; recovery has no question revision.
func (context recoveryContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.github.WorkflowID}
}

// recoveryPorts are the ports of a recovered Turn. They read what the Turn
// recorded and never record: the execution lost its authority.
type recoveryPorts struct {
	authority   execution.TurnAuthority
	coordinator *Coordinator
	turn        Turn
	requestID   string
	publication *mcpgithub.PublicationRecord
}

var (
	_ completestage.Ports              = recoveryPorts{}
	_ mcpgithub.RecoveredMutationPorts = recoveryPorts{}
	_ clarification.RecoveryPorts      = recoveryPorts{}
)

// CollaborationLedger is the Work Item collaboration that the clarification
// group reconciles a recovered mutation against.
func (ports recoveryPorts) CollaborationLedger() clarification.RecoveryLedger {
	return collaborationLedger{ports.coordinator.config.Repositories.Collaboration}
}

// collaborationLedger is the collaboration repository as the clarification
// group's recovery ledger, with every optional ledger.
type collaborationLedger struct{ repository.Collaboration }

var (
	_ clarification.RequestRejectionLedger    = collaborationLedger{}
	_ clarification.NonPublicationLedger      = collaborationLedger{}
	_ clarification.ResolutionRejectionLedger = collaborationLedger{}
	_ clarification.AssessmentEffectLedger    = collaborationLedger{}
)

func (ledger collaborationLedger) ConfirmClarificationPublication(ctx context.Context, workItem, round string, source collaboration.Source) error {
	return ledger.ConfirmPublication(ctx, workItem, round, source)
}

func (ports recoveryPorts) Authority() execution.TurnAuthority { return ports.authority }

// CompleteStage refuses: a recovered execution declares nothing.
func (recoveryPorts) CompleteStage(context.Context, completestage.Request, definition.Evidence) (definition.Declaration, error) {
	return definition.Declaration{}, fmt.Errorf("a recovered Turn declares no outcome: %w", execution.ErrAuthorityLost)
}

func (ports recoveryPorts) Recorded(ctx context.Context) (completestage.Recorded, bool, error) {
	return ports.coordinator.recorded(ctx, ports.turn, ports.requestID)
}

func (ports recoveryPorts) RecoveredMutation(id string) (mcpgithub.PublicationRecord, bool) {
	if ports.publication == nil || ports.publication.ID != id {
		return mcpgithub.PublicationRecord{}, false
	}
	return *ports.publication, true
}
