package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// coordinatorCollaboration binds the configurable coordinator's
// collaboration repository to the Store's Work Item collaboration: the
// collaboration of the Work Item's owner (workItemOwner), which recovery
// reconciles against through the Store's own methods. The webhook intake
// admits human input through this binding, by the Work Item's
// repository.WorkItem.HumanInputRoute, never through the owner-neutral
// Store.AdmitHumanInput. A Turn's records hold the authority of the fence this
// Store issued for the Turn's execution and are bound to the operation's
// reservation in the Turn's mutation ledger; the Store takes the owner of
// such a record from the Turn's lease.
type coordinatorCollaboration struct{ *Store }

var _ repository.Collaboration = coordinatorCollaboration{}

// Open binds the Work Item's collaboration to its channel. A channel
// without its provider or key, another channel of the Work Item, and a
// channel of another Work Item are repository.ErrInvalid.
func (collaborations coordinatorCollaboration) Open(ctx context.Context, workItem string, channel repository.CollaborationChannel) error {
	err := collaborations.OpenWorkItemCollaboration(ctx, workItemOwner(workItem), channel)
	if errors.Is(err, collaboration.ErrInvalid) || errors.Is(err, ErrParticipantConfigurationConflict) {
		return fmt.Errorf("open the collaboration of Work Item %s on channel %+v: %w: %w", workItem, channel, repository.ErrInvalid, err)
	}
	return err
}

func (collaborations coordinatorCollaboration) Retire(ctx context.Context, workItem string) error {
	return portError(collaborations.RetireCollaborationRounds(ctx, workItem))
}

func (collaborations coordinatorCollaboration) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	return collaborations.GetCollaboration(ctx, workItem)
}

func (collaborations coordinatorCollaboration) Prepare(ctx context.Context, workItem, participant, turn string, lineage ...string) (map[string]json.RawMessage, error) {
	return collaborations.PrepareCollaboration(ctx, workItemOwner(workItem), participant, turn, lineage...)
}

func (collaborations coordinatorCollaboration) Record(ctx context.Context, workItem, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	page, err := collaborations.GetCollaborationRecord(ctx, workItem, participant, turn, collection, index, offset)
	return page, portError(err)
}

// Request records a clarification round of the fenced Turn. A request of a
// Participant whose ACTIVE activation runs a Stage that cannot pause for
// human input is rejected first (repository.WorkItem.CannotPause), without
// a record: the activation's Stage never changes, so the same request is
// rejected the same way again.
func (collaborations coordinatorCollaboration) Request(ctx context.Context, fence execution.AuthorityFence, workItem, operation string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	lease, err := fencedLease(fence)
	if err != nil {
		return collaboration.Round{}, err
	}
	cannotPause, err := collaborations.cannotPause(ctx, workItem, fence.Authority().Key.AssignmentID)
	if err != nil {
		return collaboration.Round{}, err
	}
	if cannotPause {
		return collaboration.Round{}, &collaboration.RequestValidationError{Code: collaboration.StageCannotPause}
	}
	round, err := collaborations.RequestClarification(ctx, lease, operation, questions, preflight)
	return round, portError(err)
}

func (collaborations coordinatorCollaboration) ConfirmPublication(ctx context.Context, workItem, round string, source collaboration.Source) error {
	return portError(collaborations.ConfirmClarificationPublication(ctx, workItem, round, source))
}

func (collaborations coordinatorCollaboration) SaveArtifact(ctx context.Context, fence execution.AuthorityFence, _, id string, artifact collaboration.RenderedPublication) error {
	lease, err := fencedLease(fence)
	if err != nil {
		return err
	}
	return portError(collaborations.SaveCollaborationArtifact(ctx, lease, id, artifact))
}

func (collaborations coordinatorCollaboration) Resolve(ctx context.Context, fence execution.AuthorityFence, _, operation, round string, resolutions []collaboration.Resolution) error {
	lease, err := fencedLease(fence)
	if err != nil {
		return err
	}
	return portError(collaborations.ResolveClarification(ctx, lease, operation, round, resolutions))
}

func (collaborations coordinatorCollaboration) Assess(ctx context.Context, fence execution.AuthorityFence, _, operation string, assessments []collaboration.Assessment) error {
	lease, err := fencedLease(fence)
	if err != nil {
		return err
	}
	return portError(collaborations.AssessHumanInput(ctx, lease, operation, assessments))
}

// AdmitHumanInput admits one human input into the Work Item's collaboration
// by its HumanInputRoute (repository.Collaboration), in one transaction that
// locks the collaboration and then the Work Item, so no write of either
// interleaves: a Work Item without an ACTIVE Attempt, or that does not
// exist, records nothing and returns the zero Receipt. An accepted input
// advances the Work Item's revision. Every other writer that locks both
// locks its Turn's rows first and never holds the Work Item while it waits
// for the collaboration, so this order cannot deadlock with a fenced
// declaration or a clarification record.
func (collaborations coordinatorCollaboration) AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error) {
	tx, err := collaborations.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return collaboration.Receipt{}, fmt.Errorf("begin human input admission: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	state, err := readCollaborationTx(ctx, tx, input.WorkItemID)
	if err != nil {
		return collaboration.Receipt{}, err
	}
	item, found, err := loadWorkItemTx(ctx, tx, input.WorkItemID, " FOR UPDATE")
	if err != nil || !found {
		return collaboration.Receipt{}, err
	}
	attempt, active := item.ActiveAttempt()
	if !active {
		return collaboration.Receipt{}, nil
	}
	restored, err := restoreDefinitionTx(ctx, tx, item.ID, attempt.Definition)
	if err != nil {
		return collaboration.Receipt{}, err
	}
	route := item.HumanInputRoute(restored)
	receipt, err := acceptHumanInputTx(ctx, tx, &state, input, collaboration.Admission{Active: true, ParticipantID: route.Running, Refusal: route.Refusal, RoundsRetired: route.RoundsRetired, Routed: true})
	if err != nil {
		return collaboration.Receipt{}, err
	}
	if receipt.ResponseID != "" {
		if _, err := tx.Exec(ctx, `UPDATE coordinator_work_items SET revision = revision + 1, updated_at = clock_timestamp() WHERE id = $1`, item.ID); err != nil {
			return collaboration.Receipt{}, fmt.Errorf("advance Work Item %s for its human input: %w", item.ID, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return collaboration.Receipt{}, fmt.Errorf("commit human input admission: %w", err)
	}
	return receipt, nil
}

// cannotPause reports whether participant's ACTIVE activation of the Work
// Item runs a Stage that cannot pause for human input
// (repository.WorkItem.CannotPause).
func (collaborations coordinatorCollaboration) cannotPause(ctx context.Context, workItem, participant string) (bool, error) {
	tx, err := collaborations.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return false, fmt.Errorf("begin the Stage read of Work Item %s: %w", workItem, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	item, found, err := loadWorkItemTx(ctx, tx, workItem, "")
	if err != nil || !found {
		return false, err
	}
	attempt, active := item.ActiveAttempt()
	if !active {
		return false, nil
	}
	restored, err := restoreDefinitionTx(ctx, tx, item.ID, attempt.Definition)
	if err != nil {
		return false, err
	}
	return item.CannotPause(restored, participant), nil
}

// restoreDefinitionTx restores the stored Definition snapshot hash of a
// Work Item's Attempt.
func restoreDefinitionTx(ctx context.Context, tx pgx.Tx, workItem, hash string) (definition.Definition, error) {
	var canonical []byte
	if err := tx.QueryRow(ctx, `SELECT canonical FROM coordinator_definition_snapshots WHERE hash = $1`, hash).Scan(&canonical); err != nil {
		return definition.Definition{}, fmt.Errorf("read the Definition snapshot of Work Item %s: %w", workItem, err)
	}
	restored, err := definition.Restore(hash, canonical)
	if err != nil {
		return definition.Definition{}, fmt.Errorf("restore the Definition of Work Item %s: %w", workItem, err)
	}
	return restored, nil
}

// fencedLease is the private lease of a fence this Store issued for a
// claimed Turn execution; any other fence is lost authority.
func fencedLease(fence execution.AuthorityFence) (AgentTurnLease, error) {
	held, ok := fence.(heldTurnLease)
	if !ok {
		return AgentTurnLease{}, AuthorityError(fmt.Errorf("the fence is no claim of this platform: %w", ErrAgentTurnFenceLost))
	}
	return held.heldTurnLease(), nil
}
