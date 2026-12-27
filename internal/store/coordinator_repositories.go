package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/coordinator"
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
	return repository.Announcing(repository.Repositories{
		Snapshots: coordinatorSnapshots{store: store}, WorkItems: coordinatorWorkItems{store: store}, Collaboration: coordinatorCollaboration{Store: store},
		StartedWorkItems: coordinatorStarted{store: store}, Conversation: coordinatorConversation{store: store},
		Mirroring: coordinatorMirroring{store: store}, Users: coordinatorUsers{store: store},
		Installed:  coordinatorInstalled{store: store},
		ModelCalls: coordinatorModelCalls{store: store},
	}, &store.changes)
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
	created, err := createWorkItemTx(ctx, tx, item)
	if err != nil {
		return created, err
	}
	if err := commitCoordinatorTx(ctx, tx, "Work Item creation"); err != nil {
		return repository.WorkItem{}, err
	}
	return created, nil
}

// createWorkItemTx creates item, or returns the Work Item that exists already
// with ErrExists.
func createWorkItemTx(ctx context.Context, tx pgx.Tx, item repository.WorkItem) (repository.WorkItem, error) {
	if item.ID != "" {
		// The Work Item lock serializes a concurrent creation of the same
		// Work Item, so the second one returns the first unchanged.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('coordinator-work-item:' || $1, 0))`, item.ID); err != nil {
			return repository.WorkItem{}, fmt.Errorf("lock Work Item %s: %w", item.ID, err)
		}
		stored, found, err := loadWorkItemTx(ctx, tx, item.ID, false)
		if err != nil {
			return repository.WorkItem{}, err
		}
		if found {
			return stored, fmt.Errorf("Work Item %s: %w", item.ID, repository.ErrExists)
		}
	}
	item = storedPrecision(item)
	stored, err := snapshotsStoredTx(ctx, tx, item)
	if err != nil {
		return repository.WorkItem{}, err
	}
	if err := repository.Validate(nil, item, stored); err != nil {
		return repository.WorkItem{}, err
	}
	if item.Issue.ID != 0 {
		owner, err := linkIssueTx(ctx, tx, item.ID, item.Issue)
		if err != nil {
			return repository.WorkItem{}, err
		}
		if owner != item.ID {
			stored, _, err := loadWorkItemTx(ctx, tx, owner, false)
			if err != nil {
				return repository.WorkItem{}, err
			}
			return stored, fmt.Errorf("Work Item %s with the Linked Issue %d: %w", owner, item.Issue.ID, repository.ErrExists)
		}
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO code_repositories (id, owner, name) VALUES ($1, $2, $3)
ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, name = EXCLUDED.name
WHERE (code_repositories.owner, code_repositories.name) IS DISTINCT FROM (EXCLUDED.owner, EXCLUDED.name)`,
		item.Repository.ID, item.Repository.Owner, item.Repository.Name); err != nil {
		return repository.WorkItem{}, fmt.Errorf("store the repository of Work Item %s: %w", item.ID, err)
	}
	created := storedPrecision(item)
	created.Revision = 1
	projection := created.Projection
	if err := tx.QueryRow(ctx, `
INSERT INTO coordinator_work_items (
    id, repository_id, workflow, revision, change_proposal, projection_requested, projection_projected, projection_tries,
    projection_not_before, projection_claimed_until, projection_last_error, projection_failed, closed, dormant,
    mirror_changes, mirrored_title, mirrored_title_at, mirrored_description, mirrored_description_at, mirror_state_waits, mirror_asked_at,
    mirror_nest_waits, mirror_left_apart, checks_outcome, checks_change_proposal, change_proposal_end, ended_change_proposal
)
VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''), $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, NULLIF($24, ''), $25, NULLIF($26, ''), $27)
RETURNING number`,
		created.ID, created.Repository.ID, created.Workflow, created.Revision, optionalJSON(created.ChangeProposal),
		projection.Requested, projection.Projected, projection.Tries, optionalTime(projection.NotBefore), optionalTime(projection.ClaimedUntil),
		projection.LastError, projection.Failed, created.Closed, created.Dormant,
		created.Mirror.Changes, created.Mirror.Title.Revision, optionalTime(created.Mirror.Title.At), created.Mirror.Description.Revision,
		optionalTime(created.Mirror.Description.At), created.Mirror.StateWaits, optionalTime(created.Mirror.Asked),
		created.Mirror.NestWaits, created.Mirror.LeftApart, created.LastChecks.Outcome, optionalJSON(created.LastChecks.ChangeProposal),
		created.ChangeProposalEnd.State, optionalJSON(created.ChangeProposalEnd.ChangeProposal)).Scan(&created.Number); err != nil {
		return repository.WorkItem{}, fmt.Errorf("create Work Item %s: %w", created.ID, err)
	}
	if parent := created.Mirror.Parent; parent.ID != 0 {
		if _, err := tx.Exec(ctx, `
INSERT INTO work_item_issue_parents (work_item_id, parent_issue_id, parent_issue_number, labels) VALUES ($1, $2, $3, COALESCE($4, '{}'::text[]))`,
			created.ID, parent.ID, parent.Number, created.IssueLabels); err != nil {
			return repository.WorkItem{}, fmt.Errorf("store the parent of the Issue of Work Item %s: %w", created.ID, err)
		}
	}
	if err := writeWorkItemTx(ctx, tx, nil, created); err != nil {
		return repository.WorkItem{}, err
	}
	created.Entries, created.DeclaredAt = nil, time.Time{}
	return created, nil
}

// linkIssueTx links issue to the Work Item workItem unless another Work Item
// holds it, and returns the ID of the Work Item it is linked to. It waits
// for a concurrent transaction that links the same Issue.
func linkIssueTx(ctx context.Context, tx pgx.Tx, workItem string, issue repository.LinkedIssue) (string, error) {
	if _, err := tx.Exec(ctx, `
INSERT INTO work_item_linked_issues (work_item_id, issue_id, issue_number) VALUES ($1, $2, $3)
ON CONFLICT (issue_id) DO NOTHING`, workItem, issue.ID, issue.Number); err != nil {
		return "", fmt.Errorf("link the Issue %d to Work Item %s: %w", issue.ID, workItem, err)
	}
	var owner string
	if err := tx.QueryRow(ctx, `SELECT work_item_id FROM work_item_linked_issues WHERE issue_id = $1`, issue.ID).Scan(&owner); err != nil {
		return "", fmt.Errorf("read the Work Item of the Issue %d: %w", issue.ID, err)
	}
	return owner, nil
}

func (items coordinatorWorkItems) Linked(ctx context.Context, issue int64) (string, error) {
	return items.find(ctx, fmt.Sprintf("the Work Item of the Issue %d", issue), `SELECT work_item_id FROM work_item_linked_issues WHERE issue_id = $1`, issue)
}

func (items coordinatorWorkItems) Numbered(ctx context.Context, number int64) (string, error) {
	return items.find(ctx, "Work Item "+repository.WorkItemName(number), `SELECT id FROM coordinator_work_items WHERE number = $1`, number)
}

func (items coordinatorWorkItems) WithChangeProposal(ctx context.Context, repositoryID int64, members json.RawMessage) (string, error) {
	return items.find(ctx, fmt.Sprintf("the Work Item of the Change Proposal %s", members),
		`SELECT id FROM coordinator_work_items WHERE repository_id = $1 AND change_proposal @> $2 LIMIT 1`, repositoryID, members)
}

// find returns the Work Item ID that query selects by keys; what names it in
// an error.
func (items coordinatorWorkItems) find(ctx context.Context, what, query string, keys ...any) (string, error) {
	var id string
	err := items.store.pool.QueryRow(ctx, query, keys...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%s: %w", what, repository.ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", what, err)
	}
	return id, nil
}

func (items coordinatorWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	tx, err := items.store.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return repository.WorkItem{}, fmt.Errorf("begin Work Item read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	item, found, err := loadWorkItemTx(ctx, tx, id, false)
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
	stored, found, err := loadWorkItemTx(ctx, tx, item.ID, true)
	if err != nil {
		return repository.WorkItem{}, err
	}
	if !found {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: %w", item.ID, repository.ErrNotFound)
	}
	if item.Revision != stored.Revision {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s at revision %d: %w", item.ID, item.Revision, repository.ErrStale)
	}
	item = storedPrecision(item)
	snapshotStored, err := snapshotsStoredTx(ctx, tx, item)
	if err != nil {
		return repository.WorkItem{}, err
	}
	if err := repository.Validate(&stored, item, snapshotStored); err != nil {
		return repository.WorkItem{}, err
	}
	if item.Issue != stored.Issue {
		owner, err := linkIssueTx(ctx, tx, item.ID, item.Issue)
		if err != nil {
			return repository.WorkItem{}, err
		}
		if owner != item.ID {
			return repository.WorkItem{}, fmt.Errorf("the Issue %d belongs to Work Item %s: %w", item.Issue.ID, owner, repository.ErrExists)
		}
	}
	saved := item
	saved.Revision, saved.Repository = stored.Revision+1, stored.Repository
	projection := saved.Projection
	if _, err := tx.Exec(ctx, `
UPDATE coordinator_work_items SET
    revision = $2, change_proposal = $3, projection_requested = $4, projection_projected = $5, projection_tries = $6,
    projection_not_before = $7, projection_claimed_until = $8, projection_last_error = NULLIF($9, ''), projection_failed = $10,
    closed = $11, dormant = $12, workflow = NULLIF($13, ''), mirror_changes = $14, mirrored_title = $15, mirrored_title_at = $16,
    mirrored_description = $17, mirrored_description_at = $18, mirror_state_waits = $19, mirror_asked_at = $20, mirror_nest_waits = $21, mirror_left_apart = $22,
    checks_outcome = NULLIF($23, ''), checks_change_proposal = $24, change_proposal_end = NULLIF($25, ''), ended_change_proposal = $26,
    updated_at = clock_timestamp()
WHERE id = $1`,
		saved.ID, saved.Revision, optionalJSON(saved.ChangeProposal), projection.Requested, projection.Projected, projection.Tries,
		optionalTime(projection.NotBefore), optionalTime(projection.ClaimedUntil), projection.LastError, projection.Failed,
		saved.Closed, saved.Dormant, saved.Workflow, saved.Mirror.Changes,
		saved.Mirror.Title.Revision, optionalTime(saved.Mirror.Title.At), saved.Mirror.Description.Revision, optionalTime(saved.Mirror.Description.At),
		saved.Mirror.StateWaits, optionalTime(saved.Mirror.Asked), saved.Mirror.NestWaits, saved.Mirror.LeftApart,
		saved.LastChecks.Outcome, optionalJSON(saved.LastChecks.ChangeProposal),
		saved.ChangeProposalEnd.State, optionalJSON(saved.ChangeProposalEnd.ChangeProposal)); err != nil {
		return repository.WorkItem{}, fmt.Errorf("save Work Item %s: %w", saved.ID, err)
	}
	if err := writeWorkItemTx(ctx, tx, &stored, saved); err != nil {
		return repository.WorkItem{}, err
	}
	if err := commitCoordinatorTx(ctx, tx, "Work Item save"); err != nil {
		return repository.WorkItem{}, err
	}
	saved.Entries, saved.DeclaredAt = nil, time.Time{}
	return saved, nil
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

// storedPrecision returns a copy of item with its text, effect, projection,
// and checks evaluation times at the microsecond precision PostgreSQL
// stores, so an aggregate the binding returns compares equal with the one it
// reads back.
func storedPrecision(item repository.WorkItem) repository.WorkItem {
	item = item.Clone()
	for _, at := range []*time.Time{&item.Mirror.Title.At, &item.Mirror.Description.At, &item.Mirror.Asked} {
		*at = at.Truncate(time.Microsecond)
	}
	item.Projection.NotBefore = item.Projection.NotBefore.Truncate(time.Microsecond)
	item.Projection.ClaimedUntil = item.Projection.ClaimedUntil.Truncate(time.Microsecond)
	for index := range item.Texts {
		text := &item.Texts[index]
		text.At, text.Updated = text.At.Truncate(time.Microsecond), text.Updated.Truncate(time.Microsecond)
	}
	for index := range item.Effects {
		effect := &item.Effects[index]
		effect.NotBefore = effect.NotBefore.Truncate(time.Microsecond)
		effect.ClaimedUntil = effect.ClaimedUntil.Truncate(time.Microsecond)
		effect.FinishedAt = effect.FinishedAt.Truncate(time.Microsecond)
	}
	for index := range item.Attempts {
		attempt := &item.Attempts[index]
		attempt.Started, attempt.Ended = attempt.Started.Truncate(time.Microsecond), attempt.Ended.Truncate(time.Microsecond)
		for position := range item.Attempts[index].Activations {
			activation := &item.Attempts[index].Activations[position]
			activation.Started, activation.Ended = activation.Started.Truncate(time.Microsecond), activation.Ended.Truncate(time.Microsecond)
			if checks := activation.Checks; checks != nil {
				checks.Started, checks.Deadline = checks.Started.Truncate(time.Microsecond), checks.Deadline.Truncate(time.Microsecond)
				checks.NextPoll, checks.ClaimedUntil = checks.NextPoll.Truncate(time.Microsecond), checks.ClaimedUntil.Truncate(time.Microsecond)
			}
		}
	}
	return item
}

// optionalJSON is a JSON column value: NULL when absent.
func optionalJSON(value json.RawMessage) any {
	if len(value) == 0 {
		return nil
	}
	return []byte(value)
}

// optionalTime is a time column value: NULL for the zero time.
func optionalTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value
}

// optionalBytes is NULL for "", and otherwise the bytes of value.
func optionalBytes(value string) any {
	if value == "" {
		return nil
	}
	return []byte(value)
}

// writeWorkItemTx writes the rows of next that differ from stored, which
// repository.Validate accepted as a change of stored (nil when next is
// new): new Participants, every Attempt with its current state and Human
// Handoff record, every activation with its current state, declaration,
// and Turn grant, new events, new or changed effects, new revisions of its
// title and description, the entries the change adds to its conversation, and
// the start of its mirroring.
func writeWorkItemTx(ctx context.Context, tx pgx.Tx, stored *repository.WorkItem, next repository.WorkItem) error {
	known, knownTexts := 0, 0
	if stored != nil {
		known, knownTexts = len(stored.Participants), len(stored.Texts)
	}
	for index, text := range next.Texts[knownTexts:] {
		if _, err := tx.Exec(ctx, `
INSERT INTO work_item_revisions (work_item_id, "position", title, description, author_kind, author_name, author_external_id, written_at, source_updated_at, operation)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			next.ID, knownTexts+index, text.Title, text.Description, string(text.Author.Kind), text.Author.Name, text.Author.ExternalID, text.At, optionalTime(text.Updated), text.Operation); err != nil {
			return fmt.Errorf("store the title and description of Work Item %s: %w", next.ID, err)
		}
	}
	entries, err := repository.EntriesOf(stored, next, time.Now())
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := recordEntryTx(ctx, tx, next.ID, entry); err != nil {
			return err
		}
	}
	if stored == nil || next.Mirrored() && !stored.Mirrored() {
		if err := startMirroringTx(ctx, tx, next); err != nil {
			return err
		}
	}
	// A Participant retires or is superseded before its Profile's new one
	// is inserted, so the Profile never has two current Participants.
	for position, participant := range next.Participants[:known] {
		if participant == stored.Participants[position] {
			continue
		}
		if _, err := tx.Exec(ctx, `
UPDATE coordinator_participants SET retired = $3, superseded = $4, runtime_binding = $5 WHERE work_item_id = $1 AND "position" = $2`,
			next.ID, position, participant.Retired, participant.Superseded, participant.RuntimeBinding); err != nil {
			return fmt.Errorf("change Participant %s of Work Item %s: %w", participant.ID, next.ID, err)
		}
	}
	for position, participant := range next.Participants[known:] {
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_participants (work_item_id, "position", id, profile, session_id, runtime_binding, retired, superseded)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			next.ID, known+position, participant.ID, participant.Profile, participant.SessionID, participant.RuntimeBinding,
			participant.Retired, participant.Superseded); err != nil {
			return fmt.Errorf("store Participant %s of Work Item %s: %w", participant.ID, next.ID, err)
		}
	}
	for _, attempt := range next.Attempts {
		var handoff repository.Handoff
		if attempt.Handoff != nil {
			handoff = *attempt.Handoff
		}
		stageRoles := []byte("{}")
		if len(attempt.StageRoles) != 0 {
			encoded, err := json.Marshal(attempt.StageRoles)
			if err != nil {
				return fmt.Errorf("encode the Stage Roles of Attempt %d of Work Item %s: %w", attempt.Number, next.ID, err)
			}
			stageRoles = encoded
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_attempts (
    work_item_id, number, definition_hash, source_commit, state,
    handoff_cause, handoff_activation_id, handoff_event_id, handoff_effect_id, handoff_detail, handoff_stage,
    handoff_interrupted, handoff_occurrence, stage_roles, handoff_at, handoff_trigger_input, started_at, ended_at
)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''), CASE WHEN $6 = '' THEN NULL ELSE $10 END, NULLIF($11, ''),
        NULLIF($12, ''), NULLIF($13, ''), $14, $15, $16, $17, $18)
ON CONFLICT (work_item_id, number) DO UPDATE SET
    state = EXCLUDED.state, handoff_cause = EXCLUDED.handoff_cause, handoff_activation_id = EXCLUDED.handoff_activation_id,
    handoff_event_id = EXCLUDED.handoff_event_id, handoff_effect_id = EXCLUDED.handoff_effect_id, handoff_detail = EXCLUDED.handoff_detail,
    handoff_stage = EXCLUDED.handoff_stage, handoff_interrupted = EXCLUDED.handoff_interrupted, handoff_occurrence = EXCLUDED.handoff_occurrence,
    handoff_at = EXCLUDED.handoff_at, handoff_trigger_input = EXCLUDED.handoff_trigger_input, ended_at = EXCLUDED.ended_at
WHERE coordinator_attempts.state IS DISTINCT FROM EXCLUDED.state`,
			next.ID, attempt.Number, attempt.Definition, attempt.SourceCommit, string(attempt.State),
			string(handoff.Cause), handoff.Activation, handoff.Event, handoff.Effect, handoff.Detail, handoff.Stage,
			handoff.Interrupted, handoff.Occurrence, stageRoles, optionalTime(handoff.At), optionalBytes(handoff.TriggerInput),
			optionalTime(attempt.Started), optionalTime(attempt.Ended)); err != nil {
			return fmt.Errorf("store Attempt %d of Work Item %s: %w", attempt.Number, next.ID, err)
		}
		// Activations are written in order, so an activation that ends is
		// written before one that starts in the same save.
		for position, activation := range attempt.Activations {
			// checks_head is NULL exactly for an activation without an
			// evaluation; an evaluation whose provider reads its head stores
			// an empty head until that read.
			var checks repository.ChecksEvaluation
			var checksHead *string
			if activation.Checks != nil {
				checks = *activation.Checks
				checksHead = &checks.Head
			}
			if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_activations (
    work_item_id, attempt_number, "position", id, stage, trigger, state, participant_id, turn_request_id,
    outcome, outcome_head, outcome_summary, outcome_operation, capabilities, settling,
    revision, head, head_request, stopping, occurrence, dropped,
    checks_head, checks_started, checks_deadline, checks_next_poll, checks_claimed_until, checks_state,
    outcome_summary_redacted, trigger_input, on_change_proposal,
    outcome_output, outcome_output_redacted, plan_revision, investigated_commit, checks_provider_head, published_revision, started_at, ended_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''), NULLIF($11, ''), NULLIF($12, ''), NULLIF($13, ''), $14, $15,
        NULLIF($16, ''), NULLIF($17, ''), NULLIF($18, ''), $19, NULLIF($20, ''), NULLIF($21, ''),
        $22, $23, $24, $25, $26, $27, NULLIF($28, ''), $29, $30,
        NULLIF($31, ''), NULLIF($32, ''), NULLIF($33, 0), NULLIF($34, ''), $35, NULLIF($36, 0), $37, $38)
ON CONFLICT (work_item_id, attempt_number, "position") DO UPDATE SET
    state = EXCLUDED.state, participant_id = EXCLUDED.participant_id, turn_request_id = EXCLUDED.turn_request_id, outcome = EXCLUDED.outcome, outcome_head = EXCLUDED.outcome_head,
    outcome_summary = EXCLUDED.outcome_summary, outcome_summary_redacted = EXCLUDED.outcome_summary_redacted, outcome_operation = EXCLUDED.outcome_operation,
    outcome_output = EXCLUDED.outcome_output, outcome_output_redacted = EXCLUDED.outcome_output_redacted,
    plan_revision = EXCLUDED.plan_revision, investigated_commit = EXCLUDED.investigated_commit, published_revision = EXCLUDED.published_revision,
    capabilities = EXCLUDED.capabilities, settling = EXCLUDED.settling, head = EXCLUDED.head,
    head_request = EXCLUDED.head_request, stopping = EXCLUDED.stopping, dropped = EXCLUDED.dropped,
    checks_head = EXCLUDED.checks_head, checks_started = EXCLUDED.checks_started, checks_deadline = EXCLUDED.checks_deadline,
    checks_next_poll = EXCLUDED.checks_next_poll, checks_claimed_until = EXCLUDED.checks_claimed_until,
    checks_state = EXCLUDED.checks_state, checks_provider_head = EXCLUDED.checks_provider_head, started_at = EXCLUDED.started_at, ended_at = EXCLUDED.ended_at
WHERE (coordinator_activations.state, coordinator_activations.participant_id, coordinator_activations.turn_request_id, coordinator_activations.outcome, coordinator_activations.outcome_head,
       coordinator_activations.outcome_summary, coordinator_activations.outcome_summary_redacted, coordinator_activations.outcome_operation,
       coordinator_activations.outcome_output, coordinator_activations.outcome_output_redacted,
       coordinator_activations.plan_revision, coordinator_activations.investigated_commit, coordinator_activations.published_revision,
       coordinator_activations.capabilities,
       coordinator_activations.settling, coordinator_activations.head, coordinator_activations.head_request, coordinator_activations.stopping,
       coordinator_activations.dropped,
       coordinator_activations.checks_head, coordinator_activations.checks_started, coordinator_activations.checks_deadline,
       coordinator_activations.checks_next_poll, coordinator_activations.checks_claimed_until, coordinator_activations.checks_state,
       coordinator_activations.checks_provider_head, coordinator_activations.started_at, coordinator_activations.ended_at)
      IS DISTINCT FROM (EXCLUDED.state, EXCLUDED.participant_id, EXCLUDED.turn_request_id, EXCLUDED.outcome, EXCLUDED.outcome_head, EXCLUDED.outcome_summary,
       EXCLUDED.outcome_summary_redacted, EXCLUDED.outcome_operation,
       EXCLUDED.outcome_output, EXCLUDED.outcome_output_redacted, EXCLUDED.plan_revision, EXCLUDED.investigated_commit, EXCLUDED.published_revision,
       EXCLUDED.capabilities, EXCLUDED.settling, EXCLUDED.head, EXCLUDED.head_request, EXCLUDED.stopping, EXCLUDED.dropped,
       EXCLUDED.checks_head, EXCLUDED.checks_started, EXCLUDED.checks_deadline, EXCLUDED.checks_next_poll, EXCLUDED.checks_claimed_until,
       EXCLUDED.checks_state, EXCLUDED.checks_provider_head, EXCLUDED.started_at, EXCLUDED.ended_at)`,
				next.ID, attempt.Number, position, activation.ID, activation.Stage, activation.Trigger, string(activation.State),
				activation.Participant, activation.TurnRequestID, activation.Outcome, activation.OutcomeHead,
				activation.OutcomeSummary, activation.OutcomeOperation, activation.Capabilities,
				activation.Settling, activation.Revision, activation.Head, activation.HeadRequest, activation.Stopping, activation.Occurrence, string(activation.Dropped),
				checksHead, optionalTime(checks.Started), optionalTime(checks.Deadline),
				optionalTime(checks.NextPoll), optionalTime(checks.ClaimedUntil), []byte(checks.State), activation.RedactedOutcomeSummary,
				[]byte(activation.TriggerInput), activation.OnChangeProposal,
				activation.OutcomeOutput, activation.RedactedOutcomeOutput, activation.PlanRevision, activation.InvestigatedCommit, checks.ProviderHead,
				activation.PublishedRevision, optionalTime(activation.Started), optionalTime(activation.Ended)); err != nil {
				return fmt.Errorf("store activation %s of Work Item %s: %w", activation.ID, next.ID, err)
			}
		}
	}
	knownEvents, knownWaits, knownEffects := 0, 0, 0
	if stored != nil {
		knownEvents, knownWaits, knownEffects = len(stored.Events), len(stored.Waits), len(stored.Effects)
	}
	for position, event := range next.Events[knownEvents:] {
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_events (
    work_item_id, "position", id, attempt_number, name, source_activation_id, source_stage, revision, payload, activation_id, refusal, occurrence,
    to_source, sender_work_item_id
)
VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, NULLIF($8, ''), $9, NULLIF($10, ''), NULLIF($11, ''), NULLIF($12, ''), $13, NULLIF($14, ''))`,
			next.ID, knownEvents+position, event.ID, event.Attempt, event.Name, event.SourceActivation, event.SourceStage,
			event.Revision, optionalJSON(event.Payload), event.Activation, string(event.Refusal), event.Occurrence,
			event.ToSource, event.Sender); err != nil {
			return fmt.Errorf("store event %s of Work Item %s: %w", event.ID, next.ID, err)
		}
	}
	for position, wait := range next.Waits {
		if position < knownWaits && stored.Waits[position].Continuation == wait.Continuation && stored.Waits[position].Closed == wait.Closed {
			continue
		}
		var answers any
		if wait.Continuation != "" {
			encoded, err := json.Marshal(storedAnswers(wait.Answers))
			if err != nil {
				return err
			}
			answers = encoded
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_waits (
    work_item_id, "position", activation_id, turn_request_id, agent_turn_id, outcome, outcome_summary, outcome_operation,
    continuation_turn_request_id, answers, closed, outcome_summary_redacted, outcome_output, outcome_output_redacted, began_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), $10, $11, $12, $13, $14, $15)
ON CONFLICT (work_item_id, "position") DO UPDATE SET
    continuation_turn_request_id = EXCLUDED.continuation_turn_request_id, answers = EXCLUDED.answers, closed = EXCLUDED.closed`,
			next.ID, position, wait.Activation, wait.TurnRequestID, wait.AgentTurn, wait.Outcome, wait.Summary, wait.Operation,
			wait.Continuation, answers, wait.Closed, wait.RedactedSummary, wait.Output, wait.RedactedOutput, optionalTime(wait.Began)); err != nil {
			return fmt.Errorf("store wait %s of Work Item %s: %w", wait.TurnRequestID, next.ID, err)
		}
	}
	for position, effect := range next.Effects {
		if position < knownEffects && sameStoredEffect(stored.Effects[position], effect) {
			continue
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO coordinator_effects (
    work_item_id, "position", id, attempt_number, activation_id, kind, value, state, tries, not_before, claimed_until, last_error, finished_at,
    ignore_failure, include_agent_output, include_handoff_cause, unredacted, on_change_proposal, change_proposal, options
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NULLIF($12, ''), $13, $14, $15, $16, $17, $18, $19, NULLIF($20, ''))
ON CONFLICT (work_item_id, "position") DO UPDATE SET
    state = EXCLUDED.state, tries = EXCLUDED.tries, not_before = EXCLUDED.not_before, claimed_until = EXCLUDED.claimed_until,
    last_error = EXCLUDED.last_error, finished_at = EXCLUDED.finished_at, change_proposal = EXCLUDED.change_proposal`,
			next.ID, position, effect.ID, effect.Attempt, effect.Activation, effect.Kind, effect.Value, string(effect.State), effect.Tries,
			optionalTime(effect.NotBefore), optionalTime(effect.ClaimedUntil), effect.LastError, optionalTime(effect.FinishedAt),
			effect.IgnoreFailure, effect.IncludeAgentOutput, effect.IncludeHandoffCause, effect.Unredacted,
			effect.OnChangeProposal, optionalJSON(effect.ChangeProposal), effect.Options); err != nil {
			return fmt.Errorf("store effect %s of Work Item %s: %w", effect.ID, next.ID, err)
		}
	}
	return nil
}

// sameStoredEffect reports whether an effect's stored row needs no write. The
// Change Proposal that it names never changes, so only whether it names one is
// compared.
func sameStoredEffect(stored, next repository.Effect) bool {
	return stored.State == next.State && stored.Tries == next.Tries && stored.NotBefore.Equal(next.NotBefore) &&
		stored.ClaimedUntil.Equal(next.ClaimedUntil) && stored.LastError == next.LastError && stored.FinishedAt.Equal(next.FinishedAt) &&
		(len(stored.ChangeProposal) == 0) == (len(next.ChangeProposal) == 0)
}

// loadWorkItemTx reads one Work Item aggregate; forUpdate locks its Work Item
// row.
func loadWorkItemTx(ctx context.Context, tx pgx.Tx, id string, forUpdate bool) (repository.WorkItem, bool, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE OF item"
	}
	var item repository.WorkItem
	var changeProposal, checked, endedProposal []byte
	var notBefore, claimedUntil, titleAt, descriptionAt, askedAt *time.Time
	projection := &item.Projection
	err := tx.QueryRow(ctx, `
SELECT item.id, item.number, repository.id, repository.owner, repository.name, COALESCE(linked.issue_id, 0), COALESCE(linked.issue_number, 0),
       COALESCE(workflow, ''), revision, change_proposal, projection_requested, projection_projected, projection_tries,
       projection_not_before, projection_claimed_until, COALESCE(projection_last_error, ''), projection_failed, closed, dormant,
       mirror_changes, mirrored_title, mirrored_title_at, mirrored_description, mirrored_description_at, mirror_state_waits, mirror_asked_at,
       COALESCE(parent.parent_issue_id, 0), COALESCE(parent.parent_issue_number, 0), mirror_nest_waits, parent.labels, mirror_left_apart,
       COALESCE(checks_outcome, ''), checks_change_proposal, COALESCE(change_proposal_end, ''), ended_change_proposal
FROM coordinator_work_items AS item
JOIN code_repositories AS repository ON repository.id = item.repository_id
LEFT JOIN work_item_linked_issues AS linked ON linked.work_item_id = item.id
LEFT JOIN work_item_issue_parents AS parent ON parent.work_item_id = item.id
WHERE item.id = $1`+lock, id).
		Scan(&item.ID, &item.Number, &item.Repository.ID, &item.Repository.Owner, &item.Repository.Name, &item.Issue.ID, &item.Issue.Number, &item.Workflow, &item.Revision, &changeProposal, &projection.Requested, &projection.Projected, &projection.Tries,
			&notBefore, &claimedUntil, &projection.LastError, &projection.Failed, &item.Closed, &item.Dormant,
			&item.Mirror.Changes, &item.Mirror.Title.Revision, &titleAt, &item.Mirror.Description.Revision, &descriptionAt, &item.Mirror.StateWaits, &askedAt,
			&item.Mirror.Parent.ID, &item.Mirror.Parent.Number, &item.Mirror.NestWaits, &item.IssueLabels, &item.Mirror.LeftApart,
			&item.LastChecks.Outcome, &checked, &item.ChangeProposalEnd.State, &endedProposal)
	item.Mirror.Title.At, item.Mirror.Description.At, item.Mirror.Asked = timeOrZero(titleAt).UTC(), timeOrZero(descriptionAt).UTC(), timeOrZero(askedAt).UTC()
	projection.NotBefore, projection.ClaimedUntil = timeOrZero(notBefore), timeOrZero(claimedUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return repository.WorkItem{}, false, nil
	}
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	if len(item.IssueLabels) == 0 {
		item.IssueLabels = nil
	}
	if changeProposal != nil {
		item.ChangeProposal = json.RawMessage(bytes.Clone(changeProposal))
	}
	item.LastChecks.ChangeProposal, item.ChangeProposalEnd.ChangeProposal = bytes.Clone(checked), bytes.Clone(endedProposal)
	rows, err := tx.Query(ctx, `
SELECT title, description, author_kind, author_name, author_external_id, written_at, source_updated_at, operation FROM work_item_revisions WHERE work_item_id = $1 ORDER BY "position"`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the title and description of Work Item %s: %w", id, err)
	}
	item.Texts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.TextRevision, error) {
		var text repository.TextRevision
		var updated *time.Time
		err := row.Scan(&text.Title, &text.Description, &text.Author.Kind, &text.Author.Name, &text.Author.ExternalID, &text.At, &updated, &text.Operation)
		text.At, text.Updated = text.At.UTC(), timeOrZero(updated).UTC()
		return text, err
	})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the title and description of Work Item %s: %w", id, err)
	}
	rows, err = tx.Query(ctx, `
SELECT id, profile, session_id, runtime_binding, retired, superseded FROM coordinator_participants WHERE work_item_id = $1 ORDER BY "position"`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Participants of Work Item %s: %w", id, err)
	}
	item.Participants, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Participant, error) {
		var participant repository.Participant
		err := row.Scan(&participant.ID, &participant.Profile, &participant.SessionID, &participant.RuntimeBinding, &participant.Retired, &participant.Superseded)
		return participant, err
	})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Participants of Work Item %s: %w", id, err)
	}
	rows, err = tx.Query(ctx, `
SELECT number, definition_hash, source_commit, state, COALESCE(handoff_cause, ''), COALESCE(handoff_activation_id, ''),
       COALESCE(handoff_event_id, ''), COALESCE(handoff_effect_id, ''), COALESCE(handoff_detail, ''), COALESCE(handoff_stage, ''),
       COALESCE(handoff_interrupted, ''), COALESCE(handoff_occurrence, ''), stage_roles, handoff_at, handoff_trigger_input, started_at, ended_at
FROM coordinator_attempts WHERE work_item_id = $1 ORDER BY number`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Attempts of Work Item %s: %w", id, err)
	}
	item.Attempts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Attempt, error) {
		var attempt repository.Attempt
		var handoff repository.Handoff
		var stageRoles []byte
		var handoffAt, startedAt, endedAt *time.Time
		var handoffTriggerInput []byte
		err := row.Scan(&attempt.Number, &attempt.Definition, &attempt.SourceCommit, &attempt.State,
			&handoff.Cause, &handoff.Activation, &handoff.Event, &handoff.Effect, &handoff.Detail, &handoff.Stage,
			&handoff.Interrupted, &handoff.Occurrence, &stageRoles, &handoffAt, &handoffTriggerInput, &startedAt, &endedAt)
		attempt.Started, attempt.Ended = timeOrZero(startedAt), timeOrZero(endedAt)
		handoff.At, handoff.TriggerInput = timeOrZero(handoffAt), string(handoffTriggerInput)
		if err == nil {
			// An Attempt that binds no Stage reads as none, as it was saved.
			err = json.Unmarshal(stageRoles, &attempt.StageRoles)
			if len(attempt.StageRoles) == 0 {
				attempt.StageRoles = nil
			}
		}
		if handoff.Cause != "" {
			attempt.Handoff = &handoff
		}
		return attempt, err
	})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the Attempts of Work Item %s: %w", id, err)
	}
	rows, err = tx.Query(ctx, `
SELECT attempt_number, id, stage, trigger, state, COALESCE(participant_id, ''), COALESCE(turn_request_id, ''),
       COALESCE(outcome, ''), COALESCE(outcome_head, ''), COALESCE(outcome_summary, ''), COALESCE(outcome_operation, ''),
       capabilities, settling,
       COALESCE(revision, ''), COALESCE(head, ''), COALESCE(head_request, ''), stopping, COALESCE(occurrence, ''), COALESCE(dropped, ''),
       checks_head, checks_started, checks_deadline, checks_next_poll, checks_claimed_until, checks_state,
       COALESCE(outcome_summary_redacted, ''), trigger_input, on_change_proposal,
       COALESCE(outcome_output, ''), COALESCE(outcome_output_redacted, ''), COALESCE(plan_revision, 0), COALESCE(investigated_commit, ''),
       checks_provider_head, COALESCE(published_revision, 0), started_at, ended_at
FROM coordinator_activations WHERE work_item_id = $1 ORDER BY attempt_number, "position"`, id)
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the activations of Work Item %s: %w", id, err)
	}
	defer rows.Close()
	for rows.Next() {
		var number int
		var activation repository.Activation
		var checksHead *string
		var providerHead bool
		var checksStarted, deadline, nextPoll, claimedUntil, started, ended *time.Time
		var checksState, triggerInput []byte
		if err := rows.Scan(&number, &activation.ID, &activation.Stage, &activation.Trigger, &activation.State, &activation.Participant,
			&activation.TurnRequestID, &activation.Outcome, &activation.OutcomeHead, &activation.OutcomeSummary, &activation.OutcomeOperation,
			&activation.Capabilities, &activation.Settling,
			&activation.Revision, &activation.Head, &activation.HeadRequest, &activation.Stopping, &activation.Occurrence, &activation.Dropped,
			&checksHead, &checksStarted, &deadline, &nextPoll, &claimedUntil, &checksState, &activation.RedactedOutcomeSummary, &triggerInput,
			&activation.OnChangeProposal,
			&activation.OutcomeOutput, &activation.RedactedOutcomeOutput, &activation.PlanRevision, &activation.InvestigatedCommit,
			&providerHead, &activation.PublishedRevision, &started, &ended); err != nil {
			return repository.WorkItem{}, false, fmt.Errorf("read the activations of Work Item %s: %w", id, err)
		}
		activation.TriggerInput = triggerInput
		activation.Started, activation.Ended = timeOrZero(started), timeOrZero(ended)
		if checksHead != nil {
			activation.Checks = &repository.ChecksEvaluation{
				Head: *checksHead, Started: timeOrZero(checksStarted), Deadline: timeOrZero(deadline),
				NextPoll: timeOrZero(nextPoll), ClaimedUntil: timeOrZero(claimedUntil),
				State: checksState, ProviderHead: providerHead,
			}
		}
		if number < 1 || number > len(item.Attempts) || item.Attempts[number-1].Number != number {
			return repository.WorkItem{}, false, fmt.Errorf("Work Item %s has an activation of the unknown Attempt %d", id, number)
		}
		item.Attempts[number-1].Activations = append(item.Attempts[number-1].Activations, activation)
	}
	if err := rows.Err(); err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("read the activations of Work Item %s: %w", id, err)
	}
	rows.Close()
	if item.Events, err = loadEventsTx(ctx, tx, id); err != nil {
		return repository.WorkItem{}, false, err
	}
	if item.Waits, err = loadWaitsTx(ctx, tx, id); err != nil {
		return repository.WorkItem{}, false, err
	}
	if item.Effects, err = loadEffectsTx(ctx, tx, id); err != nil {
		return repository.WorkItem{}, false, err
	}
	return item, true, nil
}

func loadEventsTx(ctx context.Context, tx pgx.Tx, id string) ([]repository.Event, error) {
	rows, err := tx.Query(ctx, `
SELECT id, attempt_number, name, COALESCE(source_activation_id, ''), source_stage, COALESCE(revision, ''), payload, COALESCE(activation_id, ''),
    COALESCE(refusal, ''), COALESCE(occurrence, ''), to_source, COALESCE(sender_work_item_id, '')
FROM coordinator_events WHERE work_item_id = $1 ORDER BY "position"`, id)
	if err != nil {
		return nil, fmt.Errorf("read the events of Work Item %s: %w", id, err)
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Event, error) {
		var event repository.Event
		var payload []byte
		err := row.Scan(&event.ID, &event.Attempt, &event.Name, &event.SourceActivation, &event.SourceStage, &event.Revision, &payload, &event.Activation, &event.Refusal,
			&event.Occurrence, &event.ToSource, &event.Sender)
		if payload != nil {
			event.Payload = json.RawMessage(bytes.Clone(payload))
		}
		return event, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the events of Work Item %s: %w", id, err)
	}
	if len(events) == 0 {
		return nil, nil
	}
	return events, nil
}

// storedAnswer is the stored form of a wait's answer.
type storedAnswer struct {
	Reference string `json:"reference"`
	Source    string `json:"source"`
}

func storedAnswers(answers []repository.Answer) []storedAnswer {
	stored := make([]storedAnswer, 0, len(answers))
	for _, answer := range answers {
		stored = append(stored, storedAnswer(answer))
	}
	return stored
}

func loadWaitsTx(ctx context.Context, tx pgx.Tx, id string) ([]repository.Wait, error) {
	rows, err := tx.Query(ctx, `
SELECT activation_id, turn_request_id, agent_turn_id, outcome, outcome_summary, outcome_operation, COALESCE(continuation_turn_request_id, ''), answers, closed,
       outcome_summary_redacted, outcome_output, outcome_output_redacted, began_at
FROM coordinator_waits WHERE work_item_id = $1 ORDER BY "position"`, id)
	if err != nil {
		return nil, fmt.Errorf("read the waits of Work Item %s: %w", id, err)
	}
	waits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Wait, error) {
		var wait repository.Wait
		var answers []byte
		var began *time.Time
		if err := row.Scan(&wait.Activation, &wait.TurnRequestID, &wait.AgentTurn, &wait.Outcome, &wait.Summary, &wait.Operation, &wait.Continuation, &answers, &wait.Closed,
			&wait.RedactedSummary, &wait.Output, &wait.RedactedOutput, &began); err != nil {
			return repository.Wait{}, err
		}
		wait.Began = timeOrZero(began)
		if answers != nil {
			var stored []storedAnswer
			if err := json.Unmarshal(answers, &stored); err != nil {
				return repository.Wait{}, err
			}
			for _, answer := range stored {
				wait.Answers = append(wait.Answers, repository.Answer(answer))
			}
		}
		return wait, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the waits of Work Item %s: %w", id, err)
	}
	if len(waits) == 0 {
		return nil, nil
	}
	return waits, nil
}

func loadEffectsTx(ctx context.Context, tx pgx.Tx, id string) ([]repository.Effect, error) {
	rows, err := tx.Query(ctx, `
SELECT id, attempt_number, activation_id, kind, value, state, tries, not_before, claimed_until, COALESCE(last_error, ''), finished_at, ignore_failure,
       include_agent_output, include_handoff_cause, unredacted, on_change_proposal, change_proposal, COALESCE(options, '')
FROM coordinator_effects WHERE work_item_id = $1 ORDER BY "position"`, id)
	if err != nil {
		return nil, fmt.Errorf("read the effects of Work Item %s: %w", id, err)
	}
	effects, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.Effect, error) {
		var effect repository.Effect
		var notBefore, claimedUntil, finishedAt *time.Time
		var changeProposal []byte
		err := row.Scan(&effect.ID, &effect.Attempt, &effect.Activation, &effect.Kind, &effect.Value, &effect.State, &effect.Tries,
			&notBefore, &claimedUntil, &effect.LastError, &finishedAt, &effect.IgnoreFailure,
			&effect.IncludeAgentOutput, &effect.IncludeHandoffCause, &effect.Unredacted, &effect.OnChangeProposal, &changeProposal, &effect.Options)
		if changeProposal != nil {
			effect.ChangeProposal = json.RawMessage(changeProposal)
		}
		effect.NotBefore, effect.ClaimedUntil, effect.FinishedAt = timeOrZero(notBefore), timeOrZero(claimedUntil), timeOrZero(finishedAt)
		return effect, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the effects of Work Item %s: %w", id, err)
	}
	if len(effects) == 0 {
		return nil, nil
	}
	return effects, nil
}

func timeOrZero(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}

func (items coordinatorWorkItems) DueEffects(ctx context.Context, now time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: the limit of due effects must be positive", repository.ErrInvalid)
	}
	// A Work Item is due when its next effect is: a PENDING effect, due
	// and unclaimed, with no earlier effect that is PENDING or FAILED, with
	// its failure not ignored, in an Attempt that is still active (Q14,
	// WorkItem.Blocking), where a stop of a Turn runs in a lane of its own,
	// ahead of the queue (WorkItem.NextDueEffect): a stop waits only for an
	// earlier stop and for a claimed submission of its activation's Turn,
	// and the queue never waits for a stop; or when its
	// projection job is wanted, due, and unclaimed (Q19); or when the
	// active github_checks activation of its active Attempt is due for its
	// next poll and unclaimed (Q10), and that Attempt has no PENDING
	// keep_open effect (WorkItem.ChecksDue). Work Items due at the same time come
	// in the order in which their next due effect was first recorded
	// (M7-Q20), those due only for a projection or poll after them.
	rows, err := items.store.pool.Query(ctx, `
SELECT due.work_item_id
FROM (
    SELECT effect.work_item_id, effect.not_before AS due_at, effect.recorded
    FROM coordinator_effects AS effect
    WHERE effect.state = 'PENDING'
      AND (effect.not_before IS NULL OR effect.not_before <= $1)
      AND (effect.claimed_until IS NULL OR effect.claimed_until <= $1)
      AND NOT EXISTS (
          SELECT 1 FROM coordinator_effects AS earlier
          WHERE earlier.work_item_id = effect.work_item_id AND earlier."position" < effect."position"
            AND (earlier.kind = 'stop_turn') = (effect.kind = 'stop_turn')
            AND (earlier.state = 'PENDING' OR earlier.state = 'FAILED' AND earlier.kind <> 'stop_turn' AND NOT earlier.ignore_failure AND EXISTS (
                SELECT 1 FROM coordinator_attempts AS attempt
                WHERE attempt.work_item_id = earlier.work_item_id AND attempt.number = earlier.attempt_number AND attempt.state = 'ACTIVE'
            ))
      )
      AND NOT (effect.kind = 'stop_turn' AND EXISTS (
          SELECT 1 FROM coordinator_effects AS submission
          WHERE submission.work_item_id = effect.work_item_id AND submission.attempt_number = effect.attempt_number
            AND submission.activation_id = effect.activation_id AND submission.kind = 'submit_turn'
            AND submission.state = 'PENDING' AND submission.claimed_until > $1
      ))
    UNION ALL
    SELECT item.id, item.projection_not_before, NULL::bigint
    FROM coordinator_work_items AS item
    WHERE item.projection_requested > item.projection_projected AND NOT item.projection_failed
      AND (item.projection_not_before IS NULL OR item.projection_not_before <= $1)
      AND (item.projection_claimed_until IS NULL OR item.projection_claimed_until <= $1)
    UNION ALL
    SELECT activation.work_item_id, activation.checks_next_poll, NULL::bigint
    FROM coordinator_activations AS activation
    JOIN coordinator_attempts AS attempt
      ON attempt.work_item_id = activation.work_item_id AND attempt.number = activation.attempt_number
    WHERE activation.state = 'ACTIVE' AND activation.checks_head IS NOT NULL AND attempt.state = 'ACTIVE'
      AND (activation.checks_next_poll IS NULL OR activation.checks_next_poll <= $1)
      AND (activation.checks_claimed_until IS NULL OR activation.checks_claimed_until <= $1)
      AND NOT EXISTS (
          SELECT 1 FROM coordinator_effects AS keep_open
          WHERE keep_open.work_item_id = activation.work_item_id AND keep_open.attempt_number = activation.attempt_number
            AND keep_open.kind = 'keep_open' AND keep_open.state = 'PENDING'
      )
) AS due
GROUP BY due.work_item_id
ORDER BY MIN(COALESCE(due.due_at, '-infinity'::timestamptz)), MIN(due.recorded) NULLS LAST, due.work_item_id
LIMIT $2`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("read the Work Items with due effects: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the Work Items with due effects: %w", err)
	}
	return ids, nil
}

// Answered reads the Work Items one of whose activations is Resumable, an
// ACTIVE activation of the ACTIVE Attempt that waits, while the Work Item's
// collaboration holds pending human input, not yet delivered to a Turn and
// not retired (collaboration.Input.Undelivered), for the activation's
// Participant.
func (items coordinatorWorkItems) Answered(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: the limit of answered Work Items must be positive", repository.ErrInvalid)
	}
	rows, err := items.store.pool.Query(ctx, `
SELECT DISTINCT wait.work_item_id
FROM coordinator_waits AS wait
JOIN coordinator_activations AS activation ON activation.work_item_id = wait.work_item_id AND activation.id = wait.activation_id
JOIN coordinator_attempts AS attempt ON attempt.work_item_id = activation.work_item_id AND attempt.number = activation.attempt_number
JOIN work_item_collaboration AS collaboration ON collaboration.owner_kind = $1 AND collaboration.owner_id = wait.work_item_id
WHERE wait.continuation_turn_request_id IS NULL AND NOT wait.closed
  AND activation.state = 'ACTIVE' AND attempt.state = 'ACTIVE'
  AND NOT EXISTS (SELECT 1 FROM coordinator_attempts AS later WHERE later.work_item_id = attempt.work_item_id AND later.number > attempt.number)
  AND jsonb_typeof(collaboration.state->'inputs') = 'array'
  AND EXISTS (
      SELECT 1 FROM jsonb_array_elements(collaboration.state->'inputs') AS input
      WHERE input->>'participant_id' = activation.participant_id
        AND (COALESCE(input->>'delivered_to', '') = '' OR COALESCE((input->>'delivery_pending')::boolean, false))
        AND NOT COALESCE((input->>'retired')::boolean, false)
  )
ORDER BY wait.work_item_id
LIMIT $2`, coordinator.OwnerKind, limit)
	if err != nil {
		return nil, fmt.Errorf("read the answered Work Items: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the answered Work Items: %w", err)
	}
	return ids, nil
}
