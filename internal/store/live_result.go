package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// AgentTurnResultRoute is a trusted result consumer registered by composition
// and bound to an admitted Agent Turn. It is never an Agent argument.
type AgentTurnResultRoute string

const (
	// AgentTurnResultQueue holds result-ready jobs.
	AgentTurnResultQueue = "agent-turn-results"
	// ConsumeAgentTurnResultJobKind is the result-ready job kind of every route.
	ConsumeAgentTurnResultJobKind = "CONSUME_AGENT_TURN_RESULT"

	agentTurnResultJobMaxAttempts = 3
	agentTurnResultJobPriority    = 90

	maximumConsumptionReceiptBytes = 256
)

var (
	// ErrAgentTurnResultConflict means a Turn/epoch already published a different technical result or route.
	ErrAgentTurnResultConflict = errors.New("agent turn result conflicts with the published result")
	// ErrAgentTurnResultInvalid means a technical result cannot represent one safe execution ending.
	ErrAgentTurnResultInvalid = errors.New("agent turn technical result is invalid")
	// ErrAgentTurnResultNotFound means no result was published for the Turn/epoch.
	ErrAgentTurnResultNotFound = errors.New("agent turn result not found")
	// ErrAgentTurnResultPending means evidence is protected by a result awaiting its consumer.
	ErrAgentTurnResultPending = errors.New("agent turn result is pending")
	// ErrAgentTurnResultRouteMismatch means a consumer tried to consume a result bound to another route.
	ErrAgentTurnResultRouteMismatch = errors.New("agent turn result is bound to another route")
	// ErrAgentTurnResultRouteUnregistered means admitted or pending work uses a route without a registered consumer.
	ErrAgentTurnResultRouteUnregistered = errors.New("agent turn result route has no registered consumer")
)

const maximumAgentTurnResultRouteBytes = 128

// resultRouteSet validates the result routes registered by composition. A
// Store without routes admits no Turn.
func resultRouteSet(routes []AgentTurnResultRoute) (map[AgentTurnResultRoute]bool, error) {
	set := make(map[AgentTurnResultRoute]bool, len(routes))
	for _, route := range routes {
		if route == "" || strings.TrimSpace(string(route)) != string(route) || len(route) > maximumAgentTurnResultRouteBytes || set[route] {
			return nil, fmt.Errorf("invalid or duplicate result route %q", route)
		}
		set[route] = true
	}
	return set, nil
}

// AgentTurnTechnicalResult carries technical completion facts only; it is not
// a business outcome. Exactly one of PromptResponse, PromptError,
// PublicationConflict, and Recovery describes how the execution ended.
type AgentTurnTechnicalResult struct {
	PromptResponse           *agent.Outcome
	PromptError              string
	PromptDiagnostic         string
	PromptProviderDiagnostic *agent.ProviderDiagnostic
	Capture                  execution.CaptureRef
	// PublicationConflict records that pre-launch publication recovery found
	// an existing branch or Pull Request that does not match this Participant.
	PublicationConflict bool
	// Recovery records an execution whose authority fenced recovery took over.
	// Only the acknowledgment closing its last recovery barrier publishes it.
	Recovery *AgentTurnRecoveryEnding
}

// AgentTurnRecoveryEnding is the technical ending of an execution that fenced
// recovery stopped and reconciled. No live execution reported how its prompt
// ended; prompt evidence recorded before the fence stays on the Turn.
type AgentTurnRecoveryEnding struct {
	// RuntimeOOM records that the stop worker confirmed an out-of-memory kill.
	RuntimeOOM bool
	// MutationReconciliationExhausted records that reconciliation could not
	// establish every mutation outcome and recorded the unknowable ones FAILED.
	MutationReconciliationExhausted bool
	// MutationReconciliationDiagnostic explains that exhaustion.
	MutationReconciliationDiagnostic string
}

// AgentTurnResult is the immutable execution-result checkpoint of one Turn/epoch.
type AgentTurnResult struct {
	AgentTurnID    string
	ExecutionEpoch int64
	Route          AgentTurnResultRoute
	ResultJobID    string
	Digest         string
	Technical      AgentTurnTechnicalResult
	PublishedAt    time.Time
}

type agentTurnResultRecord struct {
	AgentTurnResult
	executionJobID      string
	executionAttempt    int
	executionLeaseOwner string
	executionLeaseToken string
	executionOwnerID    string
	executionOwnerHash  []byte
	digest              []byte
	// The recovery provenance is set only for a result published by the
	// acknowledgment that closed the last recovery barrier.
	recoveryJobID         string
	recoveryJobKind       string
	recoveryJobAttempt    int
	recoveryJobLeaseOwner string
	recoveryJobLeaseToken string
}

func (record agentTurnResultRecord) recovered() bool {
	return record.recoveryJobID != ""
}

// unclaimed reports a result published for a request cancelled before its
// execution was claimed: it has no execution provenance.
func (record agentTurnResultRecord) unclaimed() bool {
	return record.executionJobID == ""
}

type lockedAgentTurnResultDelivery struct {
	job       Job
	execution Job
	result    agentTurnResultRecord
	turn      lockedTurn
	hierarchy lockedHierarchy
}

type agentTurnTechnicalRecord struct {
	PromptResponse           *agentTurnPromptResponseRecord `json:"prompt_response,omitempty"`
	PromptError              string                         `json:"prompt_error,omitempty"`
	PromptDiagnostic         string                         `json:"prompt_diagnostic,omitempty"`
	PromptProviderDiagnostic *agent.ProviderDiagnostic      `json:"prompt_provider_diagnostic,omitempty"`
	Capture                  *agentTurnCaptureRecord        `json:"capture,omitempty"`
	PublicationConflict      bool                           `json:"publication_conflict,omitempty"`
	Recovery                 *agentTurnRecoveryRecord       `json:"recovery,omitempty"`
}

type agentTurnRecoveryRecord struct {
	RuntimeOOM                       bool   `json:"runtime_oom,omitempty"`
	MutationReconciliationExhausted  bool   `json:"mutation_reconciliation_exhausted,omitempty"`
	MutationReconciliationDiagnostic string `json:"mutation_reconciliation_diagnostic,omitempty"`
}

type agentTurnPromptResponseRecord struct {
	Admitted          bool                              `json:"admitted"`
	Status            agent.Status                      `json:"status"`
	FailureClass      string                            `json:"failure_class,omitempty"`
	FailureDiagnostic *agent.ProviderDiagnostic         `json:"failure_diagnostic,omitempty"`
	FailureGeneration string                            `json:"failure_generation,omitempty"`
	LimitReached      bool                              `json:"limit_reached,omitempty"`
	StepBudget        *agentevent.StepBudgetObservation `json:"step_budget,omitempty"`
	BudgetSummary     string                            `json:"budget_summary,omitempty"`
}

type agentTurnCaptureRecord struct {
	AssignmentID          string `json:"assignment_id"`
	AgentSessionID        string `json:"agent_session_id"`
	AgentTurnID           string `json:"agent_turn_id"`
	ExecutionEpoch        int64  `json:"execution_epoch"`
	RuntimeProfileName    string `json:"runtime_profile_name"`
	RuntimeProfileVersion string `json:"runtime_profile_version"`
	Seed                  string `json:"seed"`
	OperationID           string `json:"operation_id"`
	Purpose               string `json:"purpose"`
	SHA256                string `json:"sha256"`
}

func validPromptErrorClass(class string) bool {
	switch class {
	case "DEADLINE", "CANCELLATION", "FAILURE", "INVALID_RESPONSE",
		"SUBSCRIPTION_QUOTA", "SUBSCRIPTION_AUTH", "SUBSCRIPTION_CONFIGURATION":
		return true
	default:
		return false
	}
}

func encodeAgentTurnTechnicalResult(technical AgentTurnTechnicalResult) (agentTurnTechnicalRecord, json.RawMessage, error) {
	endings := 0
	for _, present := range []bool{technical.PromptResponse != nil, technical.PromptError != "", technical.PublicationConflict, technical.Recovery != nil} {
		if present {
			endings++
		}
	}
	withoutPromptEvidence := technical.PromptDiagnostic == "" && technical.PromptProviderDiagnostic == nil &&
		technical.Capture == (execution.CaptureRef{})
	if endings != 1 || technical.PromptError != "" && !validPromptErrorClass(technical.PromptError) ||
		technical.PublicationConflict && !withoutPromptEvidence || technical.Recovery != nil && !withoutPromptEvidence {
		return agentTurnTechnicalRecord{}, nil, ErrAgentTurnResultInvalid
	}
	record := agentTurnTechnicalRecord{
		PromptError: technical.PromptError, PromptDiagnostic: sanitizeAgentTurnDiagnostic(technical.PromptDiagnostic),
		PromptProviderDiagnostic: technical.PromptProviderDiagnostic, PublicationConflict: technical.PublicationConflict,
	}
	if recovery := technical.Recovery; recovery != nil {
		diagnostic := sanitizeAgentTurnDiagnostic(recovery.MutationReconciliationDiagnostic)
		if recovery.MutationReconciliationExhausted != (diagnostic != "") {
			return agentTurnTechnicalRecord{}, nil, ErrAgentTurnResultInvalid
		}
		record.Recovery = &agentTurnRecoveryRecord{
			RuntimeOOM: recovery.RuntimeOOM, MutationReconciliationExhausted: recovery.MutationReconciliationExhausted,
			MutationReconciliationDiagnostic: diagnostic,
		}
	}
	if response := technical.PromptResponse; response != nil {
		if response.Status == "" {
			return agentTurnTechnicalRecord{}, nil, ErrAgentTurnResultInvalid
		}
		record.PromptResponse = &agentTurnPromptResponseRecord{
			Admitted: response.Admitted, Status: response.Status, FailureClass: response.FailureClass,
			FailureDiagnostic: response.FailureDiagnostic, FailureGeneration: response.FailureGeneration,
			LimitReached: response.LimitReached, StepBudget: response.StepBudget, BudgetSummary: response.BudgetSummary,
		}
	}
	if capture := technical.Capture; capture != (execution.CaptureRef{}) {
		key := capture.Request.Workspace.Key
		record.Capture = &agentTurnCaptureRecord{
			AssignmentID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID,
			ExecutionEpoch: key.ExecutionEpoch, RuntimeProfileName: key.RuntimeProfileName,
			RuntimeProfileVersion: key.RuntimeProfileVersion, Seed: capture.Request.Workspace.Seed,
			OperationID: capture.Request.OperationID, Purpose: string(capture.Request.Purpose), SHA256: capture.SHA256,
		}
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return agentTurnTechnicalRecord{}, nil, fmt.Errorf("%w: %v", ErrAgentTurnResultInvalid, err)
	}
	return record, encoded, nil
}

func decodeAgentTurnTechnicalResult(encoded []byte) (AgentTurnTechnicalResult, error) {
	var record agentTurnTechnicalRecord
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return AgentTurnTechnicalResult{}, fmt.Errorf("decode Agent Turn technical result: %w", err)
	}
	technical := AgentTurnTechnicalResult{
		PromptError: record.PromptError, PromptDiagnostic: record.PromptDiagnostic,
		PromptProviderDiagnostic: record.PromptProviderDiagnostic, PublicationConflict: record.PublicationConflict,
	}
	if recovery := record.Recovery; recovery != nil {
		technical.Recovery = &AgentTurnRecoveryEnding{
			RuntimeOOM: recovery.RuntimeOOM, MutationReconciliationExhausted: recovery.MutationReconciliationExhausted,
			MutationReconciliationDiagnostic: recovery.MutationReconciliationDiagnostic,
		}
	}
	if response := record.PromptResponse; response != nil {
		technical.PromptResponse = &agent.Outcome{
			Admitted: response.Admitted, Status: response.Status, FailureClass: response.FailureClass,
			FailureDiagnostic: response.FailureDiagnostic, FailureGeneration: response.FailureGeneration,
			LimitReached: response.LimitReached, StepBudget: response.StepBudget, BudgetSummary: response.BudgetSummary,
		}
	}
	if capture := record.Capture; capture != nil {
		technical.Capture = execution.CaptureRef{
			Request: execution.CaptureRequest{
				Workspace: execution.WorkspaceRef{
					Key: execution.Key{
						AssignmentID: capture.AssignmentID, AgentSessionID: capture.AgentSessionID,
						AgentTurnID: capture.AgentTurnID, ExecutionEpoch: capture.ExecutionEpoch,
						RuntimeProfileName: capture.RuntimeProfileName, RuntimeProfileVersion: capture.RuntimeProfileVersion,
					},
					Seed: capture.Seed,
				},
				OperationID: capture.OperationID, Purpose: execution.CapturePurpose(capture.Purpose),
			},
			SHA256: capture.SHA256,
		}
	}
	return technical, nil
}

func agentTurnResultDigest(turnID string, epoch int64, technical json.RawMessage) ([]byte, error) {
	canonical, err := canonicalJSON(technical)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(struct {
		AgentTurnID    string          `json:"agent_turn_id"`
		ExecutionEpoch int64           `json:"execution_epoch"`
		Technical      json.RawMessage `json:"technical"`
	}{turnID, epoch, canonical})
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(encoded)
	return digest[:], nil
}

// PublishAgentTurnResult atomically records the immutable technical result of
// a stopped, drained live execution with its result-ready job, completes the
// execution job, releases the execution slot, and transfers ownership out of
// the execution worker. The Turn stays SETTLING and active, excluding another
// writer until the registered consumer interprets the result. Replaying the
// same result with the same execution authority returns the same checkpoint.
func (store *Store) PublishAgentTurnResult(ctx context.Context, lease AgentTurnLease, technical AgentTurnTechnicalResult) (AgentTurnResult, error) {
	if technical.Recovery != nil {
		// Only the final recovery barrier acknowledgment publishes a recovered ending.
		return AgentTurnResult{}, ErrAgentTurnResultInvalid
	}
	_, technicalJSON, err := encodeAgentTurnTechnicalResult(technical)
	if err != nil {
		return AgentTurnResult{}, err
	}
	if !validSettlementLease(lease) {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	digest, err := agentTurnResultDigest(lease.ID, lease.ExecutionEpoch, technicalJSON)
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("%w: %v", ErrAgentTurnResultInvalid, err)
	}
	ownerHash := sha256.Sum256([]byte(lease.OwnerToken))
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("begin Agent Turn result publication: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The execution job row is the source lock shared with expired-execution
	// recovery, so exactly one of them takes authority over this execution.
	executionJob, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 FOR UPDATE`, lease.JobLease.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("lock published Agent Turn execution job: %w", err)
	}
	if !sameAgentTurnExecutionIdentity(executionJob, lease) {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	existing, err := readAgentTurnResultTx(ctx, tx, `WHERE agent_turn_id = $1 AND execution_epoch = $2`, lease.ID, lease.ExecutionEpoch)
	if err == nil {
		if existing.executionJobID != lease.JobLease.ID || existing.executionAttempt != lease.JobLease.Attempt ||
			existing.executionLeaseOwner != lease.JobLease.LeaseOwner || existing.executionLeaseToken != lease.JobLease.LeaseToken ||
			existing.executionOwnerID != lease.OwnerID || !bytes.Equal(existing.executionOwnerHash, ownerHash[:]) {
			return AgentTurnResult{}, ErrAgentTurnFenceLost
		}
		route, err := agentTurnResultRouteTx(ctx, tx, lease.ID)
		if err != nil {
			return AgentTurnResult{}, err
		}
		if existing.Route != route || !bytes.Equal(existing.digest, digest) {
			return AgentTurnResult{}, ErrAgentTurnResultConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return AgentTurnResult{}, fmt.Errorf("commit replayed Agent Turn result publication: %w", err)
		}
		return existing.AgentTurnResult, nil
	}
	if !errors.Is(err, ErrAgentTurnResultNotFound) {
		return AgentTurnResult{}, err
	}

	job, turn, err := lockLiveAgentTurnPublication(ctx, tx, lease)
	if err != nil {
		return AgentTurnResult{}, err
	}
	route, err := agentTurnResultRouteTx(ctx, tx, turn.ID)
	if err != nil {
		return AgentTurnResult{}, err
	}
	resultJobID, err := store.enqueueAgentTurnResultDeliveryTx(ctx, tx, job, route)
	if err != nil {
		return AgentTurnResult{}, err
	}
	var publishedAt time.Time
	if err := tx.QueryRow(ctx, `
INSERT INTO agent_turn_results (
    agent_turn_id, execution_epoch, route, result_job_id,
    execution_job_id, execution_job_attempt_number, execution_job_lease_owner,
    execution_job_lease_token, execution_owner_id, execution_owner_token_sha256,
    technical, digest
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING published_at`, turn.ID, turn.ExecutionEpoch, route, resultJobID,
		job.ID, job.AttemptCount, job.LeaseOwner, job.LeaseToken, lease.OwnerID, ownerHash[:],
		technicalJSON, digest).Scan(&publishedAt); err != nil {
		return AgentTurnResult{}, fmt.Errorf("persist Agent Turn result checkpoint: %w", err)
	}
	jobResult, err := json.Marshal(map[string]any{"agent_turn_result_job_id": resultJobID})
	if err != nil {
		return AgentTurnResult{}, err
	}
	completedAttempt, err := tx.Exec(ctx, `
UPDATE job_attempts SET status = 'SUCCEEDED', finished_at = clock_timestamp(), result = $4
WHERE job_id = $1 AND lease_token = $2 AND attempt_number = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, jobResult)
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("complete published Agent Turn execution attempt: %w", err)
	}
	if completedAttempt.RowsAffected() != 1 {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	completedJob, err := tx.Exec(ctx, `
UPDATE jobs SET status = 'SUCCEEDED', lease_owner = NULL, lease_token = NULL,
    leased_at = NULL, lease_expires_at = NULL, heartbeat_at = NULL,
    updated_at = clock_timestamp(), completed_at = clock_timestamp(), result = $4, last_error = NULL
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, jobResult)
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("complete published Agent Turn execution job: %w", err)
	}
	if completedJob.RowsAffected() != 1 {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	// The execution lease fields leave as one group; the result job carries
	// its own delivery lease from here on.
	transferred, err := tx.Exec(ctx, `
UPDATE agent_turns
SET owner_id = NULL, owner_token = NULL, leased_at = NULL, lease_expires_at = NULL, heartbeat_at = NULL
WHERE id = $1 AND execution_epoch = $2 AND control_revision = $3 AND owner_token = $4
  AND active AND status = 'SETTLING' AND NOT mutation_admission_open
  AND mutation_admission_closed_at IS NOT NULL`,
		turn.ID, turn.ExecutionEpoch, turn.ControlRevision, lease.OwnerToken)
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("transfer published Agent Turn ownership: %w", err)
	}
	if transferred.RowsAffected() != 1 {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	// Cleanup proved the Runtime Process stopped before publication, so the
	// pending interpretation holds no execution capacity.
	released, err := tx.Exec(ctx, `
DELETE FROM agent_turn_slots WHERE agent_turn_id = $1 AND agent_session_id = $2
  AND execution_epoch = $3 AND control_revision = $4 AND owner_id = $5 AND owner_token = $6`,
		turn.ID, turn.AgentSessionID, turn.ExecutionEpoch, turn.ControlRevision, lease.OwnerID, lease.OwnerToken)
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("release published Agent Turn slot: %w", err)
	}
	if released.RowsAffected() != 1 {
		return AgentTurnResult{}, ErrAgentTurnFenceLost
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnResult{}, fmt.Errorf("commit Agent Turn result publication: %w", err)
	}
	return AgentTurnResult{
		AgentTurnID: turn.ID, ExecutionEpoch: turn.ExecutionEpoch,
		Route: route, ResultJobID: resultJobID, Digest: hex.EncodeToString(digest),
		Technical: mustDecodePublishedTechnical(technicalJSON), PublishedAt: publishedAt.UTC(),
	}, nil
}

// enqueueAgentTurnResultDeliveryTx inserts the result-ready job of one
// Turn/epoch on its registered route. scope carries the Turn's hierarchy.
func (store *Store) enqueueAgentTurnResultDeliveryTx(ctx context.Context, tx pgx.Tx, scope Job, route AgentTurnResultRoute) (string, error) {
	if !store.resultRoutes[route] {
		return "", fmt.Errorf("%w: %s", ErrAgentTurnResultRouteUnregistered, route)
	}
	payload, err := json.Marshal(map[string]any{
		"agent_turn_id": scope.AgentTurnID, "execution_epoch": scope.ExecutionEpoch, "route": route,
	})
	if err != nil {
		return "", err
	}
	resultJobID, err := insertJobTx(ctx, tx, jobInsert{
		queue: AgentTurnResultQueue, kind: ConsumeAgentTurnResultJobKind, payload: payload,
		priority: agentTurnResultJobPriority, maxAttempts: agentTurnResultJobMaxAttempts,
		idempotencyKey: fmt.Sprintf("agent-turn-result:%s:%d", scope.AgentTurnID, scope.ExecutionEpoch),
		scope: jobInsertScope{
			agentParticipantID: scope.AgentParticipantID, agentSessionID: scope.AgentSessionID,
			agentTurnID: scope.AgentTurnID, executionEpoch: scope.ExecutionEpoch,
		},
	})
	if err != nil {
		return "", fmt.Errorf("enqueue Agent Turn result delivery: %w", err)
	}
	return resultJobID, nil
}

// mustDecodePublishedTechnical returns the normalized form just encoded by
// encodeAgentTurnTechnicalResult, which always decodes.
func mustDecodePublishedTechnical(encoded json.RawMessage) AgentTurnTechnicalResult {
	technical, err := decodeAgentTurnTechnicalResult(encoded)
	if err != nil {
		panic(err)
	}
	return technical
}

func agentTurnResultRouteTx(ctx context.Context, tx pgx.Tx, turnID string) (AgentTurnResultRoute, error) {
	var route AgentTurnResultRoute
	if err := tx.QueryRow(ctx, `SELECT result_route FROM agent_turns WHERE id = $1`, turnID).Scan(&route); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrAgentTurnFenceLost
		}
		return "", fmt.Errorf("read Agent Turn result route: %w", err)
	}
	return route, nil
}

const agentTurnResultSelect = `
SELECT agent_turn_id::text, execution_epoch, route, result_job_id::text,
       COALESCE(execution_job_id::text, ''), COALESCE(execution_job_attempt_number, 0),
       COALESCE(execution_job_lease_owner, ''), COALESCE(execution_job_lease_token::text, ''),
       COALESCE(execution_owner_id, ''), COALESCE(execution_owner_token_sha256, ''::bytea),
       technical, digest, published_at, COALESCE(recovery_job_id::text, ''),
       COALESCE(recovery_job_kind, ''), COALESCE(recovery_job_attempt_number, 0),
       COALESCE(recovery_job_lease_owner, ''), COALESCE(recovery_job_lease_token::text, '')
FROM agent_turn_results `

func readAgentTurnResultTx(ctx context.Context, tx pgx.Tx, where string, args ...any) (agentTurnResultRecord, error) {
	var record agentTurnResultRecord
	var technical []byte
	err := tx.QueryRow(ctx, agentTurnResultSelect+where, args...).Scan(
		&record.AgentTurnID, &record.ExecutionEpoch, &record.Route, &record.ResultJobID,
		&record.executionJobID, &record.executionAttempt, &record.executionLeaseOwner,
		&record.executionLeaseToken, &record.executionOwnerID, &record.executionOwnerHash,
		&technical, &record.digest, &record.PublishedAt, &record.recoveryJobID,
		&record.recoveryJobKind, &record.recoveryJobAttempt, &record.recoveryJobLeaseOwner,
		&record.recoveryJobLeaseToken)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentTurnResultRecord{}, ErrAgentTurnResultNotFound
	}
	if err != nil {
		return agentTurnResultRecord{}, fmt.Errorf("read Agent Turn result checkpoint: %w", err)
	}
	record.Technical, err = decodeAgentTurnTechnicalResult(technical)
	if err != nil {
		return agentTurnResultRecord{}, err
	}
	if record.recovered() != (record.Technical.Recovery != nil) {
		return agentTurnResultRecord{}, fmt.Errorf("%w: recovery provenance does not match the technical ending", ErrAgentTurnResultInvalid)
	}
	record.Digest = hex.EncodeToString(record.digest)
	record.PublishedAt = record.PublishedAt.UTC()
	return record, nil
}

// GetAgentTurnResult reads the immutable checkpoint of one Turn/epoch.
func (store *Store) GetAgentTurnResult(ctx context.Context, turnID string, epoch int64) (AgentTurnResult, error) {
	if !validUUID(turnID) || epoch <= 0 {
		return AgentTurnResult{}, ErrAgentTurnResultNotFound
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return AgentTurnResult{}, fmt.Errorf("begin Agent Turn result read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	record, err := readAgentTurnResultTx(ctx, tx, `WHERE agent_turn_id = $1 AND execution_epoch = $2`, turnID, epoch)
	if err != nil {
		return AgentTurnResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnResult{}, fmt.Errorf("commit Agent Turn result read: %w", err)
	}
	return record.AgentTurnResult, nil
}

func validAgentTurnResultLease(lease JobLease) bool {
	return lease.Queue == AgentTurnResultQueue && lease.Kind == ConsumeAgentTurnResultJobKind &&
		validUUID(lease.ID) && validUUID(lease.LeaseToken) && lease.Attempt > 0 &&
		strings.TrimSpace(lease.LeaseOwner) != "" &&
		validUUID(lease.AgentTurnID) && lease.ExecutionEpoch > 0
}

// lockAgentTurnResultDeliveryTx locks the exact live delivery lease, the
// hierarchy, and the source Turn. The checkpoint and the completed execution job are immutable and only
// read.
func lockAgentTurnResultDeliveryTx(ctx context.Context, tx pgx.Tx, lease JobLease) (lockedAgentTurnResultDelivery, error) {
	if !validAgentTurnResultLease(lease) {
		return lockedAgentTurnResultDelivery{}, ErrJobLeaseLost
	}
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1 FOR UPDATE`, lease.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedAgentTurnResultDelivery{}, ErrJobLeaseLost
	}
	if err != nil {
		return lockedAgentTurnResultDelivery{}, fmt.Errorf("lock Agent Turn result delivery: %w", err)
	}
	var jobLive, attemptLive bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(lease_expires_at > clock_timestamp(), FALSE) FROM jobs WHERE id = $1`, job.ID).Scan(&jobLive); err != nil {
		return lockedAgentTurnResultDelivery{}, fmt.Errorf("check Agent Turn result delivery lease: %w", err)
	}
	if job.Queue != AgentTurnResultQueue || job.Kind != ConsumeAgentTurnResultJobKind || job.Status != JobLeased ||
		!jobLive || job.LeaseOwner != lease.LeaseOwner || job.LeaseToken != lease.LeaseToken ||
		job.AttemptCount != lease.Attempt || job.AgentParticipantID != lease.AgentParticipantID ||
		job.AgentSessionID != lease.AgentSessionID || job.AgentTurnID != lease.AgentTurnID ||
		job.ExecutionEpoch != lease.ExecutionEpoch {
		return lockedAgentTurnResultDelivery{}, ErrJobLeaseLost
	}
	err = tx.QueryRow(ctx, `
SELECT status = 'LEASED' AND lease_token = $3 AND lease_owner = $4 AND lease_expires_at > clock_timestamp()
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 FOR UPDATE`,
		job.ID, job.AttemptCount, job.LeaseToken, job.LeaseOwner).Scan(&attemptLive)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !attemptLive {
		return lockedAgentTurnResultDelivery{}, ErrJobLeaseLost
	}
	if err != nil {
		return lockedAgentTurnResultDelivery{}, fmt.Errorf("lock Agent Turn result delivery attempt: %w", err)
	}
	result, err := readAgentTurnResultTx(ctx, tx, `WHERE result_job_id = $1`, job.ID)
	if errors.Is(err, ErrAgentTurnResultNotFound) {
		return lockedAgentTurnResultDelivery{}, ErrJobLeaseLost
	}
	if err != nil {
		return lockedAgentTurnResultDelivery{}, err
	}
	if result.AgentTurnID != job.AgentTurnID || result.ExecutionEpoch != job.ExecutionEpoch {
		return lockedAgentTurnResultDelivery{}, ErrJobLeaseLost
	}
	var executionJob Job
	if result.unclaimed() {
		executionJob, err = scanJob(tx.QueryRow(ctx, jobSelect+` WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = $3`,
			job.AgentTurnID, job.ExecutionEpoch, RunAgentTurnJobKind))
	} else {
		executionJob, err = scanJob(tx.QueryRow(ctx, jobSelect+` WHERE id = $1`, result.executionJobID))
	}
	if err != nil {
		return lockedAgentTurnResultDelivery{}, fmt.Errorf("lock Agent Turn result source execution: %w", err)
	}
	// A live publication completed its execution job; fenced recovery ended it
	// as FAILED, or as SUCCEEDED when a live execution handed it to recovery.
	// A request cancelled before its claim cancelled its unclaimed job.
	executionEnded := !result.unclaimed() && executionJob.Status == JobSucceeded ||
		result.recovered() && executionJob.Status == JobFailed ||
		result.unclaimed() && executionJob.Status == JobCancelled && executionJob.AttemptCount == 0
	if executionJob.Kind != RunAgentTurnJobKind || !executionEnded ||
		executionJob.AttemptCount != result.executionAttempt || executionJob.AgentTurnID != job.AgentTurnID ||
		executionJob.ExecutionEpoch != job.ExecutionEpoch || executionJob.AgentParticipantID != job.AgentParticipantID ||
		executionJob.AgentSessionID != job.AgentSessionID {
		return lockedAgentTurnResultDelivery{}, ErrAgentTurnFenceLost
	}
	hierarchy, err := lockHierarchy(ctx, tx, hierarchyFromJob(executionJob))
	if err != nil {
		return lockedAgentTurnResultDelivery{}, err
	}
	turn, err := lockAgentTurn(ctx, tx, job.AgentTurnID)
	if err != nil {
		return lockedAgentTurnResultDelivery{}, err
	}
	turn.AgentParticipantID = executionJob.AgentParticipantID
	if turn.ExecutionEpoch != job.ExecutionEpoch || turn.AgentSessionID != job.AgentSessionID {
		return lockedAgentTurnResultDelivery{}, ErrAgentTurnFenceLost
	}
	return lockedAgentTurnResultDelivery{job: job, execution: executionJob, result: result, turn: turn, hierarchy: hierarchy}, nil
}

// requirePending accepts only the normal pending-result representation under
// current automation authority.
func (delivery lockedAgentTurnResultDelivery) requirePending() error {
	turn := delivery.turn
	// A request cancelled before its claim, or a Turn whose launch failed or
	// was cancelled before a runtime bound its Session, never activated the
	// Session, so it may still be CREATING.
	hierarchyAllows := delivery.hierarchy.allowsAcquisition()
	if !turn.active || turn.Status != AgentTurnSettling || turn.MutationAdmissionOpen ||
		turn.ownerID != "" || turn.ownerToken != "" || turn.leasePresent ||
		!hierarchyAllows || delivery.hierarchy.controlRevision != turn.ControlRevision {
		return ErrAgentTurnFenceLost
	}
	return nil
}

// acknowledgeAgentTurnResultDeliveryFailure releases a failed delivery
// attempt without marking the result consumed. Exhausted delivery keeps the
// result pending and its retries alive.
func (store *Store) acknowledgeAgentTurnResultDeliveryFailure(ctx context.Context, lease JobLease, cause error, retryDelay time.Duration) error {
	if cause == nil {
		return errors.New("acknowledge Agent Turn result delivery failure: cause is nil")
	}
	if retryDelay < 0 || retryDelay > maximumJobDelay {
		return fmt.Errorf("acknowledge Agent Turn result delivery failure: retry delay must be between zero and %s", maximumJobDelay)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Agent Turn result delivery failure acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	delivery, err := lockAgentTurnResultDeliveryTx(ctx, tx, lease)
	if err != nil {
		return err
	}
	job := delivery.job
	if job.AttemptCount >= job.MaxAttempts {
		continued, err := continueIrreversibleJobAfterExhaustionTx(ctx, tx, job)
		if err != nil {
			return err
		}
		if !continued {
			return ErrJobLeaseLost
		}
		retryDelay = turnexecution.ExhaustedRetryDelay(job.AttemptCount, retryDelay)
	}
	if err := failLeasedJobTx(ctx, tx, job, sanitizeAgentTurnDiagnostic(cause.Error()), retryDelay); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Agent Turn result delivery failure acknowledgement: %w", err)
	}
	return nil
}

// continueExhaustedAgentTurnResultDeliveryTx reports whether an exhausted
// delivery is still pending: a recovered result until its recovery settles,
// a live one while its Turn waits for interpretation.
func continueExhaustedAgentTurnResultDeliveryTx(ctx context.Context, tx pgx.Tx, job Job) (bool, error) {
	var status AgentTurnStatus
	var active, recovered, recoveryPending bool
	err := tx.QueryRow(ctx, `
SELECT turn.status, turn.active, result.recovery_job_id IS NOT NULL,
       turn.recovery_started_at IS NOT NULL AND turn.recovery_settled_at IS NULL
FROM agent_turn_results AS result
JOIN agent_turns AS turn ON turn.id = result.agent_turn_id AND turn.execution_epoch = result.execution_epoch
WHERE result.result_job_id = $1 AND result.agent_turn_id = $2 AND result.execution_epoch = $3
FOR UPDATE OF turn`, job.ID, job.AgentTurnID, job.ExecutionEpoch).Scan(&status, &active, &recovered, &recoveryPending)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrJobLeaseLost
	}
	if err != nil {
		return false, fmt.Errorf("inspect exhausted Agent Turn result delivery: %w", err)
	}
	if recovered {
		return !active && recoveryPending, nil
	}
	return active && status == AgentTurnSettling, nil
}

// ValidateAgentTurnResultRoutes fails closed when an admitted Turn, a Turn
// whose fenced recovery will publish its result, or a pending result uses a
// route without a registered consumer. It changes nothing: pending work is
// neither discarded nor mapped to another consumer.
func (store *Store) ValidateAgentTurnResultRoutes(ctx context.Context, registered ...AgentTurnResultRoute) error {
	accepted := make([]string, 0, len(registered))
	for _, route := range registered {
		if !store.resultRoutes[route] {
			return fmt.Errorf("%w: the Store cannot deliver route %q", ErrAgentTurnResultRouteUnregistered, route)
		}
		accepted = append(accepted, string(route))
	}
	rows, err := store.pool.Query(ctx, `
SELECT DISTINCT COALESCE(route, '') FROM (
    SELECT turn.result_route AS route FROM agent_turns AS turn
    WHERE turn.active OR (turn.recovery_started_at IS NOT NULL AND turn.recovery_settled_at IS NULL)
    UNION ALL
    SELECT result.route FROM agent_turn_results AS result
    JOIN jobs AS delivery ON delivery.id = result.result_job_id
    WHERE delivery.status IN ('AVAILABLE', 'LEASED')
) AS pending
WHERE route IS NULL OR NOT (route = ANY($1::text[]))`, accepted)
	if err != nil {
		return fmt.Errorf("validate Agent Turn result routes: %w", err)
	}
	defer rows.Close()
	var unregistered []string
	for rows.Next() {
		var route string
		if err := rows.Scan(&route); err != nil {
			return fmt.Errorf("validate Agent Turn result routes: %w", err)
		}
		if route == "" {
			route = "<none>"
		}
		unregistered = append(unregistered, route)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("validate Agent Turn result routes: %w", err)
	}
	if len(unregistered) != 0 {
		sort.Strings(unregistered)
		return fmt.Errorf("%w: %s", ErrAgentTurnResultRouteUnregistered, strings.Join(unregistered, ", "))
	}
	return nil
}

// completeAgentTurnResultDeliveryTx is the consumption acknowledgment of every
// route: under the exact delivery lease it records the consumption receipt
// and ends delivery. It runs in the transaction that commits the consumer's
// interpretation.
func completeAgentTurnResultDeliveryTx(ctx context.Context, tx pgx.Tx, job Job, receiptID string, result json.RawMessage) error {
	if receiptID == "" || strings.TrimSpace(receiptID) != receiptID || len(receiptID) > maximumConsumptionReceiptBytes {
		return fmt.Errorf("%w: consumption receipt identity", ErrAgentTurnResultInvalid)
	}
	attempt, err := tx.Exec(ctx, `
UPDATE job_attempts SET status = 'SUCCEEDED', finished_at = clock_timestamp(), result = $5
WHERE job_id = $1 AND lease_owner = $2 AND lease_token = $3 AND attempt_number = $4 AND status = 'LEASED'`,
		job.ID, job.LeaseOwner, job.LeaseToken, job.AttemptCount, result)
	if err != nil {
		return fmt.Errorf("complete Agent Turn result delivery attempt: %w", err)
	}
	if attempt.RowsAffected() != 1 {
		return ErrJobLeaseLost
	}
	completed, err := tx.Exec(ctx, `
UPDATE jobs SET status = 'SUCCEEDED', lease_owner = NULL, lease_token = NULL,
    leased_at = NULL, lease_expires_at = NULL, heartbeat_at = NULL,
    updated_at = clock_timestamp(), completed_at = clock_timestamp(), result = $4, last_error = NULL
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount, result)
	if err != nil {
		return fmt.Errorf("complete Agent Turn result delivery: %w", err)
	}
	if completed.RowsAffected() != 1 {
		return ErrJobLeaseLost
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_result_receipts (result_job_id, agent_turn_id, execution_epoch, receipt_id, result_job_attempt_number)
VALUES ($1, $2, $3, $4, $5)`, job.ID, job.AgentTurnID, job.ExecutionEpoch, receiptID, job.AttemptCount); err != nil {
		return fmt.Errorf("record Agent Turn result consumption receipt: %w", err)
	}
	return nil
}

// maxAgentTurnDiagnosticRunes bounds every technical diagnostic persisted
// with an Agent Turn result.
const maxAgentTurnDiagnosticRunes = 4096

func sanitizeAgentTurnDiagnostic(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > maxAgentTurnDiagnosticRunes {
		value = string(runes[:maxAgentTurnDiagnosticRunes])
	}
	return value
}

func validSettlementLease(lease AgentTurnLease) bool {
	return validUUID(lease.ID) && validUUID(lease.AgentParticipantID) && validUUID(lease.AgentSessionID) &&
		validUUID(lease.JobLease.ID) && validUUID(lease.JobLease.LeaseToken) && validUUID(lease.OwnerToken) &&
		lease.ExecutionEpoch > 0 && lease.ControlRevision > 0 && lease.JobLease.Attempt > 0 &&
		strings.TrimSpace(lease.JobLease.LeaseOwner) != "" && strings.TrimSpace(lease.OwnerID) != ""
}

// lockLiveAgentTurnPublication locks the exact live execution authority of a
// stopped Turn whose mutation admission closed with every mutation settled.
func lockLiveAgentTurnPublication(ctx context.Context, tx pgx.Tx, lease AgentTurnLease) (Job, lockedTurn, error) {
	job, err := lockAgentTurnJob(ctx, tx, lease.JobLease, true)
	if err != nil || job.LeaseOwner != lease.JobLease.LeaseOwner || !sameAgentTurnExecutionIdentity(job, lease) {
		return Job{}, lockedTurn{}, ErrAgentTurnFenceLost
	}
	hierarchy, err := lockHierarchy(ctx, tx, hierarchyFromJob(job))
	if err != nil {
		return Job{}, lockedTurn{}, err
	}
	turn, err := lockAgentTurn(ctx, tx, lease.ID)
	if err != nil {
		return Job{}, lockedTurn{}, err
	}
	turn.AgentParticipantID = job.AgentParticipantID
	// A pre-launch failure or cancellation publishes while the Session is
	// still CREATING; the lease fence below is the same as for ACTIVE.
	if !hierarchy.allowsAcquisition() || hierarchy.controlRevision != lease.ControlRevision || !turn.active ||
		turn.AgentParticipantID != lease.AgentParticipantID || turn.AgentSessionID != lease.AgentSessionID ||
		turn.ExecutionEpoch != lease.ExecutionEpoch || turn.ControlRevision != lease.ControlRevision ||
		turn.ownerID != lease.OwnerID || turn.ownerToken != lease.OwnerToken || !turn.leaseLive {
		return Job{}, lockedTurn{}, ErrAgentTurnFenceLost
	}
	if turn.MutationAdmissionOpen {
		return Job{}, lockedTurn{}, ErrMutationAdmissionClosed
	}
	// A Turn whose ledger held unresolved mutations at close is RECONCILING.
	// It never publishes: its execution hands the Turn to recovery, which
	// reconciles those mutations.
	if turn.Status == AgentTurnReconciling {
		return Job{}, lockedTurn{}, ErrAgentTurnMutationsUnsettled
	}
	if turn.Status != AgentTurnSettling {
		return Job{}, lockedTurn{}, ErrAgentTurnFenceLost
	}
	var admissionClosed, unsettled bool
	if err := tx.QueryRow(ctx, `
SELECT mutation_admission_closed_at IS NOT NULL,
       EXISTS (SELECT 1 FROM tool_invocations WHERE agent_turn_id = $1
           AND execution_epoch = $2 AND kind = 'MUTATION'
           AND state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING'))
FROM agent_turns WHERE id = $1`, turn.ID, turn.ExecutionEpoch).Scan(&admissionClosed, &unsettled); err != nil {
		return Job{}, lockedTurn{}, fmt.Errorf("inspect Agent Turn publication barrier: %w", err)
	}
	if !admissionClosed {
		return Job{}, lockedTurn{}, ErrMutationAdmissionClosed
	}
	if unsettled {
		return Job{}, lockedTurn{}, ErrAgentTurnMutationsUnsettled
	}
	if err := lockAgentTurnSlots(ctx, tx); err != nil {
		return Job{}, lockedTurn{}, err
	}
	var slotLive bool
	err = tx.QueryRow(ctx, `
SELECT lease_expires_at > clock_timestamp() FROM agent_turn_slots
WHERE agent_turn_id = $1 AND agent_session_id = $2 AND execution_epoch = $3
  AND control_revision = $4 AND owner_id = $5 AND owner_token = $6 FOR UPDATE`,
		turn.ID, turn.AgentSessionID, turn.ExecutionEpoch, turn.ControlRevision,
		lease.OwnerID, lease.OwnerToken).Scan(&slotLive)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !slotLive {
		return Job{}, lockedTurn{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return Job{}, lockedTurn{}, fmt.Errorf("lock Agent Turn publication slot: %w", err)
	}
	return job, turn, nil
}
