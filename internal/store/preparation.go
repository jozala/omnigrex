package store

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/workflow"
)

var (
	// ErrAgentTurnPreparationFenceLost means preparation ownership or immutable intent is stale.
	ErrAgentTurnPreparationFenceLost = errors.New("agent turn preparation fence lost")
	// ErrAgentTurnPreparationVerificationStale means authoritative GitHub
	// verification observed a head that no longer matches durable state.
	// The caller must fetch a fresh observation and retry within the existing
	// preparation job budget; it must not create a Turn on the stale head.
	ErrAgentTurnPreparationVerificationStale = errors.New("agent turn preparation verification is stale")
	// ErrParticipantConfigurationConflict means an existing Participant has a different immutable binding.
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
	// ErrHumanSessionControlActive means another Session in the Workflow is already human-controlled.
	ErrHumanSessionControlActive = errors.New("workflow already has a human-controlled agent session")
)

// AgentParticipantStatus is the durable lifecycle state of a Participant.
type AgentParticipantStatus string

const (
	AgentParticipantActive          AgentParticipantStatus = "ACTIVE"
	AgentParticipantWaitingForHuman AgentParticipantStatus = "WAITING_FOR_HUMAN"
	AgentParticipantCompleted       AgentParticipantStatus = "COMPLETED"
	AgentParticipantSuperseded      AgentParticipantStatus = "SUPERSEDED"
)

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

// ParticipantRuntimeBinding is the immutable Runtime Profile identity pinned to a Participant.
type ParticipantRuntimeBinding struct {
	AgentProfileName            string
	RuntimeProfileName          string
	RuntimeProfileVersion       string
	RuntimeProfileContentSHA256 string
	RuntimeImageDigest          string
}

// AgentProfileSnapshot is the credential-free mutable Agent Profile content used for one turn.
type AgentProfileSnapshot struct {
	CommitSHA     string
	ContentSHA256 []byte
	Config        json.RawMessage
}

// ParticipantPreparation supplies one Stage's Participant binding and per-turn profile snapshot.
type ParticipantPreparation struct {
	Binding           ParticipantRuntimeBinding
	RuntimeContract   json.RawMessage
	Profile           AgentProfileSnapshot
	ProfilePath       string
	TurnConfiguration json.RawMessage
}

// AgentTurnPreparationSpec supplies preparations for exact Workflow Stages.
//
// VerifiedHeadSHA carries an authoritative GitHub Pull Request head observed
// outside database locks for the durable current Change Proposal.
// Empty means no verification was performed (initial development without a
// Change Proposal or a caller without a GitHub verifier); the preparation
// then requires the job's expected head to match the stored head.
// A nonempty value repairs a stale stored head transactionally before Turn
// creation and scopes the new Turn to the verified head.
type AgentTurnPreparationSpec struct {
	// VerifiedImplementationAuthorization binds fresh open-Issue and actor-permission
	// observations to the exact unused grant before first Developer admission.
	VerifiedImplementationAuthorization string
	ReviewAdmission                     *ReviewAdmission
	Stages                              map[workflow.StageID]ParticipantPreparation
	VerifiedHeadSHA                     string
	VerifiedPRNumber                    int64
	VerifiedPRID                        int64
}

// ActiveChangeProposal is the durable current Change Proposal association used
// for authoritative GitHub verification before Turn creation.
type ActiveChangeProposal struct {
	PullRequestID     int64
	PullRequestNumber int64
	RepositoryID      int64
	RepositoryOwner   string
	RepositoryName    string
	HeadRef           string
	HeadSHA           string
	BaseRef           string
	BaseSHA           string
}

// AgentParticipant is the durable profile identity participating in one Workflow generation.
type AgentParticipant struct {
	ParticipantRuntimeBinding
	ID                            string
	createdByPreparationJobID     string
	reactivatedByPreparationJobID string
	WorkflowID                    string
	Role                          workflow.Role
	Generation                    int
	Status                        AgentParticipantStatus
	RuntimeStatePath              string
	CreatedAt                     time.Time
	UpdatedAt                     time.Time
	CompletedAt                   *time.Time
	RetentionUntil                *time.Time
	StateDeletedAt                *time.Time
}

// StageAssignment is the immutable selection of a Participant for one Stage and generation.
type StageAssignment struct {
	WorkflowID           string
	AssignmentGeneration int
	Stage                workflow.StageID
	Role                 workflow.Role
	AgentParticipantID   string
	CreatedAt            time.Time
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

// AgentTurnPreparation is the fenced identity returned while a preparation job is live.
type AgentTurnPreparation struct {
	JobID             string
	WorkflowID        string
	WorkflowAttemptID string
	WorkflowRevision  int64
	Mode              workflow.AssignmentGeneration
	Stage             workflow.StageID
	Role              workflow.Role
	Purpose           workflow.TurnPurpose
	ExpectedHeadSHA   string
	RetryOfTurnID     string
	ChangeProposalID  string
	Participant       AgentParticipant
	StageAssignment   StageAssignment
	Session           AgentSession
}

// AgentTurnPreparationCommit is the atomic turn allocation and execution-job result.
type AgentTurnPreparationCommit struct {
	Participant     AgentParticipant
	StageAssignment StageAssignment
	Session         AgentSession
	Turn            AgentTurn
	Job             Job
}

// ParticipantConfigurationHandoff is the durable outcome of acknowledging an immutable Participant binding conflict.
type ParticipantConfigurationHandoff struct {
	JobID             string
	WorkflowID        string
	WorkflowAttemptID string
	Role              workflow.Role
	WorkflowRevision  uint64
}

// AgentTurnPreparationFailureAcknowledgement is the durable retry or terminal outcome of one failed preparation attempt.
type AgentTurnPreparationFailureAcknowledgement struct {
	JobID             string
	WorkflowID        string
	WorkflowAttemptID string
	Role              workflow.Role
	RetryScheduled    bool
	WorkflowRevision  uint64
}

type agentTurnPreparationPayload struct {
	Mode            workflow.AssignmentGeneration `json:"mode"`
	Stage           workflow.StageID              `json:"stage"`
	Role            workflow.Role                 `json:"role"`
	Purpose         workflow.TurnPurpose          `json:"purpose"`
	ExpectedHeadSHA string                        `json:"expected_head_sha"`
	RetryOfTurnID   string                        `json:"retry_of_turn_id"`
	Revision        int64                         `json:"revision"`
}

// PrepareAgentTurn atomically establishes the Assignment and Session, allocates the Turn,
// enqueues its execution Job, and acknowledges the preparation Job.
func (store *Store) PrepareAgentTurn(ctx context.Context, lease JobLease, spec AgentTurnPreparationSpec) (AgentTurnPreparationCommit, error) {
	if !validUUID(lease.ID) || !validUUID(lease.LeaseToken) || !validUUID(lease.WorkflowID) || lease.Attempt <= 0 {
		return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnPreparationCommit{}, fmt.Errorf("begin agent turn preparation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAgentTurnPreparationWorkflow(ctx, tx, lease.WorkflowID); err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	job, err := lockPreparationJobTx(ctx, tx, lease)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	payload, err := decodeAgentTurnPreparationPayload(job.Payload)
	if err != nil || !store.validAgentTurnPreparationPayload(payload, job) {
		return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
	}
	participantPreparation, ok := spec.Stages[payload.Stage]
	if !ok {
		return AgentTurnPreparationCommit{}, fmt.Errorf("prepare Agent Turn: no preparation for Stage %q", payload.Stage)
	}
	if err := validateParticipantPreparation(payload.Role, participantPreparation); err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if len(participantPreparation.RuntimeContract) != 0 {
		binding := runtimeBinding(participantPreparation.Binding)
		if _, err := runtimeprofile.DecodeContract(participantPreparation.RuntimeContract, binding); err != nil {
			return AgentTurnPreparationCommit{}, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO runtime_profile_contracts (content_sha256, contract) VALUES ($1, $2) ON CONFLICT (content_sha256) DO NOTHING`, binding.ContentSHA256, participantPreparation.RuntimeContract); err != nil {
			return AgentTurnPreparationCommit{}, fmt.Errorf("persist Runtime Profile contract: %w", err)
		}
	}
	profile := participantPreparation.Profile
	changeProposalID, verifiedHead, err := store.lockPreparationWorkflowVerified(ctx, tx, job, payload, spec)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if verifiedHead != "" {
		payload.ExpectedHeadSHA = verifiedHead
	}
	redirected, err := store.fenceImplementationPreparationTx(ctx, tx, job, payload, profile.CommitSHA, spec.VerifiedImplementationAuthorization)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if redirected {
		if err = tx.Commit(ctx); err != nil {
			return AgentTurnPreparationCommit{}, err
		}
		return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
	}
	participant, stageAssignment, err := ensurePreparationParticipant(ctx, tx, job.ID, job.WorkflowID, payload, participantPreparation)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	session, err := ensurePreparationSession(ctx, tx, participant)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if session.Status == AgentSessionRetained {
		if _, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET status = CASE WHEN runtime_capabilities IS NULL THEN 'CREATING' ELSE 'ACTIVE' END,
    retained_at = NULL, updated_at = clock_timestamp()
WHERE id = $1 AND status = 'RETAINED'`, session.ID); err != nil {
			return AgentTurnPreparationCommit{}, fmt.Errorf("reactivate retained agent session: %w", err)
		}
		session.Status = AgentSessionCreating
		if len(session.RuntimeCapabilities) != 0 {
			session.Status = AgentSessionActive
		}
		session.RetainedAt = nil
	}
	preparation := AgentTurnPreparation{
		JobID: job.ID, WorkflowID: job.WorkflowID, WorkflowAttemptID: job.WorkflowAttemptID,
		WorkflowRevision: payload.Revision, Mode: payload.Mode, Stage: payload.Stage, Role: payload.Role,
		Purpose: payload.Purpose, ExpectedHeadSHA: payload.ExpectedHeadSHA, RetryOfTurnID: payload.RetryOfTurnID,
		ChangeProposalID: changeProposalID, Participant: participant, StageAssignment: stageAssignment,
		Session: session,
	}
	policy, ok := store.policies.Lookup(preparation.Role)
	if !ok {
		return AgentTurnPreparationCommit{}, errors.New("prepare Agent Turn: Role policy is unavailable")
	}
	profileConfig, err := validateAgentProfileSnapshot(profile, participantPreparation.ProfilePath, policy, preparation)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if session.ControlOwner != SessionControlAutomation || session.ControlRevision <= 0 ||
		(session.Status != AgentSessionCreating && session.Status != AgentSessionActive) {
		return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active)`, preparation.WorkflowID).Scan(&active); err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if active {
		return AgentTurnPreparationCommit{}, ErrAgentTurnActive
	}
	operationLineageID := ""
	if preparation.RetryOfTurnID != "" {
		var retrySession, retryStatus string
		var retryActive, recoverySettled bool
		err := tx.QueryRow(ctx, `
SELECT agent_session_id::text, status, active, recovery_settled_at IS NOT NULL,
       operation_lineage_id::text
FROM agent_turns WHERE id = $1 FOR UPDATE`, preparation.RetryOfTurnID).Scan(
			&retrySession, &retryStatus, &retryActive, &recoverySettled, &operationLineageID,
		)
		if err != nil || retrySession != session.ID || retryActive || !retryableTurnStatus(AgentTurnStatus(retryStatus), recoverySettled) {
			return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
		}
	}
	var recoveryUnsettled, mutationsUnsettled bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns
    WHERE workflow_id = $1 AND recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL
)`, preparation.WorkflowID).Scan(&recoveryUnsettled); err != nil {
		return AgentTurnPreparationCommit{}, fmt.Errorf("check Agent Turn preparation recovery barrier: %w", err)
	}
	if recoveryUnsettled {
		return AgentTurnPreparationCommit{}, ErrAgentTurnRecoveryUnsettled
	}
	if err := tx.QueryRow(ctx, unsettledMutationsForSessionSQL, session.ID).Scan(&mutationsUnsettled); err != nil {
		return AgentTurnPreparationCommit{}, fmt.Errorf("check Agent Turn preparation mutations: %w", err)
	}
	if mutationsUnsettled {
		return AgentTurnPreparationCommit{}, ErrAgentTurnMutationsUnsettled
	}
	reviewStart, err := consumeReviewAdmissionTx(ctx, tx, job, payload, preparation.ExpectedHeadSHA, spec.ReviewAdmission)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	turnID, err := randomUUID()
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if operationLineageID == "" {
		operationLineageID = turnID
	}
	turnNumber := session.NextTurnNumber
	executionEpoch := session.NextExecutionEpoch
	if turnNumber <= 0 || executionEpoch <= 0 {
		return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
	}
	turnConfiguration := participantPreparation.TurnConfiguration
	if len(turnConfiguration) == 0 {
		turnConfiguration = json.RawMessage(`{}`)
	}
	if payload.Role == workflow.RoleDeveloper {
		var repair json.RawMessage
		err := tx.QueryRow(ctx, `SELECT jsonb_build_object('evidence',evidence,'repair_usage',attempt.ci_repair_usage,'limit',3)
 FROM review_ci_decisions d JOIN workflow_attempts attempt ON attempt.id=d.workflow_attempt_id
 WHERE d.workflow_attempt_id=$1 AND d.decision='repair' ORDER BY d.workflow_revision DESC LIMIT 1`, job.WorkflowAttemptID).Scan(&repair)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return AgentTurnPreparationCommit{}, err
		}
		if len(repair) > 0 {
			var configuration map[string]json.RawMessage
			if json.Unmarshal(turnConfiguration, &configuration) != nil || configuration == nil {
				return AgentTurnPreparationCommit{}, errors.New("invalid turn configuration")
			}
			configuration["ci_repair"] = repair
			turnConfiguration, _ = json.Marshal(configuration)
		}
	}
	if len(reviewStart) > 0 {
		var configuration map[string]json.RawMessage
		if json.Unmarshal(turnConfiguration, &configuration) != nil || configuration == nil {
			return AgentTurnPreparationCommit{}, errors.New("invalid turn configuration")
		}
		configuration["review_start"] = reviewStart
		turnConfiguration, _ = json.Marshal(configuration)
	}
	if err = consumeImplementationTx(ctx, tx, job.WorkflowID, turnID, payload.Stage); err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	turnConfiguration, err = prepareCollaborationTx(ctx, tx, job.WorkflowID, participant.ID, turnID, job.WorkflowAttemptID+":"+string(payload.Stage), turnConfiguration)
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if _, err = tx.Exec(ctx, `UPDATE workflows SET clarification_waiting=FALSE WHERE id=$1`, job.WorkflowID); err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	turnConfiguration, err = canonicalJSON(turnConfiguration)
	if err != nil || turnConfiguration[0] != '{' {
		return AgentTurnPreparationCommit{}, errors.New("prepare Agent Turn: invalid turn configuration snapshot")
	}
	turn := AgentTurn{
		AgentTurnSpec: AgentTurnSpec{
			AgentSessionID: session.ID, WorkflowAttemptID: preparation.WorkflowAttemptID,
			RetryOfTurnID: preparation.RetryOfTurnID, Stage: preparation.Stage, Purpose: preparation.Purpose,
			ChangeProposalID: preparation.ChangeProposalID, ExpectedHeadSHA: preparation.ExpectedHeadSHA,
			ControlRevision: session.ControlRevision, AgentProfileCommitSHA: profile.CommitSHA,
			AgentProfileContentSHA256: append([]byte(nil), profile.ContentSHA256...), AgentProfileConfig: profileConfig,
			TurnConfiguration: turnConfiguration,
		},
		ID: turnID, AgentParticipantID: participant.ID, TurnNumber: turnNumber,
		operationLineageID: operationLineageID,
		ExecutionEpoch:     executionEpoch, Status: AgentTurnQueued,
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO agent_turns (
	    id, workflow_id, preparation_job_id, agent_session_id, workflow_attempt_id,
	    turn_number, execution_epoch, retry_of_turn_id, operation_lineage_id, status, active, control_revision,
	    agent_profile_commit_sha, agent_profile_content_sha256, agent_profile_config, turn_configuration,
	    stage_id, purpose, change_proposal_id, expected_head_sha, result_route
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'QUEUED', TRUE, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
RETURNING created_at`, turn.ID, preparation.WorkflowID, job.ID, session.ID,
		preparation.WorkflowAttemptID, turn.TurnNumber, turn.ExecutionEpoch,
		nullableString(turn.RetryOfTurnID), turn.operationLineageID, turn.ControlRevision, turn.AgentProfileCommitSHA,
		turn.AgentProfileContentSHA256, turn.AgentProfileConfig, turn.TurnConfiguration, turn.Stage, turn.Purpose,
		nullableString(turn.ChangeProposalID), nullableString(turn.ExpectedHeadSHA),
		// Every Turn admitted by the legacy Workflow path delivers its live
		// result to the legacy consumer; the route is fixed at admission.
		LegacyAgentTurnResultRoute).Scan(&turn.CreatedAt); err != nil {
		return AgentTurnPreparationCommit{}, fmt.Errorf("insert prepared Agent Turn: %w", err)
	}
	if payload.Role == workflow.RoleDeveloper && bytes.Contains(turnConfiguration, []byte(`"ci_repair"`)) {
		if err := enqueueReviewPresentationTx(ctx, tx, job.WorkflowID, job.WorkflowAttemptID); err != nil {
			return AgentTurnPreparationCommit{}, err
		}
	}
	if payload.Role == workflow.RoleReviewer {
		if _, err := tx.Exec(ctx, `UPDATE review_admission_requests SET status='ADMITTED',admitted_turn_id=$2,updated_at=clock_timestamp() WHERE id=$1`, spec.ReviewAdmission.ID, turn.ID); err != nil {
			return AgentTurnPreparationCommit{}, err
		}
		if err := enqueueReviewPresentationTx(ctx, tx, job.WorkflowID, job.WorkflowAttemptID); err != nil {
			return AgentTurnPreparationCommit{}, err
		}
	}
	result, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET next_turn_number = next_turn_number + 1, next_execution_epoch = next_execution_epoch + 1,
    updated_at = clock_timestamp()
WHERE id = $1 AND control_owner = 'AUTOMATION' AND control_revision = $2
  AND status IN ('CREATING', 'ACTIVE')`, session.ID, session.ControlRevision)
	if err != nil || result.RowsAffected() != 1 {
		return AgentTurnPreparationCommit{}, ErrAgentTurnPreparationFenceLost
	}
	executionPayload, err := json.Marshal(map[string]any{
		"agent_turn_id": turn.ID, "agent_session_id": session.ID,
		"execution_epoch": turn.ExecutionEpoch, "control_revision": turn.ControlRevision,
	})
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	executionJobID, err := insertJobTx(ctx, tx, jobInsert{
		queue: AgentTurnQueue, kind: RunAgentTurnJobKind, payload: executionPayload,
		maxAttempts: 1, idempotencyKey: "run-agent-turn:" + turn.ID,
		scope: jobInsertScope{
			workflowID: preparation.WorkflowID, workflowAttemptID: preparation.WorkflowAttemptID,
			agentParticipantID: participant.ID, agentSessionID: session.ID,
			agentTurnID: turn.ID, executionEpoch: turn.ExecutionEpoch,
		},
	})
	if err != nil {
		return AgentTurnPreparationCommit{}, fmt.Errorf("enqueue prepared Agent Turn: %w", err)
	}
	if spec.VerifiedHeadSHA != "" {
		if err := store.enqueueVerifiedPreparationLabelsTx(ctx, tx, job, payload); err != nil {
			return AgentTurnPreparationCommit{}, err
		}
	}
	jobResult, err := json.Marshal(map[string]any{
		"agent_participant_id": participant.ID, "agent_session_id": session.ID,
		"agent_turn_id": turnID, "execution_job_id": executionJobID, "execution_epoch": executionEpoch,
	})
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if err := completeAcknowledgementJobTx(ctx, tx, job, jobResult, ErrAgentTurnPreparationFenceLost); err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	executionJob, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1`, executionJobID))
	if err != nil {
		return AgentTurnPreparationCommit{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnPreparationCommit{}, fmt.Errorf("commit agent turn preparation: %w", err)
	}
	session.NextTurnNumber++
	session.NextExecutionEpoch++
	return AgentTurnPreparationCommit{
		Participant: participant, StageAssignment: stageAssignment,
		Session: session, Turn: turn, Job: executionJob,
	}, nil
}

// AcknowledgeParticipantConfigurationConflict revalidates immutable binding drift and atomically creates a Human Handoff.
func (store *Store) AcknowledgeParticipantConfigurationConflict(ctx context.Context, lease JobLease, spec AgentTurnPreparationSpec) (ParticipantConfigurationHandoff, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ParticipantConfigurationHandoff{}, fmt.Errorf("begin Participant configuration conflict acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAgentTurnPreparationWorkflow(ctx, tx, lease.WorkflowID); err != nil {
		return ParticipantConfigurationHandoff{}, err
	}

	job, err := lockFencedWorkflowJob(ctx, tx, lease, PrepareAgentTurnJobKind, ErrAgentTurnPreparationFenceLost)
	if err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	payload, err := decodeAgentTurnPreparationPayload(job.Payload)
	if err != nil || !store.validAgentTurnPreparationPayload(payload, job) {
		return ParticipantConfigurationHandoff{}, ErrAgentTurnPreparationFenceLost
	}
	preparation, ok := spec.Stages[payload.Stage]
	if !ok {
		return ParticipantConfigurationHandoff{}, ErrAgentTurnPreparationFenceLost
	}
	if err := validateParticipantPreparation(payload.Role, preparation); err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	if _, err := store.lockPreparationWorkflow(ctx, tx, job, payload); err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	conflict, err := revalidateParticipantConfigurationConflict(ctx, tx, job, payload, preparation)
	if err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	if !conflict {
		return ParticipantConfigurationHandoff{}, ErrAgentTurnPreparationFenceLost
	}

	snapshot, err := rehydrateWorkflow(ctx, tx, job.WorkflowID)
	if err != nil {
		return ParticipantConfigurationHandoff{}, fmt.Errorf("rehydrate Participant configuration conflict Workflow: %w", err)
	}
	decision := store.reducer.Reduce(snapshot, workflow.AssignmentConfigurationConflictEvent{
		EventMetadata: workflow.EventMetadata{
			ID: job.ID, ObservedAt: job.CreatedAt, WorkItem: snapshot.WorkItem,
			ExpectedRevision: uint64(payload.Revision),
		},
		Role: payload.Role,
	})
	if err := validateWorkflowDecision(snapshot, decision); err != nil || decision.Disposition != workflow.DispositionApplied || decision.Reason != workflow.ReasonAssignmentConfigurationConflict {
		return ParticipantConfigurationHandoff{}, ErrAgentTurnPreparationFenceLost
	}
	normalizedEventID, settlementID, err := readWorkflowJobActionProvenance(ctx, tx, job.ID)
	if err != nil {
		return ParticipantConfigurationHandoff{}, ErrAgentTurnPreparationFenceLost
	}
	actionNamespace := "prepare-agent-turn:" + job.ID
	if err := persistAppliedDecisionWithProvenance(ctx, tx, normalizedEventID, settlementID, job.WorkflowID, snapshot, decision, actionNamespace); err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	jobResult, err := json.Marshal(map[string]any{
		"reason": decision.Reason, "revision": decision.Snapshot.Revision,
	})
	if err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	if err := completeAcknowledgementJobTx(ctx, tx, job, jobResult, ErrAgentTurnPreparationFenceLost); err != nil {
		return ParticipantConfigurationHandoff{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ParticipantConfigurationHandoff{}, fmt.Errorf("commit Participant configuration conflict acknowledgement: %w", err)
	}
	return ParticipantConfigurationHandoff{
		JobID: job.ID, WorkflowID: job.WorkflowID, WorkflowAttemptID: job.WorkflowAttemptID,
		Role: payload.Role, WorkflowRevision: decision.Snapshot.Revision,
	}, nil
}

// AcknowledgeAgentTurnPreparationFailure records a failed preparation attempt and either retries it or creates a Human Handoff atomically.
func (store *Store) AcknowledgeAgentTurnPreparationFailure(ctx context.Context, lease JobLease, cause error, retryable bool, retryDelay time.Duration) (AgentTurnPreparationFailureAcknowledgement, error) {
	if cause == nil || strings.TrimSpace(cause.Error()) == "" {
		return AgentTurnPreparationFailureAcknowledgement{}, errors.New("acknowledge Agent Turn preparation failure: cause is empty")
	}
	if retryDelay < 0 || retryDelay > maximumJobDelay {
		return AgentTurnPreparationFailureAcknowledgement{}, fmt.Errorf("acknowledge Agent Turn preparation failure: retry delay must be between zero and %s", maximumJobDelay)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnPreparationFailureAcknowledgement{}, fmt.Errorf("begin Agent Turn preparation failure acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAgentTurnPreparationWorkflow(ctx, tx, lease.WorkflowID); err != nil {
		return AgentTurnPreparationFailureAcknowledgement{}, err
	}

	job, err := lockFencedWorkflowJob(ctx, tx, lease, PrepareAgentTurnJobKind, ErrAgentTurnPreparationFenceLost)
	if err != nil {
		return AgentTurnPreparationFailureAcknowledgement{}, err
	}
	payload, err := decodeAgentTurnPreparationPayload(job.Payload)
	if err != nil || !store.validAgentTurnPreparationPayload(payload, job) {
		return AgentTurnPreparationFailureAcknowledgement{}, ErrAgentTurnPreparationFenceLost
	}
	eventRevision := payload.Revision
	if _, err := store.lockPreparationWorkflow(ctx, tx, job, payload); err != nil {
		if !errors.Is(err, ErrAgentTurnPreparationFenceLost) {
			return AgentTurnPreparationFailureAcknowledgement{}, err
		}
		// A synchronization (or another applied transition) may have superseded
		// the observation while it was in flight. Re-stage superseded-but-valid
		// observations against current state instead of stranding the job.
		// Supersession is decided from the durable fences, not only the error
		// sentinel: a retryable external failure (such as a transient GitHub
		// verification error) racing with a committed transition must also be
		// discarded and reconciled again through bounded recovery.
		if !retryable && !isSupersededPreparationObservation(cause) {
			return AgentTurnPreparationFailureAcknowledgement{}, err
		}
		refreshed, currentRevision, ok, refreshErr := store.refreshSupersededPreparationTx(ctx, tx, job, payload)
		if refreshErr != nil {
			return AgentTurnPreparationFailureAcknowledgement{}, refreshErr
		}
		if !ok {
			return AgentTurnPreparationFailureAcknowledgement{}, err
		}
		payload = refreshed
		eventRevision = currentRevision
		retryable = true
	}
	retryScheduled := retryable && job.AttemptCount < job.MaxAttempts
	attemptResult, err := tx.Exec(ctx, `
UPDATE job_attempts
SET status = 'FAILED', finished_at = clock_timestamp(), retryable = $4, last_error = $5
WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, retryable, cause.Error())
	if err != nil || attemptResult.RowsAffected() != 1 {
		return AgentTurnPreparationFailureAcknowledgement{}, ErrAgentTurnPreparationFenceLost
	}
	jobResult, err := tx.Exec(ctx, `
UPDATE jobs
SET status = CASE WHEN $4 THEN 'AVAILABLE' ELSE 'FAILED' END,
    available_at = CASE WHEN $4 THEN clock_timestamp() + $5 * interval '1 microsecond' ELSE available_at END,
    lease_owner = NULL, lease_token = NULL, leased_at = NULL, lease_expires_at = NULL,
    heartbeat_at = NULL, updated_at = clock_timestamp(),
    completed_at = CASE WHEN $4 THEN NULL ELSE clock_timestamp() END,
    last_error = $6
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, retryScheduled, retryDelay.Microseconds(), cause.Error())
	if err != nil || jobResult.RowsAffected() != 1 {
		return AgentTurnPreparationFailureAcknowledgement{}, ErrAgentTurnPreparationFenceLost
	}

	acknowledgement := AgentTurnPreparationFailureAcknowledgement{
		JobID: job.ID, WorkflowID: job.WorkflowID, WorkflowAttemptID: job.WorkflowAttemptID,
		Role: payload.Role, RetryScheduled: retryScheduled, WorkflowRevision: uint64(payload.Revision),
	}
	if !retryScheduled {
		snapshot, err := rehydrateWorkflow(ctx, tx, job.WorkflowID)
		if err != nil {
			return AgentTurnPreparationFailureAcknowledgement{}, fmt.Errorf("rehydrate Agent Turn preparation failure Workflow: %w", err)
		}
		var assignmentsExist bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_participants
    WHERE workflow_id = $1 AND status <> 'SUPERSEDED' AND state_deleted_at IS NULL
)`, job.WorkflowID).Scan(&assignmentsExist); err != nil {
			return AgentTurnPreparationFailureAcknowledgement{}, fmt.Errorf("inspect preparation Assignments: %w", err)
		}
		decision := store.reducer.Reduce(snapshot, workflow.AgentTurnPreparationFailedEvent{
			EventMetadata: workflow.EventMetadata{
				ID: job.ID, ObservedAt: job.CreatedAt, WorkItem: snapshot.WorkItem,
				ExpectedRevision: uint64(eventRevision),
			},
			Role: payload.Role, Diagnostic: cause.Error(), AssignmentsExist: assignmentsExist,
		})
		if err := validateWorkflowDecision(snapshot, decision); err != nil || decision.Disposition != workflow.DispositionApplied || decision.Reason != workflow.ReasonAgentTurnPreparationFailed {
			return AgentTurnPreparationFailureAcknowledgement{}, ErrAgentTurnPreparationFenceLost
		}
		normalizedEventID, settlementID, err := readWorkflowJobActionProvenance(ctx, tx, job.ID)
		if err != nil {
			return AgentTurnPreparationFailureAcknowledgement{}, ErrAgentTurnPreparationFenceLost
		}
		if err := persistAppliedDecisionWithProvenance(ctx, tx, normalizedEventID, settlementID, job.WorkflowID, snapshot, decision, "prepare-agent-turn:"+job.ID); err != nil {
			return AgentTurnPreparationFailureAcknowledgement{}, err
		}
		acknowledgement.WorkflowRevision = decision.Snapshot.Revision
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnPreparationFailureAcknowledgement{}, fmt.Errorf("commit Agent Turn preparation failure acknowledgement: %w", err)
	}
	return acknowledgement, nil
}

// GetActiveChangeProposal returns the durable current Change Proposal for
// authoritative GitHub verification, or nil when the Workflow has no Change
// Proposal yet (initial development). It performs no locking; the caller must
// re-verify association and head transactionally before Turn creation.
func (store *Store) GetActiveChangeProposal(ctx context.Context, workflowID string) (*ActiveChangeProposal, error) {
	if !validUUID(workflowID) {
		return nil, ErrAgentTurnPreparationFenceLost
	}
	var proposal ActiveChangeProposal
	err := store.pool.QueryRow(ctx, `
SELECT pull_request_id, pull_request_number, repository_id, repository_owner,
       repository_name, head_ref, head_sha, base_ref, base_sha
FROM change_proposals WHERE workflow_id = $1 AND active`, workflowID).Scan(
		&proposal.PullRequestID, &proposal.PullRequestNumber, &proposal.RepositoryID,
		&proposal.RepositoryOwner, &proposal.RepositoryName, &proposal.HeadRef,
		&proposal.HeadSHA, &proposal.BaseRef, &proposal.BaseSHA)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get active Change Proposal: %w", err)
	}
	return &proposal, nil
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

// ListAgentParticipants returns every Participant generation for a Workflow.
func (store *Store) ListAgentParticipants(ctx context.Context, workflowID string) ([]AgentParticipant, error) {
	if !validUUID(workflowID) {
		return nil, ErrAgentParticipantNotFound
	}
	rows, err := store.pool.Query(ctx, agentParticipantSelect+` WHERE workflow_id = $1 ORDER BY generation, agent_profile_name`, workflowID)
	if err != nil {
		return nil, fmt.Errorf("list Agent Participants: %w", err)
	}
	defer rows.Close()
	var participants []AgentParticipant
	for rows.Next() {
		participant, err := scanAgentParticipant(rows)
		if err != nil {
			return nil, fmt.Errorf("scan Agent Participant: %w", err)
		}
		participants = append(participants, participant)
	}
	return participants, rows.Err()
}

// ListStageAssignments returns immutable Stage bindings for a Workflow.
func (store *Store) ListStageAssignments(ctx context.Context, workflowID string) ([]StageAssignment, error) {
	if !validUUID(workflowID) {
		return nil, ErrAgentParticipantNotFound
	}
	rows, err := store.pool.Query(ctx, `
SELECT workflow_id::text, assignment_generation, stage_id, role,
       agent_participant_id::text, created_at
FROM stage_assignments WHERE workflow_id = $1
ORDER BY assignment_generation, stage_id`, workflowID)
	if err != nil {
		return nil, fmt.Errorf("list Stage Assignments: %w", err)
	}
	defer rows.Close()
	var assignments []StageAssignment
	for rows.Next() {
		var assignment StageAssignment
		if err := rows.Scan(&assignment.WorkflowID, &assignment.AssignmentGeneration,
			&assignment.Stage, &assignment.Role, &assignment.AgentParticipantID,
			&assignment.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan Stage Assignment: %w", err)
		}
		assignments = append(assignments, assignment)
	}
	return assignments, rows.Err()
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

// GetAgentSessionForParticipant returns the continuation-capable Session for a Participant.
func (store *Store) GetAgentSessionForParticipant(ctx context.Context, participantID string) (AgentSession, error) {
	if !validUUID(participantID) {
		return AgentSession{}, ErrAgentSessionNotFound
	}
	session, err := scanAgentSession(store.pool.QueryRow(ctx, agentSessionSelect+`
	 WHERE agent_participant_id = $1 AND status IN ('CREATING', 'ACTIVE', 'RETAINED')`, participantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentSession{}, ErrAgentSessionNotFound
	}
	if err != nil {
		return AgentSession{}, fmt.Errorf("get current Agent Session: %w", err)
	}
	return session, nil
}

// TransferAgentSessionControl compare-and-sets session authority and advances its revision once.
// controllerID identifies the Control Owner, including a human, not the Orchestrator process.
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
	var workflowID, assignmentID string
	var participantRole workflow.Role
	if err := tx.QueryRow(ctx, `
SELECT assignment.workflow_id::text, assignment.id::text, assignment.role
FROM agent_sessions AS session
JOIN agent_participants AS assignment ON assignment.id = session.agent_participant_id
WHERE session.id = $1`, sessionID).Scan(&workflowID, &assignmentID, &participantRole); err != nil {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	var lockedWorkflowID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM workflows WHERE id = $1 FOR UPDATE`, workflowID).Scan(&lockedWorkflowID); err != nil {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	var assignmentStatus AgentParticipantStatus
	if err := tx.QueryRow(ctx, `SELECT status FROM agent_participants WHERE id = $1 AND workflow_id = $2 FOR UPDATE`, assignmentID, workflowID).Scan(&assignmentStatus); err != nil ||
		assignmentStatus != AgentParticipantActive && assignmentStatus != AgentParticipantWaitingForHuman {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1 AND agent_participant_id = $2 FOR UPDATE`, sessionID, assignmentID))
	if err != nil || session.ControlRevision != expectedRevision ||
		session.Status != AgentSessionActive && session.Status != AgentSessionRetained {
		return AgentSession{}, ErrAgentSessionControlFenceLost
	}
	if session.HumanPromptToken != "" {
		return AgentSession{}, existingHumanPromptAdmissionError(ctx, tx, sessionID)
	}
	if owner == SessionControlHuman {
		policy, ok := store.policies.Lookup(participantRole)
		if !ok || !policy.AllowHumanSessionControl {
			return AgentSession{}, ErrAgentSessionControlFenceLost
		}
		var alreadyControlled bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_sessions
    WHERE workflow_id = $1 AND id <> $2 AND control_owner = 'HUMAN'
      AND status IN ('ACTIVE', 'RETAINED')
)`, workflowID, sessionID).Scan(&alreadyControlled); err != nil {
			return AgentSession{}, err
		}
		if alreadyControlled {
			return AgentSession{}, ErrHumanSessionControlActive
		}
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active)`, workflowID).Scan(&active); err != nil {
		return AgentSession{}, err
	}
	if active {
		return AgentSession{}, ErrAgentTurnActive
	}
	var priorIntentPending bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM jobs WHERE workflow_id = $1
    AND kind = 'REVALIDATE_TERMINAL_INTENT' AND status IN ('AVAILABLE', 'LEASED'))`,
		workflowID).Scan(&priorIntentPending); err != nil {
		return AgentSession{}, err
	}
	if priorIntentPending {
		return AgentSession{}, ErrAgentTurnRecoveryUnsettled
	}
	var recoveryUnsettled, mutationsUnsettled bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns
    WHERE agent_session_id = $1 AND recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL
)`, sessionID).Scan(&recoveryUnsettled); err != nil {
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
	if owner == SessionControlHuman {
		if err := cancelReviewAdmissionForHumanControlTx(ctx, tx, workflowID); err != nil {
			return AgentSession{}, err
		}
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
	workflowID, _, session, err := lockHumanPromptSession(ctx, tx, sessionID)
	if err != nil || session.ControlOwner != SessionControlHuman || session.ControlRevision != expectedRevision ||
		session.Status != AgentSessionActive && session.Status != AgentSessionRetained {
		return HumanPromptLease{}, ErrAgentSessionControlFenceLost
	}
	if session.RuntimeSessionID == "" || session.RuntimeSessionID != runtimeSessionID {
		return HumanPromptLease{}, ErrAgentSessionRuntimeConflict
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active)`, workflowID).Scan(&active); err != nil {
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
	workflowID, _, session, err := lockHumanPromptSession(ctx, tx, lease.AgentSessionID)
	if err != nil || session.ControlOwner != SessionControlHuman || session.ControlRevision != lease.ControlRevision ||
		session.RuntimeSessionID != lease.RuntimeSessionID || session.HumanPromptToken != lease.Token ||
		session.Status != AgentSessionActive && session.Status != AgentSessionRetained {
		return ErrHumanPromptLeaseLost
	}
	var leaseLive, active bool
	if err := tx.QueryRow(ctx, `SELECT human_prompt_lease_expires_at > clock_timestamp() FROM agent_sessions WHERE id = $1`, lease.AgentSessionID).Scan(&leaseLive); err != nil {
		return fmt.Errorf("check human prompt lease heartbeat fence: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active)`, workflowID).Scan(&active); err != nil {
		return fmt.Errorf("check active Agent Turn during human prompt heartbeat: %w", err)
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

func lockHumanPromptSession(ctx context.Context, tx pgx.Tx, sessionID string) (string, string, AgentSession, error) {
	var workflowID, assignmentID, lockedWorkflowID, lockedAssignmentID string
	if err := tx.QueryRow(ctx, `
SELECT assignment.workflow_id::text, assignment.id::text
FROM agent_sessions AS session
JOIN agent_participants AS assignment ON assignment.id = session.agent_participant_id
WHERE session.id = $1`, sessionID).Scan(&workflowID, &assignmentID); err != nil {
		return "", "", AgentSession{}, err
	}
	if err := tx.QueryRow(ctx, `SELECT id::text FROM workflows WHERE id = $1 FOR UPDATE`, workflowID).Scan(&lockedWorkflowID); err != nil {
		return "", "", AgentSession{}, err
	}
	if err := tx.QueryRow(ctx, `SELECT id::text FROM agent_participants WHERE id = $1 AND workflow_id = $2 FOR UPDATE`, assignmentID, workflowID).Scan(&lockedAssignmentID); err != nil {
		return "", "", AgentSession{}, err
	}
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1 AND agent_participant_id = $2 FOR UPDATE`, sessionID, assignmentID))
	return workflowID, assignmentID, session, err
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

func validateParticipantPreparation(role workflow.Role, preparation ParticipantPreparation) error {
	binding := preparation.Binding
	if strings.TrimSpace(binding.AgentProfileName) == "" || strings.TrimSpace(binding.RuntimeProfileName) == "" ||
		strings.TrimSpace(binding.RuntimeProfileVersion) == "" || !validRuntimeProfileContentSHA256(binding.RuntimeProfileContentSHA256) ||
		strings.TrimSpace(binding.RuntimeImageDigest) == "" || strings.TrimSpace(preparation.ProfilePath) == "" {
		return fmt.Errorf("prepare Agent Turn: %s Participant binding is incomplete", role)
	}
	return nil
}

func decodeAgentTurnPreparationPayload(value json.RawMessage) (agentTurnPreparationPayload, error) {
	var payload agentTurnPreparationPayload
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return agentTurnPreparationPayload{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return agentTurnPreparationPayload{}, errors.New("preparation payload has trailing content")
	}
	return payload, nil
}

func (store *Store) validAgentTurnPreparationPayload(payload agentTurnPreparationPayload, job Job) bool {
	if job.WorkflowID == "" || job.WorkflowAttemptID == "" || job.AgentParticipantID != "" ||
		job.AgentSessionID != "" || job.AgentTurnID != "" || job.ExecutionEpoch != 0 || payload.Revision <= 0 {
		return false
	}
	if payload.Mode != workflow.AssignmentGenerationCurrent && payload.Mode != workflow.AssignmentGenerationRetained && payload.Mode != workflow.AssignmentGenerationNew {
		return false
	}
	if _, ok := store.reducer.Definition().Stage(payload.Stage); !ok {
		return false
	}
	if !store.policies.Contains(payload.Role) {
		return false
	}
	switch payload.Purpose {
	case workflow.TurnPurposeCIRepair, workflow.TurnPurposeInitialPlanning, workflow.TurnPurposeInitialDevelopment, workflow.TurnPurposeReview,
		workflow.TurnPurposeRequestedChanges, workflow.TurnPurposeRetry,
		workflow.TurnPurposeSynchronization, workflow.TurnPurposeReactivation:
	default:
		return false
	}
	return (payload.RetryOfTurnID == "") == (payload.Purpose != workflow.TurnPurposeRetry) &&
		(payload.RetryOfTurnID == "" || validUUID(payload.RetryOfTurnID))
}

func (store *Store) lockPreparationWorkflow(ctx context.Context, tx pgx.Tx, job Job, payload agentTurnPreparationPayload) (string, error) {
	var status, assignmentStatus, runtimeState string
	var revision int64
	if err := tx.QueryRow(ctx, `
SELECT status, state_revision, desired_assignment_status, desired_runtime_state
FROM workflows WHERE id = $1 FOR UPDATE`, job.WorkflowID).Scan(&status, &revision, &assignmentStatus, &runtimeState); err != nil ||
		revision != payload.Revision || !workflowAllowsTurns(status) || assignmentStatus != "ACTIVE" || runtimeState != "ACTIVE" {
		return "", ErrAgentTurnPreparationFenceLost
	}
	definition := store.reducer.Definition()
	stage, ok := definition.Stage(payload.Stage)
	if !ok || string(stage.State) != status || stage.Role != payload.Role || !definition.AcceptsPurpose(payload.Stage, payload.Purpose) {
		return "", ErrAgentTurnPreparationFenceLost
	}
	var active bool
	var currentStage workflow.StageID
	if err := tx.QueryRow(ctx, `SELECT active, current_stage FROM workflow_attempts WHERE id = $1 AND workflow_id = $2 FOR UPDATE`, job.WorkflowAttemptID, job.WorkflowID).Scan(&active, &currentStage); err != nil || !active || currentStage != payload.Stage {
		return "", ErrAgentTurnPreparationFenceLost
	}
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active
)`, job.WorkflowID).Scan(&active); err != nil || active {
		return "", ErrAgentTurnPreparationFenceLost
	}
	var proposalID, headSHA string
	err := tx.QueryRow(ctx, `SELECT id::text, head_sha FROM change_proposals WHERE workflow_id = $1 AND active FOR UPDATE`, job.WorkflowID).Scan(&proposalID, &headSHA)
	if errors.Is(err, pgx.ErrNoRows) {
		policy, knownRole := store.policies.Lookup(payload.Role)
		if payload.ExpectedHeadSHA != "" || !knownRole || policy.RequiresChangeProposal {
			return "", ErrAgentTurnPreparationFenceLost
		}
		return "", nil
	}
	if err != nil || payload.ExpectedHeadSHA == "" || payload.ExpectedHeadSHA != headSHA {
		return "", ErrAgentTurnPreparationFenceLost
	}
	return proposalID, nil
}

// lockPreparationWorkflowVerified applies authoritative GitHub verification
// before Turn creation. Without verification it preserves the strict
// expected-head fence. With verification it repairs a stale stored head
// transactionally and scopes the Turn to the verified head, discards a stale
// job payload when durable state already advanced to the verified head, and
// requests a fresh observation (retryable) when the verification itself is
// stale. Association changes remain fenced as permanent preparation loss,
// which the worker escalates to a Human Handoff without creating a Turn.
func (store *Store) lockPreparationWorkflowVerified(ctx context.Context, tx pgx.Tx, job Job, payload agentTurnPreparationPayload, spec AgentTurnPreparationSpec) (string, string, error) {
	if spec.VerifiedHeadSHA == "" {
		proposalID, err := store.lockPreparationWorkflow(ctx, tx, job, payload)
		return proposalID, "", err
	}
	if !validVerifiedHeadSHA(spec.VerifiedHeadSHA) || spec.VerifiedPRID <= 0 || spec.VerifiedPRNumber <= 0 {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	var status, assignmentStatus, runtimeState string
	var revision int64
	if err := tx.QueryRow(ctx, `
SELECT status, state_revision, desired_assignment_status, desired_runtime_state
FROM workflows WHERE id = $1 FOR UPDATE`, job.WorkflowID).Scan(&status, &revision, &assignmentStatus, &runtimeState); err != nil ||
		revision != payload.Revision || !workflowAllowsTurns(status) || assignmentStatus != "ACTIVE" || runtimeState != "ACTIVE" {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	definition := store.reducer.Definition()
	stage, ok := definition.Stage(payload.Stage)
	if !ok || string(stage.State) != status || stage.Role != payload.Role || !definition.AcceptsPurpose(payload.Stage, payload.Purpose) {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	var active bool
	var currentStage workflow.StageID
	if err := tx.QueryRow(ctx, `SELECT active, current_stage FROM workflow_attempts WHERE id = $1 AND workflow_id = $2 FOR UPDATE`, job.WorkflowAttemptID, job.WorkflowID).Scan(&active, &currentStage); err != nil || !active || currentStage != payload.Stage {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active
)`, job.WorkflowID).Scan(&active); err != nil || active {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	var proposalID, storedHead string
	var storedPRID, storedPRNumber int64
	err := tx.QueryRow(ctx, `SELECT id::text, head_sha, pull_request_id, pull_request_number FROM change_proposals WHERE workflow_id = $1 AND active FOR UPDATE`, job.WorkflowID).Scan(&proposalID, &storedHead, &storedPRID, &storedPRNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	if err != nil {
		return "", "", err
	}
	if storedPRID != spec.VerifiedPRID || storedPRNumber != spec.VerifiedPRNumber {
		return "", "", ErrAgentTurnPreparationFenceLost
	}
	switch {
	case storedHead == payload.ExpectedHeadSHA && storedHead == spec.VerifiedHeadSHA:
		return proposalID, "", nil
	case storedHead == payload.ExpectedHeadSHA && storedHead != spec.VerifiedHeadSHA:
		if _, err := tx.Exec(ctx, `UPDATE change_proposals SET head_sha = $2, ready_for_sha = NULL, updated_at = clock_timestamp() WHERE id = $1`, proposalID, spec.VerifiedHeadSHA); err != nil {
			return "", "", fmt.Errorf("repair verified Change Proposal head: %w", err)
		}
		return proposalID, spec.VerifiedHeadSHA, nil
	case storedHead != payload.ExpectedHeadSHA && storedHead == spec.VerifiedHeadSHA:
		return proposalID, spec.VerifiedHeadSHA, nil
	default:
		return "", "", ErrAgentTurnPreparationVerificationStale
	}
}

// enqueueVerifiedPreparationLabelsTx publishes the visible active-state labels
// once authoritative verification has succeeded and the Turn is allocated.
// Activations with an existing Change Proposal defer their state labels at
// trigger time (keeping the handoff/ready labels while verification is
// pending, retrying, or about to fail), so this is the first moment the
// orchestrator may advertise Developer/Reviewer activity. The job converges
// current Workflow state like any label reconciliation and consumes the run
// marker; handoff decisions carry their own label actions when verification
// never succeeds. Only verified preparations enqueue it, so initial
// development and existing unverified callers keep their trigger-time labels.
func (store *Store) enqueueVerifiedPreparationLabelsTx(ctx context.Context, tx pgx.Tx, job Job, payload agentTurnPreparationPayload) error {
	stage, ok := store.reducer.Definition().Stage(payload.Stage)
	if !ok {
		return ErrAgentTurnPreparationFenceLost
	}
	labelPayload, err := json.Marshal(map[string]any{
		"state": string(stage.State), "ready_for_sha": "", "consume_run": true, "revision": payload.Revision,
	})
	if err != nil {
		return fmt.Errorf("encode verified preparation labels: %w", err)
	}
	if _, err := insertJobTx(ctx, tx, jobInsert{
		queue: WorkflowActionQueue, kind: ReconcileGitHubLabelsJobKind, payload: labelPayload,
		maxAttempts: 3, idempotencyKey: "prepare-agent-turn:" + job.ID + ":reconcile-github-labels",
		scope: jobInsertScope{workflowID: job.WorkflowID, workflowAttemptID: job.WorkflowAttemptID},
	}); err != nil {
		return fmt.Errorf("enqueue verified preparation labels: %w", err)
	}
	return nil
}

func validVerifiedHeadSHA(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if character >= '0' && character <= '9' {
			continue
		}
		lower := character | 0x20
		if lower < 'a' || lower > 'f' {
			return false
		}
	}
	return true
}

// isSupersededPreparationObservation reports whether a preparation failure
// may reflect a committed transition (such as a tracking-only synchronization)
// superseding the observation rather than a terminal fence such as closure,
// cancellation, or a rejected Change Proposal identity.
func isSupersededPreparationObservation(cause error) bool {
	return errors.Is(cause, ErrAgentTurnPreparationFenceLost) ||
		errors.Is(cause, ErrAgentTurnPreparationVerificationStale)
}

// refreshSupersededPreparationTx re-stages a superseded preparation job against
// current durable state: the live revision and stored Change Proposal head.
// It preserves closure, association, cancellation, and active-Turn restrictions
// by only refreshing while the Workflow still allows Turns for the same active
// attempt, Stage, and Role with no active Turn and an active Change Proposal.
// Callers reschedule the refreshed job within its existing attempt budget, so
// racing observations are discarded and reconciled again through bounded
// recovery instead of stranding the job or launching a Turn on stale metadata.
func (store *Store) refreshSupersededPreparationTx(ctx context.Context, tx pgx.Tx, job Job, payload agentTurnPreparationPayload) (agentTurnPreparationPayload, int64, bool, error) {
	var status, assignmentStatus, runtimeState string
	var revision int64
	if err := tx.QueryRow(ctx, `
SELECT status, state_revision, desired_assignment_status, desired_runtime_state
FROM workflows WHERE id = $1`, job.WorkflowID).Scan(&status, &revision, &assignmentStatus, &runtimeState); err != nil {
		return agentTurnPreparationPayload{}, 0, false, err
	}
	if revision == payload.Revision || !workflowAllowsTurns(status) || assignmentStatus != "ACTIVE" || runtimeState != "ACTIVE" {
		return agentTurnPreparationPayload{}, 0, false, nil
	}
	definition := store.reducer.Definition()
	stage, ok := definition.Stage(payload.Stage)
	if !ok || string(stage.State) != status || stage.Role != payload.Role || !definition.AcceptsPurpose(payload.Stage, payload.Purpose) {
		return agentTurnPreparationPayload{}, 0, false, nil
	}
	var active bool
	var currentStage workflow.StageID
	if err := tx.QueryRow(ctx, `SELECT active, current_stage FROM workflow_attempts WHERE id = $1 AND workflow_id = $2`, job.WorkflowAttemptID, job.WorkflowID).Scan(&active, &currentStage); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return agentTurnPreparationPayload{}, 0, false, nil
		}
		return agentTurnPreparationPayload{}, 0, false, err
	}
	if !active || currentStage != payload.Stage {
		return agentTurnPreparationPayload{}, 0, false, nil
	}
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns WHERE workflow_id = $1 AND active
)`, job.WorkflowID).Scan(&active); err != nil {
		return agentTurnPreparationPayload{}, 0, false, err
	}
	if active {
		return agentTurnPreparationPayload{}, 0, false, nil
	}
	var headSHA string
	if err := tx.QueryRow(ctx, `SELECT head_sha FROM change_proposals WHERE workflow_id = $1 AND active`, job.WorkflowID).Scan(&headSHA); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return agentTurnPreparationPayload{}, 0, false, nil
		}
		return agentTurnPreparationPayload{}, 0, false, err
	}
	refreshed := payload
	refreshed.Revision = revision
	refreshed.ExpectedHeadSHA = headSHA
	refreshedPayload, err := json.Marshal(refreshed)
	if err != nil {
		return agentTurnPreparationPayload{}, 0, false, fmt.Errorf("encode refreshed preparation payload: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE jobs SET payload = $2, updated_at = clock_timestamp() WHERE id = $1`, job.ID, refreshedPayload); err != nil {
		return agentTurnPreparationPayload{}, 0, false, fmt.Errorf("re-stage superseded preparation payload: %w", err)
	}
	return refreshed, revision, true, nil
}

func lockAgentTurnPreparationWorkflow(ctx context.Context, tx pgx.Tx, workflowID string) error {
	if !validUUID(workflowID) {
		return ErrAgentTurnPreparationFenceLost
	}
	var lockedID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM workflows WHERE id = $1 FOR UPDATE`, workflowID).Scan(&lockedID); err != nil || lockedID != workflowID {
		return ErrAgentTurnPreparationFenceLost
	}
	return nil
}

type agentProfileConfig struct {
	MaxSteps     *stepbudget.Limit                        `json:"max_steps,omitempty"`
	Name         string                                   `json:"name"`
	Path         string                                   `json:"path"`
	Role         workflow.Role                            `json:"role"`
	Runtime      string                                   `json:"runtime"`
	Model        string                                   `json:"model"`
	Thinking     string                                   `json:"thinking,omitempty"`
	Permissions  map[string]agentprofile.PermissionAction `json:"permissions"`
	Instructions string                                   `json:"instructions"`
}

func validateAgentProfileSnapshot(profile AgentProfileSnapshot, expectedPath string, policy role.Policy, preparation AgentTurnPreparation) (json.RawMessage, error) {
	if strings.TrimSpace(profile.CommitSHA) == "" || len(profile.ContentSHA256) != 32 {
		return nil, errors.New("prepare Agent Turn: invalid Agent Profile provenance")
	}
	return validateAgentProfileConfigForIdentity(profile.Config, expectedPath, policy, preparation)
}

func validateAgentProfileConfigForIdentity(value json.RawMessage, expectedPath string, policy role.Policy, preparation AgentTurnPreparation) (json.RawMessage, error) {
	config, err := canonicalJSON(value)
	if err != nil {
		return nil, fmt.Errorf("prepare Agent Turn: Agent Profile config: %w", err)
	}
	catalog, err := role.NewPolicyCatalog([]role.ID{policy.Role}, []role.Policy{policy})
	if err != nil {
		return nil, err
	}
	if _, err := agentprofile.DecodeSnapshot(config, catalog); err != nil {
		return nil, err
	}
	var snapshot agentProfileConfig
	decoder := json.NewDecoder(bytes.NewReader(config))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return nil, fmt.Errorf("prepare Agent Turn: Agent Profile structure: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("prepare Agent Turn: Agent Profile structure has trailing content")
	}
	if strings.TrimSpace(snapshot.Name) == "" || snapshot.Name != preparation.Participant.AgentProfileName {
		return nil, errors.New("prepare Agent Turn: Agent Profile name does not match Assignment")
	}
	if !agentprofile.ValidPath(snapshot.Path) || (expectedPath != "" && snapshot.Path != expectedPath) {
		return nil, errors.New("prepare Agent Turn: Agent Profile path does not match selected Agent Profile")
	}
	if snapshot.Role != preparation.Role || policy.Role != preparation.Role {
		return nil, errors.New("prepare Agent Turn: Agent Profile Role does not match preparation")
	}
	runtimeParts := strings.Split(snapshot.Runtime, "/")
	if snapshot.Runtime != runtimeprofile.PiRuntimeReference || len(runtimeParts) != 2 ||
		runtimeParts[0] != preparation.Participant.RuntimeProfileName || runtimeParts[1] != preparation.Participant.RuntimeProfileVersion {
		return nil, errors.New("prepare Agent Turn: Agent Profile runtime does not match Assignment")
	}
	if !validProfileReference(snapshot.Model) {
		return nil, errors.New("prepare Agent Turn: Agent Profile model must use provider/model syntax")
	}
	if snapshot.Thinking != "" && !agent.ValidThinking(snapshot.Thinking) {
		return nil, fmt.Errorf("%w: prepare Agent Turn: unsupported Pi Profile configuration", agentprofile.ErrInvalidProfile)
	}
	if err := agentprofile.ValidatePiPermissions(policy, snapshot.Permissions); err != nil {
		return nil, fmt.Errorf("prepare Agent Turn: Agent Profile policy: %w", err)
	}
	if strings.TrimSpace(snapshot.Instructions) == "" {
		return nil, errors.New("prepare Agent Turn: Agent Profile instructions are blank")
	}
	var decoded any
	if err := json.Unmarshal(config, &decoded); err != nil {
		return nil, err
	}
	if containsCredential(decoded) {
		return nil, errors.New("prepare Agent Turn: Agent Profile config contains credentials")
	}
	return config, nil
}

func validProfileReference(value string) bool {
	if strings.Count(value, "/") != 1 || containsWhitespaceOrControl(value) {
		return false
	}
	parts := strings.Split(value, "/")
	return parts[0] != "" && parts[1] != ""
}

func containsWhitespaceOrControl(value string) bool {
	for _, character := range value {
		if unicode.IsSpace(character) || unicode.IsControl(character) {
			return true
		}
	}
	return false
}

func containsCredential(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			normalized := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
			if normalized == "authorization" || normalized == "api_key" || normalized == "private_key" ||
				normalized == "password" || normalized == "secret" || normalized == "credential" || normalized == "credentials" ||
				normalized == "token" || strings.HasSuffix(normalized, "_password") || strings.HasSuffix(normalized, "_secret") ||
				strings.HasSuffix(normalized, "_credential") || strings.HasSuffix(normalized, "_credentials") || strings.HasSuffix(normalized, "_token") {
				return true
			}
			if containsCredential(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if containsCredential(child) {
				return true
			}
		}
	}
	return false
}

func ensurePreparationParticipant(ctx context.Context, tx pgx.Tx, preparationJobID, workflowID string, payload agentTurnPreparationPayload, preparation ParticipantPreparation) (AgentParticipant, StageAssignment, error) {
	generation, err := preparationGeneration(ctx, tx, preparationJobID, workflowID, payload.Mode)
	if err != nil {
		return AgentParticipant{}, StageAssignment{}, err
	}

	stageAssignment, participant, err := readStageAssignment(ctx, tx, workflowID, generation, payload.Stage, true)
	if err == nil {
		if stageAssignment.Role != payload.Role || participant.Role != payload.Role ||
			participant.ParticipantRuntimeBinding != preparation.Binding {
			return AgentParticipant{}, StageAssignment{}, ErrParticipantConfigurationConflict
		}
		participant, err = reactivatePreparationParticipant(ctx, tx, participant, preparationJobID, payload.Mode)
		return participant, stageAssignment, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return AgentParticipant{}, StageAssignment{}, err
	}

	var conflictingRole workflow.Role
	err = tx.QueryRow(ctx, `
SELECT participant.role
FROM agent_participants AS participant
JOIN workflows AS participant_workflow ON participant_workflow.id = participant.workflow_id
JOIN workflows AS current_workflow ON current_workflow.id = $3
WHERE participant.agent_profile_name = $1 AND participant.role <> $2
  AND participant_workflow.repository_id = current_workflow.repository_id
LIMIT 1 FOR SHARE OF participant`, preparation.Binding.AgentProfileName, payload.Role, workflowID).Scan(&conflictingRole)
	if err == nil {
		return AgentParticipant{}, StageAssignment{}, ErrParticipantConfigurationConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return AgentParticipant{}, StageAssignment{}, err
	}

	participant, err = scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+`
 WHERE workflow_id = $1 AND generation = $2 AND agent_profile_name = $3 FOR UPDATE`,
		workflowID, generation, preparation.Binding.AgentProfileName))
	if errors.Is(err, pgx.ErrNoRows) {
		participant, err = insertAgentParticipant(ctx, tx, preparationJobID, workflowID, generation, payload.Role, preparation.Binding)
	}
	if err != nil {
		return AgentParticipant{}, StageAssignment{}, err
	}
	if participant.Role != payload.Role || participant.ParticipantRuntimeBinding != preparation.Binding {
		return AgentParticipant{}, StageAssignment{}, ErrParticipantConfigurationConflict
	}
	participant, err = reactivatePreparationParticipant(ctx, tx, participant, preparationJobID, payload.Mode)
	if err != nil {
		return AgentParticipant{}, StageAssignment{}, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO stage_assignments (
    workflow_id, assignment_generation, stage_id, role,
    agent_participant_id, created_by_preparation_job_id
)
VALUES ($1, $2, $3, $4, $5, $6)`, workflowID, generation, payload.Stage,
		payload.Role, participant.ID, preparationJobID); err != nil {
		return AgentParticipant{}, StageAssignment{}, fmt.Errorf("create Stage Assignment: %w", err)
	}
	stageAssignment, participant, err = readStageAssignment(ctx, tx, workflowID, generation, payload.Stage, false)
	return participant, stageAssignment, err
}

func preparationGeneration(ctx context.Context, tx pgx.Tx, preparationJobID, workflowID string, mode workflow.AssignmentGeneration) (int, error) {
	if mode == workflow.AssignmentGenerationNew {
		var generation int
		err := tx.QueryRow(ctx, `
SELECT assignment_generation FROM stage_assignments
WHERE workflow_id = $1 AND created_by_preparation_job_id = $2
ORDER BY assignment_generation DESC LIMIT 1`, workflowID, preparationJobID).Scan(&generation)
		if err == nil {
			return generation, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
		if err := tx.QueryRow(ctx, `
SELECT COALESCE(MAX(generation), 0) + 1 FROM agent_participants
WHERE workflow_id = $1`, workflowID).Scan(&generation); err != nil {
			return 0, err
		}
		return generation, nil
	}
	var generation int
	if err := tx.QueryRow(ctx, `
SELECT MAX(generation) FROM agent_participants
WHERE workflow_id = $1 AND state_deleted_at IS NULL`, workflowID).Scan(&generation); err != nil || generation <= 0 {
		return 0, ErrAgentTurnPreparationFenceLost
	}
	return generation, nil
}

func readStageAssignment(ctx context.Context, tx pgx.Tx, workflowID string, generation int, stage workflow.StageID, lock bool) (StageAssignment, AgentParticipant, error) {
	query := agentParticipantStageAssignmentSelect + `
 JOIN stage_assignments AS stage_assignment ON stage_assignment.agent_participant_id = participant.id
 WHERE stage_assignment.workflow_id = $1 AND stage_assignment.assignment_generation = $2
   AND stage_assignment.stage_id = $3`
	if lock {
		query += ` FOR SHARE OF stage_assignment, participant`
	}
	var assignment StageAssignment
	participant, err := scanAgentParticipantWithPrefix(tx.QueryRow(ctx, query, workflowID, generation, stage), &assignment)
	return assignment, participant, err
}

const agentParticipantStageAssignmentSelect = `
SELECT participant.id::text, COALESCE(participant.created_by_preparation_job_id::text, ''),
       COALESCE(participant.reactivated_by_preparation_job_id::text, ''), participant.workflow_id::text,
       participant.role, participant.generation, participant.status, participant.agent_profile_name,
       participant.runtime_profile_name, participant.runtime_profile_version,
	       participant.runtime_profile_content_sha256, participant.runtime_image_digest,
       participant.runtime_state_path, participant.created_at, participant.updated_at,
       participant.completed_at, participant.retention_until, participant.state_deleted_at,
       stage_assignment.workflow_id::text, stage_assignment.assignment_generation,
       stage_assignment.stage_id, stage_assignment.role, stage_assignment.agent_participant_id::text,
       stage_assignment.created_at
FROM agent_participants AS participant`

func scanAgentParticipantWithPrefix(row rowScanner, stage *StageAssignment) (AgentParticipant, error) {
	var participant AgentParticipant
	err := row.Scan(&participant.ID, &participant.createdByPreparationJobID, &participant.reactivatedByPreparationJobID,
		&participant.WorkflowID, &participant.Role, &participant.Generation, &participant.Status,
		&participant.AgentProfileName, &participant.RuntimeProfileName, &participant.RuntimeProfileVersion,
		&participant.RuntimeProfileContentSHA256, &participant.RuntimeImageDigest, &participant.RuntimeStatePath,
		&participant.CreatedAt, &participant.UpdatedAt, &participant.CompletedAt, &participant.RetentionUntil,
		&participant.StateDeletedAt, &stage.WorkflowID, &stage.AssignmentGeneration, &stage.Stage,
		&stage.Role, &stage.AgentParticipantID, &stage.CreatedAt)
	return participant, err
}

func insertAgentParticipant(ctx context.Context, tx pgx.Tx, preparationJobID, workflowID string, generation int, role workflow.Role, binding ParticipantRuntimeBinding) (AgentParticipant, error) {
	id, err := randomUUID()
	if err != nil {
		return AgentParticipant{}, err
	}
	path := "assignment-" + id + "/runtime-state"
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, generation, status, agent_profile_name,
    runtime_profile_name, runtime_profile_version, runtime_profile_content_sha256,
    runtime_image_digest, runtime_state_path, created_by_preparation_job_id
)
VALUES ($1, $2, $3, $4, 'ACTIVE', $5, $6, $7, $8, $9, $10, $11)`, id, workflowID,
		role, generation, binding.AgentProfileName, binding.RuntimeProfileName,
		binding.RuntimeProfileVersion, binding.RuntimeProfileContentSHA256,
		binding.RuntimeImageDigest, path, preparationJobID); err != nil {
		return AgentParticipant{}, fmt.Errorf("create Agent Participant: %w", err)
	}
	return scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+` WHERE id = $1`, id))
}

func reactivatePreparationParticipant(ctx context.Context, tx pgx.Tx, participant AgentParticipant, preparationJobID string, mode workflow.AssignmentGeneration) (AgentParticipant, error) {
	if participant.StateDeletedAt != nil || participant.Status == AgentParticipantSuperseded {
		return AgentParticipant{}, ErrAgentTurnPreparationFenceLost
	}
	if participant.Status == AgentParticipantActive {
		return participant, nil
	}
	allowed := mode == workflow.AssignmentGenerationRetained && participant.Status == AgentParticipantCompleted
	if mode == workflow.AssignmentGenerationCurrent && participant.Status == AgentParticipantWaitingForHuman {
		var err error
		allowed, err = participantHandoffAllowsReactivation(ctx, tx, preparationJobID, participant.ID)
		if err != nil {
			return AgentParticipant{}, err
		}
	}
	if !allowed {
		return AgentParticipant{}, ErrAgentTurnPreparationFenceLost
	}
	if _, err := tx.Exec(ctx, `
UPDATE agent_participants
SET status = 'ACTIVE', completed_at = NULL, retention_until = NULL,
    waiting_handoff_attempt_id = NULL, reactivated_by_preparation_job_id = $2, updated_at = clock_timestamp()
WHERE id = $1`, participant.ID, preparationJobID); err != nil {
		return AgentParticipant{}, err
	}
	participant.Status, participant.CompletedAt, participant.RetentionUntil = AgentParticipantActive, nil, nil
	participant.reactivatedByPreparationJobID = preparationJobID
	return participant, nil
}

func runtimeBinding(binding ParticipantRuntimeBinding) runtimeprofile.Binding {
	return runtimeprofile.Binding{
		Name: binding.RuntimeProfileName, Version: binding.RuntimeProfileVersion,
		ContentSHA256: binding.RuntimeProfileContentSHA256, Image: binding.RuntimeImageDigest,
	}
}

// Waiting is Participant-local: an unused Participant may remain waiting through
// several successful Attempts. Its own Handoff, not the previous Attempt, is
// the provenance required for a later human-authorized continuation.
func participantHandoffAllowsReactivation(ctx context.Context, tx pgx.Tx, preparationJobID, participantID string) (bool, error) {
	var allowed bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM jobs AS preparation
    JOIN workflow_attempts AS current_attempt
      ON current_attempt.id = preparation.workflow_attempt_id
     AND current_attempt.workflow_id = preparation.workflow_id
    JOIN agent_participants AS participant ON participant.workflow_id = current_attempt.workflow_id
    JOIN workflow_attempts AS handoff_attempt
      ON handoff_attempt.id = participant.waiting_handoff_attempt_id
     AND handoff_attempt.workflow_id = participant.workflow_id
    WHERE preparation.id = $1 AND participant.id = $2
      AND preparation.kind = 'PREPARE_AGENT_TURN' AND current_attempt.active
      AND current_attempt.trigger_delivery_id IS NOT NULL
      AND handoff_attempt.attempt_number < current_attempt.attempt_number
      AND NOT handoff_attempt.active
      AND handoff_attempt.human_handoff_reason IS NOT NULL
)`, preparationJobID, participantID).Scan(&allowed); err != nil {
		return false, fmt.Errorf("verify Participant Human Handoff for reactivation: %w", err)
	}
	return allowed, nil
}

func revalidateParticipantConfigurationConflict(ctx context.Context, tx pgx.Tx, job Job, payload agentTurnPreparationPayload, preparation ParticipantPreparation) (bool, error) {
	generation, err := preparationGeneration(ctx, tx, job.ID, job.WorkflowID, payload.Mode)
	if err != nil {
		return false, err
	}
	stageAssignment, participant, err := readStageAssignment(ctx, tx, job.WorkflowID, generation, payload.Stage, true)
	if err == nil {
		if stageAssignment.Role != payload.Role || participant.Role != payload.Role ||
			participant.ParticipantRuntimeBinding != preparation.Binding {
			return true, nil
		}
		return participantSessionBindingConflict(ctx, tx, participant)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}

	var role workflow.Role
	err = tx.QueryRow(ctx, `
SELECT participant.role
FROM agent_participants AS participant
JOIN workflows AS participant_workflow ON participant_workflow.id = participant.workflow_id
JOIN workflows AS current_workflow ON current_workflow.id = $3
WHERE participant.agent_profile_name = $1 AND participant.role <> $2
  AND participant_workflow.repository_id = current_workflow.repository_id
LIMIT 1 FOR SHARE OF participant`, preparation.Binding.AgentProfileName, payload.Role, job.WorkflowID).Scan(&role)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	participant, err = scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+`
 WHERE workflow_id = $1 AND generation = $2 AND agent_profile_name = $3 FOR UPDATE`,
		job.WorkflowID, generation, preparation.Binding.AgentProfileName))
	if err == nil {
		if participant.Role != payload.Role || participant.ParticipantRuntimeBinding != preparation.Binding {
			return true, nil
		}
		return participantSessionBindingConflict(ctx, tx, participant)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return false, nil
}

func participantSessionBindingConflict(ctx context.Context, tx pgx.Tx, participant AgentParticipant) (bool, error) {
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+`
 WHERE agent_participant_id = $1 AND status IN ('CREATING', 'ACTIVE', 'RETAINED') FOR UPDATE`, participant.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return session.RuntimeProfileName != participant.RuntimeProfileName ||
		session.RuntimeProfileVersion != participant.RuntimeProfileVersion ||
		session.RuntimeProfileContentSHA256 != participant.RuntimeProfileContentSHA256 ||
		session.RuntimeImageDigest != participant.RuntimeImageDigest ||
		session.RuntimeStatePath != participant.RuntimeStatePath, nil
}

func ensurePreparationSession(ctx context.Context, tx pgx.Tx, assignment AgentParticipant) (AgentSession, error) {
	session, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+`
 WHERE agent_participant_id = $1 AND status IN ('CREATING', 'ACTIVE', 'RETAINED') FOR UPDATE`, assignment.ID))
	if err == nil {
		if session.RuntimeProfileName != assignment.RuntimeProfileName ||
			session.RuntimeProfileVersion != assignment.RuntimeProfileVersion ||
			session.RuntimeProfileContentSHA256 != assignment.RuntimeProfileContentSHA256 ||
			session.RuntimeImageDigest != assignment.RuntimeImageDigest ||
			session.RuntimeStatePath != assignment.RuntimeStatePath {
			return AgentSession{}, ErrParticipantConfigurationConflict
		}
		return session, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return AgentSession{}, err
	}
	id, err := randomUUID()
	if err != nil {
		return AgentSession{}, err
	}
	var number int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(session_number), 0) + 1 FROM agent_sessions WHERE agent_participant_id = $1`, assignment.ID).Scan(&number); err != nil {
		return AgentSession{}, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status,
    control_owner, control_revision, controller_id, control_acquired_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'CREATING', 'AUTOMATION', 1, 'automation', clock_timestamp())`,
		id, assignment.ID, number, assignment.RuntimeProfileName, assignment.RuntimeProfileVersion,
		assignment.RuntimeProfileContentSHA256, assignment.RuntimeImageDigest, assignment.RuntimeStatePath); err != nil {
		return AgentSession{}, fmt.Errorf("create Agent Session: %w", err)
	}
	return scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1`, id))
}

const agentParticipantSelect = `
SELECT id::text, COALESCE(created_by_preparation_job_id::text, ''),
       COALESCE(reactivated_by_preparation_job_id::text, ''), workflow_id::text, role, generation, status, agent_profile_name,
       runtime_profile_name, runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest,
       runtime_state_path, created_at, updated_at, completed_at, retention_until, state_deleted_at
FROM agent_participants`

func scanAgentParticipant(row rowScanner) (AgentParticipant, error) {
	var assignment AgentParticipant
	err := row.Scan(&assignment.ID, &assignment.createdByPreparationJobID, &assignment.reactivatedByPreparationJobID,
		&assignment.WorkflowID, &assignment.Role, &assignment.Generation,
		&assignment.Status, &assignment.AgentProfileName, &assignment.RuntimeProfileName,
		&assignment.RuntimeProfileVersion, &assignment.RuntimeProfileContentSHA256,
		&assignment.RuntimeImageDigest, &assignment.RuntimeStatePath,
		&assignment.CreatedAt, &assignment.UpdatedAt, &assignment.CompletedAt,
		&assignment.RetentionUntil, &assignment.StateDeletedAt)
	return assignment, err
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

func validRuntimeProfileContentSHA256(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
