package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// CoordinatorRepositories binds the configurable coordinator's repositories
// (internal/coordinator/repository) to the Store's database: provider-neutral
// coordinator tables in the same database as the execution platform, so a
// fenced Work Item write re-checks the authority of a Turn execution inside
// its own transaction.
//
// SaveFenced holds the platform's authority transactionally rather than
// trusting the fence's own report: it accepts only a fence that this Store
// issued for a claimed Turn execution (the execution's ledger or its Agent
// Turn authority), resolves that fence's private lease, and validates the
// complete lease chain (owner token, execution epoch, control revision, and
// the live Turn, job, and slot leases) under row locks in the transaction
// that writes the Work Item. Any other fence identifies no claim of this
// platform and is refused as lost authority, so a fence that merely reports
// itself valid never stands in for the check.
func (store *Store) CoordinatorRepositories() repository.Repositories {
	return repository.Repositories{Snapshots: coordinatorSnapshots{store: store}, WorkItems: coordinatorWorkItems{store: store}}
}

// heldTurnLease is a fence this Store issued for one claimed Turn execution.
type heldTurnLease interface {
	heldTurnLease() AgentTurnLease
}

func (ledger *turnLedger) heldTurnLease() AgentTurnLease { return ledger.lease }

func (f agentTurnFence) heldTurnLease() AgentTurnLease { return f.lease }

// holdTurnAuthority validates the authority of fence inside tx and keeps its
// row locks until tx ends. A fence this Store did not issue, or whose
// authority does not name its own lease, is lost authority. A fenced save is
// a mutation's write, so it holds the authority exactly as the mutation
// ledger's writes do: the Session must be ACTIVE under automation control,
// never still CREATING, and the claim must be exactly the fence's.
func holdTurnAuthority(ctx context.Context, tx pgx.Tx, fence execution.AuthorityFence, action string) error {
	held, ok := fence.(heldTurnLease)
	if !ok {
		return AuthorityError(fmt.Errorf("%s: the fence is no claim of this platform: %w", action, ErrAgentTurnFenceLost))
	}
	lease := held.heldTurnLease()
	if authority := fence.Authority(); authority.Key != lease.ExecutionKey() || authority.ControlRevision != lease.ControlRevision {
		return AuthorityError(fmt.Errorf("%s: the fence's authority is not its lease: %w", action, ErrAgentTurnFenceLost))
	}
	if !validUUID(lease.ID) || !validUUID(lease.AgentSessionID) || !validUUID(lease.OwnerToken) || lease.ExecutionEpoch <= 0 || lease.ControlRevision <= 0 {
		return AuthorityError(ErrAgentTurnFenceLost)
	}
	_, err := validateAgentTurnLeaseTx(ctx, tx, lease, action, false, true, " FOR UPDATE")
	return AuthorityError(err)
}

// commitCoordinatorTx commits a coordinator write. PostgreSQL reports a
// COMMIT it refused, such as a deferred constraint violation, as a server
// error, after which nothing was stored. Any other COMMIT failure, such as a
// connection lost while COMMIT was in flight or a cancelled context, leaves
// the outcome unknown: the write may have committed. It is
// repository.ErrOutcomeUnknown, so the caller reads the stored state again
// instead of treating the write as failed.
func commitCoordinatorTx(ctx context.Context, tx pgx.Tx, action string) error {
	err := tx.Commit(ctx)
	if err == nil {
		return nil
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		return fmt.Errorf("commit %s: %w", action, err)
	}
	return fmt.Errorf("commit %s: %w: %w", action, repository.ErrOutcomeUnknown, err)
}

type coordinatorSnapshots struct{ store *Store }

func (snapshots coordinatorSnapshots) Put(ctx context.Context, snapshot repository.DefinitionSnapshot) error {
	if err := repository.ValidateSnapshot(snapshot); err != nil {
		return err
	}
	tx, err := snapshots.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Definition snapshot write: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_definition_snapshots (hash, canonical) VALUES ($1, $2)
ON CONFLICT (hash) DO NOTHING`, snapshot.Hash, snapshot.Canonical); err != nil {
		return fmt.Errorf("store Definition snapshot %s: %w", snapshot.Hash, err)
	}
	return commitCoordinatorTx(ctx, tx, "Definition snapshot write")
}

func (snapshots coordinatorSnapshots) Get(ctx context.Context, hash string) (repository.DefinitionSnapshot, error) {
	var canonical []byte
	err := snapshots.store.pool.QueryRow(ctx, `SELECT canonical FROM coordinator_definition_snapshots WHERE hash = $1`, hash).Scan(&canonical)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.DefinitionSnapshot{}, fmt.Errorf("Definition snapshot %s: %w", hash, repository.ErrNotFound)
	}
	if err != nil {
		return repository.DefinitionSnapshot{}, fmt.Errorf("read Definition snapshot %s: %w", hash, err)
	}
	return repository.DefinitionSnapshot{Hash: hash, Canonical: canonical}, nil
}

type coordinatorWorkItems struct{ store *Store }

func (items coordinatorWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	tx, err := items.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return repository.WorkItem{}, fmt.Errorf("begin Work Item creation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if item.ID != "" {
		// The Work Item lock serializes a concurrent creation of the same
		// Work Item, so the second one returns the first unchanged.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('coordinator-work-item:' || $1, 0))`, item.ID); err != nil {
			return repository.WorkItem{}, fmt.Errorf("lock Work Item %s: %w", item.ID, err)
		}
		stored, found, err := loadWorkItemTx(ctx, tx, item.ID, "")
		if err != nil {
			return repository.WorkItem{}, err
		}
		if found {
			return stored, fmt.Errorf("Work Item %s: %w", item.ID, repository.ErrExists)
		}
	}
	stored, err := snapshotsStoredTx(ctx, tx, item)
	if err != nil {
		return repository.WorkItem{}, err
	}
	if err := repository.Validate(nil, item, stored); err != nil {
		return repository.WorkItem{}, err
	}
	created := item.Clone()
	created.Revision = 1
	if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_work_items (id, subject, workflow, revision) VALUES ($1, $2, $3, $4)`,
		created.ID, []byte(created.Subject), created.Workflow, created.Revision); err != nil {
		return repository.WorkItem{}, fmt.Errorf("create Work Item %s: %w", created.ID, err)
	}
	if err := writeWorkItemTx(ctx, tx, nil, created); err != nil {
		return repository.WorkItem{}, err
	}
	if err := commitCoordinatorTx(ctx, tx, "Work Item creation"); err != nil {
		return repository.WorkItem{}, err
	}
	return created.Clone(), nil
}

func (items coordinatorWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	tx, err := items.store.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return repository.WorkItem{}, fmt.Errorf("begin Work Item read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	item, found, err := loadWorkItemTx(ctx, tx, id, "")
	if err != nil {
		return repository.WorkItem{}, err
	}
	if !found {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: %w", id, repository.ErrNotFound)
	}
	if err := tx.Commit(ctx); err != nil {
		return repository.WorkItem{}, fmt.Errorf("commit Work Item read: %w", err)
	}
	return item, nil
}

func (items coordinatorWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	return items.save(ctx, item, nil)
}

func (items coordinatorWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if fence == nil {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: a fenced save needs a fence: %w", item.ID, repository.ErrInvalid)
	}
	return items.save(ctx, item, fence)
}

// save stores item at its next revision in one transaction. With a fence,
// the transaction first holds the fence's Turn authority (see
// CoordinatorRepositories), so the write commits only while that authority
// holds; the platform rows it locks are always locked before the Work Item.
func (items coordinatorWorkItems) save(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	tx, err := items.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return repository.WorkItem{}, fmt.Errorf("begin Work Item save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if fence != nil {
		if err := holdTurnAuthority(ctx, tx, fence, "save fenced Work Item"); err != nil {
			return repository.WorkItem{}, err
		}
	}
	stored, found, err := loadWorkItemTx(ctx, tx, item.ID, " FOR UPDATE")
	if err != nil {
		return repository.WorkItem{}, err
	}
	if !found {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: %w", item.ID, repository.ErrNotFound)
	}
	if item.Revision != stored.Revision {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s at revision %d: %w", item.ID, item.Revision, repository.ErrStale)
	}
	snapshotStored, err := snapshotsStoredTx(ctx, tx, item)
	if err != nil {
		return repository.WorkItem{}, err
	}
	if err := repository.Validate(&stored, item, snapshotStored); err != nil {
		return repository.WorkItem{}, err
	}
	saved := item.Clone()
	saved.Revision = stored.Revision + 1
	if _, err := tx.Exec(ctx, `UPDATE coordinator_work_items SET revision = $2, updated_at = clock_timestamp() WHERE id = $1`, saved.ID, saved.Revision); err != nil {
		return repository.WorkItem{}, fmt.Errorf("save Work Item %s: %w", saved.ID, err)
	}
	if err := writeWorkItemTx(ctx, tx, &stored, saved); err != nil {
		return repository.WorkItem{}, err
	}
	if err := commitCoordinatorTx(ctx, tx, "Work Item save"); err != nil {
		return repository.WorkItem{}, err
	}
	return saved.Clone(), nil
}

// snapshotsStoredTx reads which Definition snapshots item's Attempts name
// and returns the lookup that repository.Validate needs.
func snapshotsStoredTx(ctx context.Context, tx pgx.Tx, item repository.WorkItem) (func(string) bool, error) {
	hashes := make([]string, 0, len(item.Attempts))
	for _, attempt := range item.Attempts {
		hashes = append(hashes, attempt.Definition)
	}
	rows, err := tx.Query(ctx, `SELECT hash FROM coordinator_definition_snapshots WHERE hash = ANY($1)`, hashes)
	if err != nil {
		return nil, fmt.Errorf("read Definition snapshots: %w", err)
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read Definition snapshots: %w", err)
	}
	found := make(map[string]bool, len(stored))
	for _, hash := range stored {
		found[hash] = true
	}
	return func(hash string) bool { return found[hash] }, nil
}

// writeWorkItemTx writes the rows of next that differ from stored, which
// repository.Validate accepted as a change of stored (nil when next is
// new): new Participants, and every Attempt and activation with its
// current state and declaration.
func writeWorkItemTx(ctx context.Context, tx pgx.Tx, stored *repository.WorkItem, next repository.WorkItem) error {
	known := 0
	if stored != nil {
		known = len(stored.Participants)
	}
	for position, participant := range next.Participants[known:] {
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_participants (work_item_id, "position", id, profile, session_id) VALUES ($1, $2, $3, $4, $5)`,
			next.ID, known+position, participant.ID, participant.Profile, participant.SessionID); err != nil {
			return fmt.Errorf("store Participant %s of Work Item %s: %w", participant.ID, next.ID, err)
		}
	}
	for _, attempt := range next.Attempts {
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_attempts (work_item_id, number, definition_hash, source_commit, state) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (work_item_id, number) DO UPDATE SET state = EXCLUDED.state
WHERE coordinator_attempts.state IS DISTINCT FROM EXCLUDED.state`,
			next.ID, attempt.Number, attempt.Definition, attempt.SourceCommit, string(attempt.State)); err != nil {
			return fmt.Errorf("store Attempt %d of Work Item %s: %w", attempt.Number, next.ID, err)
		}
		// Activations are written in order, so an activation that ends is
		// written before one that starts in the same save.
		for position, activation := range attempt.Activations {
			if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_activations (
    work_item_id, attempt_number, "position", id, stage, trigger, state, participant_id, turn_request_id,
    outcome, outcome_head, outcome_summary, outcome_operation
)
VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''), NULLIF($11, ''), NULLIF($12, ''), NULLIF($13, ''))
ON CONFLICT (work_item_id, attempt_number, "position") DO UPDATE SET
    state = EXCLUDED.state, outcome = EXCLUDED.outcome, outcome_head = EXCLUDED.outcome_head,
    outcome_summary = EXCLUDED.outcome_summary, outcome_operation = EXCLUDED.outcome_operation
WHERE (coordinator_activations.state, coordinator_activations.outcome, coordinator_activations.outcome_head,
       coordinator_activations.outcome_summary, coordinator_activations.outcome_operation)
      IS DISTINCT FROM (EXCLUDED.state, EXCLUDED.outcome, EXCLUDED.outcome_head, EXCLUDED.outcome_summary, EXCLUDED.outcome_operation)`,
				next.ID, attempt.Number, position, activation.ID, activation.Stage, activation.Trigger, string(activation.State),
				activation.Participant, activation.TurnRequestID, activation.Outcome, activation.OutcomeHead,
				activation.OutcomeSummary, activation.OutcomeOperation); err != nil {
				return fmt.Errorf("store activation %s of Work Item %s: %w", activation.ID, next.ID, err)
			}
		}
	}
	return nil
}

// loadWorkItemTx reads one Work Item aggregate; lock is empty or a row lock
// clause for the Work Item row.
func loadWorkItemTx(ctx context.Context, tx pgx.Tx, id, lock string) (repository.WorkItem, bool, error) {
	var item repository.WorkItem
	var subject []byte
	err := tx.QueryRow(ctx, `SELECT id, subject, workflow, revision FROM coordinator_work_items WHERE id = $1`+lock, id).
		Scan(&item.ID, &subject, &item.Workflow, &item.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.WorkItem{}, false, nil
	}
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	item.Subject = json.RawMessage(bytes.Clone(subject))
	rows, err := tx.Query(ctx, `SELECT id, profile, session_id FROM coordinator_participants WHERE work_item_id = $1 ORDER BY "position"`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Participants of Work Item %s: %w", id, err)
	}
	item.Participants, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Participant, error) {
		var participant repository.Participant
		err := row.Scan(&participant.ID, &participant.Profile, &participant.SessionID)
		return participant, err
	})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Participants of Work Item %s: %w", id, err)
	}
	rows, err = tx.Query(ctx, `SELECT number, definition_hash, source_commit, state FROM coordinator_attempts WHERE work_item_id = $1 ORDER BY number`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Attempts of Work Item %s: %w", id, err)
	}
	item.Attempts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Attempt, error) {
		var attempt repository.Attempt
		err := row.Scan(&attempt.Number, &attempt.Definition, &attempt.SourceCommit, &attempt.State)
		return attempt, err
	})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Attempts of Work Item %s: %w", id, err)
	}
	rows, err = tx.Query(ctx, `
SELECT attempt_number, id, stage, trigger, state, COALESCE(participant_id, ''), COALESCE(turn_request_id, ''),
       COALESCE(outcome, ''), COALESCE(outcome_head, ''), COALESCE(outcome_summary, ''), COALESCE(outcome_operation, '')
FROM coordinator_activations WHERE work_item_id = $1 ORDER BY attempt_number, "position"`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the activations of Work Item %s: %w", id, err)
	}
	defer rows.Close()
	for rows.Next() {
		var number int
		var activation repository.Activation
		if err := rows.Scan(&number, &activation.ID, &activation.Stage, &activation.Trigger, &activation.State, &activation.Participant,
			&activation.TurnRequestID, &activation.Outcome, &activation.OutcomeHead, &activation.OutcomeSummary, &activation.OutcomeOperation); err != nil {
			return repository.WorkItem{}, false, fmt.Errorf("read the activations of Work Item %s: %w", id, err)
		}
		if number < 1 || number > len(item.Attempts) || item.Attempts[number-1].Number != number {
			return repository.WorkItem{}, false, fmt.Errorf("Work Item %s has an activation of the unknown Attempt %d", id, number)
		}
		item.Attempts[number-1].Activations = append(item.Attempts[number-1].Activations, activation)
	}
	if err := rows.Err(); err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the activations of Work Item %s: %w", id, err)
	}
	return item, true, nil
}
