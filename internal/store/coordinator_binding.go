package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/mcp"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// CoordinatorSessions provisions the Agent Sessions of the configurable
// coordinator's Participants on runtime, the Runtime Profile that the
// coordinator binds them to, with the repository environment of the
// Session request folded in when it has one (decision 0012): its image,
// platform, and requirements, which the launch qualifies. The owner of
// each Session is the Participant's Work Item: an owner of kind
// coordinator.OwnerKind whose ID is the Work Item's ID (decision D-OWN).
// Provisioning first records the Runtime Profile's canonical contract, so
// the Participant's protected state stays resolvable after the configured
// Catalog no longer holds that profile; both steps are idempotent, so
// provisioning an already provisioned Session of the same Participant and
// Work Item with the same binding succeeds without change.
func (store *Store) CoordinatorSessions(runtime runtimeprofile.Profile) coordinator.Sessions {
	return coordinatorSessions{store: store, runtime: runtime}
}

type coordinatorSessions struct {
	store   *Store
	runtime runtimeprofile.Profile
}

// ProvisionSession provisions the Participant's Session on the Runtime
// Profile with the repository environment folded in. A Session that is
// already provisioned is provisioned again on the Runtime Profile binding
// its Participant recorded, which checks it without reading the
// repository environment.
func (sessions coordinatorSessions) ProvisionSession(ctx context.Context, session coordinator.ParticipantSession) error {
	owner := workItemOwner(session.WorkItem)
	participant, err := scanAgentParticipant(sessions.store.pool.QueryRow(ctx, agentParticipantSelect+`
WHERE id = (SELECT agent_participant_id FROM agent_sessions WHERE id = $1)`, session.Session))
	if err == nil {
		return sessions.store.ProvisionAgentSession(ctx, AgentSessionProvision{
			Owner: owner, ParticipantID: session.Participant, SessionID: session.Session, Runtime: participant.RuntimeBinding(),
		})
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read the Agent Session %s: %w", session.Session, err)
	}
	runtime := sessions.runtime
	environment, err := session.Environment(ctx)
	if err != nil {
		return err
	}
	if environment != nil {
		if runtime, err = environment.Apply(runtime); err != nil {
			return fmt.Errorf("fold the repository environment into Runtime Profile %s/%s: %w", runtime.Contract().Name, runtime.Contract().Version, err)
		}
	}
	if err := sessions.store.RecordRuntimeProfileContract(ctx, runtime); err != nil {
		return err
	}
	return sessions.store.ProvisionAgentSession(ctx, AgentSessionProvision{
		Owner: owner, ParticipantID: session.Participant, SessionID: session.Session, Runtime: runtime.Binding(),
	})
}

// Reactivate cancels every scheduled retention generation of the Work
// Item's owner and returns the Participants of the owner whose retained
// state was collected. A collection that is already authorized is
// ErrParticipantCollectionIrrevocable until it finishes; the caller
// retries it.
func (retention coordinatorRetention) Reactivate(ctx context.Context, workItem string) ([]string, error) {
	owner := workItemOwner(workItem)
	rows, err := retention.store.pool.Query(ctx, `
SELECT retention_token FROM participant_retention_generations
WHERE owner_kind = $1 AND owner_id = $2 AND status IN ('SCHEDULED', 'COLLECTING')
ORDER BY created_at`, owner.Kind, owner.ID)
	if err != nil {
		return nil, fmt.Errorf("read the Participant retention of Work Item %s: %w", workItem, err)
	}
	tokens, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the Participant retention of Work Item %s: %w", workItem, err)
	}
	for _, token := range tokens {
		if err := retention.store.CancelParticipantRetention(ctx, owner, token); err != nil {
			return nil, fmt.Errorf("cancel the Participant retention of Work Item %s: %w", workItem, err)
		}
	}
	rows, err = retention.store.pool.Query(ctx, `
SELECT id::text FROM agent_participants WHERE owner_kind = $1 AND owner_id = $2 AND state_deleted_at IS NOT NULL ORDER BY id`, owner.Kind, owner.ID)
	if err != nil {
		return nil, fmt.Errorf("read the collected Participants of Work Item %s: %w", workItem, err)
	}
	collected, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the collected Participants of Work Item %s: %w", workItem, err)
	}
	return collected, nil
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
