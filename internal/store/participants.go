package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
)

var (
	// ErrInvalidOwner means an owner lacks its kind or identity, or reuses an
	// identity of another kind.
	ErrInvalidOwner = errors.New("invalid platform owner")
	// ErrParticipantConfigurationConflict means an existing Participant or
	// Session has a different immutable owner or binding.
	ErrParticipantConfigurationConflict = errors.New("agent participant configuration conflict")
	// ErrAgentParticipantNotFound means the requested Participant does not exist.
	ErrAgentParticipantNotFound = errors.New("agent participant not found")
	// ErrAgentSessionControlFenceLost means a control transfer used a stale revision or identity.
	ErrAgentSessionControlFenceLost = errors.New("agent session control fence lost")
	// ErrHumanPromptLeaseActive means a durable human prompt token already owns Session admission.
	ErrHumanPromptLeaseActive = errors.New("human prompt lease already active")
	// ErrHumanPromptAdmissionUncertain means an expired durable token may still represent running agent work.
	ErrHumanPromptAdmissionUncertain = errors.New("human prompt admission outcome is uncertain")
	// ErrHumanPromptLeaseLost means a human prompt operation no longer owns its durable fence.
	ErrHumanPromptLeaseLost = errors.New("human prompt lease lost")
	// ErrHumanSessionControlActive means another Session of the owner is already human-controlled.
	ErrHumanSessionControlActive = errors.New("owner already has a human-controlled agent session")
)

var ownerKindPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// Owner is the opaque coordinator owner of platform records. Its ID is the
// owner correlation carried by capability scopes and collaboration records,
// so one ID never belongs to two kinds.
type Owner struct{ Kind, ID string }

// Valid reports whether the owner has a well-formed kind and identity.
func (owner Owner) Valid() bool {
	return ownerKindPattern.MatchString(owner.Kind) && strings.TrimSpace(owner.ID) != "" &&
		owner.ID == strings.TrimSpace(owner.ID) && len(owner.ID) <= 256
}

// AgentSessionProvision is owner provisioning outside the port contract: a
// Participant of the owner, its Agent Session, and the Participant's
// immutable Runtime Profile binding.
type AgentSessionProvision struct {
	Owner         Owner
	ParticipantID string
	SessionID     string
	Runtime       runtimeprofile.Binding
}

// AgentSessionStatus is the durable lifecycle state of an Agent Session.
type AgentSessionStatus string

const (
	AgentSessionCreating AgentSessionStatus = "CREATING"
	AgentSessionActive   AgentSessionStatus = "ACTIVE"
	AgentSessionRetained AgentSessionStatus = "RETAINED"
	AgentSessionDeleted  AgentSessionStatus = "DELETED"
	AgentSessionFailed   AgentSessionStatus = "FAILED"
)

// SessionControlOwner identifies who may submit the next prompt to an Agent Session.
type SessionControlOwner string

const (
	SessionControlAutomation SessionControlOwner = "AUTOMATION"
	SessionControlHuman      SessionControlOwner = "HUMAN"
)

// AgentParticipant is the durable owner-scoped identity that holds retained
// runtime state across the Agent Sessions of one coordinator owner.
type AgentParticipant struct {
	ID                          string
	Owner                       Owner
	RuntimeProfileName          string
	RuntimeProfileVersion       string
	RuntimeProfileContentSHA256 string
	RuntimeImageDigest          string
	RuntimeStatePath            string
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
	StateDeletedAt              *time.Time
}

// RuntimeBinding is the Participant's immutable Runtime Profile binding.
func (participant AgentParticipant) RuntimeBinding() runtimeprofile.Binding {
	return runtimeprofile.Binding{
		Name: participant.RuntimeProfileName, Version: participant.RuntimeProfileVersion,
		ContentSHA256: participant.RuntimeProfileContentSHA256, Image: participant.RuntimeImageDigest,
	}
}

// AgentSession is the coordinator-facing durable Agent Session record.
type AgentSession struct {
	ID                          string
	AgentParticipantID          string
	SessionNumber               int
	RuntimeSessionID            string
	RuntimeCapabilities         json.RawMessage
	RuntimeProfileName          string
	RuntimeProfileVersion       string
	RuntimeProfileContentSHA256 string
	RuntimeImageDigest          string
	RuntimeStatePath            string
	Status                      AgentSessionStatus
	ControlOwner                SessionControlOwner
	ControlRevision             int64
	ControllerID                string
	ControlAcquiredAt           *time.Time
	HumanPromptToken            string
	HumanPromptLeasedAt         *time.Time
	HumanPromptLeaseExpiresAt   *time.Time
	HumanPromptHeartbeatAt      *time.Time
	NextTurnNumber              int64
	NextExecutionEpoch          int64
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
	ActivatedAt                 *time.Time
	RetainedAt                  *time.Time
	StateDeletedAt              *time.Time
}

// HumanPromptLease is the durable fence authorizing one human prompt lifecycle.
type HumanPromptLease struct {
	AgentSessionID   string
	ControlRevision  int64
	RuntimeSessionID string
	Token            string
	LeasedAt         time.Time
	LeaseExpiresAt   time.Time
}

// ProvisionAgentSession records a Participant of the owner with its
// immutable Runtime Profile binding and its first Agent Session. Repeating
// the exact provisioning is a no-op; any other reuse of the Participant or
// Session identity, or of the owner identity under another kind, is refused.
func (store *Store) ProvisionAgentSession(ctx context.Context, provision AgentSessionProvision) error {
	runtime := provision.Runtime
	if !provision.Owner.Valid() {
		return ErrInvalidOwner
	}
	if !validUUID(provision.ParticipantID) || !validUUID(provision.SessionID) || provision.ParticipantID == provision.SessionID ||
		strings.TrimSpace(runtime.Name) == "" || strings.TrimSpace(runtime.Version) == "" ||
		strings.TrimSpace(runtime.ContentSHA256) == "" || strings.TrimSpace(runtime.Image) == "" {
		return fmt.Errorf("%w: incomplete Participant, Session, or Runtime Profile binding", ErrParticipantConfigurationConflict)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Agent Session provisioning: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockOwnerTx(ctx, tx, provision.Owner); err != nil {
		return err
	}
	if retained, err := ownerHasLiveRetentionTx(ctx, tx, provision.Owner); err != nil {
		return err
	} else if retained {
		return fmt.Errorf("%w: the owner's Participants are scheduled for collection", ErrParticipantConfigurationConflict)
	}
	participant, err := scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+` WHERE id = $1 FOR UPDATE`, provision.ParticipantID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		participant = AgentParticipant{
			ID: provision.ParticipantID, Owner: provision.Owner, RuntimeProfileName: runtime.Name,
			RuntimeProfileVersion: runtime.Version, RuntimeProfileContentSHA256: runtime.ContentSHA256,
			RuntimeImageDigest: runtime.Image, RuntimeStatePath: "assignment-" + provision.ParticipantID + "/runtime-state",
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO agent_participants (
    id, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, participant.ID, participant.Owner.Kind, participant.Owner.ID,
			participant.RuntimeProfileName, participant.RuntimeProfileVersion, participant.RuntimeProfileContentSHA256,
			participant.RuntimeImageDigest, participant.RuntimeStatePath); err != nil {
			return fmt.Errorf("create Agent Participant: %w", err)
		}
	case err != nil:
		return fmt.Errorf("lock Agent Participant: %w", err)
	case participant.Owner != provision.Owner || participant.RuntimeBinding() != runtime || participant.StateDeletedAt != nil:
		return ErrParticipantConfigurationConflict
	}
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1 FOR UPDATE`, provision.SessionID))
	if err == nil {
		if session.AgentParticipantID != participant.ID {
			return ErrParticipantConfigurationConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("lock Agent Session: %w", err)
	}
	var current bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_sessions WHERE agent_participant_id = $1 AND status IN ('CREATING', 'ACTIVE', 'RETAINED'))`,
		participant.ID).Scan(&current); err != nil {
		return fmt.Errorf("check current Agent Session: %w", err)
	}
	if current {
		return ErrParticipantConfigurationConflict
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status,
    control_owner, control_revision, controller_id, control_acquired_at
)
SELECT $1, $2, COALESCE(MAX(session_number), 0) + 1, $3, $4, $5, $6, $7, 'CREATING', 'AUTOMATION', 1, 'automation', clock_timestamp()
FROM agent_sessions WHERE agent_participant_id = $2`,
		provision.SessionID, participant.ID, participant.RuntimeProfileName, participant.RuntimeProfileVersion,
		participant.RuntimeProfileContentSHA256, participant.RuntimeImageDigest, participant.RuntimeStatePath); err != nil {
		return fmt.Errorf("create Agent Session: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Agent Session provisioning: %w", err)
	}
	return nil
}

// lockOwnerTx serializes the creation of one owner's records and refuses an
// owner ID already used under another kind: owner IDs are unique across
// kinds. It is taken before any row lock of the owner.
func lockOwnerTx(ctx context.Context, tx pgx.Tx, owner Owner) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "platform-owner:"+owner.ID); err != nil {
		return fmt.Errorf("serialize owner records: %w", err)
	}
	var otherKind bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_participants WHERE owner_id = $1 AND owner_kind <> $2)
    OR EXISTS (SELECT 1 FROM work_item_collaboration WHERE owner_id = $1 AND owner_kind <> $2)
    OR EXISTS (SELECT 1 FROM participant_retention_generations WHERE owner_id = $1 AND owner_kind <> $2)`,
		owner.ID, owner.Kind).Scan(&otherKind); err != nil {
		return fmt.Errorf("check owner identity: %w", err)
	}
	if otherKind {
		return ErrInvalidOwner
	}
	return nil
}

// GetAgentParticipant returns one durable Participant record.
func (store *Store) GetAgentParticipant(ctx context.Context, participantID string) (AgentParticipant, error) {
	if !validUUID(participantID) {
		return AgentParticipant{}, ErrAgentParticipantNotFound
	}
	participant, err := scanAgentParticipant(store.pool.QueryRow(ctx, agentParticipantSelect+` WHERE id = $1`, participantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentParticipant{}, ErrAgentParticipantNotFound
	}
	if err != nil {
		return AgentParticipant{}, fmt.Errorf("get Agent Participant: %w", err)
	}
	return participant, nil
}

// GetAgentSession returns one durable Agent Session record.
func (store *Store) GetAgentSession(ctx context.Context, sessionID string) (AgentSession, error) {
	if !validUUID(sessionID) {
		return AgentSession{}, ErrAgentSessionNotFound
	}
	session, err := scanAgentSession(store.pool.QueryRow(ctx, agentSessionSelect+` WHERE id = $1`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentSession{}, ErrAgentSessionNotFound
	}
	if err != nil {
		return AgentSession{}, fmt.Errorf("get Agent Session: %w", err)
	}
	return session, nil
}

// TransferAgentSessionControl compare-and-sets Session authority and advances
// its revision once. controllerID identifies the Control Owner, including a
// human, not the Orchestrator process. At most one Session of an owner is
// human-controlled, and control never moves while the Session has an
// unfinished Turn, recovery, or mutation.
func (store *Store) TransferAgentSessionControl(ctx context.Context, sessionID string, expectedRevision int64, owner SessionControlOwner, controllerID string) (AgentSession, error) {
	if !validUUID(sessionID) || expectedRevision <= 0 ||
		(owner != SessionControlAutomation && owner != SessionControlHuman) || strings.TrimSpace(controllerID) == "" {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentSession{}, fmt.Errorf("begin Agent Session control transfer: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Human control is unique per owner, so the owner lock is taken before
	// the Session hierarchy, as every writer of the owner's records takes it.
	var sessionOwner Owner
	if err := tx.QueryRow(ctx, `
SELECT participant.owner_kind, participant.owner_id
FROM agent_sessions AS session
JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
WHERE session.id = $1`, sessionID).Scan(&sessionOwner.Kind, &sessionOwner.ID); err != nil {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	if err := lockOwnerTx(ctx, tx, sessionOwner); err != nil {
		return AgentSession{}, err
	}
	participant, session, err := lockSessionHierarchyTx(ctx, tx, sessionID)
	if err != nil || participant.Owner != sessionOwner || participant.StateDeletedAt != nil || session.ControlRevision != expectedRevision ||
		session.Status != AgentSessionActive && session.Status != AgentSessionRetained {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	if session.HumanPromptToken != "" {
		return AgentSession{}, existingHumanPromptAdmissionError(ctx, tx, sessionID)
	}
	if owner == SessionControlHuman {
		var alreadyControlled bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_sessions AS session
    JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
    WHERE participant.owner_kind = $1 AND participant.owner_id = $2 AND session.id <> $3
      AND session.control_owner = 'HUMAN' AND session.status IN ('ACTIVE', 'RETAINED')
)`, participant.Owner.Kind, participant.Owner.ID, sessionID).Scan(&alreadyControlled); err != nil {
			return AgentSession{}, err
		}
		if alreadyControlled {
			return AgentSession{}, ErrHumanSessionControlActive
		}
	}
	var active, recoveryUnsettled, mutationsUnsettled bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE agent_session_id = $1 AND active)`, sessionID).Scan(&active); err != nil {
		return AgentSession{}, err
	}
	if active {
		return AgentSession{}, ErrAgentTurnActive
	}
	if err := tx.QueryRow(ctx, unsettledRecoveryForSessionSQL, sessionID).Scan(&recoveryUnsettled); err != nil {
		return AgentSession{}, err
	}
	if recoveryUnsettled {
		return AgentSession{}, ErrAgentTurnRecoveryUnsettled
	}
	if err := tx.QueryRow(ctx, unsettledMutationsForSessionSQL, sessionID).Scan(&mutationsUnsettled); err != nil {
		return AgentSession{}, err
	}
	if mutationsUnsettled {
		return AgentSession{}, ErrAgentTurnMutationsUnsettled
	}
	result, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET control_owner = $3, control_revision = control_revision + 1,
    controller_id = $4, control_acquired_at = clock_timestamp(), updated_at = clock_timestamp(),
    human_prompt_token = NULL, human_prompt_leased_at = NULL,
    human_prompt_lease_expires_at = NULL, human_prompt_heartbeat_at = NULL
WHERE id = $1 AND control_revision = $2`, sessionID, expectedRevision, owner, controllerID)
	if err != nil || result.RowsAffected() != 1 {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	session, err = scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1`, sessionID))
	if err != nil {
		return AgentSession{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentSession{}, fmt.Errorf("commit Agent Session control transfer: %w", err)
	}
	return session, nil
}

// AcquireHumanPromptLease atomically admits one human prompt under the exact durable Session fence.
func (store *Store) AcquireHumanPromptLease(ctx context.Context, sessionID string, expectedRevision int64, runtimeSessionID string, duration time.Duration) (HumanPromptLease, error) {
	if !validUUID(sessionID) || expectedRevision <= 0 || strings.TrimSpace(runtimeSessionID) == "" {
		return HumanPromptLease{}, ErrAgentSessionControlFenceLost
	}
	if err := validatePositiveDuration("human prompt lease", duration); err != nil {
		return HumanPromptLease{}, err
	}
	token, err := randomUUID()
	if err != nil {
		return HumanPromptLease{}, fmt.Errorf("create human prompt lease token: %w", err)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return HumanPromptLease{}, fmt.Errorf("begin human prompt lease acquisition: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, session, err := lockSessionHierarchyTx(ctx, tx, sessionID)
	if err != nil || session.ControlOwner != SessionControlHuman || session.ControlRevision != expectedRevision ||
		session.Status != AgentSessionActive && session.Status != AgentSessionRetained {
		return HumanPromptLease{}, ErrAgentSessionControlFenceLost
	}
	if session.RuntimeSessionID == "" || session.RuntimeSessionID != runtimeSessionID {
		return HumanPromptLease{}, ErrAgentSessionRuntimeConflict
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE agent_session_id = $1 AND active)`, sessionID).Scan(&active); err != nil {
		return HumanPromptLease{}, fmt.Errorf("check active Agent Turn before human prompt: %w", err)
	}
	if active {
		return HumanPromptLease{}, ErrAgentTurnActive
	}
	if session.HumanPromptToken != "" {
		return HumanPromptLease{}, existingHumanPromptAdmissionError(ctx, tx, sessionID)
	}
	lease := HumanPromptLease{AgentSessionID: sessionID, ControlRevision: expectedRevision, RuntimeSessionID: runtimeSessionID, Token: token}
	err = tx.QueryRow(ctx, `
WITH lease_time AS (SELECT clock_timestamp() AS now)
UPDATE agent_sessions AS session
SET human_prompt_token = $2, human_prompt_leased_at = lease_time.now,
    human_prompt_lease_expires_at = lease_time.now + $3 * interval '1 microsecond',
    human_prompt_heartbeat_at = lease_time.now, updated_at = lease_time.now
FROM lease_time
WHERE session.id = $1
RETURNING session.human_prompt_leased_at, session.human_prompt_lease_expires_at`,
		sessionID, token, duration.Microseconds()).Scan(&lease.LeasedAt, &lease.LeaseExpiresAt)
	if err != nil {
		return HumanPromptLease{}, fmt.Errorf("acquire human prompt lease: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return HumanPromptLease{}, fmt.Errorf("commit human prompt lease acquisition: %w", err)
	}
	return lease, nil
}

// HeartbeatHumanPromptLease extends a live lease while revalidating its complete durable fence.
func (store *Store) HeartbeatHumanPromptLease(ctx context.Context, lease HumanPromptLease, extension time.Duration) error {
	if !validUUID(lease.AgentSessionID) || !validUUID(lease.Token) || lease.ControlRevision <= 0 || strings.TrimSpace(lease.RuntimeSessionID) == "" {
		return ErrHumanPromptLeaseLost
	}
	if err := validatePositiveDuration("human prompt lease heartbeat", extension); err != nil {
		return err
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin human prompt lease heartbeat: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, session, err := lockSessionHierarchyTx(ctx, tx, lease.AgentSessionID)
	if err != nil || session.ControlOwner != SessionControlHuman || session.ControlRevision != lease.ControlRevision ||
		session.RuntimeSessionID != lease.RuntimeSessionID || session.HumanPromptToken != lease.Token ||
		session.Status != AgentSessionActive && session.Status != AgentSessionRetained {
		return ErrHumanPromptLeaseLost
	}
	var leaseLive, active bool
	if err := tx.QueryRow(ctx, `
SELECT human_prompt_lease_expires_at > clock_timestamp(),
       EXISTS (SELECT 1 FROM agent_turns WHERE agent_session_id = $1 AND active)
FROM agent_sessions WHERE id = $1`, lease.AgentSessionID).Scan(&leaseLive, &active); err != nil {
		return fmt.Errorf("check human prompt lease heartbeat fence: %w", err)
	}
	if !leaseLive || active {
		return ErrHumanPromptLeaseLost
	}
	result, err := tx.Exec(ctx, `
WITH lease_time AS (SELECT clock_timestamp() AS now)
UPDATE agent_sessions AS session
SET human_prompt_heartbeat_at = lease_time.now,
    human_prompt_lease_expires_at = lease_time.now + $3 * interval '1 microsecond',
    updated_at = lease_time.now
FROM lease_time
WHERE session.id = $1 AND session.human_prompt_token = $2`, lease.AgentSessionID, lease.Token, extension.Microseconds())
	if err != nil {
		return fmt.Errorf("heartbeat human prompt lease: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrHumanPromptLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit human prompt lease heartbeat: %w", err)
	}
	return nil
}

// ReleaseHumanPromptLease clears only the exact durable human prompt fence.
func (store *Store) ReleaseHumanPromptLease(ctx context.Context, lease HumanPromptLease) error {
	if !validUUID(lease.AgentSessionID) || !validUUID(lease.Token) {
		return ErrHumanPromptLeaseLost
	}
	result, err := store.pool.Exec(ctx, `
UPDATE agent_sessions
SET human_prompt_token = NULL, human_prompt_leased_at = NULL,
    human_prompt_lease_expires_at = NULL, human_prompt_heartbeat_at = NULL,
    updated_at = clock_timestamp()
WHERE id = $1 AND human_prompt_token = $2`, lease.AgentSessionID, lease.Token)
	if err != nil {
		return fmt.Errorf("release human prompt lease: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrHumanPromptLeaseLost
	}
	return nil
}

// lockSessionHierarchyTx locks the Session's Participant, then the Session,
// the platform lock order shared by every Session and Turn transaction.
func lockSessionHierarchyTx(ctx context.Context, tx pgx.Tx, sessionID string) (AgentParticipant, AgentSession, error) {
	var participantID string
	if err := tx.QueryRow(ctx, `SELECT agent_participant_id::text FROM agent_sessions WHERE id = $1`, sessionID).Scan(&participantID); err != nil {
		return AgentParticipant{}, AgentSession{}, err
	}
	participant, err := scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+` WHERE id = $1 FOR UPDATE`, participantID))
	if err != nil {
		return AgentParticipant{}, AgentSession{}, err
	}
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1 AND agent_participant_id = $2 FOR UPDATE`, sessionID, participantID))
	return participant, session, err
}

func existingHumanPromptAdmissionError(ctx context.Context, tx pgx.Tx, sessionID string) error {
	var leaseLive bool
	if err := tx.QueryRow(ctx, `
SELECT COALESCE(human_prompt_lease_expires_at > clock_timestamp(), FALSE)
FROM agent_sessions WHERE id = $1`, sessionID).Scan(&leaseLive); err != nil {
		return fmt.Errorf("classify existing human prompt admission: %w", err)
	}
	if leaseLive {
		return ErrHumanPromptLeaseActive
	}
	return ErrHumanPromptAdmissionUncertain
}

const agentParticipantSelect = `
SELECT id::text, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
       runtime_profile_content_sha256, runtime_image_digest, runtime_state_path,
       created_at, updated_at, state_deleted_at
FROM agent_participants`

func scanAgentParticipant(row rowScanner) (AgentParticipant, error) {
	var participant AgentParticipant
	err := row.Scan(&participant.ID, &participant.Owner.Kind, &participant.Owner.ID,
		&participant.RuntimeProfileName, &participant.RuntimeProfileVersion,
		&participant.RuntimeProfileContentSHA256, &participant.RuntimeImageDigest,
		&participant.RuntimeStatePath, &participant.CreatedAt, &participant.UpdatedAt,
		&participant.StateDeletedAt)
	return participant, err
}

const agentSessionSelect = `
SELECT id::text, agent_participant_id::text, session_number,
       runtime_profile_name, runtime_profile_version, runtime_profile_content_sha256,
       runtime_image_digest, runtime_state_path,
       status, control_owner, control_revision, COALESCE(controller_id, ''),
       control_acquired_at, COALESCE(human_prompt_token::text, ''), human_prompt_leased_at,
       human_prompt_lease_expires_at, human_prompt_heartbeat_at,
       next_turn_number, next_execution_epoch, created_at, updated_at,
       activated_at, retained_at, state_deleted_at, COALESCE(runtime_session_id, ''), runtime_capabilities
FROM agent_sessions`

func scanAgentSession(row rowScanner) (AgentSession, error) {
	var session AgentSession
	var runtimeCapabilities []byte
	err := row.Scan(&session.ID, &session.AgentParticipantID, &session.SessionNumber,
		&session.RuntimeProfileName, &session.RuntimeProfileVersion,
		&session.RuntimeProfileContentSHA256, &session.RuntimeImageDigest,
		&session.RuntimeStatePath, &session.Status,
		&session.ControlOwner, &session.ControlRevision, &session.ControllerID,
		&session.ControlAcquiredAt, &session.HumanPromptToken, &session.HumanPromptLeasedAt,
		&session.HumanPromptLeaseExpiresAt, &session.HumanPromptHeartbeatAt,
		&session.NextTurnNumber, &session.NextExecutionEpoch,
		&session.CreatedAt, &session.UpdatedAt, &session.ActivatedAt, &session.RetainedAt,
		&session.StateDeletedAt, &session.RuntimeSessionID, &runtimeCapabilities)
	if err != nil {
		return AgentSession{}, err
	}
	if runtimeCapabilities != nil {
		session.RuntimeCapabilities, err = canonicalJSON(runtimeCapabilities)
	}
	return session, err
}
