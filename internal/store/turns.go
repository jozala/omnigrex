package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/workflow"
)

var (
	ErrAgentSessionNotFound        = errors.New("agent session not found")
	ErrAgentTurnActive             = errors.New("agent turn already active")
	ErrAgentTurnFenceLost          = errors.New("agent turn fence lost")
	ErrAgentTurnMutationsUnsettled = errors.New("agent turn mutations are unsettled")
	ErrAgentTurnHierarchyInactive  = errors.New("agent turn hierarchy is inactive")
	ErrAgentTurnNotExpired         = errors.New("agent turn ownership is not expired")
	ErrAgentTurnRecoveryUnsettled  = errors.New("agent turn recovery is unsettled")
	ErrAgentTurnRecoveryFenceLost  = errors.New("agent turn recovery job fence lost")
	ErrMutationAdmissionClosed     = errors.New("mutation admission is closed")
	ErrMutationOperationConflict   = errors.New("mutation operation identity conflict")
	ErrMutationStateConflict       = errors.New("mutation state conflict")
	ErrReviewerActorConflict       = errors.New("reviewer actor identity conflict")
)

const (
	AgentTurnQueue                     = "agent-turns"
	RunAgentTurnJobKind                = "RUN_AGENT_TURN"
	AgentTurnRecoveryQueue             = "agent-turn-recovery"
	StopStaleRuntimeJobKind            = "STOP_STALE_RUNTIME"
	ReconcileAgentTurnMutationsJobKind = "RECONCILE_AGENT_TURN_MUTATIONS"
	agentTurnRecoveryJobMaxAttempts    = 3
	stopStaleRuntimeJobPriority        = 100
	reconcileTurnMutationsJobPriority  = 90

	agentTurnSlotsLockID = int64(0x4f4d4e49534c4f54)

	recoveryContinuationPendingInfrastructure = "PENDING_INFRASTRUCTURE_FAILURE"
	recoveryContinuationInfrastructureApplied = "INFRASTRUCTURE_FAILURE_APPLIED"
	recoveryContinuationMutationHandoff       = "MUTATION_RECONCILIATION_HANDOFF_APPLIED"
	recoveryContinuationDefinitionHandoff     = "WORKFLOW_DEFINITION_HANDOFF_APPLIED"
	recoveryContinuationTerminalPending       = "TERMINAL_CORROBORATION_PENDING"
	recoveryContinuationTerminalApplied       = "TERMINAL_CORROBORATION_APPLIED"
	recoveryContinuationClosureCancelled      = "CLOSURE_CANCELLED"
	// recoveryContinuationResultConsumed settles the recovery of a recovered
	// result consumed on a non-legacy route, without Workflow policy.
	recoveryContinuationResultConsumed = "RESULT_CONSUMED"
)

// AgentTurnStatus is the durable lifecycle state of an Agent Turn.
type AgentTurnStatus string

const (
	AgentTurnQueued        AgentTurnStatus = "QUEUED"
	AgentTurnStarting      AgentTurnStatus = "STARTING"
	AgentTurnRunning       AgentTurnStatus = "RUNNING"
	AgentTurnCancelling    AgentTurnStatus = "CANCELLING"
	AgentTurnSettling      AgentTurnStatus = "SETTLING"
	AgentTurnReconciling   AgentTurnStatus = "RECONCILING"
	AgentTurnCorroborating AgentTurnStatus = "CORROBORATING"
	AgentTurnSucceeded     AgentTurnStatus = "SUCCEEDED"
	AgentTurnFailed        AgentTurnStatus = "FAILED"
	AgentTurnInterrupted   AgentTurnStatus = "INTERRUPTED"
	AgentTurnTimedOut      AgentTurnStatus = "TIMED_OUT"
)

// AgentTurnSpec captures the immutable inputs of an Agent Turn.
type AgentTurnSpec struct {
	AgentSessionID            string
	WorkflowAttemptID         string
	RetryOfTurnID             string
	Stage                     workflow.StageID
	Purpose                   workflow.TurnPurpose
	ChangeProposalID          string
	ExpectedHeadSHA           string
	ControlRevision           int64
	AgentProfileCommitSHA     string
	AgentProfileContentSHA256 []byte
	AgentProfileConfig        json.RawMessage
	TurnConfiguration         json.RawMessage
}

// AgentTurn identifies one prompt-response interaction and its execution fence.
type AgentTurn struct {
	AgentTurnSpec
	ID                    string
	AgentParticipantID    string
	operationLineageID    string
	TurnNumber            int64
	ExecutionEpoch        int64
	Status                AgentTurnStatus
	MutationAdmissionOpen bool
	CreatedAt             time.Time
}

// AgentTurnLease binds Runtime Process ownership to the durable execution job attempt.
type AgentTurnLease struct {
	AgentTurn
	JobLease       JobLease
	OwnerID        string
	OwnerToken     string
	LeaseExpiresAt time.Time
	// RuntimeProfileName and RuntimeProfileVersion are the Participant's
	// immutable Runtime Profile identity, part of the Turn's execution key.
	RuntimeProfileName    string
	RuntimeProfileVersion string
	// CancellationRequested reports, as of the last lease refresh, a recorded
	// cancellation request of the Turn's neutral request.
	CancellationRequested bool
}

type agentTurnJobPayload struct {
	AgentTurnID     string `json:"agent_turn_id"`
	AgentSessionID  string `json:"agent_session_id"`
	ExecutionEpoch  int64  `json:"execution_epoch"`
	ControlRevision int64  `json:"control_revision"`
}

// AgentTurnRepository is the immutable repository and Work Item scope of an acquired Agent Turn.
type AgentTurnRepository struct {
	ID    int64
	Owner string
	Name  string
}

type AgentTurnIssue struct {
	ID     int64
	Number int64
}

// AgentTurnChangeProposal is the active GitHub Pull Request scope of an acquired Agent Turn.
type AgentTurnChangeProposal struct {
	ID                string
	PullRequestID     int64
	PullRequestNumber int64
	BaseRef           string
	BaseSHA           string
	HeadRef           string
	HeadSHA           string
}

// AgentTurnPublication is verified in-progress Developer work, not a review-ready Change Proposal.
type AgentTurnPublication struct {
	HeadRef                 string
	HeadSHA                 string
	BaseRef                 string
	PullRequestID           int64
	PullRequestNumber       int64
	PullRequestNodeID       string
	SourcePublishMutationID string
	SourceOpenPRMutationID  string
}

// AgentTurnExecutionContext contains only durable launch inputs read under the live turn fence.
type AgentTurnExecutionContext struct {
	WorkflowID               string
	Repository               AgentTurnRepository
	Issue                    AgentTurnIssue
	ChangeProposal           *AgentTurnChangeProposal
	Publication              *AgentTurnPublication
	Participant              AgentParticipant
	Session                  AgentSession
	Turn                     AgentTurn
	PriorTerminalIntent      *AgentTurnPriorTerminalIntent
	PriorReviewRequiresHuman *AgentTurnPriorTerminalIntent
}

type AgentTurnPriorTerminalIntent struct {
	SourceInvocationID string
	SourceTurnID       string
	ToolName           string
	ExpectedHeadSHA    string
}

// AgentTurnCompletion describes the guarded terminal state of an Agent Turn.
type AgentTurnCompletion struct {
	Status    AgentTurnStatus
	Outcome   json.RawMessage
	LastError string
}

// AgentTurnRecovery is the durable result of fencing execution ownership.
type AgentTurnRecovery struct {
	TurnID                  string
	JobID                   string
	ExecutionEpoch          int64
	Status                  AgentTurnStatus
	MutationsUnsettled      bool
	SuccessorAllowed        bool
	RuntimeStopRequired     bool
	RecoveryStartedAt       *time.Time
	RuntimeStoppedAt        *time.Time
	RecoverySettledAt       *time.Time
	StopRuntimeJobID        string
	ReconcileMutationsJobID string
	SettlementID            string
	Continuation            string
	// ResultJobID is the result-ready job of the recovered result published
	// when the last recovery barrier closed.
	ResultJobID string
}

// RecoveredMutationOutcome is a known terminal result established by reconciliation.
type RecoveredMutationOutcome struct {
	State     MutationState
	Result    json.RawMessage
	LastError string
}

// MutationState is the durable state of an admitted external mutation.
type MutationState string

const (
	MutationReserved    MutationState = "RESERVED"
	MutationInFlight    MutationState = "IN_FLIGHT"
	MutationUnknown     MutationState = "UNKNOWN"
	MutationSucceeded   MutationState = "SUCCEEDED"
	MutationFailed      MutationState = "FAILED"
	MutationReconciling MutationState = "RECONCILING"
)

// MutationSpec is the stable definition reserved before an external side effect.
type MutationSpec struct {
	OperationID        string
	ToolName           string
	Request            json.RawMessage
	ExternalService    string
	ExternalResourceID string
	ExpectedSHA        string
}

// MutationReservation records admission, sequencing, and current durable state.
type MutationReservation struct {
	ID                 string
	AgentTurnID        string
	ExecutionEpoch     int64
	InvocationNumber   int64
	OperationID        string
	ToolName           string
	Request            json.RawMessage
	State              MutationState
	ExternalService    string
	ExternalResourceID string
	ExpectedSHA        string
	ProposedSHA        string
	HistoryPublication bool
	Result             json.RawMessage
	LastError          string
	AdmittedAt         time.Time
	StartedAt          *time.Time
	FinishedAt         *time.Time
}

// ReadInvocation is the credential-free result metadata for one synchronous read tool call.
type ReadInvocation struct {
	ToolName   string
	Request    json.RawMessage
	Result     json.RawMessage
	LastError  string
	StartedAt  time.Time
	FinishedAt time.Time
}

type ReadInvocationRecord struct {
	ID               string
	AgentTurnID      string
	ExecutionEpoch   int64
	InvocationNumber int64
	ToolName         string
	Request          json.RawMessage
	Result           json.RawMessage
	Succeeded        bool
	Duration         time.Duration
	StartedAt        time.Time
	FinishedAt       time.Time
}

// ClaimAndAcquireAgentTurn atomically claims the next queued execution job and occupies a global slot.
func (store *Store) ClaimAndAcquireAgentTurn(ctx context.Context, ownerID string, lease time.Duration, concurrencyLimit int) (AgentTurnLease, bool, error) {
	if strings.TrimSpace(ownerID) == "" {
		return AgentTurnLease{}, false, errors.New("claim and acquire agent turn: owner is empty")
	}
	if err := validatePositiveDuration("claim and acquire agent turn lease", lease); err != nil {
		return AgentTurnLease{}, false, err
	}
	if concurrencyLimit <= 0 || concurrencyLimit > 10_000 {
		return AgentTurnLease{}, false, errors.New("claim and acquire agent turn: concurrency limit must be between 1 and 10000")
	}
	jobToken, err := randomUUID()
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("claim and acquire agent turn: %w", err)
	}
	ownerToken, err := randomUUID()
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("claim and acquire agent turn: %w", err)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("begin atomic agent turn acquisition: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := lockAgentTurnSlots(ctx, tx); err != nil {
		return AgentTurnLease{}, false, err
	}
	var occupied int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM agent_turn_slots WHERE lease_expires_at > clock_timestamp()`).Scan(&occupied); err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("count agent turn slots: %w", err)
	}
	if occupied >= concurrencyLimit {
		if err := tx.Commit(ctx); err != nil {
			return AgentTurnLease{}, false, fmt.Errorf("commit capacity-limited agent turn claim: %w", err)
		}
		return AgentTurnLease{}, false, nil
	}

	job, err := scanJob(tx.QueryRow(ctx, jobSelect+`
WHERE queue = $1
  AND kind = $2
  AND status = 'AVAILABLE'
  AND available_at <= clock_timestamp()
  AND attempt_count < max_attempts
ORDER BY priority DESC, available_at, id
FOR UPDATE SKIP LOCKED
LIMIT 1`, AgentTurnQueue, RunAgentTurnJobKind))
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return AgentTurnLease{}, false, fmt.Errorf("commit empty agent turn claim: %w", err)
		}
		return AgentTurnLease{}, false, nil
	}
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("select claimable agent turn job: %w", err)
	}
	payload, err := decodeAgentTurnJobPayload(job.Payload)
	if err != nil || !validAgentTurnJobPayload(payload, job) {
		return AgentTurnLease{}, false, ErrAgentTurnFenceLost
	}
	hierarchy, err := lockHierarchy(ctx, tx, hierarchyFromJob(job), job.WorkflowAttemptID)
	if err != nil {
		return AgentTurnLease{}, false, err
	}
	if hierarchy.controlRevision != payload.ControlRevision {
		return AgentTurnLease{}, false, ErrAgentTurnFenceLost
	}
	turn, err := lockAgentTurn(ctx, tx, job.AgentTurnID)
	if err != nil {
		return AgentTurnLease{}, false, err
	}
	if !hierarchy.allowsAcquisition(turn.AgentTurn) {
		return AgentTurnLease{}, false, ErrAgentTurnHierarchyInactive
	}
	if !turn.active || turn.AgentSessionID != job.AgentSessionID || turn.WorkflowAttemptID != job.WorkflowAttemptID ||
		turn.ExecutionEpoch != job.ExecutionEpoch || turn.ControlRevision != payload.ControlRevision ||
		turn.Status != AgentTurnQueued && turn.Status != AgentTurnStarting ||
		turn.ownerID != "" || turn.ownerToken != "" || turn.leasePresent {
		return AgentTurnLease{}, false, ErrAgentTurnFenceLost
	}
	var runtimeProfileName, runtimeProfileVersion string
	if err := tx.QueryRow(ctx, `SELECT runtime_profile_name, runtime_profile_version FROM agent_participants WHERE id = $1`,
		job.AgentParticipantID).Scan(&runtimeProfileName, &runtimeProfileVersion); err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("read agent turn runtime profile: %w", err)
	}

	var attempt int
	var leasedAt, expiresAt time.Time
	err = tx.QueryRow(ctx, `
UPDATE jobs
SET status = 'LEASED', attempt_count = attempt_count + 1,
    lease_owner = $2, lease_token = $3, leased_at = clock_timestamp(),
    lease_expires_at = clock_timestamp() + $4 * interval '1 microsecond',
    heartbeat_at = clock_timestamp(), updated_at = clock_timestamp(),
    completed_at = NULL, result = NULL, last_error = NULL
WHERE id = $1 AND status = 'AVAILABLE' AND attempt_count < max_attempts
RETURNING attempt_count, leased_at, lease_expires_at`, job.ID, ownerID, jobToken, lease.Microseconds()).Scan(
		&attempt, &leasedAt, &expiresAt,
	)
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("lease agent turn job: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO job_attempts (
    job_id, attempt_number, lease_owner, lease_token, status, leased_at,
    lease_expires_at, heartbeat_at
)
VALUES ($1, $2, $3, $4, 'LEASED', $5, $6, clock_timestamp())`,
		job.ID, attempt, ownerID, jobToken, leasedAt, expiresAt); err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("record agent turn job attempt: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_slots (
    agent_turn_id, agent_session_id, execution_epoch, control_revision,
    owner_id, owner_token, lease_expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, turn.ID, turn.AgentSessionID, turn.ExecutionEpoch,
		turn.ControlRevision, ownerID, ownerToken, expiresAt); err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("occupy agent turn slot: %w", err)
	}
	result, err := tx.Exec(ctx, `
UPDATE agent_turns
SET status = 'RUNNING', owner_id = $2, owner_token = $3, leased_at = clock_timestamp(),
    lease_expires_at = $4, heartbeat_at = NULL, mutation_admission_open = FALSE,
    mutation_admission_closed_at = NULL, started_at = COALESCE(started_at, clock_timestamp())
WHERE id = $1 AND execution_epoch = $5 AND control_revision = $6 AND active
  AND status IN ('QUEUED', 'STARTING') AND owner_id IS NULL AND owner_token IS NULL`,
		turn.ID, ownerID, ownerToken, expiresAt, turn.ExecutionEpoch, turn.ControlRevision)
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("start claimed agent turn: %w", err)
	}
	if result.RowsAffected() != 1 {
		return AgentTurnLease{}, false, ErrAgentTurnFenceLost
	}
	job, err = scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1`, job.ID))
	if err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("read acquired agent turn job: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnLease{}, false, fmt.Errorf("commit atomic agent turn acquisition: %w", err)
	}
	turn.AgentTurn.Status = AgentTurnRunning
	turn.AgentTurn.MutationAdmissionOpen = false
	turn.AgentTurn.AgentParticipantID = job.AgentParticipantID
	jobLease := JobLease{Job: job, Attempt: attempt}
	return AgentTurnLease{
		AgentTurn: turn.AgentTurn, JobLease: jobLease, OwnerID: ownerID,
		OwnerToken: ownerToken, LeaseExpiresAt: expiresAt,
		RuntimeProfileName: runtimeProfileName, RuntimeProfileVersion: runtimeProfileVersion,
	}, true, nil
}

// RefreshAgentTurnLease atomically extends every execution fence and returns its database-derived expiration.
func (store *Store) RefreshAgentTurnLease(ctx context.Context, lease AgentTurnLease, extension time.Duration) (AgentTurnLease, error) {
	if err := validatePositiveDuration("heartbeat agent turn lease", extension); err != nil {
		return AgentTurnLease{}, err
	}
	var expiresAt time.Time
	var cancellationRequested bool
	err := store.withLockedAgentTurnLeaseStatus(ctx, lease, "heartbeat agent turn", true, func(tx pgx.Tx, _ lockedTurn) error {
		if err := tx.QueryRow(ctx, `
SELECT clock_timestamp() + $1 * interval '1 microsecond',
       EXISTS (SELECT 1 FROM agent_turn_requests WHERE agent_turn_id = $2 AND cancellation_requested_at IS NOT NULL)`,
			extension.Microseconds(), lease.ID).Scan(&expiresAt, &cancellationRequested); err != nil {
			return err
		}
		updates := []struct {
			query string
			args  []any
		}{
			{`UPDATE jobs SET heartbeat_at = clock_timestamp(), lease_expires_at = $4, updated_at = clock_timestamp() WHERE id = $1 AND lease_token = $2 AND attempt_count = $3`, []any{lease.JobLease.ID, lease.JobLease.LeaseToken, lease.JobLease.Attempt, expiresAt}},
			{`UPDATE job_attempts SET heartbeat_at = clock_timestamp(), lease_expires_at = $4 WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`, []any{lease.JobLease.ID, lease.JobLease.LeaseToken, lease.JobLease.Attempt, expiresAt}},
			{`UPDATE agent_turns SET heartbeat_at = clock_timestamp(), lease_expires_at = $5 WHERE id = $1 AND execution_epoch = $2 AND control_revision = $3 AND owner_token = $4`, []any{lease.ID, lease.ExecutionEpoch, lease.ControlRevision, lease.OwnerToken, expiresAt}},
			{`UPDATE agent_turn_slots SET lease_expires_at = $5 WHERE agent_turn_id = $1 AND execution_epoch = $2 AND control_revision = $3 AND owner_token = $4`, []any{lease.ID, lease.ExecutionEpoch, lease.ControlRevision, lease.OwnerToken, expiresAt}},
		}
		for _, update := range updates {
			result, err := tx.Exec(ctx, update.query, update.args...)
			if err != nil {
				return err
			}
			if result.RowsAffected() != 1 {
				return ErrAgentTurnFenceLost
			}
		}
		return nil
	})
	if err != nil {
		return AgentTurnLease{}, err
	}
	lease.LeaseExpiresAt = expiresAt
	lease.JobLease.Job.LeaseExpiresAt = &expiresAt
	lease.CancellationRequested = cancellationRequested
	return lease, nil
}

// BeginAgentTurnRecovery transfers a live, MCP-drained Turn to durable recovery workers.
// A retry with the exact original lease returns the live barrier.
func (store *Store) BeginAgentTurnRecovery(ctx context.Context, lease AgentTurnLease) (AgentTurnRecovery, error) {
	if !validUUID(lease.ID) || !validUUID(lease.AgentParticipantID) || !validUUID(lease.AgentSessionID) ||
		!validUUID(lease.JobLease.ID) || !validUUID(lease.JobLease.LeaseToken) || !validUUID(lease.OwnerToken) ||
		lease.ExecutionEpoch <= 0 || lease.ControlRevision <= 0 || lease.JobLease.Attempt <= 0 ||
		strings.TrimSpace(lease.JobLease.LeaseOwner) == "" || strings.TrimSpace(lease.OwnerID) == "" {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin live Agent Turn recovery: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 FOR UPDATE`, lease.JobLease.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("lock live Agent Turn recovery job: %w", err)
	}
	if !sameAgentTurnExecutionIdentity(job, lease) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if job.Status == JobSucceeded {
		recovery, err := lockRepeatedLiveRecovery(ctx, tx, job, lease)
		if err != nil {
			return AgentTurnRecovery{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return AgentTurnRecovery{}, fmt.Errorf("commit repeated live Agent Turn mutation recovery: %w", err)
		}
		return recovery, nil
	}
	if job.Status != JobLeased || job.LeaseOwner != lease.JobLease.LeaseOwner ||
		job.LeaseToken != lease.JobLease.LeaseToken || job.AttemptCount != lease.JobLease.Attempt ||
		job.LeaseExpiresAt == nil {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	var attemptStatus, attemptOwner, attemptToken string
	var attemptLive bool
	err = tx.QueryRow(ctx, `
SELECT status, lease_owner, lease_token::text, lease_expires_at > clock_timestamp()
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 FOR UPDATE`,
		job.ID, lease.JobLease.Attempt).Scan(&attemptStatus, &attemptOwner, &attemptToken, &attemptLive)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("lock live Agent Turn execution attempt: %w", err)
	}
	if attemptStatus != string(JobLeased) || attemptOwner != lease.JobLease.LeaseOwner ||
		attemptToken != lease.JobLease.LeaseToken || !attemptLive {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	var jobLive bool
	if err := tx.QueryRow(ctx, `SELECT lease_expires_at > clock_timestamp() FROM jobs WHERE id = $1`, job.ID).Scan(&jobLive); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("check live Agent Turn execution job lease: %w", err)
	}
	if !jobLive {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	hierarchy, err := lockHierarchy(ctx, tx, hierarchyFromJob(job), job.WorkflowAttemptID)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	if !hierarchy.allowsActiveTurn() || hierarchy.controlRevision != lease.ControlRevision {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	turn, err := lockAgentTurn(ctx, tx, lease.ID)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	turn.AgentParticipantID = job.AgentParticipantID
	if !turn.active || turn.Status != AgentTurnSettling && turn.Status != AgentTurnReconciling || turn.MutationAdmissionOpen || !turn.leaseLive ||
		turn.AgentParticipantID != lease.AgentParticipantID || turn.AgentSessionID != lease.AgentSessionID ||
		turn.WorkflowAttemptID != lease.WorkflowAttemptID || turn.ExecutionEpoch != lease.ExecutionEpoch ||
		turn.ControlRevision != lease.ControlRevision || turn.ownerID != lease.OwnerID || turn.ownerToken != lease.OwnerToken {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	var admissionClosed, recoveryAbsent bool
	if err := tx.QueryRow(ctx, `
SELECT mutation_admission_closed_at IS NOT NULL,
       recovery_started_at IS NULL AND NOT runtime_stop_required
           AND runtime_stopped_at IS NULL AND recovery_settled_at IS NULL
           AND stop_runtime_job_id IS NULL AND reconcile_mutations_job_id IS NULL
FROM agent_turns WHERE id = $1`, lease.ID).Scan(&admissionClosed, &recoveryAbsent); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("inspect live Agent Turn recovery state: %w", err)
	}
	if !admissionClosed || !recoveryAbsent {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if err := lockAgentTurnSlots(ctx, tx); err != nil {
		return AgentTurnRecovery{}, err
	}
	var slotLive bool
	err = tx.QueryRow(ctx, `
SELECT lease_expires_at > clock_timestamp() FROM agent_turn_slots
WHERE agent_turn_id = $1 AND agent_session_id = $2 AND execution_epoch = $3
  AND control_revision = $4 AND owner_id = $5 AND owner_token = $6 FOR UPDATE`,
		lease.ID, lease.AgentSessionID, lease.ExecutionEpoch, lease.ControlRevision,
		lease.OwnerID, lease.OwnerToken).Scan(&slotLive)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("lock controlled-handoff Agent Turn slot: %w", err)
	}
	if !slotLive {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	var recoveryMutations, residualMutations int
	if err := tx.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE state IN ('UNKNOWN', 'RECONCILING', 'SUCCEEDED')),
       count(*) FILTER (WHERE state IN ('RESERVED', 'IN_FLIGHT'))
FROM tool_invocations
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'`,
		lease.ID, lease.ExecutionEpoch).Scan(&recoveryMutations, &residualMutations); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("inspect live Agent Turn recovery mutations: %w", err)
	}
	if residualMutations != 0 {
		return AgentTurnRecovery{}, ErrAgentTurnMutationsUnsettled
	}
	if _, err := tx.Exec(ctx, `
UPDATE tool_invocations SET state = 'RECONCILING', updated_at = clock_timestamp()
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION' AND state = 'UNKNOWN'`,
		lease.ID, lease.ExecutionEpoch); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin live Agent Turn mutation reconciliation: %w", err)
	}
	stopJobID, err := enqueueAgentTurnRecoveryJob(ctx, tx, job, turn, StopStaleRuntimeJobKind, stopStaleRuntimeJobPriority)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	reconcileJobID := ""
	if recoveryMutations != 0 {
		reconcileJobID, err = enqueueAgentTurnRecoveryJob(ctx, tx, job, turn, ReconcileAgentTurnMutationsJobKind, reconcileTurnMutationsJobPriority)
		if err != nil {
			return AgentTurnRecovery{}, err
		}
	}
	recoveryStatus := AgentTurnInterrupted
	if recoveryMutations != 0 {
		recoveryStatus = AgentTurnReconciling
	}
	jobResult := json.RawMessage(`{"controlled_handoff":true}`)
	attemptResult, err := tx.Exec(ctx, `
UPDATE job_attempts
SET status = 'SUCCEEDED', finished_at = clock_timestamp(), result = $4
WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, jobResult)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("complete controlled-handoff execution attempt: %w", err)
	}
	if attemptResult.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	jobUpdate, err := tx.Exec(ctx, `
UPDATE jobs
SET status = 'SUCCEEDED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
    lease_expires_at = NULL, heartbeat_at = NULL, updated_at = clock_timestamp(),
    completed_at = clock_timestamp(), result = $4, last_error = NULL
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, jobResult)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("complete controlled-handoff execution job: %w", err)
	}
	if jobUpdate.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	slotDelete, err := tx.Exec(ctx, `
DELETE FROM agent_turn_slots
WHERE agent_turn_id = $1 AND agent_session_id = $2 AND execution_epoch = $3
  AND control_revision = $4 AND owner_id = $5 AND owner_token = $6`,
		lease.ID, lease.AgentSessionID, lease.ExecutionEpoch, lease.ControlRevision,
		lease.OwnerID, lease.OwnerToken)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("release controlled-handoff Agent Turn slot: %w", err)
	}
	if slotDelete.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	ownerHash := sha256.Sum256([]byte(lease.OwnerToken))
	turnUpdate, err := tx.Exec(ctx, `
UPDATE agent_turns
SET status = $5, active = FALSE, mutation_admission_open = FALSE,
    owner_id = NULL, owner_token = NULL, leased_at = NULL, lease_expires_at = NULL,
    heartbeat_at = NULL, completed_at = clock_timestamp(), last_error = NULL,
    recovery_started_at = clock_timestamp(), runtime_stop_required = TRUE,
    runtime_stopped_at = NULL, recovery_settled_at = NULL,
    stop_runtime_job_id = $6, reconcile_mutations_job_id = $7,
    recovery_original_owner_id = $8, recovery_original_owner_token_sha256 = $9,
    recovery_continuation = 'PENDING_INFRASTRUCTURE_FAILURE', recovery_settlement_id = NULL
WHERE id = $1 AND execution_epoch = $2 AND control_revision = $3 AND owner_token = $4
  AND active AND status IN ('SETTLING', 'RECONCILING') AND NOT mutation_admission_open
  AND mutation_admission_closed_at IS NOT NULL AND recovery_started_at IS NULL`,
		lease.ID, lease.ExecutionEpoch, lease.ControlRevision, lease.OwnerToken, recoveryStatus, stopJobID, nullableString(reconcileJobID),
		lease.OwnerID, ownerHash[:])
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("fence controlled-handoff Agent Turn: %w", err)
	}
	if turnUpdate.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	recovery, err := readAgentTurnRecovery(ctx, tx, lease.ID, lease.ExecutionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("read controlled-handoff recovery: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("commit live Agent Turn recovery: %w", err)
	}
	return recovery, nil
}

// RecoverExpiredAgentTurn terminally fences an expired job/turn ownership without reusing its epoch.
// Repeating the exact recovery after an ambiguous commit returns the existing durable barrier.
func (store *Store) RecoverExpiredAgentTurn(ctx context.Context, turnID string, executionEpoch int64) (AgentTurnRecovery, error) {
	if !validUUID(turnID) || executionEpoch <= 0 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin agent turn recovery: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+`
WHERE kind = 'RUN_AGENT_TURN' AND agent_turn_id = $1 AND execution_epoch = $2
FOR UPDATE`, turnID, executionEpoch))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("look up expired agent turn job: %w", err)
	}
	if job.Status != JobLeased {
		recovery, err := readAgentTurnRecovery(ctx, tx, turnID, executionEpoch)
		if err != nil || recovery.JobID != job.ID {
			return AgentTurnRecovery{}, ErrAgentTurnFenceLost
		}
		if err := tx.Commit(ctx); err != nil {
			return AgentTurnRecovery{}, fmt.Errorf("commit repeated agent turn recovery: %w", err)
		}
		return recovery, nil
	}
	recovery, err := recoverExpiredAgentTurnTx(ctx, tx, job)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("commit agent turn recovery: %w", err)
	}
	return recovery, nil
}

func recoverExpiredAgentTurnTx(ctx context.Context, tx pgx.Tx, claimedJob Job) (AgentTurnRecovery, error) {
	job, err := lockExpiredAgentTurnJob(ctx, tx, claimedJob.ID, claimedJob.AgentTurnID, claimedJob.ExecutionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	turnID := job.AgentTurnID
	executionEpoch := job.ExecutionEpoch
	if _, err := lockHierarchy(ctx, tx, hierarchyFromJob(job), job.WorkflowAttemptID); err != nil {
		return AgentTurnRecovery{}, err
	}
	turn, err := lockAgentTurn(ctx, tx, turnID)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	if !turn.active || turn.ExecutionEpoch != executionEpoch || turn.ownerID == "" || turn.ownerToken == "" ||
		turn.Status != AgentTurnQueued && turn.Status != AgentTurnStarting && turn.Status != AgentTurnRunning &&
			turn.Status != AgentTurnCancelling && turn.Status != AgentTurnSettling && turn.Status != AgentTurnReconciling {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if turn.leaseLive {
		return AgentTurnRecovery{}, ErrAgentTurnNotExpired
	}
	if err := lockAgentTurnSlots(ctx, tx); err != nil {
		return AgentTurnRecovery{}, err
	}
	var slotLive bool
	err = tx.QueryRow(ctx, `SELECT lease_expires_at > clock_timestamp() FROM agent_turn_slots WHERE agent_turn_id = $1 FOR UPDATE`, turnID).Scan(&slotLive)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnRecovery{}, fmt.Errorf("lock expired agent turn slot: %w", err)
	}
	if err == nil && slotLive {
		return AgentTurnRecovery{}, ErrAgentTurnNotExpired
	}
	if _, err := tx.Exec(ctx, `
UPDATE tool_invocations
SET state = 'FAILED', finished_at = clock_timestamp(), updated_at = clock_timestamp(),
    last_error = 'execution expired before mutation started'
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
  AND state = 'RESERVED' AND started_at IS NULL`, turnID, executionEpoch); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("fail unstarted recovered mutations: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE tool_invocations
SET state = 'UNKNOWN', updated_at = clock_timestamp(), last_error = 'execution expired with mutation in flight'
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
  AND state = 'IN_FLIGHT'`, turnID, executionEpoch); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("mark in-flight recovered mutations unknown: %w", err)
	}
	var reconciliationRequired bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM tool_invocations
    WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
      AND state IN ('UNKNOWN', 'RECONCILING', 'SUCCEEDED')
)`, turnID, executionEpoch).Scan(&reconciliationRequired); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("check recovery mutations: %w", err)
	}
	status := AgentTurnInterrupted
	if reconciliationRequired {
		status = AgentTurnReconciling
	}
	stopJobID, err := enqueueAgentTurnRecoveryJob(ctx, tx, job, turn, StopStaleRuntimeJobKind, stopStaleRuntimeJobPriority)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	reconcileJobID := ""
	if reconciliationRequired {
		reconcileJobID, err = enqueueAgentTurnRecoveryJob(ctx, tx, job, turn, ReconcileAgentTurnMutationsJobKind, reconcileTurnMutationsJobPriority)
		if err != nil {
			return AgentTurnRecovery{}, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM agent_turn_slots WHERE agent_turn_id = $1`, turnID); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("release expired agent turn slot: %w", err)
	}
	attemptResult, err := tx.Exec(ctx, `
UPDATE job_attempts
SET status = 'EXPIRED', finished_at = clock_timestamp(), retryable = FALSE, last_error = 'agent turn execution lease expired'
WHERE job_id = $1 AND attempt_number = $2 AND lease_token = $3 AND status = 'LEASED'`,
		job.ID, job.AttemptCount, job.LeaseToken)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("expire agent turn job attempt: %w", err)
	}
	if attemptResult.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	jobResult, err := tx.Exec(ctx, `
UPDATE jobs
SET status = 'FAILED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
    lease_expires_at = NULL, heartbeat_at = NULL, updated_at = clock_timestamp(),
    completed_at = clock_timestamp(), last_error = 'agent turn execution lease expired'
WHERE id = $1 AND status = 'LEASED'`, job.ID)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("fail expired agent turn job: %w", err)
	}
	if jobResult.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	ownerHash := sha256.Sum256([]byte(turn.ownerToken))
	var recoveryStartedAt time.Time
	turnResult := tx.QueryRow(ctx, `
UPDATE agent_turns
SET status = $2, active = FALSE, mutation_admission_open = FALSE,
    mutation_admission_closed_at = COALESCE(mutation_admission_closed_at, clock_timestamp()),
    owner_id = NULL, owner_token = NULL, leased_at = NULL, lease_expires_at = NULL,
	    heartbeat_at = NULL, completed_at = clock_timestamp(), last_error = 'execution lease expired',
	    recovery_started_at = clock_timestamp(), runtime_stop_required = TRUE,
	    runtime_stopped_at = NULL, recovery_settled_at = NULL,
	    stop_runtime_job_id = $3, reconcile_mutations_job_id = $4,
	    recovery_original_owner_id = $5, recovery_original_owner_token_sha256 = $6,
	    recovery_continuation = 'PENDING_INFRASTRUCTURE_FAILURE', recovery_settlement_id = NULL
WHERE id = $1 AND active
RETURNING recovery_started_at`, turnID, status, stopJobID, nullableString(reconcileJobID),
		turn.ownerID, ownerHash[:]).Scan(&recoveryStartedAt)
	if err := turnResult; err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("fence expired agent turn: %w", err)
	}
	recovery, err := readAgentTurnRecovery(ctx, tx, turnID, executionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("read expired Agent Turn recovery: %w", err)
	}
	if recovery.RecoveryStartedAt == nil || !recovery.RecoveryStartedAt.Equal(recoveryStartedAt) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	return recovery, nil
}

// AcknowledgeRecoveredRuntimeStopped records stale Runtime Process termination
// under its recovery-job fence. When it closes the last recovery barrier it
// publishes the recovered result for the registered result consumer instead
// of reducing it.
func (store *Store) AcknowledgeRecoveredRuntimeStopped(ctx context.Context, lease JobLease) (AgentTurnRecovery, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin stale runtime acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, StopStaleRuntimeJobKind)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	result, err := tx.Exec(ctx, `
UPDATE agent_turns
SET runtime_stopped_at = COALESCE(runtime_stopped_at, clock_timestamp())
WHERE id = $1 AND agent_session_id = $2 AND execution_epoch = $3
  AND recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL`,
		job.AgentTurnID, job.AgentSessionID, job.ExecutionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("acknowledge stale runtime stopped: %w", err)
	}
	if result.RowsAffected() != 1 {
		return AgentTurnRecovery{}, ErrAgentTurnRecoveryFenceLost
	}
	if err := completeRecoveryJobTx(ctx, tx, job, json.RawMessage(`{"runtime_stopped":true}`)); err != nil {
		return AgentTurnRecovery{}, err
	}
	if err := store.completeAgentTurnRecoveryBarrierTx(ctx, tx, job, ""); err != nil {
		return AgentTurnRecovery{}, err
	}
	recovery, err := readAgentTurnRecovery(ctx, tx, job.AgentTurnID, job.ExecutionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("read acknowledged recovery: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("commit stale runtime acknowledgement: %w", err)
	}
	return recovery, nil
}

// ReconcileRecoveredMutation records a known terminal result after stale Runtime Process stop is durable.
func (store *Store) ReconcileRecoveredMutation(ctx context.Context, lease JobLease, mutationID string, outcome RecoveredMutationOutcome) (MutationReservation, error) {
	if !validUUID(mutationID) {
		return MutationReservation{}, ErrMutationStateConflict
	}
	var result json.RawMessage
	switch outcome.State {
	case MutationSucceeded:
		var err error
		result, err = canonicalJSON(outcome.Result)
		if err != nil {
			return MutationReservation{}, fmt.Errorf("reconcile recovered mutation: result: %w", err)
		}
		if outcome.LastError != "" {
			return MutationReservation{}, errors.New("reconcile recovered mutation: successful outcome has an error")
		}
	case MutationFailed:
		if strings.TrimSpace(outcome.LastError) == "" || len(outcome.Result) != 0 {
			return MutationReservation{}, errors.New("reconcile recovered mutation: failed outcome requires only an error")
		}
	default:
		return MutationReservation{}, errors.New("reconcile recovered mutation: outcome must be SUCCEEDED or FAILED")
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return MutationReservation{}, fmt.Errorf("begin recovered mutation reconciliation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, ReconcileAgentTurnMutationsJobKind)
	if err != nil {
		return MutationReservation{}, err
	}
	if err := requireRecoveredRuntimeStopped(ctx, tx, job); err != nil {
		return MutationReservation{}, err
	}
	update, err := tx.Exec(ctx, `
UPDATE tool_invocations
SET state = $4, result = $5, last_error = NULLIF($6, ''),
    updated_at = clock_timestamp(), finished_at = clock_timestamp(),
    duration_ms = CASE WHEN started_at IS NULL THEN NULL
        ELSE GREATEST(0, (EXTRACT(EPOCH FROM (clock_timestamp() - started_at)) * 1000)::bigint) END
WHERE id = $1 AND agent_turn_id = $2 AND execution_epoch = $3 AND kind = 'MUTATION'
  AND state IN ('UNKNOWN', 'RECONCILING')`, mutationID, job.AgentTurnID, job.ExecutionEpoch,
		outcome.State, nullableJSON(result), outcome.LastError)
	if err != nil {
		return MutationReservation{}, fmt.Errorf("reconcile recovered mutation: %w", err)
	}
	if update.RowsAffected() != 1 {
		return MutationReservation{}, ErrMutationStateConflict
	}
	mutation, err := getMutationByID(ctx, tx, mutationID)
	if err != nil {
		return MutationReservation{}, fmt.Errorf("read reconciled mutation: %w", err)
	}
	if outcome.State == MutationSucceeded {
		if err := store.bindReviewerActorForSubmitReview(ctx, tx, job.AgentParticipantID, mutation.ToolName, result, true); err != nil {
			return MutationReservation{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return MutationReservation{}, fmt.Errorf("commit recovered mutation reconciliation: %w", err)
	}
	return mutation, nil
}

// CompleteAgentTurnRecovery verifies that barrier completion durably handed the
// recovery on: its recovered result was published for the result consumer, or
// the recovery already settled.
func (store *Store) CompleteAgentTurnRecovery(ctx context.Context, turnID string, executionEpoch int64) (AgentTurnRecovery, error) {
	if !validUUID(turnID) || executionEpoch <= 0 {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin Agent Turn recovery completion: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	recovery, err := readAgentTurnRecovery(ctx, tx, turnID, executionEpoch)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AgentTurnRecovery{}, ErrAgentTurnFenceLost
		}
		return AgentTurnRecovery{}, fmt.Errorf("read settled Agent Turn recovery: %w", err)
	}
	settled := recovery.RecoverySettledAt != nil && recovery.Continuation != recoveryContinuationPendingInfrastructure &&
		(recovery.Continuation != recoveryContinuationInfrastructureApplied || recovery.SettlementID != "")
	if !settled && (recovery.RecoverySettledAt != nil || recovery.ResultJobID == "") {
		return AgentTurnRecovery{}, ErrAgentTurnRecoveryUnsettled
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("commit Agent Turn recovery completion: %w", err)
	}
	return recovery, nil
}

// OpenMutationAdmission allows the live, job-bound owner to reserve side effects.
func (store *Store) OpenMutationAdmission(ctx context.Context, lease AgentTurnLease) error {
	return store.withLockedAgentTurnLease(ctx, lease, "open mutation admission", func(tx pgx.Tx, turn lockedTurn) error {
		if turn.Status != AgentTurnRunning {
			return ErrAgentTurnFenceLost
		}
		_, err := tx.Exec(ctx, `UPDATE agent_turns SET mutation_admission_open = TRUE, mutation_admission_closed_at = NULL WHERE id = $1`, lease.ID)
		return err
	})
}

// CloseMutationAdmission serializes with reservation and starts the settlement barrier.
func (store *Store) CloseMutationAdmission(ctx context.Context, lease AgentTurnLease) error {
	return store.withLockedAgentTurnLease(ctx, lease, "close mutation admission", func(tx pgx.Tx, turn lockedTurn) error {
		return closeLiveMutationAdmissionTx(ctx, tx, turn, false, "", "")
	})
}

// ValidateTurnFence checks the live job attempt, hierarchy, turn owner, and global slot.
func (store *Store) ValidateTurnFence(ctx context.Context, lease AgentTurnLease) error {
	return store.withLockedAgentTurnLeaseStatus(ctx, lease, "validate agent turn fence", true, func(pgx.Tx, lockedTurn) error { return nil })
}

// WithAgentTurnFence holds the exact live RUNNING Agent Turn authority while operation executes.
// The callback receives the transaction-scoped context and must not call Store methods.
func (store *Store) WithAgentTurnFence(ctx context.Context, lease AgentTurnLease, operation func(context.Context) error) error {
	if operation == nil {
		return errors.New("hold Agent Turn fence: operation is nil")
	}
	operationCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	return store.withLockedAgentTurnLeaseOptions(ctx, lease, "hold Agent Turn fence", true, true, func(_ pgx.Tx, turn lockedTurn) error {
		if turn.Status != AgentTurnRunning {
			return ErrAgentTurnFenceLost
		}
		return operation(operationCtx)
	})
}

// WithAgentTurnCleanupFence holds exact live authority while a settling Turn detaches its workspace.
func (store *Store) WithAgentTurnCleanupFence(ctx context.Context, lease AgentTurnLease, operation func(context.Context) error) error {
	if operation == nil {
		return errors.New("hold Agent Turn cleanup fence: operation is nil")
	}
	operationCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	return store.withLockedAgentTurnLeaseOptions(ctx, lease, "hold Agent Turn cleanup fence", true, true, func(_ pgx.Tx, turn lockedTurn) error {
		if turn.Status != AgentTurnRunning && turn.Status != AgentTurnSettling && turn.Status != AgentTurnReconciling {
			return ErrAgentTurnFenceLost
		}
		return operation(operationCtx)
	})
}

// GetAgentTurnExecutionContext returns launch inputs only while the exact acquired epoch remains live.
func (store *Store) GetAgentTurnExecutionContext(ctx context.Context, lease AgentTurnLease) (AgentTurnExecutionContext, error) {
	var execution AgentTurnExecutionContext
	err := store.withLockedAgentTurnLeaseStatus(ctx, lease, "get Agent Turn execution context", true, func(tx pgx.Tx, turn lockedTurn) error {
		var err error
		execution, err = loadAgentTurnExecutionContextTx(ctx, tx, lease.JobLease.WorkflowID, turn)
		return err
	})
	if err != nil {
		return AgentTurnExecutionContext{}, err
	}
	return execution, nil
}

// loadAgentTurnExecutionContextTx reads the immutable execution context of a
// locked Turn whose participant identity was bound by the caller's authority.
func loadAgentTurnExecutionContextTx(ctx context.Context, tx pgx.Tx, workflowID string, turn lockedTurn) (AgentTurnExecutionContext, error) {
	var execution AgentTurnExecutionContext
	if err := tx.QueryRow(ctx, `
SELECT id::text, repository_id, repository_owner, repository_name, issue_id, issue_number
FROM workflows WHERE id = $1`, workflowID).Scan(
		&execution.WorkflowID, &execution.Repository.ID, &execution.Repository.Owner,
		&execution.Repository.Name, &execution.Issue.ID, &execution.Issue.Number,
	); err != nil {
		return AgentTurnExecutionContext{}, err
	}
	participant, err := scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+` WHERE id = $1`, turn.AgentParticipantID))
	if err != nil {
		return AgentTurnExecutionContext{}, err
	}
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1`, turn.AgentSessionID))
	if err != nil {
		return AgentTurnExecutionContext{}, err
	}
	execution.Participant = participant
	execution.Session = session
	execution.Turn = turn.AgentTurn
	if turn.RetryOfTurnID != "" {
		prior := &AgentTurnPriorTerminalIntent{}
		err := tx.QueryRow(ctx, `
WITH RECURSIVE ancestors (id) AS (
    SELECT retry_of_turn_id FROM agent_turns WHERE id = $1
    UNION ALL
    SELECT source.retry_of_turn_id FROM agent_turns AS source
    JOIN ancestors ON source.id = ancestors.id WHERE ancestors.id IS NOT NULL
)
SELECT mutation.id::text, source.id::text, mutation.tool_name, COALESCE(mutation.expected_sha, '')
FROM ancestors
JOIN agent_turns AS source ON source.id = ancestors.id
JOIN tool_invocations AS mutation ON mutation.agent_turn_id = source.id
WHERE source.workflow_attempt_id = $2 AND source.agent_session_id = $3
  AND source.operation_lineage_id = $4 AND source.status IN ('FAILED', 'INTERRUPTED', 'TIMED_OUT')
   AND (source.prompt_recorded_at IS NULL OR source.prompt_stop_reason = 'completed'
         OR source.prompt_error_class IN ('FAILURE', 'DEADLINE', 'SUBSCRIPTION_QUOTA', 'SUBSCRIPTION_AUTH', 'SUBSCRIPTION_CONFIGURATION'))
   AND (source.outcome IS NULL OR (source.outcome->'admitted' = 'true'::jsonb
        AND source.outcome->>'status' = 'completed'
        AND COALESCE(source.outcome->'limit_reached', 'false'::jsonb) = 'false'::jsonb))
   AND (source.last_error IS NULL OR (source.last_error NOT LIKE 'Agent prompt was cancelled%'
        AND source.last_error NOT LIKE 'Agent prompt returned an invalid outcome%'))
  AND mutation.kind = 'MUTATION' AND mutation.state = 'SUCCEEDED'
  AND mutation.tool_name IN ('request_review', 'submit_review')
  AND (SELECT count(DISTINCT CASE WHEN terminal.tool_name = 'confirm_prior_terminal_intent'
                  THEN COALESCE(terminal.result->>'source_invocation_id', terminal.id::text)
                  ELSE terminal.id::text END) FROM ancestors AS prior_turn
       JOIN tool_invocations AS terminal ON terminal.agent_turn_id = prior_turn.id
       WHERE terminal.kind = 'MUTATION' AND terminal.state = 'SUCCEEDED'
         AND terminal.tool_name IN ('complete_planning', 'request_clarification', 'request_review', 'submit_review', 'report_blocked', 'confirm_prior_terminal_intent')
 AND NOT (terminal.tool_name='request_clarification' AND `+clarificationRejectionSQL("terminal.result")+`)) = 1
  AND EXISTS (SELECT 1 FROM agent_turn_settlements AS settlement
              WHERE settlement.agent_turn_id = source.id
                AND settlement.workflow_outcome = 'INFRASTRUCTURE_FAILED')
  AND NOT EXISTS (SELECT 1 FROM agent_turn_corroborations AS checkpoint
                  WHERE checkpoint.agent_turn_id = source.id)
ORDER BY source.turn_number DESC, mutation.invocation_number DESC LIMIT 1`,
			turn.ID, turn.WorkflowAttemptID, turn.AgentSessionID, turn.operationLineageID).Scan(
			&prior.SourceInvocationID, &prior.SourceTurnID, &prior.ToolName, &prior.ExpectedHeadSHA)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return AgentTurnExecutionContext{}, err
		}
		if err == nil {
			execution.PriorTerminalIntent = prior
		}
		if execution.PriorTerminalIntent == nil && participant.Role == workflow.RoleReviewer {
			unconfirmable := &AgentTurnPriorTerminalIntent{}
			err := tx.QueryRow(ctx, `
WITH RECURSIVE ancestors (id) AS (
    SELECT retry_of_turn_id FROM agent_turns WHERE id = $1
    UNION ALL
    SELECT source.retry_of_turn_id FROM agent_turns AS source
    JOIN ancestors ON source.id = ancestors.id WHERE ancestors.id IS NOT NULL
)
SELECT mutation.id::text, source.id::text, mutation.tool_name, mutation.expected_sha
FROM ancestors JOIN agent_turns AS source ON source.id = ancestors.id
JOIN tool_invocations AS mutation ON mutation.agent_turn_id = source.id
WHERE source.workflow_attempt_id = $2 AND source.agent_session_id = $3
  AND source.operation_lineage_id = $4 AND mutation.kind = 'MUTATION'
  AND mutation.state = 'SUCCEEDED' AND mutation.tool_name = 'submit_review'
  AND mutation.expected_sha = $5
ORDER BY source.turn_number DESC, mutation.invocation_number DESC LIMIT 1`,
				turn.ID, turn.WorkflowAttemptID, turn.AgentSessionID, turn.operationLineageID,
				turn.ExpectedHeadSHA).Scan(&unconfirmable.SourceInvocationID, &unconfirmable.SourceTurnID,
				&unconfirmable.ToolName, &unconfirmable.ExpectedHeadSHA)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return AgentTurnExecutionContext{}, err
			}
			if err == nil {
				execution.PriorReviewRequiresHuman = unconfirmable
			}
		}
	}

	if turn.ChangeProposalID == "" {
		publication := &AgentTurnPublication{}
		err := tx.QueryRow(ctx, `
SELECT head_ref, head_sha, base_ref, COALESCE(pull_request_id, 0), COALESCE(pull_request_number, 0),
       COALESCE(pull_request_node_id, ''), source_publish_mutation_id::text,
       COALESCE(source_open_pr_mutation_id::text, '')
FROM agent_turn_publications WHERE agent_turn_id = $1 AND execution_epoch = $2`, turn.ID, turn.ExecutionEpoch).Scan(
			&publication.HeadRef, &publication.HeadSHA, &publication.BaseRef,
			&publication.PullRequestID, &publication.PullRequestNumber, &publication.PullRequestNodeID,
			&publication.SourcePublishMutationID, &publication.SourceOpenPRMutationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return execution, nil
		}
		if err != nil {
			return AgentTurnExecutionContext{}, err
		}
		execution.Publication = publication
		return execution, nil
	}
	proposal := &AgentTurnChangeProposal{}
	if err := tx.QueryRow(ctx, `
SELECT id::text, pull_request_id, pull_request_number, base_ref, base_sha, head_ref, head_sha
FROM change_proposals
WHERE id = $1 AND workflow_id = $2 AND repository_id = $3 AND active`,
		turn.ChangeProposalID, execution.WorkflowID, execution.Repository.ID,
	).Scan(&proposal.ID, &proposal.PullRequestID, &proposal.PullRequestNumber,
		&proposal.BaseRef, &proposal.BaseSHA, &proposal.HeadRef, &proposal.HeadSHA); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AgentTurnExecutionContext{}, ErrAgentTurnFenceLost
		}
		return AgentTurnExecutionContext{}, err
	}
	if proposal.HeadSHA != turn.ExpectedHeadSHA {
		return AgentTurnExecutionContext{}, ErrAgentTurnFenceLost
	}
	execution.ChangeProposal = proposal
	return execution, nil
}

// MutationReservationRejection proves admission stopped before allocating or
// committing a reservation. Database/commit failures must never use this type.
// It does not settle any earlier operation whose durability is ambiguous.
type MutationReservationRejection struct{ Cause error }

func (err *MutationReservationRejection) Error() string { return err.Cause.Error() }
func (err *MutationReservationRejection) Unwrap() error { return err.Cause }

// ReserveMutation allocates a stable operation and monotonic invocation before a side effect.
func (store *Store) ReserveMutation(ctx context.Context, lease AgentTurnLease, spec MutationSpec) (MutationReservation, error) {
	request, err := validateMutationSpec(spec)
	if err != nil {
		return MutationReservation{}, &MutationReservationRejection{Cause: err}
	}
	spec.Request = request
	invocationID, err := randomUUID()
	if err != nil {
		return MutationReservation{}, fmt.Errorf("reserve mutation: %w", err)
	}
	var reservation MutationReservation
	var requestRejection *collaboration.RequestValidationError
	err = store.withLockedAgentTurnLease(ctx, lease, "reserve mutation", func(tx pgx.Tx, turn lockedTurn) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2 || ':' || $3, 0))`, turn.operationLineageID, spec.ToolName, spec.OperationID); err != nil {
			return err
		}
		existing, err := getMutationByOperation(ctx, tx, turn.operationLineageID, spec.ToolName, spec.OperationID)
		if err == nil {
			if existing.AgentTurnID == turn.ID && !sameMutationDefinition(existing, spec) ||
				existing.AgentTurnID != turn.ID && !sameAgentMutationDefinition(existing, spec) {
				return &MutationReservationRejection{Cause: ErrMutationOperationConflict}
			}
			if existing.AgentTurnID != turn.ID {
				if err := validateMutationReplayAncestor(ctx, tx, turn.ID, existing.AgentTurnID); err != nil {
					return err
				}
				if err := rejectIneligibleTerminalReplay(ctx, tx, existing); err != nil {
					return err
				}
			}
			reservation = existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !turn.MutationAdmissionOpen || turn.Status != AgentTurnRunning {
			return &MutationReservationRejection{Cause: ErrMutationAdmissionClosed}
		}
		// Count-only mistakes have no possible effect before reservation. Prove
		// this under admission authority rather than allocating a fake mutation.
		if spec.ToolName == "request_clarification" {
			var args struct {
				Questions []collaboration.Question `json:"questions"`
			}
			if err := json.Unmarshal(request, &args); err != nil {
				return &MutationReservationRejection{Cause: err}
			}
			state, err := readCollaborationTx(ctx, tx, lease.JobLease.WorkflowID)
			if err != nil {
				return err
			}
			fingerprint := fmt.Sprintf("%x", sha256.Sum256(WithoutReservationSignature(spec.ToolName, request)))
			for _, prior := range state.RequestAdmissionRejections {
				if prior.OperationID == spec.OperationID && prior.OperationLineageID == turn.operationLineageID && prior.ParticipantID == turn.AgentParticipantID {
					if prior.RequestSHA256 != fingerprint {
						return &MutationReservationRejection{Cause: ErrMutationOperationConflict}
					}
					copy := prior.Validation
					requestRejection = &copy
					return nil
				}
			}
			var participantRole workflow.Role
			if err := tx.QueryRow(ctx, `SELECT role FROM agent_participants WHERE id=$1`, turn.AgentParticipantID).Scan(&participantRole); err != nil {
				return err
			}
			if len(args.Questions) > 50 || participantRole == workflow.RolePlanner && len(args.Questions) > 5 {
				requestRejection = &collaboration.RequestValidationError{Code: "question_limit_exceeded"}
				state.RequestAdmissionRejections = append(state.RequestAdmissionRejections, collaboration.RequestAdmissionRejection{OperationID: spec.OperationID, OperationLineageID: turn.operationLineageID, ParticipantID: turn.AgentParticipantID, RequestSHA256: fingerprint, Validation: *requestRejection})
				return saveCollaborationTx(ctx, tx, lease.JobLease.WorkflowID, state)
			}
		}
		if spec.ToolName == "complete_planning" || spec.ToolName == "request_review" || spec.ToolName == "submit_review" || spec.ToolName == "confirm_prior_terminal_intent" {
			state, err := readCollaborationTx(ctx, tx, lease.JobLease.WorkflowID)
			if err != nil {
				return err
			}
			if state.Pending(turn.AgentParticipantID) {
				return &MutationReservationRejection{Cause: ErrPendingHumanInput}
			}
			read, err := acceptedPlanDeliveredTx(ctx, tx, turn.ID)
			if err != nil {
				return err
			}
			if !read || state.Unresolved(turn.AgentParticipantID) || state.AssessmentBlocked(turn.AgentParticipantID) {
				return &MutationReservationRejection{Cause: ErrUnresolvedClarification}
			}
		}
		var number int64
		if err := tx.QueryRow(ctx, `UPDATE agent_turns SET next_invocation_number = next_invocation_number + 1 WHERE id = $1 RETURNING next_invocation_number - 1`, lease.ID).Scan(&number); err != nil {
			return err
		}
		reservation = MutationReservation{
			ID: invocationID, AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch,
			InvocationNumber: number, OperationID: spec.OperationID, ToolName: spec.ToolName,
			Request: spec.Request, State: MutationReserved, ExternalService: spec.ExternalService,
			ExternalResourceID: spec.ExternalResourceID, ExpectedSHA: spec.ExpectedSHA,
			HistoryPublication: spec.ToolName == "publish_changes",
		}
		return tx.QueryRow(ctx, `
INSERT INTO tool_invocations (
	    id, agent_turn_id, execution_epoch, operation_lineage_id, invocation_number, tool_name, kind, state,
	    idempotency_key, operation_id, request, external_service, external_resource_id, expected_sha, history_publication
)
VALUES ($1, $2, $3, $4, $5, $6, 'MUTATION', 'RESERVED', $7, $7, $8, $9, $10, $11, $12)
RETURNING admitted_at`, invocationID, lease.ID, lease.ExecutionEpoch, turn.operationLineageID, number, spec.ToolName,
			spec.OperationID, spec.Request, nullableString(spec.ExternalService),
			nullableString(spec.ExternalResourceID), nullableString(spec.ExpectedSHA), reservation.HistoryPublication).Scan(&reservation.AdmittedAt)
	})
	if err != nil {
		return MutationReservation{}, err
	}
	// A failed/ambiguous receipt commit must not carry non-admission proof.
	if requestRejection != nil {
		return MutationReservation{}, &MutationReservationRejection{Cause: requestRejection}
	}
	return reservation, nil
}

// AcknowledgeMutationReplay projects one validated ancestor result into the current turn ledger.
func (store *Store) AcknowledgeMutationReplay(ctx context.Context, lease AgentTurnLease, sourceID string, spec MutationSpec) error {
	request, err := validateMutationSpec(spec)
	if err != nil {
		return err
	}
	if !validUUID(sourceID) {
		return ErrMutationOperationConflict
	}
	spec.Request = request
	return store.withLockedAgentTurnLease(ctx, lease, "acknowledge mutation replay", func(tx pgx.Tx, turn lockedTurn) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2 || ':' || $3, 0))`, turn.operationLineageID, spec.ToolName, spec.OperationID); err != nil {
			return err
		}
		source, err := getMutationByOperation(ctx, tx, turn.operationLineageID, spec.ToolName, spec.OperationID)
		if err != nil {
			return err
		}
		if source.ID != sourceID || source.AgentTurnID == turn.ID || !sameAgentMutationDefinition(source, spec) ||
			source.State != MutationSucceeded && source.State != MutationFailed {
			return ErrMutationOperationConflict
		}
		if err := validateMutationReplayAncestor(ctx, tx, turn.ID, source.AgentTurnID); err != nil {
			return err
		}
		if err := rejectIneligibleTerminalReplay(ctx, tx, source); err != nil {
			return err
		}
		return recordTerminalMutationReplay(ctx, tx, turn, source)
	})
}

// RecordReadInvocation appends one terminal read-tool record under the live Agent Turn fence.
func (store *Store) RecordReadInvocation(ctx context.Context, lease AgentTurnLease, invocation ReadInvocation) (ReadInvocationRecord, error) {
	if strings.TrimSpace(invocation.ToolName) == "" || invocation.StartedAt.IsZero() || invocation.FinishedAt.Before(invocation.StartedAt) {
		return ReadInvocationRecord{}, errors.New("record read invocation: invalid metadata")
	}
	request, err := canonicalJSON(invocation.Request)
	if err != nil {
		return ReadInvocationRecord{}, fmt.Errorf("record read invocation: request: %w", err)
	}
	succeeded := invocation.LastError == ""
	var result json.RawMessage
	if succeeded {
		result, err = canonicalJSON(invocation.Result)
		if err != nil {
			return ReadInvocationRecord{}, fmt.Errorf("record read invocation: result: %w", err)
		}
	} else if strings.TrimSpace(invocation.LastError) == "" || len(invocation.Result) != 0 {
		return ReadInvocationRecord{}, errors.New("record read invocation: failed read requires only an error")
	}
	id, err := randomUUID()
	if err != nil {
		return ReadInvocationRecord{}, fmt.Errorf("record read invocation: %w", err)
	}
	duration := invocation.FinishedAt.Sub(invocation.StartedAt).Round(time.Millisecond)
	var record ReadInvocationRecord
	err = store.withLockedAgentTurnLease(ctx, lease, "record read invocation", func(tx pgx.Tx, turn lockedTurn) error {
		if turn.Status != AgentTurnRunning {
			return ErrAgentTurnFenceLost
		}
		var number int64
		if err := tx.QueryRow(ctx, `UPDATE agent_turns SET next_invocation_number = next_invocation_number + 1 WHERE id = $1 RETURNING next_invocation_number - 1`, lease.ID).Scan(&number); err != nil {
			return err
		}
		state := MutationSucceeded
		if !succeeded {
			state = MutationFailed
		}
		_, err := tx.Exec(ctx, `
INSERT INTO tool_invocations (
	    id, agent_turn_id, execution_epoch, operation_lineage_id, invocation_number, tool_name, kind, state,
	    request, result, started_at, finished_at, duration_ms, last_error
)
VALUES ($1, $2, $3, $4, $5, $6, 'READ', $7, $8, $9, $10, $11, $12, NULLIF($13, ''))`,
			id, lease.ID, lease.ExecutionEpoch, turn.operationLineageID, number, invocation.ToolName, state, request,
			nullableJSON(result), invocation.StartedAt, invocation.FinishedAt, duration.Milliseconds(), invocation.LastError)
		if err != nil {
			return err
		}
		if succeeded && invocation.ToolName == "get_collaboration_record" {
			if err := recordCollaborationDeliveryTx(ctx, tx, turn, lease.JobLease.WorkflowID, request, result); err != nil {
				return err
			}
		}
		record = ReadInvocationRecord{
			ID: id, AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch,
			InvocationNumber: number, ToolName: invocation.ToolName, Request: request,
			Result: result, Succeeded: succeeded, Duration: duration,
			StartedAt: invocation.StartedAt, FinishedAt: invocation.FinishedAt,
		}
		return nil
	})
	return record, err
}

// StartMutation moves one reservation to IN_FLIGHT using a fenced compare-and-swap.
func (store *Store) StartMutation(ctx context.Context, lease AgentTurnLease, mutationID string) (MutationReservation, error) {
	if !validUUID(mutationID) {
		return MutationReservation{}, ErrMutationStateConflict
	}
	var mutation MutationReservation
	err := store.withLockedAgentTurnLease(ctx, lease, "start mutation", func(tx pgx.Tx, _ lockedTurn) error {
		result, err := tx.Exec(ctx, `
UPDATE tool_invocations SET state = 'IN_FLIGHT', started_at = clock_timestamp(), updated_at = clock_timestamp()
WHERE id = $1 AND agent_turn_id = $2 AND execution_epoch = $3 AND kind = 'MUTATION' AND state = 'RESERVED'`,
			mutationID, lease.ID, lease.ExecutionEpoch)
		if err != nil || result.RowsAffected() != 1 {
			if err == nil {
				err = ErrMutationStateConflict
			}
			return err
		}
		mutation, err = getMutationByID(ctx, tx, mutationID)
		return err
	})
	return mutation, err
}

// RecordProposedPublicationTip binds one validated Git commit to a live
// publication mutation before the external push can start.
func (store *Store) RecordProposedPublicationTip(ctx context.Context, lease AgentTurnLease, mutationID, tip string) error {
	if !validUUID(mutationID) || !validPublicationObjectID(tip) {
		return ErrMutationStateConflict
	}
	return store.withLockedAgentTurnLease(ctx, lease, "record proposed publication tip", func(tx pgx.Tx, turn lockedTurn) error {
		if turn.Status != AgentTurnRunning {
			return ErrAgentTurnFenceLost
		}
		result, err := tx.Exec(ctx, `
UPDATE tool_invocations SET proposed_sha = $4, updated_at = clock_timestamp()
WHERE id = $1 AND agent_turn_id = $2 AND execution_epoch = $3
  AND kind = 'MUTATION' AND tool_name = 'publish_changes'
  AND state = 'IN_FLIGHT' AND history_publication AND proposed_sha IS NULL`, mutationID, lease.ID, lease.ExecutionEpoch, tip)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return ErrMutationStateConflict
		}
		return nil
	})
}

func validPublicationObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

// CompleteMutation records a known successful outcome from IN_FLIGHT or RECONCILING.
func (store *Store) CompleteMutation(ctx context.Context, lease AgentTurnLease, mutationID string, result json.RawMessage) error {
	canonical, err := canonicalJSON(result)
	if err != nil {
		return fmt.Errorf("complete mutation: result: %w", err)
	}
	return store.mutateMutationState(ctx, lease, mutationID, "complete mutation", []MutationState{MutationInFlight, MutationReconciling}, MutationSucceeded, canonical, nil)
}

// FailMutation records a known terminal failure from an admitted active state.
func (store *Store) FailMutation(ctx context.Context, lease AgentTurnLease, mutationID string, cause error) error {
	if cause == nil {
		return errors.New("fail mutation: cause is nil")
	}
	return store.mutateMutationState(ctx, lease, mutationID, "fail mutation", []MutationState{MutationReserved, MutationInFlight, MutationReconciling}, MutationFailed, nil, cause)
}

// MarkMutationUnknown records an ambiguous external result that requires reconciliation.
func (store *Store) MarkMutationUnknown(ctx context.Context, lease AgentTurnLease, mutationID string, cause error) error {
	if cause == nil {
		return errors.New("mark mutation unknown: cause is nil")
	}
	return store.mutateMutationState(ctx, lease, mutationID, "mark mutation unknown", []MutationState{MutationInFlight}, MutationUnknown, nil, cause)
}

// BeginMutationReconciliation moves an UNKNOWN mutation into active reconciliation.
func (store *Store) BeginMutationReconciliation(ctx context.Context, lease AgentTurnLease, mutationID string) error {
	return store.mutateMutationState(ctx, lease, mutationID, "begin mutation reconciliation", []MutationState{MutationUnknown}, MutationReconciling, nil, nil)
}

// ListUnsettledMutations returns every non-terminal mutation under a validated fence.
func (store *Store) ListUnsettledMutations(ctx context.Context, lease AgentTurnLease) ([]MutationReservation, error) {
	var mutations []MutationReservation
	err := store.withLockedAgentTurnLease(ctx, lease, "list unsettled mutations", func(tx pgx.Tx, _ lockedTurn) error {
		rows, err := tx.Query(ctx, mutationSelect+`
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
AND state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING')
ORDER BY invocation_number`, lease.ID, lease.ExecutionEpoch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			mutation, err := scanMutation(rows)
			if err != nil {
				return err
			}
			mutations = append(mutations, mutation)
		}
		return rows.Err()
	})
	return mutations, err
}

// FinalizeAgentTurn settles both the turn and its bound execution job after all mutations terminate.
func (store *Store) FinalizeAgentTurn(ctx context.Context, lease AgentTurnLease, completion AgentTurnCompletion) error {
	if !terminalAgentTurnStatus(completion.Status) {
		return errors.New("finalize agent turn: status is not terminal")
	}
	var outcome json.RawMessage
	var err error
	if len(completion.Outcome) != 0 {
		outcome, err = canonicalJSON(completion.Outcome)
		if err != nil {
			return fmt.Errorf("finalize agent turn: outcome: %w", err)
		}
	}
	return store.withLockedAgentTurnLease(ctx, lease, "finalize agent turn", func(tx pgx.Tx, turn lockedTurn) error {
		if turn.MutationAdmissionOpen || turn.Status != AgentTurnSettling && turn.Status != AgentTurnReconciling {
			return ErrMutationAdmissionClosed
		}
		var unsettled bool
		if err := tx.QueryRow(ctx, unsettledMutationsForTurnSQL, lease.ID, lease.ExecutionEpoch).Scan(&unsettled); err != nil {
			return err
		}
		if unsettled {
			return ErrAgentTurnMutationsUnsettled
		}
		jobResult, err := json.Marshal(map[string]any{"turn_status": completion.Status, "outcome": json.RawMessage(outcome)})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_turn_slots WHERE agent_turn_id = $1 AND owner_token = $2`, lease.ID, lease.OwnerToken); err != nil {
			return err
		}
		attemptResult, err := tx.Exec(ctx, `
UPDATE job_attempts SET status = 'SUCCEEDED', finished_at = clock_timestamp(), result = $4
WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`,
			lease.JobLease.ID, lease.JobLease.LeaseToken, lease.JobLease.Attempt, jobResult)
		if err != nil {
			return err
		}
		if attemptResult.RowsAffected() != 1 {
			return ErrAgentTurnFenceLost
		}
		jobUpdate, err := tx.Exec(ctx, `
UPDATE jobs SET status = 'SUCCEEDED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
lease_expires_at = NULL, heartbeat_at = NULL, updated_at = clock_timestamp(),
completed_at = clock_timestamp(), result = $4, last_error = NULL
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3`,
			lease.JobLease.ID, lease.JobLease.LeaseToken, lease.JobLease.Attempt, jobResult)
		if err != nil {
			return err
		}
		if jobUpdate.RowsAffected() != 1 {
			return ErrAgentTurnFenceLost
		}
		turnUpdate, err := tx.Exec(ctx, `
UPDATE agent_turns SET status = $5, active = FALSE, owner_id = NULL, owner_token = NULL,
leased_at = NULL, lease_expires_at = NULL, heartbeat_at = NULL, completed_at = clock_timestamp(),
outcome = $6, last_error = NULLIF($7, '')
WHERE id = $1 AND execution_epoch = $2 AND control_revision = $3 AND owner_token = $4`,
			lease.ID, lease.ExecutionEpoch, lease.ControlRevision, lease.OwnerToken,
			completion.Status, nullableJSON(outcome), completion.LastError)
		if err == nil && turnUpdate.RowsAffected() != 1 {
			return ErrAgentTurnFenceLost
		}
		return err
	})
}

type hierarchyIdentity struct {
	workflowID, attemptID, assignmentID, sessionID string
}

type lockedHierarchy struct {
	controlRevision  int64
	workflowStatus   string
	attemptActive    bool
	assignmentStatus string
	sessionStatus    AgentSessionStatus
	controlOwner     SessionControlOwner
}

type lockedTurn struct {
	AgentTurn
	active, leasePresent, leaseLive bool
	ownerID, ownerToken             string
}

func lockHierarchy(ctx context.Context, tx pgx.Tx, hierarchy hierarchyIdentity, attemptID string) (lockedHierarchy, error) {
	return lockHierarchyWithLock(ctx, tx, hierarchy, attemptID, " FOR UPDATE")
}

func lockHierarchyWithLock(ctx context.Context, tx pgx.Tx, hierarchy hierarchyIdentity, attemptID string, clause string) (lockedHierarchy, error) {
	var locked lockedHierarchy
	if err := tx.QueryRow(ctx, `SELECT status FROM workflows WHERE id = $1 `+clause, hierarchy.workflowID).Scan(&locked.workflowStatus); err != nil {
		return lockedHierarchy{}, hierarchyLockError("workflow", err)
	}
	if err := tx.QueryRow(ctx, `SELECT active FROM workflow_attempts WHERE id = $1 AND workflow_id = $2 `+clause, attemptID, hierarchy.workflowID).Scan(&locked.attemptActive); err != nil {
		return lockedHierarchy{}, hierarchyLockError("workflow attempt", err)
	}
	if err := tx.QueryRow(ctx, `SELECT status FROM agent_participants WHERE id = $1 AND workflow_id = $2 `+clause, hierarchy.assignmentID, hierarchy.workflowID).Scan(&locked.assignmentStatus); err != nil {
		return lockedHierarchy{}, hierarchyLockError("agent assignment", err)
	}
	if err := tx.QueryRow(ctx, `
SELECT status, control_owner, control_revision
FROM agent_sessions WHERE id = $1 AND agent_participant_id = $2 `+clause,
		hierarchy.sessionID, hierarchy.assignmentID).Scan(&locked.sessionStatus, &locked.controlOwner,
		&locked.controlRevision); err != nil {
		return lockedHierarchy{}, hierarchyLockError("agent session", err)
	}
	return locked, nil
}

func (locked lockedHierarchy) allowsActiveTurn() bool {
	return workflowAllowsTurns(locked.workflowStatus) && locked.attemptActive &&
		locked.assignmentStatus == "ACTIVE" && locked.sessionStatus == AgentSessionActive &&
		locked.controlOwner == SessionControlAutomation
}

func (locked lockedHierarchy) allowsAcquisition(turn AgentTurn) bool {
	if locked.allowsActiveTurn() {
		return true
	}
	return workflowAllowsTurns(locked.workflowStatus) && locked.attemptActive &&
		locked.assignmentStatus == "ACTIVE" && locked.sessionStatus == AgentSessionCreating &&
		locked.controlOwner == SessionControlAutomation
}

func decodeAgentTurnJobPayload(value json.RawMessage) (agentTurnJobPayload, error) {
	var payload agentTurnJobPayload
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return agentTurnJobPayload{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return agentTurnJobPayload{}, errors.New("agent turn job payload has trailing content")
	}
	return payload, nil
}

func validAgentTurnJobPayload(payload agentTurnJobPayload, job Job) bool {
	return job.Queue == AgentTurnQueue && job.Kind == RunAgentTurnJobKind && job.MaxAttempts == 1 &&
		job.WorkflowID != "" && job.WorkflowAttemptID != "" && job.AgentParticipantID != "" &&
		job.AgentSessionID != "" && job.AgentTurnID != "" && job.ExecutionEpoch > 0 &&
		payload.AgentTurnID == job.AgentTurnID && payload.AgentSessionID == job.AgentSessionID &&
		payload.ExecutionEpoch == job.ExecutionEpoch && payload.ControlRevision > 0
}

func lockAgentTurnJob(ctx context.Context, tx pgx.Tx, lease JobLease, requireLive bool) (Job, error) {
	return lockAgentTurnJobWithLock(ctx, tx, lease, requireLive, " FOR UPDATE")
}

func lockAgentTurnJobWithLock(ctx context.Context, tx pgx.Tx, lease JobLease, requireLive bool, clause string) (Job, error) {
	if !validUUID(lease.ID) || !validUUID(lease.LeaseToken) || lease.Attempt <= 0 {
		return Job{}, ErrAgentTurnFenceLost
	}
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 `+clause, lease.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return Job{}, fmt.Errorf("lock agent turn job: %w", err)
	}
	if job.Kind != RunAgentTurnJobKind || job.MaxAttempts != 1 || job.AgentTurnID == "" || job.ExecutionEpoch <= 0 ||
		job.Status != JobLeased || job.LeaseToken != lease.LeaseToken || job.AttemptCount != lease.Attempt {
		return Job{}, ErrAgentTurnFenceLost
	}
	var attemptLive bool
	var attemptOwner string
	err = tx.QueryRow(ctx, `
SELECT status = 'LEASED' AND lease_token = $3 AND lease_expires_at > clock_timestamp(), lease_owner
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 `+clause,
		job.ID, lease.Attempt, lease.LeaseToken).Scan(&attemptLive, &attemptOwner)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && requireLive && (!attemptLive || job.LeaseExpiresAt == nil) {
		return Job{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return Job{}, fmt.Errorf("lock agent turn job attempt: %w", err)
	}
	if requireLive {
		if lease.LeaseOwner != "" && attemptOwner != lease.LeaseOwner {
			return Job{}, ErrAgentTurnFenceLost
		}
		var jobLive bool
		if err := tx.QueryRow(ctx, `SELECT lease_expires_at > clock_timestamp() FROM jobs WHERE id = $1`, job.ID).Scan(&jobLive); err != nil || !jobLive {
			return Job{}, ErrAgentTurnFenceLost
		}
	}
	return job, nil
}

func lockExpiredAgentTurnJob(ctx context.Context, tx pgx.Tx, jobID, turnID string, epoch int64) (Job, error) {
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 FOR UPDATE`, jobID))
	if err != nil {
		return Job{}, fmt.Errorf("lock expired agent turn job: %w", err)
	}
	if job.Kind != RunAgentTurnJobKind || job.Status != JobLeased || job.AgentTurnID != turnID || job.ExecutionEpoch != epoch || job.LeaseExpiresAt == nil {
		return Job{}, ErrAgentTurnFenceLost
	}
	var expired bool
	if err := tx.QueryRow(ctx, `SELECT lease_expires_at <= clock_timestamp() FROM jobs WHERE id = $1`, jobID).Scan(&expired); err != nil {
		return Job{}, err
	}
	if !expired {
		return Job{}, ErrAgentTurnNotExpired
	}
	var attemptExpired bool
	if err := tx.QueryRow(ctx, `
SELECT status = 'LEASED' AND lease_expires_at <= clock_timestamp()
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 AND lease_token = $3 FOR UPDATE`,
		job.ID, job.AttemptCount, job.LeaseToken).Scan(&attemptExpired); err != nil || !attemptExpired {
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			return Job{}, ErrAgentTurnNotExpired
		}
		return Job{}, err
	}
	return job, nil
}

func hierarchyFromJob(job Job) hierarchyIdentity {
	return hierarchyIdentity{
		workflowID: job.WorkflowID, attemptID: job.WorkflowAttemptID,
		assignmentID: job.AgentParticipantID, sessionID: job.AgentSessionID,
	}
}

func sameAgentTurnExecutionIdentity(job Job, lease AgentTurnLease) bool {
	return job.ID == lease.JobLease.ID && job.Queue == AgentTurnQueue && job.Kind == RunAgentTurnJobKind &&
		job.MaxAttempts == 1 && job.AttemptCount == lease.JobLease.Attempt &&
		job.IdempotencyKey == lease.JobLease.IdempotencyKey && job.WorkflowID == lease.JobLease.WorkflowID &&
		job.WorkflowAttemptID == lease.JobLease.WorkflowAttemptID &&
		job.AgentParticipantID == lease.JobLease.AgentParticipantID &&
		job.AgentSessionID == lease.JobLease.AgentSessionID && job.AgentTurnID == lease.JobLease.AgentTurnID &&
		job.ExecutionEpoch == lease.JobLease.ExecutionEpoch && bytes.Equal(job.Payload, lease.JobLease.Payload) &&
		job.WorkflowAttemptID == lease.WorkflowAttemptID && job.AgentParticipantID == lease.AgentParticipantID &&
		job.AgentSessionID == lease.AgentSessionID && job.AgentTurnID == lease.ID &&
		job.ExecutionEpoch == lease.ExecutionEpoch
}

func lockRepeatedLiveRecovery(ctx context.Context, tx pgx.Tx, job Job, lease AgentTurnLease) (AgentTurnRecovery, error) {
	if !controlledHandoffResult(job.Result) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	var attemptStatus, attemptOwner, attemptToken string
	var attemptResult []byte
	if err := tx.QueryRow(ctx, `
SELECT status, lease_owner, lease_token::text, result
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 FOR UPDATE`,
		job.ID, lease.JobLease.Attempt).Scan(&attemptStatus, &attemptOwner, &attemptToken, &attemptResult); err != nil ||
		attemptStatus != string(JobSucceeded) || attemptOwner != lease.JobLease.LeaseOwner ||
		attemptToken != lease.JobLease.LeaseToken || !controlledHandoffResult(attemptResult) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	if _, err := lockHierarchy(ctx, tx, hierarchyFromJob(job), job.WorkflowAttemptID); err != nil {
		return AgentTurnRecovery{}, err
	}
	turn, err := lockAgentTurn(ctx, tx, lease.ID)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	if turn.active || turn.Status != AgentTurnInterrupted && turn.Status != AgentTurnReconciling || turn.MutationAdmissionOpen || turn.leasePresent ||
		turn.AgentSessionID != lease.AgentSessionID || turn.WorkflowAttemptID != lease.WorkflowAttemptID ||
		turn.ExecutionEpoch != lease.ExecutionEpoch || turn.ControlRevision != lease.ControlRevision ||
		turn.ownerID != "" || turn.ownerToken != "" {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	recovery, err := readAgentTurnRecovery(ctx, tx, lease.ID, lease.ExecutionEpoch)
	if err != nil || recovery.RecoverySettledAt != nil || recovery.JobID != job.ID ||
		recovery.Status != AgentTurnInterrupted && recovery.Status != AgentTurnReconciling || recovery.StopRuntimeJobID == "" ||
		recovery.Status == AgentTurnReconciling && recovery.ReconcileMutationsJobID == "" ||
		recovery.Status == AgentTurnInterrupted && recovery.ReconcileMutationsJobID != "" {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	var identity recoveryJobIdentity
	var payload []byte
	if err := tx.QueryRow(ctx, `SELECT payload FROM jobs WHERE id = $1 AND kind = $2`,
		recovery.StopRuntimeJobID, StopStaleRuntimeJobKind).Scan(&payload); err != nil ||
		json.Unmarshal(payload, &identity) != nil || identity.WorkflowID != job.WorkflowID ||
		identity.WorkflowAttemptID != job.WorkflowAttemptID || identity.AgentParticipantID != job.AgentParticipantID ||
		identity.AgentSessionID != job.AgentSessionID || identity.AgentTurnID != job.AgentTurnID ||
		identity.ExecutionEpoch != job.ExecutionEpoch || identity.ControlRevision != lease.ControlRevision ||
		identity.ExecutionJobID != job.ID || identity.OwnerID != lease.OwnerID ||
		identity.OwnerTokenSHA256 != ownerTokenProof(lease.OwnerToken) {
		return AgentTurnRecovery{}, ErrAgentTurnFenceLost
	}
	return recovery, nil
}

func controlledHandoffResult(result json.RawMessage) bool {
	canonical, err := canonicalJSON(result)
	return err == nil && bytes.Equal(canonical, json.RawMessage(`{"controlled_handoff":true}`))
}

func ownerTokenProof(token string) string {
	if token == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

type recoveryJobIdentity struct {
	WorkflowID         string `json:"workflow_id"`
	WorkflowAttemptID  string `json:"workflow_attempt_id"`
	AgentParticipantID string `json:"agent_participant_id"`
	AgentSessionID     string `json:"agent_session_id"`
	AgentTurnID        string `json:"agent_turn_id"`
	ExecutionEpoch     int64  `json:"execution_epoch"`
	ControlRevision    int64  `json:"control_revision"`
	ExecutionJobID     string `json:"execution_job_id"`
	OwnerID            string `json:"owner_id,omitempty"`
	OwnerTokenSHA256   string `json:"owner_token_sha256,omitempty"`
}

func enqueueAgentTurnRecoveryJob(ctx context.Context, tx pgx.Tx, executionJob Job, turn lockedTurn, kind string, priority int) (string, error) {
	identity := recoveryJobIdentity{
		WorkflowID: executionJob.WorkflowID, WorkflowAttemptID: executionJob.WorkflowAttemptID,
		AgentParticipantID: executionJob.AgentParticipantID, AgentSessionID: executionJob.AgentSessionID,
		AgentTurnID: executionJob.AgentTurnID, ExecutionEpoch: executionJob.ExecutionEpoch,
		ControlRevision: turn.ControlRevision, ExecutionJobID: executionJob.ID,
		OwnerID: turn.ownerID, OwnerTokenSHA256: ownerTokenProof(turn.ownerToken),
	}
	payload, err := json.Marshal(identity)
	if err != nil {
		return "", fmt.Errorf("encode Agent Turn recovery job: %w", err)
	}
	idempotencyKey := fmt.Sprintf("agent-turn-recovery:%s:epoch:%d:%s", executionJob.AgentTurnID, executionJob.ExecutionEpoch, strings.ToLower(kind))
	id, err := insertIdempotentJobTx(ctx, tx, jobInsert{
		queue: AgentTurnRecoveryQueue, kind: kind, payload: payload, priority: priority,
		maxAttempts: agentTurnRecoveryJobMaxAttempts, idempotencyKey: idempotencyKey,
		scope: jobInsertScope{
			workflowID: executionJob.WorkflowID, workflowAttemptID: executionJob.WorkflowAttemptID,
			agentParticipantID: executionJob.AgentParticipantID, agentSessionID: executionJob.AgentSessionID,
			agentTurnID: executionJob.AgentTurnID, executionEpoch: executionJob.ExecutionEpoch,
		},
	})
	if err != nil {
		return "", fmt.Errorf("enqueue %s job: %w", kind, err)
	}
	return id, nil
}

func lockAgentTurnRecoveryJob(ctx context.Context, tx pgx.Tx, lease JobLease, expectedKind string) (Job, lockedTurn, error) {
	if !validUUID(lease.ID) || !validUUID(lease.LeaseToken) || lease.Attempt <= 0 || strings.TrimSpace(lease.LeaseOwner) == "" {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 FOR UPDATE`, lease.ID))
	if err != nil {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	if job.Kind != expectedKind || job.Queue != AgentTurnRecoveryQueue || job.Status != JobLeased ||
		job.LeaseOwner != lease.LeaseOwner || job.LeaseToken != lease.LeaseToken || job.AttemptCount != lease.Attempt ||
		job.WorkflowID != lease.WorkflowID || job.WorkflowAttemptID != lease.WorkflowAttemptID ||
		job.AgentParticipantID != lease.AgentParticipantID || job.AgentSessionID != lease.AgentSessionID ||
		job.AgentTurnID != lease.AgentTurnID || job.ExecutionEpoch != lease.ExecutionEpoch ||
		!bytes.Equal(job.Payload, lease.Payload) {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	var jobLive bool
	if err := tx.QueryRow(ctx, `SELECT lease_expires_at > clock_timestamp() FROM jobs WHERE id = $1`, job.ID).Scan(&jobLive); err != nil || !jobLive {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	var attemptLive bool
	if err := tx.QueryRow(ctx, `
SELECT status = 'LEASED' AND lease_token = $3 AND lease_expires_at > clock_timestamp()
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 FOR UPDATE`,
		job.ID, lease.Attempt, lease.LeaseToken).Scan(&attemptLive); err != nil || !attemptLive {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	if _, err := lockHierarchy(ctx, tx, hierarchyFromJob(job), job.WorkflowAttemptID); err != nil {
		return Job{}, lockedTurn{}, err
	}
	turn, err := lockAgentTurn(ctx, tx, job.AgentTurnID)
	if err != nil {
		return Job{}, lockedTurn{}, err
	}
	var identity recoveryJobIdentity
	if err := json.Unmarshal(job.Payload, &identity); err != nil ||
		identity.WorkflowID != job.WorkflowID || identity.WorkflowAttemptID != job.WorkflowAttemptID ||
		identity.AgentParticipantID != job.AgentParticipantID || identity.AgentSessionID != job.AgentSessionID ||
		identity.AgentTurnID != job.AgentTurnID || identity.ExecutionEpoch != job.ExecutionEpoch ||
		identity.ControlRevision != turn.ControlRevision || identity.ExecutionJobID == "" ||
		turn.active || turn.Status != AgentTurnInterrupted && turn.Status != AgentTurnReconciling {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	var recoveryLive bool
	var registeredJobID string
	var originalOwnerID, originalOwnerHash string
	if err := tx.QueryRow(ctx, `
SELECT recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL,
       CASE WHEN $3 = 'STOP_STALE_RUNTIME' THEN stop_runtime_job_id::text
             ELSE reconcile_mutations_job_id::text END,
       COALESCE(recovery_original_owner_id, ''),
       COALESCE(encode(recovery_original_owner_token_sha256, 'hex'), '')
FROM agent_turns WHERE id = $1 AND execution_epoch = $2`,
		job.AgentTurnID, job.ExecutionEpoch, expectedKind).Scan(
		&recoveryLive, &registeredJobID, &originalOwnerID, &originalOwnerHash,
	); err != nil || !recoveryLive || registeredJobID != job.ID {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	if identity.OwnerID != originalOwnerID || identity.OwnerTokenSHA256 != originalOwnerHash {
		return Job{}, lockedTurn{}, ErrAgentTurnRecoveryFenceLost
	}
	if err := lockAgentTurnSlots(ctx, tx); err != nil {
		return Job{}, lockedTurn{}, err
	}
	return job, turn, nil
}

func completeRecoveryJobTx(ctx context.Context, tx pgx.Tx, job Job, result json.RawMessage) error {
	attemptResult, err := tx.Exec(ctx, `
UPDATE job_attempts
SET status = 'SUCCEEDED', finished_at = clock_timestamp(), result = $4
WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, result)
	if err != nil {
		return fmt.Errorf("complete recovery job attempt: %w", err)
	}
	if attemptResult.RowsAffected() != 1 {
		return ErrAgentTurnRecoveryFenceLost
	}
	jobResult, err := tx.Exec(ctx, `
UPDATE jobs
SET status = 'SUCCEEDED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
    lease_expires_at = NULL, heartbeat_at = NULL, updated_at = clock_timestamp(),
    completed_at = clock_timestamp(), result = $4, last_error = NULL
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, result)
	if err != nil {
		return fmt.Errorf("complete recovery job: %w", err)
	}
	if jobResult.RowsAffected() != 1 {
		return ErrAgentTurnRecoveryFenceLost
	}
	return nil
}

type recoveryQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readAgentTurnRecovery(ctx context.Context, queryer recoveryQueryer, turnID string, epoch int64) (AgentTurnRecovery, error) {
	var recovery AgentTurnRecovery
	err := queryer.QueryRow(ctx, `
SELECT turn.id::text, execution_job.id::text, turn.execution_epoch, turn.status,
       turn.runtime_stop_required, turn.recovery_started_at, turn.runtime_stopped_at,
       turn.recovery_settled_at, turn.stop_runtime_job_id::text,
       COALESCE(turn.reconcile_mutations_job_id::text, ''),
       COALESCE(turn.recovery_settlement_id::text, ''), turn.recovery_continuation,
       COALESCE(result.result_job_id::text, '')
FROM agent_turns AS turn
JOIN jobs AS execution_job ON execution_job.agent_turn_id = turn.id
    AND execution_job.execution_epoch = turn.execution_epoch
    AND execution_job.kind = 'RUN_AGENT_TURN'
LEFT JOIN agent_turn_results AS result ON result.agent_turn_id = turn.id
    AND result.execution_epoch = turn.execution_epoch AND result.recovery_job_id IS NOT NULL
WHERE turn.id = $1 AND turn.execution_epoch = $2 AND turn.recovery_started_at IS NOT NULL`,
		turnID, epoch).Scan(&recovery.TurnID, &recovery.JobID, &recovery.ExecutionEpoch,
		&recovery.Status, &recovery.RuntimeStopRequired, &recovery.RecoveryStartedAt,
		&recovery.RuntimeStoppedAt, &recovery.RecoverySettledAt,
		&recovery.StopRuntimeJobID, &recovery.ReconcileMutationsJobID,
		&recovery.SettlementID, &recovery.Continuation, &recovery.ResultJobID)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	if err := queryer.QueryRow(ctx, unsettledMutationsForTurnSQL, turnID, epoch).Scan(&recovery.MutationsUnsettled); err != nil {
		return AgentTurnRecovery{}, err
	}
	recovery.SuccessorAllowed = recovery.RecoverySettledAt != nil &&
		recovery.Continuation != recoveryContinuationTerminalPending &&
		recovery.Continuation != recoveryContinuationTerminalApplied &&
		recovery.Continuation != recoveryContinuationClosureCancelled
	return recovery, nil
}

func isAgentTurnRecoveryJob(kind string) bool {
	return kind == StopStaleRuntimeJobKind || kind == ReconcileAgentTurnMutationsJobKind ||
		kind == VerifyTerminalIntentJobKind || kind == RevalidateTerminalIntentJobKind
}

func lockAgentTurn(ctx context.Context, tx pgx.Tx, turnID string) (lockedTurn, error) {
	return lockAgentTurnWithLock(ctx, tx, turnID, " FOR UPDATE")
}

func lockAgentTurnWithLock(ctx context.Context, tx pgx.Tx, turnID string, clause string) (lockedTurn, error) {
	var turn lockedTurn
	var profileConfig []byte
	err := tx.QueryRow(ctx, `
	SELECT id::text, agent_session_id::text, workflow_attempt_id::text, operation_lineage_id::text,
	turn_number, execution_epoch, control_revision, status, mutation_admission_open, active,
	COALESCE(owner_id, ''), COALESCE(owner_token::text, ''), lease_expires_at IS NOT NULL,
	COALESCE(lease_expires_at > clock_timestamp(), FALSE), COALESCE(retry_of_turn_id::text, ''),
	stage_id, purpose, COALESCE(change_proposal_id::text, ''), COALESCE(expected_head_sha, ''),
	agent_profile_commit_sha, agent_profile_content_sha256, agent_profile_config, turn_configuration, created_at
FROM agent_turns WHERE id = $1 `+clause, turnID).Scan(
		&turn.ID, &turn.AgentSessionID, &turn.WorkflowAttemptID, &turn.operationLineageID, &turn.TurnNumber,
		&turn.ExecutionEpoch, &turn.ControlRevision, &turn.Status, &turn.MutationAdmissionOpen,
		&turn.active, &turn.ownerID, &turn.ownerToken, &turn.leasePresent, &turn.leaseLive,
		&turn.RetryOfTurnID, &turn.Stage, &turn.Purpose, &turn.ChangeProposalID, &turn.ExpectedHeadSHA,
		&turn.AgentProfileCommitSHA, &turn.AgentProfileContentSHA256,
		&profileConfig, &turn.TurnConfiguration, &turn.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return lockedTurn{}, fmt.Errorf("lock agent turn: %w", err)
	}
	turn.AgentProfileConfig, err = canonicalJSON(profileConfig)
	return turn, err
}

func lockAgentTurnSlots(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, agentTurnSlotsLockID); err != nil {
		return fmt.Errorf("lock agent turn slots: %w", err)
	}
	return nil
}

func (store *Store) withLockedAgentTurnLease(ctx context.Context, lease AgentTurnLease, action string, operation func(pgx.Tx, lockedTurn) error) error {
	return store.withLockedAgentTurnLeaseStatus(ctx, lease, action, false, operation)
}

func (store *Store) withLockedAgentTurnLeaseStatus(ctx context.Context, lease AgentTurnLease, action string, allowCreating bool, operation func(pgx.Tx, lockedTurn) error) error {
	return store.withLockedAgentTurnLeaseOptions(ctx, lease, action, allowCreating, false, operation)
}

func (store *Store) withLockedAgentTurnLeaseOptions(ctx context.Context, lease AgentTurnLease, action string, allowCreating, requireExact bool, operation func(pgx.Tx, lockedTurn) error) error {
	if !validUUID(lease.ID) || !validUUID(lease.AgentSessionID) || !validUUID(lease.OwnerToken) ||
		lease.ExecutionEpoch <= 0 || lease.ControlRevision <= 0 || strings.TrimSpace(lease.OwnerID) == "" {
		return ErrAgentTurnFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin %s: %w", action, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	turn, err := validateAgentTurnLeaseTx(ctx, tx, lease, action, allowCreating, requireExact, " FOR UPDATE")
	if err != nil {
		return err
	}
	if err := operation(tx, turn); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s: %w", action, err)
	}
	return nil
}

func (store *Store) mutateMutationState(ctx context.Context, lease AgentTurnLease, mutationID, action string, from []MutationState, to MutationState, result json.RawMessage, cause error) error {
	if !validUUID(mutationID) {
		return ErrMutationStateConflict
	}
	return store.withLockedAgentTurnLease(ctx, lease, action, func(tx pgx.Tx, turn lockedTurn) error {
		resultValue := nullableJSON(result)
		lastError := ""
		if cause != nil {
			lastError = cause.Error()
		}
		var toolName string
		err := tx.QueryRow(ctx, `
UPDATE tool_invocations
SET state = $4, result = $5, last_error = NULLIF($6, ''), updated_at = clock_timestamp(),
finished_at = CASE WHEN $4 IN ('SUCCEEDED', 'FAILED') THEN clock_timestamp() ELSE NULL END,
duration_ms = CASE WHEN $4 IN ('SUCCEEDED', 'FAILED') AND started_at IS NOT NULL
THEN GREATEST(0, (EXTRACT(EPOCH FROM (clock_timestamp() - started_at)) * 1000)::bigint) ELSE NULL END
WHERE id = $1 AND agent_turn_id = $2 AND execution_epoch = $3 AND kind = 'MUTATION' AND state = ANY($7)
RETURNING tool_name`, mutationID, lease.ID, lease.ExecutionEpoch, to, resultValue, lastError, mutationStates(from)).Scan(&toolName)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMutationStateConflict
		}
		if err != nil {
			return err
		}
		if to == MutationSucceeded {
			return store.bindReviewerActorForSubmitReview(ctx, tx, turn.AgentParticipantID, toolName, result, false)
		}
		return nil
	})
}

func (store *Store) bindReviewerActorForSubmitReview(ctx context.Context, tx pgx.Tx, assignmentID, toolName string, result json.RawMessage, recovery bool) error {
	if toolName != "submit_review" {
		return nil
	}
	var review struct {
		ActorID int64 `json:"actor_id"`
	}
	if err := json.Unmarshal(result, &review); err != nil || review.ActorID <= 0 {
		return errors.New("bind reviewer actor: submit_review result has no valid actor_id")
	}
	var assignmentRole workflow.Role
	if err := tx.QueryRow(ctx, `SELECT role FROM agent_participants WHERE id = $1`, assignmentID).Scan(&assignmentRole); err != nil {
		return ErrReviewerActorConflict
	}
	policy, ok := store.policies.Lookup(assignmentRole)
	authority, granted := policy.CredentialAuthorityForTool("submit_review")
	if ok && (!granted || authority != role.ReviewerAuthority) {
		return ErrReviewerActorConflict
	}
	if !ok && (!recovery || !role.ValidID(assignmentRole)) {
		return ErrReviewerActorConflict
	}
	updated, err := tx.Exec(ctx, `
UPDATE agent_participants
SET github_app_actor_id = COALESCE(github_app_actor_id, $2), updated_at = clock_timestamp()
WHERE id = $1 AND (status = 'ACTIVE' OR ($3 AND status = 'WAITING_FOR_HUMAN'))
  AND state_deleted_at IS NULL
  AND (github_app_actor_id IS NULL OR github_app_actor_id = $2)`, assignmentID, review.ActorID, recovery)
	if err != nil {
		return fmt.Errorf("bind reviewer actor: %w", err)
	}
	if updated.RowsAffected() != 1 {
		return ErrReviewerActorConflict
	}
	return nil
}

const mutationSelect = `
SELECT id::text, agent_turn_id::text, execution_epoch, invocation_number,
COALESCE(operation_id, ''), tool_name, request, state,
COALESCE(external_service, ''), COALESCE(external_resource_id, ''), COALESCE(expected_sha, ''), COALESCE(proposed_sha, ''), history_publication,
result, COALESCE(last_error, ''), admitted_at, started_at, finished_at
FROM tool_invocations`

const mutationLedgerSelect = `
SELECT id::text, agent_turn_id::text, execution_epoch, invocation_number,
       COALESCE(operation_id, ''), tool_name, request, state,
       COALESCE(external_service, ''), COALESCE(external_resource_id, ''), COALESCE(expected_sha, ''), COALESCE(proposed_sha, ''), history_publication,
       result, COALESCE(last_error, ''), admitted_at, started_at, finished_at
FROM (
    SELECT invocation.id, invocation.agent_turn_id, invocation.execution_epoch,
           invocation.invocation_number, invocation.operation_id, invocation.tool_name,
           invocation.request, invocation.state, invocation.external_service,
            invocation.external_resource_id, invocation.expected_sha, invocation.proposed_sha, invocation.history_publication, invocation.result,
           invocation.last_error, invocation.admitted_at, invocation.started_at,
           invocation.finished_at
    FROM tool_invocations AS invocation
    WHERE invocation.agent_turn_id = $1 AND invocation.execution_epoch = $2
      AND invocation.kind = 'MUTATION'

    UNION ALL

    SELECT source.id, replay.agent_turn_id, replay.execution_epoch,
           replay.invocation_number, source.operation_id, source.tool_name,
           source.request, source.state, source.external_service,
            source.external_resource_id, source.expected_sha, source.proposed_sha, source.history_publication, source.result,
           source.last_error, source.admitted_at, source.started_at,
           source.finished_at
    FROM tool_invocation_replays AS replay
    JOIN tool_invocations AS source
      ON source.id = replay.source_tool_invocation_id
     AND source.agent_turn_id = replay.source_agent_turn_id
     AND source.execution_epoch = replay.source_execution_epoch
     AND source.operation_lineage_id = replay.operation_lineage_id
    WHERE replay.agent_turn_id = $1 AND replay.execution_epoch = $2
) AS invocation
ORDER BY invocation_number`

func recordTerminalMutationReplay(ctx context.Context, tx pgx.Tx, turn lockedTurn, source MutationReservation) error {
	if source.AgentTurnID == turn.ID || source.State != MutationSucceeded && source.State != MutationFailed {
		return nil
	}
	if err := validateMutationReplayAncestor(ctx, tx, turn.ID, source.AgentTurnID); err != nil {
		return err
	}

	var invocationNumber int64
	err := tx.QueryRow(ctx, `
SELECT invocation_number
FROM tool_invocation_replays
WHERE agent_turn_id = $1 AND source_tool_invocation_id = $2`, turn.ID, source.ID).Scan(&invocationNumber)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if !turn.MutationAdmissionOpen || turn.Status != AgentTurnRunning {
		return ErrMutationAdmissionClosed
	}
	if err := tx.QueryRow(ctx, `
UPDATE agent_turns
SET next_invocation_number = next_invocation_number + 1
WHERE id = $1 AND execution_epoch = $2
RETURNING next_invocation_number - 1`, turn.ID, turn.ExecutionEpoch).Scan(&invocationNumber); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
INSERT INTO tool_invocation_replays (
    agent_turn_id, execution_epoch, operation_lineage_id, invocation_number,
    source_tool_invocation_id, source_agent_turn_id, source_execution_epoch
)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, turn.ID, turn.ExecutionEpoch,
		turn.operationLineageID, invocationNumber, source.ID, source.AgentTurnID, source.ExecutionEpoch)
	return err
}

func validateMutationReplayAncestor(ctx context.Context, tx pgx.Tx, turnID, sourceTurnID string) error {
	var ancestor bool
	if err := tx.QueryRow(ctx, `
WITH RECURSIVE ancestors (id) AS (
    SELECT retry_of_turn_id FROM agent_turns WHERE id = $1
    UNION ALL
    SELECT candidate.retry_of_turn_id
    FROM agent_turns AS candidate
    JOIN ancestors ON candidate.id = ancestors.id
    WHERE ancestors.id IS NOT NULL
)
SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = $2)`, turnID, sourceTurnID).Scan(&ancestor); err != nil {
		return err
	}
	if !ancestor {
		return ErrMutationOperationConflict
	}
	return nil
}

func rejectIneligibleTerminalReplay(ctx context.Context, tx pgx.Tx, source MutationReservation) error {
	if source.State != MutationSucceeded || source.ToolName == "request_clarification" && collaboration.IsRequestRejection(source.Result) {
		return nil
	}
	switch source.ToolName {
	case "complete_planning", "request_clarification", "request_review", "submit_review", "report_blocked", "confirm_prior_terminal_intent":
	default:
		return nil
	}
	var eligible bool
	if err := tx.QueryRow(ctx, `
SELECT COALESCE((outcome IS NULL OR (outcome->'admitted' = 'true'::jsonb
        AND outcome->>'status' = 'completed'
        AND COALESCE(outcome->'limit_reached', 'false'::jsonb) = 'false'::jsonb))
   AND (prompt_recorded_at IS NULL OR prompt_stop_reason = 'completed'
          OR prompt_error_class IN ('FAILURE', 'DEADLINE', 'SUBSCRIPTION_QUOTA', 'SUBSCRIPTION_AUTH', 'SUBSCRIPTION_CONFIGURATION'))
   AND (last_error IS NULL OR (last_error NOT LIKE 'Agent prompt was cancelled%'
        AND last_error NOT LIKE 'Agent prompt returned an invalid outcome%')), FALSE)
FROM agent_turns WHERE id = $1`, source.AgentTurnID).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return ErrMutationOperationConflict
	}
	return nil
}

func getMutationByOperation(ctx context.Context, tx pgx.Tx, operationLineageID, toolName, operationID string) (MutationReservation, error) {
	return scanMutation(tx.QueryRow(ctx, mutationSelect+`
WHERE operation_lineage_id = $1 AND tool_name = $2 AND operation_id = $3 AND kind = 'MUTATION'`, operationLineageID, toolName, operationID))
}

func getMutationByID(ctx context.Context, tx pgx.Tx, mutationID string) (MutationReservation, error) {
	return scanMutation(tx.QueryRow(ctx, mutationSelect+` WHERE id = $1`, mutationID))
}

func scanMutation(row rowScanner) (MutationReservation, error) {
	var mutation MutationReservation
	var request, result []byte
	err := row.Scan(
		&mutation.ID, &mutation.AgentTurnID, &mutation.ExecutionEpoch, &mutation.InvocationNumber,
		&mutation.OperationID, &mutation.ToolName, &request, &mutation.State,
		&mutation.ExternalService, &mutation.ExternalResourceID, &mutation.ExpectedSHA, &mutation.ProposedSHA, &mutation.HistoryPublication,
		&result, &mutation.LastError, &mutation.AdmittedAt, &mutation.StartedAt, &mutation.FinishedAt,
	)
	if err != nil {
		return MutationReservation{}, err
	}
	mutation.Request, err = canonicalJSON(request)
	if err != nil {
		return MutationReservation{}, err
	}
	mutation.Result = json.RawMessage(result)
	return mutation, nil
}

func sameMutationDefinition(existing MutationReservation, spec MutationSpec) bool {
	return sameAgentMutationDefinition(existing, spec) &&
		existing.ExternalService == spec.ExternalService && existing.ExternalResourceID == spec.ExternalResourceID &&
		existing.ExpectedSHA == spec.ExpectedSHA
}

func sameAgentMutationDefinition(existing MutationReservation, spec MutationSpec) bool {
	if existing.OperationID != spec.OperationID || existing.ToolName != spec.ToolName {
		return false
	}
	return bytes.Equal(WithoutReservationSignature(existing.ToolName, existing.Request), WithoutReservationSignature(spec.ToolName, spec.Request))
}

// WithoutReservationSignature removes the persisted rendered signature
// footer from comment and review requests before comparing mutation
// identity. The footer depends on the deployment-configured Role display
// name, which may change between turns; ignoring it keeps replay identity
// stable while the source reservation's original signature is retained on
// replay and used for recovery. Agent-supplied bodies are still compared
// exactly. This is the single interpretation of reservation identity shared
// by admission, replay, and backend validation.
func WithoutReservationSignature(toolName string, request json.RawMessage) json.RawMessage {
	switch toolName {
	case "publish_plan_checkpoint", "request_clarification", "comment_on_issue", "comment_on_pull_request", "submit_review", "request_review":
	default:
		return request
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(request, &object) != nil {
		return request
	}
	if _, ok := object["signature"]; !ok {
		return request
	}
	delete(object, "signature")
	encoded, err := json.Marshal(object)
	if err != nil {
		return request
	}
	normalized, err := canonicalJSON(json.RawMessage(encoded))
	if err != nil {
		return request
	}
	return normalized
}

func validateMutationSpec(spec MutationSpec) (json.RawMessage, error) {
	if strings.TrimSpace(spec.OperationID) == "" || strings.TrimSpace(spec.ToolName) == "" {
		return nil, errors.New("reserve mutation: operation ID and tool name are required")
	}
	request, err := canonicalJSON(spec.Request)
	if err != nil {
		return nil, fmt.Errorf("reserve mutation: request: %w", err)
	}
	return request, nil
}

func hierarchyLockError(entity string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAgentTurnHierarchyInactive
	}
	return fmt.Errorf("lock %s hierarchy: %w", entity, err)
}

func workflowAllowsTurns(status string) bool {
	return status != "CLOSING" && status != "CLOSED" && status != "NEEDS_HUMAN"
}

func retryableTurnStatus(status AgentTurnStatus, recoverySettled bool) bool {
	return status == AgentTurnFailed || status == AgentTurnInterrupted || status == AgentTurnTimedOut ||
		status == AgentTurnReconciling && recoverySettled
}

func terminalAgentTurnStatus(status AgentTurnStatus) bool {
	return status == AgentTurnSucceeded || status == AgentTurnFailed || status == AgentTurnInterrupted || status == AgentTurnTimedOut
}

func mutationStates(states []MutationState) []string {
	values := make([]string, len(states))
	for index, state := range states {
		values[index] = string(state)
	}
	return values
}

func nullableJSON(value json.RawMessage) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

const unsettledMutationsForSessionSQL = `
SELECT EXISTS (
    SELECT 1 FROM tool_invocations AS invocation
    JOIN agent_turns AS turn ON turn.id = invocation.agent_turn_id
    WHERE turn.agent_session_id = $1 AND invocation.kind = 'MUTATION'
    AND invocation.state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING')
)`

const unsettledRecoveryForWorkflowSQL = `
SELECT EXISTS (
    SELECT 1 FROM agent_turns
    WHERE workflow_id = $1 AND recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL
)`

const unsettledMutationsForTurnSQL = `
SELECT EXISTS (
    SELECT 1 FROM tool_invocations WHERE agent_turn_id = $1 AND execution_epoch = $2
    AND kind = 'MUTATION' AND state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING')
)`

// validateAgentTurnLeaseTx retains the same checks for both locked authority
// transactions and non-locking observations under an execution installation guard.
func validateAgentTurnLeaseTx(ctx context.Context, tx pgx.Tx, lease AgentTurnLease, action string, allowCreating, requireExact bool, clause string) (lockedTurn, error) {
	job, err := lockAgentTurnJobWithLock(ctx, tx, lease.JobLease, true, clause)
	if err != nil {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if requireExact && (job.LeaseOwner != lease.JobLease.LeaseOwner || !sameAgentTurnExecutionIdentity(job, lease)) {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if job.AgentTurnID != lease.ID || job.AgentSessionID != lease.AgentSessionID || job.ExecutionEpoch != lease.ExecutionEpoch {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	lockedHierarchy, err := lockHierarchyWithLock(ctx, tx, hierarchyFromJob(job), job.WorkflowAttemptID, clause)
	if err != nil {
		return lockedTurn{}, err
	}
	turn, err := lockAgentTurnWithLock(ctx, tx, lease.ID, clause)
	if err != nil {
		return lockedTurn{}, err
	}
	turn.AgentParticipantID = job.AgentParticipantID
	if requireExact && (turn.AgentParticipantID != lease.AgentParticipantID || turn.WorkflowAttemptID != lease.WorkflowAttemptID) {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if !lockedHierarchy.allowsActiveTurn() && !(allowCreating && lockedHierarchy.allowsAcquisition(turn.AgentTurn)) {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if !turn.active || lockedHierarchy.controlRevision != lease.ControlRevision ||
		turn.AgentSessionID != lease.AgentSessionID || turn.ExecutionEpoch != lease.ExecutionEpoch ||
		turn.ControlRevision != lease.ControlRevision || turn.ownerID != lease.OwnerID ||
		turn.ownerToken != lease.OwnerToken || !turn.leaseLive {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if clause != "" {
		if err := lockAgentTurnSlots(ctx, tx); err != nil {
			return lockedTurn{}, err
		}
	}
	var slotLive bool
	err = tx.QueryRow(ctx, `
SELECT lease_expires_at > clock_timestamp() FROM agent_turn_slots
WHERE agent_turn_id = $1 AND agent_session_id = $2 AND execution_epoch = $3
AND control_revision = $4 AND owner_id = $5 AND owner_token = $6 `+clause,
		lease.ID, lease.AgentSessionID, lease.ExecutionEpoch, lease.ControlRevision,
		lease.OwnerID, lease.OwnerToken).Scan(&slotLive)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !slotLive {
		return lockedTurn{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return lockedTurn{}, fmt.Errorf("lock slot for %s: %w", action, err)
	}
	return turn, nil
}
