package store

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/mcp"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// CoordinatorSessions provisions the Agent Sessions of the configurable
// coordinator's Participants on runtime, the Runtime Profile that the
// coordinator binds them to. The owner of each Session is the
// Participant's Work Item: an owner of kind coordinator.OwnerKind whose ID
// is the Work Item's ID (decision D-OWN). Provisioning first records
// runtime's canonical contract, so the Participant's protected state stays
// resolvable after the configured Catalog no longer holds that profile;
// both steps are idempotent, so provisioning an already provisioned Session
// of the same Participant and Work Item succeeds without change.
func (store *Store) CoordinatorSessions(runtime runtimeprofile.Profile) coordinator.Sessions {
	return coordinatorSessions{store: store, runtime: runtime}
}

type coordinatorSessions struct {
	store   *Store
	runtime runtimeprofile.Profile
}

func (sessions coordinatorSessions) ProvisionSession(ctx context.Context, session coordinator.ParticipantSession) error {
	if err := sessions.store.RecordRuntimeProfileContract(ctx, sessions.runtime); err != nil {
		return err
	}
	return sessions.store.ProvisionAgentSession(ctx, AgentSessionProvision{
		Owner:         workItemOwner(session.WorkItem),
		ParticipantID: session.Participant, SessionID: session.Session, Runtime: sessions.runtime.Binding(),
	})
}

// CoordinatorExecutions binds the platform work of the configurable
// coordinator's owners to it: claimed Turn executions to their application
// hooks, and the mutations of recovered executions to their recovery
// scopes, with the reservation's persisted publication evidence. Work of
// any other owner than the Work Item that the Turn request names fails
// closed.
type CoordinatorExecutions struct {
	Coordinator *coordinator.Coordinator
}

var (
	_ TurnApplications   = CoordinatorExecutions{}
	_ MutationRecoveries = CoordinatorExecutions{}
)

func (executions CoordinatorExecutions) Bind(claimed TurnExecution) (turnexecution.TurnApplication, error) {
	if err := coordinatorOwner(claimed.Owner, claimed.Request); err != nil {
		return nil, err
	}
	return executions.Coordinator.BindTurn(coordinator.ClaimedTurn{
		Request: claimed.Request, Key: claimed.Key, Runtime: claimed.Runtime, Ledger: claimed.Ledger, Ports: claimed.Ports, Session: claimed.Session,
	})
}

func (executions CoordinatorExecutions) Recovery(ctx context.Context, recovered RecoveredExecution, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	if err := coordinatorOwner(recovered.Owner, recovered.Request); err != nil {
		return mcp.MutationRecovery{}, err
	}
	publication := recovered.Publication
	return executions.Coordinator.Recovery(ctx, coordinator.RecoveredTurn{Request: recovered.Request, Key: recovered.Key, Publication: &publication}, reservation)
}

// workItemOwner is the platform owner of the Sessions of a Work Item's
// Participants.
func workItemOwner(workItem string) Owner {
	return Owner{Kind: coordinator.OwnerKind, ID: workItem}
}

// coordinatorOwner checks that owner is the configurable coordinator's
// owner of the Work Item that request's Turn belongs to.
func coordinatorOwner(owner Owner, request turnexecution.TurnRequest) error {
	turn, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		return fmt.Errorf("%w: the Turn request %s is not the configurable coordinator's: %w", ErrInvalidOwner, request.ID, err)
	}
	if owner != workItemOwner(turn.WorkItem) {
		return fmt.Errorf("%w: owner %s %q is not the configurable coordinator's owner of Work Item %s", ErrInvalidOwner, owner.Kind, owner.ID, turn.WorkItem)
	}
	return nil
}
