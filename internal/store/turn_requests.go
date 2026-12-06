package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// cancelledBeforeClaimDiagnostic is the technical diagnostic of a request
// cancelled before its execution was claimed.
const cancelledBeforeClaimDiagnostic = "The Turn request was cancelled before its execution was claimed; no Runtime Process was launched."

var _ turnexecution.TurnRequests = (*turnRequests)(nil)

// TurnRequests binds neutral Turn request submission to one owner: the
// legacy application record (Workflow Attempt, Stage, Purpose, and Agent
// Profile provenance) of one Agent Session. Phase-one persistence stays
// Workflow-keyed, so every admitted Turn is an ordinary Agent Turn of that
// owner. A request for another Session is ErrTurnRequestInvalid; the legacy
// route is admitted only by legacy preparation.
func (store *Store) TurnRequests(owner AgentTurnSpec) turnexecution.TurnRequests {
	return &turnRequests{store: store, owner: owner}
}

type turnRequests struct {
	store *Store
	owner AgentTurnSpec
}

// Submit implements turnexecution.TurnRequests. Validation, route
// registration, and identity replay or conflict are decided before the
// Session's availability; a refused request records nothing.
func (requests *turnRequests) Submit(ctx context.Context, submitted turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	canonical, err := turnexecution.Canonicalize(submitted)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	route := AgentTurnResultRoute(canonical.Route)
	if route == LegacyAgentTurnResultRoute {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: the legacy route is admitted only by legacy preparation", turnexecution.ErrTurnRequestInvalid)
	}
	if !requests.store.resultRoutes[route] {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: %s", turnexecution.ErrResultRouteUnregistered, route)
	}
	capabilities, err := json.Marshal(canonical.Capabilities)
	if err != nil {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: %v", turnexecution.ErrTurnRequestInvalid, err)
	}
	tx, err := requests.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("begin Turn request submission: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockTurnRequestIdentityTx(ctx, tx, canonical.ID); err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	var existingTurnID, existingDigest string
	err = tx.QueryRow(ctx, `SELECT agent_turn_id::text, digest FROM agent_turn_requests WHERE id = $1`, canonical.ID).Scan(&existingTurnID, &existingDigest)
	if err == nil {
		if existingDigest != canonical.Digest {
			return turnexecution.TurnAcceptance{}, turnexecution.ErrTurnRequestConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return turnexecution.TurnAcceptance{}, fmt.Errorf("commit replayed Turn request: %w", err)
		}
		return turnexecution.TurnAcceptance{RequestID: canonical.ID, AgentTurnID: existingTurnID, Existing: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("read Turn request: %w", err)
	}

	owner := requests.owner
	if canonical.SessionID != owner.AgentSessionID || !validUUID(owner.AgentSessionID) || !validUUID(owner.WorkflowAttemptID) ||
		owner.RetryOfTurnID != "" {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: the request's Session is not this owner's Session", turnexecution.ErrTurnRequestInvalid)
	}
	hierarchy, identity, err := lockTurnRequestOwnerTx(ctx, tx, owner)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	busy, err := sessionHasUnfinishedTurnTx(ctx, tx, identity)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	if busy {
		return turnexecution.TurnAcceptance{}, turnexecution.ErrSessionBusy
	}
	turnID, err := requests.store.admitTurnRequestTx(ctx, tx, owner, identity, hierarchy, route)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_requests (id, agent_turn_id, agent_session_id, route, intent, capabilities, digest)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, canonical.ID, turnID, identity.sessionID, route,
		[]byte(canonical.Intent), capabilities, canonical.Digest); err != nil {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("record Turn request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return turnexecution.TurnAcceptance{}, fmt.Errorf("commit Turn request submission: %w", err)
	}
	return turnexecution.TurnAcceptance{RequestID: canonical.ID, AgentTurnID: turnID}, nil
}

// lockTurnRequestIdentityTx serializes submission and cancellation of one
// request identity across every owner.
func lockTurnRequestIdentityTx(ctx context.Context, tx pgx.Tx, requestID string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "agent-turn-request:"+requestID); err != nil {
		return fmt.Errorf("serialize Turn request: %w", err)
	}
	return nil
}

// lockTurnRequestOwnerTx locks the owner's hierarchy, Workflow first, and
// requires that it admits automation Turns.
func lockTurnRequestOwnerTx(ctx context.Context, tx pgx.Tx, owner AgentTurnSpec) (lockedHierarchy, hierarchyIdentity, error) {
	identity := hierarchyIdentity{attemptID: owner.WorkflowAttemptID, sessionID: owner.AgentSessionID}
	err := tx.QueryRow(ctx, `
SELECT participant.workflow_id::text, participant.id::text
FROM agent_sessions AS session
JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
JOIN workflow_attempts AS attempt ON attempt.workflow_id = participant.workflow_id
WHERE session.id = $1 AND attempt.id = $2`, owner.AgentSessionID, owner.WorkflowAttemptID).Scan(
		&identity.workflowID, &identity.assignmentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("%w: unknown Session owner", turnexecution.ErrTurnRequestInvalid)
	}
	if err != nil {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("read Turn request owner: %w", err)
	}
	hierarchy, err := lockHierarchy(ctx, tx, identity, identity.attemptID)
	if err != nil {
		return lockedHierarchy{}, hierarchyIdentity{}, err
	}
	if !workflowAllowsTurns(hierarchy.workflowStatus) || !hierarchy.attemptActive || hierarchy.assignmentStatus != "ACTIVE" ||
		hierarchy.controlOwner != SessionControlAutomation || hierarchy.controlRevision <= 0 ||
		hierarchy.sessionStatus != AgentSessionCreating && hierarchy.sessionStatus != AgentSessionActive {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("%w: the Session owner does not admit Turns", turnexecution.ErrTurnRequestInvalid)
	}
	return hierarchy, identity, nil
}

// sessionHasUnfinishedTurnTx reports whether the Session or its Workflow has
// an unfinished Turn: accepted and not yet claimed, executing, recovering, or
// with a result pending consumption, or unsettled mutations.
func sessionHasUnfinishedTurnTx(ctx context.Context, tx pgx.Tx, identity hierarchyIdentity) (bool, error) {
	var active, recovering, mutations bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_turns WHERE (agent_session_id = $1 OR workflow_id = $2) AND active)`,
		identity.sessionID, identity.workflowID).Scan(&active); err != nil {
		return false, fmt.Errorf("check Session Turns: %w", err)
	}
	if err := tx.QueryRow(ctx, unsettledRecoveryForWorkflowSQL, identity.workflowID).Scan(&recovering); err != nil {
		return false, fmt.Errorf("check Session recovery: %w", err)
	}
	if err := tx.QueryRow(ctx, unsettledMutationsForSessionSQL, identity.sessionID).Scan(&mutations); err != nil {
		return false, fmt.Errorf("check Session mutations: %w", err)
	}
	return active || recovering || mutations, nil
}

// admitTurnRequestTx inserts the admitted Agent Turn of a neutral request
// with its execution job, as legacy preparation admits its Turns.
func (store *Store) admitTurnRequestTx(ctx context.Context, tx pgx.Tx, owner AgentTurnSpec, identity hierarchyIdentity, hierarchy lockedHierarchy, route AgentTurnResultRoute) (string, error) {
	var turnNumber, executionEpoch int64
	if err := tx.QueryRow(ctx, `SELECT next_turn_number, next_execution_epoch FROM agent_sessions WHERE id = $1`,
		identity.sessionID).Scan(&turnNumber, &executionEpoch); err != nil {
		return "", fmt.Errorf("read Session Turn sequence: %w", err)
	}
	if turnNumber <= 0 || executionEpoch <= 0 {
		return "", fmt.Errorf("%w: the Session's Turn sequence is invalid", turnexecution.ErrTurnRequestInvalid)
	}
	turnConfiguration := owner.TurnConfiguration
	if len(turnConfiguration) == 0 {
		turnConfiguration = json.RawMessage(`{}`)
	}
	turnConfiguration, err := canonicalJSON(turnConfiguration)
	if err != nil || turnConfiguration[0] != '{' {
		return "", fmt.Errorf("%w: the owner's Turn configuration is not a JSON object", turnexecution.ErrTurnRequestInvalid)
	}
	turnID, err := randomUUID()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turns (
    id, workflow_id, agent_session_id, workflow_attempt_id, turn_number, execution_epoch,
    operation_lineage_id, status, active, control_revision, agent_profile_commit_sha,
    agent_profile_content_sha256, agent_profile_config, turn_configuration, stage_id, purpose,
    change_proposal_id, expected_head_sha, result_route
)
VALUES ($1, $2, $3, $4, $5, $6, $1, 'QUEUED', TRUE, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		turnID, identity.workflowID, identity.sessionID, identity.attemptID, turnNumber, executionEpoch,
		hierarchy.controlRevision, owner.AgentProfileCommitSHA, owner.AgentProfileContentSHA256, owner.AgentProfileConfig,
		turnConfiguration, owner.Stage, owner.Purpose, nullableString(owner.ChangeProposalID),
		nullableString(owner.ExpectedHeadSHA), route); err != nil {
		return "", fmt.Errorf("insert admitted Agent Turn: %w", err)
	}
	advanced, err := tx.Exec(ctx, `
UPDATE agent_sessions
SET next_turn_number = next_turn_number + 1, next_execution_epoch = next_execution_epoch + 1,
    updated_at = clock_timestamp()
WHERE id = $1 AND control_owner = 'AUTOMATION' AND control_revision = $2
  AND status IN ('CREATING', 'ACTIVE')`, identity.sessionID, hierarchy.controlRevision)
	if err != nil {
		return "", fmt.Errorf("advance Session Turn sequence: %w", err)
	}
	if advanced.RowsAffected() != 1 {
		return "", fmt.Errorf("%w: the Session's control changed", turnexecution.ErrTurnRequestInvalid)
	}
	payload, err := json.Marshal(map[string]any{
		"agent_turn_id": turnID, "agent_session_id": identity.sessionID,
		"execution_epoch": executionEpoch, "control_revision": hierarchy.controlRevision,
	})
	if err != nil {
		return "", err
	}
	if _, err := insertJobTx(ctx, tx, jobInsert{
		queue: AgentTurnQueue, kind: RunAgentTurnJobKind, payload: payload,
		maxAttempts: 1, idempotencyKey: "run-agent-turn:" + turnID,
		scope: jobInsertScope{
			workflowID: identity.workflowID, workflowAttemptID: identity.attemptID,
			agentParticipantID: identity.assignmentID, agentSessionID: identity.sessionID,
			agentTurnID: turnID, executionEpoch: executionEpoch,
		},
	}); err != nil {
		return "", fmt.Errorf("enqueue admitted Agent Turn: %w", err)
	}
	return turnID, nil
}

// Cancel implements turnexecution.TurnRequests. It records the cancellation
// request once. A request whose execution job is still unclaimed is never
// launched: its job is cancelled and its cancelled technical result is
// published at once. An executing Turn keeps its authority and learns of
// the request through Refresh. A published, recovering, or consumed Turn is
// unchanged. Issue closure keeps its own CANCELLING ownership.
func (requests *turnRequests) Cancel(ctx context.Context, requestID string) (turnexecution.TurnCancellation, error) {
	tx, err := requests.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return turnexecution.TurnCancellation{}, fmt.Errorf("begin Turn request cancellation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockTurnRequestIdentityTx(ctx, tx, requestID); err != nil {
		return turnexecution.TurnCancellation{}, err
	}
	var turnID, sessionID string
	var route AgentTurnResultRoute
	err = tx.QueryRow(ctx, `SELECT agent_turn_id::text, agent_session_id::text, route FROM agent_turn_requests WHERE id = $1`,
		requestID).Scan(&turnID, &sessionID, &route)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && sessionID != requests.owner.AgentSessionID {
		return turnexecution.TurnCancellation{}, fmt.Errorf("%w: unknown request", turnexecution.ErrTurnRequestInvalid)
	}
	if err != nil {
		return turnexecution.TurnCancellation{}, fmt.Errorf("read Turn request: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE agent_turn_requests SET cancellation_requested_at = clock_timestamp()
WHERE id = $1 AND cancellation_requested_at IS NULL`, requestID); err != nil {
		return turnexecution.TurnCancellation{}, fmt.Errorf("record Turn cancellation request: %w", err)
	}
	if err := requests.store.publishUnclaimedCancellationTx(ctx, tx, turnID, route); err != nil {
		return turnexecution.TurnCancellation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return turnexecution.TurnCancellation{}, fmt.Errorf("commit Turn request cancellation: %w", err)
	}
	return turnexecution.TurnCancellation{RequestID: requestID, AgentTurnID: turnID}, nil
}

// publishUnclaimedCancellationTx publishes the cancelled result of a Turn
// whose execution job is still unclaimed. The Workflow is locked before the
// job, which is skipped when a concurrent claim holds it: that execution then
// learns of the cancellation through Refresh.
func (store *Store) publishUnclaimedCancellationTx(ctx context.Context, tx pgx.Tx, turnID string, route AgentTurnResultRoute) error {
	var identity hierarchyIdentity
	err := tx.QueryRow(ctx, `
SELECT turn.workflow_id::text, turn.workflow_attempt_id::text, session.agent_participant_id::text, turn.agent_session_id::text
FROM agent_turns AS turn JOIN agent_sessions AS session ON session.id = turn.agent_session_id
WHERE turn.id = $1`, turnID).Scan(&identity.workflowID, &identity.attemptID, &identity.assignmentID, &identity.sessionID)
	if err != nil {
		return fmt.Errorf("read cancelled Agent Turn: %w", err)
	}
	if _, err := lockHierarchy(ctx, tx, identity, identity.attemptID); err != nil {
		return err
	}
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+`
WHERE agent_turn_id = $1 AND kind = $2 AND status = 'AVAILABLE' AND attempt_count = 0
FOR UPDATE SKIP LOCKED`, turnID, RunAgentTurnJobKind))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock unclaimed Agent Turn execution: %w", err)
	}
	turn, err := lockAgentTurn(ctx, tx, turnID)
	if err != nil {
		return err
	}
	if !turn.active || turn.Status != AgentTurnQueued || turn.ownerToken != "" || turn.ExecutionEpoch != job.ExecutionEpoch {
		return nil
	}
	if _, err := tx.Exec(ctx, `
UPDATE jobs SET status = 'CANCELLED', updated_at = clock_timestamp(), completed_at = clock_timestamp(), last_error = $2
WHERE id = $1 AND status = 'AVAILABLE' AND attempt_count = 0`, job.ID, cancelledBeforeClaimDiagnostic); err != nil {
		return fmt.Errorf("cancel unclaimed Agent Turn execution: %w", err)
	}
	settled, err := tx.Exec(ctx, `
UPDATE agent_turns
SET status = 'SETTLING', mutation_admission_closed_at = clock_timestamp(),
    prompt_error_class = 'CANCELLATION', prompt_recorded_at = clock_timestamp()
WHERE id = $1 AND execution_epoch = $2 AND active AND status = 'QUEUED' AND owner_token IS NULL`, turn.ID, turn.ExecutionEpoch)
	if err != nil {
		return fmt.Errorf("settle cancelled Agent Turn: %w", err)
	}
	if settled.RowsAffected() != 1 {
		return ErrAgentTurnFenceLost
	}
	_, technicalJSON, err := encodeAgentTurnTechnicalResult(AgentTurnTechnicalResult{
		PromptError: string(turnexecution.PromptErrorCancellation), PromptDiagnostic: cancelledBeforeClaimDiagnostic,
	})
	if err != nil {
		return err
	}
	digest, err := agentTurnResultDigest(turn.ID, turn.ExecutionEpoch, technicalJSON)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAgentTurnResultInvalid, err)
	}
	resultJobID, err := store.enqueueAgentTurnResultDeliveryTx(ctx, tx, job, route)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_results (agent_turn_id, execution_epoch, workflow_id, route, result_job_id, technical, digest)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, turn.ID, turn.ExecutionEpoch, job.WorkflowID, route, resultJobID, technicalJSON, digest); err != nil {
		return fmt.Errorf("persist cancelled Agent Turn result checkpoint: %w", err)
	}
	return nil
}
