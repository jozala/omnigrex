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
// coordinator binds them to. Each Participant is an owner of kind
// coordinator.OwnerKind whose ID is the Participant's ID. Provisioning
// first records runtime's canonical contract, so the Participant's
// protected state stays resolvable after the configured Catalog no longer
// holds that profile; both steps are idempotent, so provisioning an already
// provisioned Session of the same Participant succeeds without change.
func (store *Store) CoordinatorSessions(runtime runtimeprofile.Profile) coordinator.Sessions {
	return coordinatorSessions{store: store, runtime: runtime}
}

type coordinatorSessions struct {
	store   *Store
	runtime runtimeprofile.Profile
}

func (sessions coordinatorSessions) ProvisionSession(ctx context.Context, participantID, sessionID string) error {
	if err := sessions.store.RecordRuntimeProfileContract(ctx, sessions.runtime); err != nil {
		return err
	}
	return sessions.store.ProvisionAgentSession(ctx, AgentSessionProvision{
		Owner:         Owner{Kind: coordinator.OwnerKind, ID: participantID},
		ParticipantID: participantID, SessionID: sessionID, Runtime: sessions.runtime.Binding(),
	})
}

// CoordinatorExecutions binds the platform work of the configurable
// coordinator's owners to it: claimed Turn executions to their application
// hooks, and the mutations of recovered executions to their recovery
// scopes, with the reservation's persisted publication evidence. Work of
// any other owner fails closed.
type CoordinatorExecutions struct {
	Coordinator *coordinator.Coordinator
}

var (
	_ TurnApplications   = CoordinatorExecutions{}
	_ MutationRecoveries = CoordinatorExecutions{}
)

func (executions CoordinatorExecutions) Bind(claimed TurnExecution) (turnexecution.TurnApplication, error) {
	if err := coordinatorOwner(claimed.Owner, claimed.Key.AssignmentID); err != nil {
		return nil, err
	}
	return executions.Coordinator.BindTurn(coordinator.ClaimedTurn{
		Request: claimed.Request, Key: claimed.Key, Runtime: claimed.Runtime, Ledger: claimed.Ledger, Ports: claimed.Ports, Session: claimed.Session,
	})
}

func (executions CoordinatorExecutions) Recovery(ctx context.Context, recovered RecoveredExecution, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	if err := coordinatorOwner(recovered.Owner, recovered.Key.AssignmentID); err != nil {
		return mcp.MutationRecovery{}, err
	}
	publication := recovered.Publication
	return executions.Coordinator.Recovery(ctx, coordinator.RecoveredTurn{Request: recovered.Request, Key: recovered.Key, Publication: &publication}, reservation)
}

// coordinatorOwner checks that owner is the configurable coordinator's
// owner of the Participant participantID.
func coordinatorOwner(owner Owner, participantID string) error {
	if owner.Kind != coordinator.OwnerKind || owner.ID != participantID {
		return fmt.Errorf("%w: owner kind %q is not the configurable coordinator's", ErrInvalidOwner, owner.Kind)
	}
	return nil
}
