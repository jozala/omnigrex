package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/retention"
)

var (
	// ErrAssignmentCollectionFenceLost means collection ownership or immutable generation identity is stale.
	ErrAssignmentCollectionFenceLost = errors.New("assignment collection fence lost")
	// ErrParticipantCollectionNotDue means the authoritative retention deadline has not elapsed.
	ErrParticipantCollectionNotDue = errors.New("participant collection is not due")
	// ErrParticipantCollectionIncomplete means the cleaner did not confirm every authorized target absent.
	ErrParticipantCollectionIncomplete = errors.New("participant collection confirmation is incomplete")
	// ErrParticipantCollectionIrrevocable means physical deletion was already authorized for this generation.
	ErrParticipantCollectionIrrevocable = errors.New("participant collection is irrevocably authorized")
	// ErrParticipantRetentionConflict means the owner already has another
	// live retention generation, or the token names a different one.
	ErrParticipantRetentionConflict = errors.New("participant retention conflict")
	// ErrParticipantRetentionBusy means the owner still has an unfinished Turn.
	ErrParticipantRetentionBusy = errors.New("participant retention: owner has an unfinished Turn")
	// ErrInvalidParticipantCleanupTargets means deletion cannot be safely authorized for the captured target set.
	ErrInvalidParticipantCleanupTargets = retention.ErrInvalidCleanupTargets
)

const (
	// ParticipantRetentionQueue holds the collection jobs of retention generations.
	ParticipantRetentionQueue = "participant-retention"
	// CollectParticipantsJobKind collects every Participant of one retention generation.
	CollectParticipantsJobKind = "COLLECT_PARTICIPANTS"
	// collectParticipantsMaxAttempts bounds attempts before authorization;
	// an authorized collection keeps retrying until it completes.
	collectParticipantsMaxAttempts = 3
	maximumRetentionTokenBytes     = 256
)

type retentionGenerationStatus string

const (
	retentionScheduled  retentionGenerationStatus = "SCHEDULED"
	retentionCollecting retentionGenerationStatus = "COLLECTING"
	retentionCollected  retentionGenerationStatus = "COLLECTED"
	retentionCancelled  retentionGenerationStatus = "CANCELLED"
)

// ParticipantCleanupTarget is one immutable Runtime State deletion target.
// SessionID is empty for the Participant-level target.
type ParticipantCleanupTarget struct {
	ParticipantID      string
	SessionID          string
	RuntimeStatePath   string
	RuntimeImageDigest string
}

var _ retention.Collections = participantCollections{}

// ParticipantCollections binds the retention Worker to the collection jobs
// of every owner's retention generations.
func (store *Store) ParticipantCollections() retention.Collections {
	return participantCollections{store: store}
}

// ScheduleParticipantRetention retains every live Participant of owner and
// schedules their collection at deadline under token. Every live Session of
// those Participants is retained, so it admits no further Turn, and the owner
// can provision no new Participant until the generation is cancelled. An
// owner with an unfinished Turn is ErrParticipantRetentionBusy. Scheduling
// the same token again with the same deadline is idempotent.
func (store *Store) ScheduleParticipantRetention(ctx context.Context, owner Owner, token string, deadline time.Time) error {
	if !owner.Valid() {
		return ErrInvalidOwner
	}
	if token == "" || strings.TrimSpace(token) != token || len(token) > maximumRetentionTokenBytes || deadline.IsZero() {
		return fmt.Errorf("%w: retention token and deadline are required", ErrParticipantRetentionConflict)
	}
	deadline = deadline.UTC().Truncate(time.Microsecond)
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Participant retention scheduling: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockOwnerTx(ctx, tx, owner); err != nil {
		return err
	}
	var existingStatus retentionGenerationStatus
	var existingDeadline time.Time
	err = tx.QueryRow(ctx, `
SELECT status, retention_deadline FROM participant_retention_generations
WHERE owner_kind = $1 AND owner_id = $2 AND retention_token = $3`, owner.Kind, owner.ID, token).Scan(&existingStatus, &existingDeadline)
	if err == nil {
		if existingStatus == retentionCancelled || !existingDeadline.Equal(deadline) {
			return ErrParticipantRetentionConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read Participant retention generation: %w", err)
	}
	if live, err := ownerHasLiveRetentionTx(ctx, tx, owner); err != nil {
		return err
	} else if live {
		return ErrParticipantRetentionConflict
	}
	rows, err := tx.Query(ctx, `
SELECT id::text FROM agent_participants
WHERE owner_kind = $1 AND owner_id = $2 AND state_deleted_at IS NULL
ORDER BY id FOR UPDATE`, owner.Kind, owner.ID)
	if err != nil {
		return fmt.Errorf("lock retained Agent Participants: %w", err)
	}
	participantIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("lock retained Agent Participants: %w", err)
	}
	if len(participantIDs) == 0 {
		return fmt.Errorf("%w: the owner has no live Participants", ErrParticipantRetentionConflict)
	}
	if _, err := tx.Exec(ctx, `
SELECT id FROM agent_sessions WHERE agent_participant_id = ANY($1::uuid[]) AND state_deleted_at IS NULL
ORDER BY id FOR UPDATE`, participantIDs); err != nil {
		return fmt.Errorf("lock retained Agent Sessions: %w", err)
	}
	if busy, err := ownerHasUnfinishedTurnTx(ctx, tx, owner); err != nil {
		return err
	} else if busy {
		return ErrParticipantRetentionBusy
	}
	if _, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET status = 'RETAINED', retained_at = COALESCE(retained_at, clock_timestamp()), updated_at = clock_timestamp()
WHERE agent_participant_id = ANY($1::uuid[]) AND state_deleted_at IS NULL
  AND status IN ('CREATING', 'ACTIVE', 'RETAINED')`, participantIDs); err != nil {
		return fmt.Errorf("retain Agent Sessions: %w", err)
	}
	generationID, err := randomUUID()
	if err != nil {
		return err
	}
	jobID, err := randomUUID()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(collectParticipantsPayload{
		GenerationID: generationID, OwnerKind: owner.Kind, OwnerID: owner.ID, RetentionToken: token,
		RetainUntil: deadline, ParticipantIDs: participantIDs,
	})
	if err != nil {
		return err
	}
	canonical, err := canonicalJSON(payload)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO participant_retention_generations (
    id, owner_kind, owner_id, retention_token, retention_deadline, status, collection_job_id
)
VALUES ($1, $2, $3, $4, $5, 'SCHEDULED', $6)`, generationID, owner.Kind, owner.ID, token, deadline, jobID); err != nil {
		return fmt.Errorf("create Participant retention generation: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO participant_retention_targets (
    retention_generation_id, agent_participant_id, session_id, runtime_state_path, runtime_image_digest
)
SELECT $1::uuid, participant.id, NULL::uuid, participant.runtime_state_path, participant.runtime_image_digest
FROM agent_participants AS participant
WHERE participant.id = ANY($2::uuid[])
UNION ALL
SELECT $1::uuid, participant.id, session.id, session.runtime_state_path, session.runtime_image_digest
FROM agent_participants AS participant
JOIN agent_sessions AS session ON session.agent_participant_id = participant.id
WHERE participant.id = ANY($2::uuid[]) AND session.state_deleted_at IS NULL`, generationID, participantIDs); err != nil {
		return fmt.Errorf("capture Participant retention targets: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO jobs (
    id, queue, kind, payload, status, priority, available_at, max_attempts,
    idempotency_key, retention_generation_id
)
VALUES ($1, $2, $3, $4, 'AVAILABLE', 0, $5, $6, $7, $8)`, jobID, ParticipantRetentionQueue, CollectParticipantsJobKind,
		canonical, deadline, collectParticipantsMaxAttempts, "collect-participants:"+generationID, generationID); err != nil {
		return fmt.Errorf("enqueue Participant collection: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Participant retention scheduling: %w", err)
	}
	return nil
}

// CancelParticipantRetention cancels the owner's retention generation named
// by token before its collection is authorized, and returns its retained
// Sessions to service. An unknown, cancelled, or collected generation is a
// no-op; an authorized one is ErrParticipantCollectionIrrevocable.
func (store *Store) CancelParticipantRetention(ctx context.Context, owner Owner, token string) error {
	if !owner.Valid() {
		return ErrInvalidOwner
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Participant retention cancellation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockOwnerTx(ctx, tx, owner); err != nil {
		return err
	}
	var generationID, jobID string
	var status retentionGenerationStatus
	err = tx.QueryRow(ctx, `
SELECT id::text, status, collection_job_id::text FROM participant_retention_generations
WHERE owner_kind = $1 AND owner_id = $2 AND retention_token = $3 FOR UPDATE`, owner.Kind, owner.ID, token).Scan(
		&generationID, &status, &jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return fmt.Errorf("lock Participant retention cancellation: %w", err)
	}
	switch status {
	case retentionCancelled, retentionCollected:
		return tx.Commit(ctx)
	case retentionCollecting:
		return ErrParticipantCollectionIrrevocable
	case retentionScheduled:
	default:
		return ErrAssignmentCollectionFenceLost
	}
	const reason = "Participant retention cancelled before collection authorization"
	var jobStatus JobStatus
	var attempt int
	var leaseToken string
	if err := tx.QueryRow(ctx, `SELECT status, attempt_count, COALESCE(lease_token::text, '') FROM jobs WHERE id = $1 FOR UPDATE`,
		jobID).Scan(&jobStatus, &attempt, &leaseToken); err != nil {
		return fmt.Errorf("lock cancelled collection job: %w", err)
	}
	if jobStatus == JobLeased {
		if _, err := tx.Exec(ctx, `
UPDATE job_attempts SET status = 'FAILED', finished_at = clock_timestamp(), retryable = FALSE, last_error = $4
WHERE job_id = $1 AND attempt_number = $2 AND lease_token = $3 AND status = 'LEASED'`,
			jobID, attempt, leaseToken, reason); err != nil {
			return fmt.Errorf("cancel leased collection attempt: %w", err)
		}
	}
	if jobStatus == JobAvailable || jobStatus == JobLeased {
		if _, err := tx.Exec(ctx, `
UPDATE jobs SET status = 'CANCELLED', lease_owner = NULL, lease_token = NULL,
    leased_at = NULL, lease_expires_at = NULL, heartbeat_at = NULL,
    completed_at = clock_timestamp(), updated_at = clock_timestamp(), last_error = $2
WHERE id = $1`, jobID, reason); err != nil {
			return fmt.Errorf("cancel collection job: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET status = CASE WHEN runtime_capabilities IS NULL THEN 'CREATING' ELSE 'ACTIVE' END,
    retained_at = NULL, updated_at = clock_timestamp()
WHERE id IN (SELECT session_id FROM participant_retention_targets WHERE retention_generation_id = $1)
  AND status = 'RETAINED'`, generationID); err != nil {
		return fmt.Errorf("return retained Agent Sessions to service: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE participant_retention_generations
SET status = 'CANCELLED', cancelled_at = clock_timestamp(), updated_at = clock_timestamp()
WHERE id = $1 AND status = 'SCHEDULED'`, generationID); err != nil {
		return fmt.Errorf("cancel Participant retention generation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Participant retention cancellation: %w", err)
	}
	return nil
}

// ownerHasLiveRetentionTx reports whether the owner has a scheduled or
// authorized retention generation.
func ownerHasLiveRetentionTx(ctx context.Context, tx pgx.Tx, owner Owner) (bool, error) {
	var live bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM participant_retention_generations
               WHERE owner_kind = $1 AND owner_id = $2 AND status IN ('SCHEDULED', 'COLLECTING'))`,
		owner.Kind, owner.ID).Scan(&live); err != nil {
		return false, fmt.Errorf("check live Participant retention: %w", err)
	}
	return live, nil
}

// ownerHasUnfinishedTurnTx reports whether any Session of the owner has an
// active Turn, which includes a published result awaiting its consumer, or
// an unsettled recovery.
func ownerHasUnfinishedTurnTx(ctx context.Context, tx pgx.Tx, owner Owner) (bool, error) {
	recovering, active, err := ownerTurnWaitsTx(ctx, tx, owner)
	return recovering || active, err
}

func ownerTurnWaitsTx(ctx context.Context, tx pgx.Tx, owner Owner) (recovering, active bool, err error) {
	err = tx.QueryRow(ctx, `
SELECT COALESCE(bool_or(turn.recovery_started_at IS NOT NULL AND turn.recovery_settled_at IS NULL), FALSE),
       COALESCE(bool_or(turn.active), FALSE)
FROM agent_turns AS turn
JOIN agent_sessions AS session ON session.id = turn.agent_session_id
JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
WHERE participant.owner_kind = $1 AND participant.owner_id = $2`, owner.Kind, owner.ID).Scan(&recovering, &active)
	if err != nil {
		return false, false, fmt.Errorf("check owner Turns: %w", err)
	}
	return recovering, active, nil
}

type participantCollections struct{ store *Store }

func (collections participantCollections) ClaimCollection(ctx context.Context, owner string, leaseDuration time.Duration) (retention.CollectionJob, bool, error) {
	lease, err := collections.store.ClaimJobKind(ctx, ParticipantRetentionQueue, CollectParticipantsJobKind, owner, leaseDuration)
	if err != nil || lease == nil {
		return nil, false, err
	}
	return participantCollection{store: collections.store, lease: *lease}, true, nil
}

type participantCollection struct {
	store *Store
	lease JobLease
}

func (job participantCollection) String() string { return "Participant collection job" }
func (job participantCollection) GoString() string {
	return "store.participantCollection{<lease redacted>}"
}

func (job participantCollection) Heartbeat(ctx context.Context, extension time.Duration) error {
	return collectionError(job.store.HeartbeatJob(ctx, job.lease, extension))
}

func (job participantCollection) Authorize(ctx context.Context) ([]retention.CleanupTarget, error) {
	targets, err := job.store.authorizeParticipantCollection(ctx, job.lease)
	if err != nil {
		return nil, collectionError(err)
	}
	return retentionCleanupTargets(targets), nil
}

func (job participantCollection) Finalize(ctx context.Context, targets []retention.CleanupTarget) error {
	captured := make([]ParticipantCleanupTarget, 0, len(targets))
	for _, target := range targets {
		captured = append(captured, ParticipantCleanupTarget{
			ParticipantID: target.AssignmentID, SessionID: target.SessionID,
			RuntimeStatePath: target.RuntimeStatePath, RuntimeImageDigest: target.RuntimeImageDigest,
		})
	}
	return collectionError(job.store.finalizeParticipantCollection(ctx, job.lease, captured))
}

func (job participantCollection) AcknowledgeFailure(ctx context.Context, cause error, retryable bool, retryDelay time.Duration) (bool, error) {
	retryScheduled, err := job.store.acknowledgeParticipantCollectionFailure(ctx, job.lease, cause, retryable, retryDelay)
	return retryScheduled, collectionError(err)
}

// collectionError classifies collection outcomes for the retention Worker.
func collectionError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrJobLeaseLost) || errors.Is(err, ErrAssignmentCollectionFenceLost):
		return retention.Classified(err, retention.ErrCollectionFenceLost)
	case errors.Is(err, ErrParticipantCollectionIncomplete):
		return retention.Classified(err, retention.ErrCollectionPermanent)
	case errors.Is(err, ErrAgentTurnRecoveryUnsettled) || errors.Is(err, ErrAgentTurnResultPending):
		return retention.Classified(err, retention.ErrCollectionDeferred)
	}
	return err
}

type collectParticipantsPayload struct {
	GenerationID   string    `json:"generation_id"`
	OwnerKind      string    `json:"owner_kind"`
	OwnerID        string    `json:"owner_id"`
	RetentionToken string    `json:"retention_token"`
	RetainUntil    time.Time `json:"retain_until"`
	ParticipantIDs []string  `json:"participant_ids"`
}

type lockedRetentionGeneration struct {
	ID, RetentionToken, CollectionJobID string
	Owner                               Owner
	Deadline                            time.Time
	Status                              retentionGenerationStatus
	AuthorizedAttempt                   int
	AuthorizedOwner, AuthorizedToken    string
	AuthorizedAt, CollectedAt           *time.Time
}

// lockCollectionTx locks the owner named by the lease's payload, then the
// exact live collection job and its generation.
func lockCollectionTx(ctx context.Context, tx pgx.Tx, lease JobLease) (Job, collectParticipantsPayload, lockedRetentionGeneration, error) {
	var claimed collectParticipantsPayload
	owner := Owner{}
	if json.Unmarshal(lease.Payload, &claimed) == nil {
		owner = Owner{Kind: claimed.OwnerKind, ID: claimed.OwnerID}
	}
	if !owner.Valid() {
		return Job{}, collectParticipantsPayload{}, lockedRetentionGeneration{}, ErrAssignmentCollectionFenceLost
	}
	if err := lockOwnerTx(ctx, tx, owner); err != nil {
		return Job{}, collectParticipantsPayload{}, lockedRetentionGeneration{}, err
	}
	job, err := lockLiveCollectionJob(ctx, tx, lease)
	if err != nil {
		return Job{}, collectParticipantsPayload{}, lockedRetentionGeneration{}, err
	}
	payload, generation, err := lockRetentionGeneration(ctx, tx, job)
	if err != nil {
		return Job{}, collectParticipantsPayload{}, lockedRetentionGeneration{}, err
	}
	return job, payload, generation, nil
}

func lockLiveCollectionJob(ctx context.Context, tx pgx.Tx, lease JobLease) (Job, error) {
	if !validUUID(lease.ID) || !validUUID(lease.LeaseToken) || lease.Attempt <= 0 || strings.TrimSpace(lease.LeaseOwner) == "" {
		return Job{}, ErrAssignmentCollectionFenceLost
	}
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 FOR UPDATE`, lease.ID))
	if err != nil || job.Kind != CollectParticipantsJobKind || job.Queue != ParticipantRetentionQueue ||
		job.Status != JobLeased || job.LeaseOwner != lease.LeaseOwner ||
		job.LeaseToken != lease.LeaseToken || job.AttemptCount != lease.Attempt ||
		!bytes.Equal(job.Payload, lease.Payload) {
		return Job{}, ErrAssignmentCollectionFenceLost
	}
	var live bool
	if err := tx.QueryRow(ctx, `
SELECT job.lease_expires_at > clock_timestamp() AND attempt.status = 'LEASED'
       AND attempt.lease_owner = $3 AND attempt.lease_token = $4 AND attempt.lease_expires_at > clock_timestamp()
FROM jobs AS job JOIN job_attempts AS attempt ON attempt.job_id = job.id AND attempt.attempt_number = $2
WHERE job.id = $1`, job.ID, lease.Attempt, lease.LeaseOwner, lease.LeaseToken).Scan(&live); err != nil || !live {
		return Job{}, ErrAssignmentCollectionFenceLost
	}
	return job, nil
}

func lockRetentionGeneration(ctx context.Context, tx pgx.Tx, job Job) (collectParticipantsPayload, lockedRetentionGeneration, error) {
	var payload collectParticipantsPayload
	if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.GenerationID == "" || payload.RetentionToken == "" ||
		payload.RetainUntil.IsZero() || len(payload.ParticipantIDs) == 0 {
		return collectParticipantsPayload{}, lockedRetentionGeneration{}, ErrAssignmentCollectionFenceLost
	}
	var generation lockedRetentionGeneration
	err := tx.QueryRow(ctx, `
SELECT id::text, owner_kind, owner_id, retention_token, retention_deadline, status, collection_job_id::text,
       COALESCE(authorized_attempt_number, 0), COALESCE(authorized_lease_owner, ''),
       COALESCE(authorized_lease_token::text, ''), authorized_at, collected_at
FROM participant_retention_generations WHERE id = $1 FOR UPDATE`, payload.GenerationID).Scan(
		&generation.ID, &generation.Owner.Kind, &generation.Owner.ID, &generation.RetentionToken, &generation.Deadline,
		&generation.Status, &generation.CollectionJobID, &generation.AuthorizedAttempt, &generation.AuthorizedOwner,
		&generation.AuthorizedToken, &generation.AuthorizedAt, &generation.CollectedAt)
	if err != nil || generation.Owner != (Owner{Kind: payload.OwnerKind, ID: payload.OwnerID}) ||
		generation.CollectionJobID != job.ID || generation.RetentionToken != payload.RetentionToken ||
		!generation.Deadline.Equal(payload.RetainUntil) {
		return collectParticipantsPayload{}, lockedRetentionGeneration{}, ErrAssignmentCollectionFenceLost
	}
	if generation.Status != retentionScheduled {
		targets, err := readRetentionTargets(ctx, tx, generation.ID)
		if err != nil {
			return collectParticipantsPayload{}, lockedRetentionGeneration{}, err
		}
		participantSet := make(map[string]struct{})
		for _, target := range targets {
			participantSet[target.ParticipantID] = struct{}{}
		}
		actualIDs := make([]string, 0, len(participantSet))
		for id := range participantSet {
			actualIDs = append(actualIDs, id)
		}
		sort.Strings(actualIDs)
		wantIDs := append([]string(nil), payload.ParticipantIDs...)
		sort.Strings(wantIDs)
		if !reflect.DeepEqual(actualIDs, wantIDs) {
			return collectParticipantsPayload{}, lockedRetentionGeneration{}, ErrAssignmentCollectionFenceLost
		}
	}
	return payload, generation, nil
}

// authorizeParticipantCollection irreversibly authorizes deletion under the
// owner and live job lease fences once the deadline elapsed and no Turn of
// the owner still needs the retained state.
func (store *Store) authorizeParticipantCollection(ctx context.Context, lease JobLease) ([]ParticipantCleanupTarget, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("begin Participant collection authorization: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, payload, generation, err := lockCollectionTx(ctx, tx, lease)
	if err != nil {
		return nil, err
	}
	// Pending expired-execution recovery, or a published result awaiting its
	// consumer, still needs the retained state and evidence; collection waits.
	recovering, active, err := ownerTurnWaitsTx(ctx, tx, generation.Owner)
	if err != nil {
		return nil, err
	}
	if recovering {
		return nil, ErrAgentTurnRecoveryUnsettled
	}
	if active {
		return nil, ErrAgentTurnResultPending
	}
	targets, err := readRetentionTargets(ctx, tx, generation.ID)
	if err != nil {
		return nil, err
	}
	switch generation.Status {
	case retentionScheduled:
		if err := validateDurableParticipantCleanupTargets(ctx, tx, payload, generation, targets); err != nil {
			return nil, err
		}
		var dueAt time.Time
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&dueAt); err != nil {
			return nil, err
		}
		if dueAt.Before(generation.Deadline) {
			return nil, ErrParticipantCollectionNotDue
		}
		if _, err := tx.Exec(ctx, `
UPDATE participant_retention_generations
SET status = 'COLLECTING', authorized_attempt_number = $2, authorized_lease_owner = $3,
    authorized_lease_token = $4, authorized_at = $5, updated_at = clock_timestamp()
WHERE id = $1 AND status = 'SCHEDULED'`, generation.ID, job.AttemptCount, job.LeaseOwner, job.LeaseToken, dueAt); err != nil {
			return nil, err
		}
	case retentionCollecting:
		if _, err := tx.Exec(ctx, `
UPDATE participant_retention_generations
SET authorized_attempt_number = $2, authorized_lease_owner = $3,
    authorized_lease_token = $4, updated_at = clock_timestamp()
WHERE id = $1 AND status = 'COLLECTING'`, generation.ID, job.AttemptCount, job.LeaseOwner, job.LeaseToken); err != nil {
			return nil, err
		}
	default:
		return nil, ErrAssignmentCollectionFenceLost
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit Participant collection authorization: %w", err)
	}
	return targets, nil
}

// finalizeParticipantCollection records deletion only after every authorized
// target is confirmed absent. A collection already finalized by the same
// attempt resolves idempotently.
func (store *Store) finalizeParticipantCollection(ctx context.Context, lease JobLease, confirmedAbsent []ParticipantCleanupTarget) error {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Participant collection finalization: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if finalized, err := finalizedCollectionTx(ctx, tx, lease); err != nil || finalized {
		return err
	}
	job, _, generation, err := lockCollectionTx(ctx, tx, lease)
	if err != nil {
		return err
	}
	if generation.Status != retentionCollecting || generation.AuthorizedAttempt != job.AttemptCount ||
		generation.AuthorizedOwner != job.LeaseOwner || generation.AuthorizedToken != job.LeaseToken || generation.AuthorizedAt == nil {
		return ErrAssignmentCollectionFenceLost
	}
	targets, err := readRetentionTargets(ctx, tx, generation.ID)
	if err != nil {
		return err
	}
	if !equalCleanupTargets(targets, confirmedAbsent) {
		return ErrParticipantCollectionIncomplete
	}
	var collectedAt time.Time
	if err := tx.QueryRow(ctx, `SELECT GREATEST(clock_timestamp(), $1::timestamptz, $2::timestamptz)`,
		*generation.AuthorizedAt, generation.Deadline).Scan(&collectedAt); err != nil {
		return err
	}
	if err := completeCollectionJobTx(ctx, tx, job); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET status = 'DELETED', state_deleted_at = COALESCE(state_deleted_at, $2), updated_at = clock_timestamp()
WHERE id IN (
    SELECT session_id FROM participant_retention_targets
    WHERE retention_generation_id = $1 AND session_id IS NOT NULL
) AND state_deleted_at IS NULL`, generation.ID, collectedAt); err != nil {
		return fmt.Errorf("mark Agent Sessions deleted: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE agent_participants
SET state_deleted_at = COALESCE(state_deleted_at, $2), updated_at = clock_timestamp()
WHERE id IN (
    SELECT agent_participant_id FROM participant_retention_targets WHERE retention_generation_id = $1
) AND state_deleted_at IS NULL`, generation.ID, collectedAt); err != nil {
		return fmt.Errorf("mark Agent Participants deleted: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE participant_retention_generations
SET status = 'COLLECTED', collected_at = $2, updated_at = clock_timestamp()
WHERE id = $1 AND status = 'COLLECTING'`, generation.ID, collectedAt); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Participant collection finalization: %w", err)
	}
	return nil
}

func completeCollectionJobTx(ctx context.Context, tx pgx.Tx, job Job) error {
	result := json.RawMessage(`{"participants_collected":true}`)
	attemptResult, err := tx.Exec(ctx, `
UPDATE job_attempts
SET status = 'SUCCEEDED', finished_at = clock_timestamp(), result = $4
WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, result)
	if err != nil || attemptResult.RowsAffected() != 1 {
		return ErrAssignmentCollectionFenceLost
	}
	jobResult, err := tx.Exec(ctx, `
UPDATE jobs
SET status = 'SUCCEEDED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
    lease_expires_at = NULL, heartbeat_at = NULL, updated_at = clock_timestamp(),
    completed_at = clock_timestamp(), result = $4, last_error = NULL
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, result)
	if err != nil || jobResult.RowsAffected() != 1 {
		return ErrAssignmentCollectionFenceLost
	}
	return nil
}

// finalizedCollectionTx reports whether the exact attempt of lease already
// finalized its generation.
func finalizedCollectionTx(ctx context.Context, tx pgx.Tx, lease JobLease) (bool, error) {
	if !validUUID(lease.ID) || !validUUID(lease.LeaseToken) || lease.Attempt <= 0 || strings.TrimSpace(lease.LeaseOwner) == "" {
		return false, nil
	}
	var finalized bool
	err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM jobs AS job
    JOIN job_attempts AS attempt ON attempt.job_id = job.id AND attempt.attempt_number = $2
    JOIN participant_retention_generations AS generation ON generation.collection_job_id = job.id
    WHERE job.id = $1 AND job.kind = $5 AND job.status = 'SUCCEEDED' AND job.attempt_count = $2
      AND attempt.status = 'SUCCEEDED' AND attempt.lease_owner = $3 AND attempt.lease_token = $4
      AND generation.status = 'COLLECTED' AND job.payload = $6::jsonb
)`, lease.ID, lease.Attempt, lease.LeaseOwner, lease.LeaseToken, CollectParticipantsJobKind, lease.Payload).Scan(&finalized)
	if err != nil {
		return false, fmt.Errorf("resolve finalized Participant collection: %w", err)
	}
	return finalized, nil
}

// acknowledgeParticipantCollectionFailure records a failed attempt and
// reports whether a retry was scheduled. A wait for a pending recovery or
// result, confirmed by durable state, retries without consuming an attempt.
// An authorized collection keeps retrying: deletion may have started.
// Invalid targets, confirmed by durable state, fail the job for good; the
// owner can cancel the generation.
func (store *Store) acknowledgeParticipantCollectionFailure(ctx context.Context, lease JobLease, cause error, retryable bool, retryDelay time.Duration) (bool, error) {
	if cause == nil || strings.TrimSpace(cause.Error()) == "" {
		return false, errors.New("acknowledge Participant collection failure: cause is empty")
	}
	if retryDelay < 0 || retryDelay > maximumJobDelay {
		return false, fmt.Errorf("acknowledge Participant collection failure: retry delay must be between zero and %s", maximumJobDelay)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, fmt.Errorf("begin Participant collection failure acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, payload, generation, err := lockCollectionTx(ctx, tx, lease)
	if err != nil {
		return false, err
	}
	retryScheduled := retryable && job.AttemptCount < job.MaxAttempts
	// Each wait is confirmed by durable state, never by the caller's cause alone.
	wait := false
	if errors.Is(cause, ErrAgentTurnRecoveryUnsettled) || errors.Is(cause, ErrAgentTurnResultPending) {
		recovering, active, err := ownerTurnWaitsTx(ctx, tx, generation.Owner)
		if err != nil {
			return false, err
		}
		wait = errors.Is(cause, ErrAgentTurnRecoveryUnsettled) && recovering || errors.Is(cause, ErrAgentTurnResultPending) && active
	}
	switch {
	case wait && (generation.Status == retentionScheduled || generation.Status == retentionCollecting):
		retryScheduled = true
		if _, err := tx.Exec(ctx, `UPDATE jobs SET max_attempts = max_attempts + 1 WHERE id = $1`, job.ID); err != nil {
			return false, err
		}
	case errors.Is(cause, ErrInvalidParticipantCleanupTargets):
		if generation.Status != retentionScheduled {
			return false, ErrAssignmentCollectionFenceLost
		}
		targets, err := readRetentionTargets(ctx, tx, generation.ID)
		if err != nil {
			return false, err
		}
		validationErr := validateDurableParticipantCleanupTargets(ctx, tx, payload, generation, targets)
		if validationErr == nil {
			return false, ErrAssignmentCollectionFenceLost
		}
		if !errors.Is(validationErr, ErrInvalidParticipantCleanupTargets) {
			return false, validationErr
		}
		retryScheduled = false
	case generation.Status == retentionCollecting:
		retryScheduled = true
		if job.AttemptCount >= job.MaxAttempts {
			continued, err := continueIrreversibleJobAfterExhaustionTx(ctx, tx, job)
			if err != nil {
				return false, err
			}
			if !continued {
				return false, ErrAssignmentCollectionFenceLost
			}
		}
	case generation.Status != retentionScheduled:
		return false, ErrAssignmentCollectionFenceLost
	}
	if retryScheduled {
		err = failLeasedJobTx(ctx, tx, job, cause.Error(), retryDelay)
	} else {
		err = failLeasedJobTerminallyTx(ctx, tx, job, cause.Error(), retryable)
	}
	if err != nil {
		return false, ErrAssignmentCollectionFenceLost
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit Participant collection failure acknowledgement: %w", err)
	}
	return retryScheduled, nil
}

func readRetentionTargets(ctx context.Context, tx pgx.Tx, generationID string) ([]ParticipantCleanupTarget, error) {
	rows, err := tx.Query(ctx, `
SELECT agent_participant_id::text, COALESCE(session_id::text, ''), runtime_state_path,
       runtime_image_digest
FROM participant_retention_targets
WHERE retention_generation_id = $1
ORDER BY agent_participant_id, session_id NULLS FIRST
FOR SHARE`, generationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []ParticipantCleanupTarget
	for rows.Next() {
		var target ParticipantCleanupTarget
		if err := rows.Scan(&target.ParticipantID, &target.SessionID, &target.RuntimeStatePath, &target.RuntimeImageDigest); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

// retentionCleanupTargets maps captured Participant cleanup targets to retention targets.
func retentionCleanupTargets(targets []ParticipantCleanupTarget) []retention.CleanupTarget {
	converted := make([]retention.CleanupTarget, 0, len(targets))
	for _, target := range targets {
		converted = append(converted, retention.CleanupTarget{
			AssignmentID: target.ParticipantID, SessionID: target.SessionID,
			RuntimeStatePath: target.RuntimeStatePath, RuntimeImageDigest: target.RuntimeImageDigest,
		})
	}
	return converted
}

func validateDurableParticipantCleanupTargets(ctx context.Context, tx pgx.Tx, payload collectParticipantsPayload, generation lockedRetentionGeneration, targets []ParticipantCleanupTarget) error {
	if err := retention.ValidateCleanupTargets(retentionCleanupTargets(targets)); err != nil {
		return err
	}
	var valid bool
	err := tx.QueryRow(ctx, `
WITH payload_assignments AS MATERIALIZED (
    SELECT DISTINCT assignment_id
    FROM unnest($3::uuid[]) AS payload(assignment_id)
), required_assignments AS MATERIALIZED (
    SELECT assignment.id AS assignment_id, assignment.runtime_state_path,
           assignment.runtime_image_digest
    FROM agent_participants AS assignment
    WHERE assignment.owner_kind = $4 AND assignment.owner_id = $2
      AND assignment.state_deleted_at IS NULL
    FOR UPDATE OF assignment
), required_sessions AS MATERIALIZED (
    SELECT session.id AS session_id,
           session.agent_participant_id AS assignment_id,
           session.runtime_state_path, session.runtime_image_digest
    FROM agent_sessions AS session
    JOIN required_assignments AS assignment
      ON assignment.assignment_id = session.agent_participant_id
    WHERE session.state_deleted_at IS NULL
    FOR SHARE OF session
), targets AS MATERIALIZED (
    SELECT target.agent_participant_id AS assignment_id, target.session_id,
           target.runtime_state_path, target.runtime_image_digest
    FROM participant_retention_targets AS target
    WHERE target.retention_generation_id = $1
    FOR SHARE OF target
)
SELECT
    (SELECT count(*) FROM payload_assignments) = cardinality($3::uuid[])
    AND NOT EXISTS (
        SELECT assignment_id FROM payload_assignments
        EXCEPT
        SELECT assignment_id FROM required_assignments
    )
    AND NOT EXISTS (
        SELECT assignment_id FROM required_assignments
        EXCEPT
        SELECT assignment_id FROM payload_assignments
    )
    AND NOT EXISTS (
        SELECT 1
        FROM required_assignments AS assignment
        WHERE NOT EXISTS (
            SELECT 1 FROM targets AS target
            WHERE target.assignment_id = assignment.assignment_id
              AND target.session_id IS NULL
              AND target.runtime_state_path = assignment.runtime_state_path
              AND target.runtime_image_digest = assignment.runtime_image_digest
        )
    )
    AND NOT EXISTS (
        SELECT 1
        FROM required_sessions AS session
        WHERE NOT EXISTS (
            SELECT 1 FROM targets AS target
            WHERE target.assignment_id = session.assignment_id
              AND target.session_id = session.session_id
              AND target.runtime_state_path = session.runtime_state_path
              AND target.runtime_image_digest = session.runtime_image_digest
        )
    )
    AND NOT EXISTS (
        SELECT 1
        FROM targets AS target
        LEFT JOIN required_assignments AS assignment
          ON assignment.assignment_id = target.assignment_id
        LEFT JOIN required_sessions AS session
          ON session.session_id = target.session_id
         AND session.assignment_id = target.assignment_id
        WHERE assignment.assignment_id IS NULL
           OR (target.session_id IS NULL AND (
               target.runtime_state_path <> assignment.runtime_state_path
               OR target.runtime_image_digest <> assignment.runtime_image_digest
           ))
           OR (target.session_id IS NOT NULL AND (
               session.session_id IS NULL
               OR target.runtime_state_path <> session.runtime_state_path
               OR target.runtime_image_digest <> session.runtime_image_digest
           ))
    )`, generation.ID, generation.Owner.ID, payload.ParticipantIDs, generation.Owner.Kind).Scan(&valid)
	if err != nil {
		return fmt.Errorf("validate durable Participant cleanup targets: %w", err)
	}
	if !valid {
		return fmt.Errorf("%w: target set does not match the owner's durable Participants", ErrInvalidParticipantCleanupTargets)
	}
	return nil
}

func equalCleanupTargets(left, right []ParticipantCleanupTarget) bool {
	if len(left) != len(right) {
		return false
	}
	key := func(target ParticipantCleanupTarget) string {
		return strings.Join([]string{target.ParticipantID, target.SessionID, target.RuntimeStatePath, target.RuntimeImageDigest}, "\x00")
	}
	leftKeys := make([]string, len(left))
	rightKeys := make([]string, len(right))
	for index := range left {
		leftKeys[index] = key(left[index])
	}
	for index := range right {
		rightKeys[index] = key(right[index])
	}
	sort.Strings(leftKeys)
	sort.Strings(rightKeys)
	return reflect.DeepEqual(leftKeys, rightKeys)
}
