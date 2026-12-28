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

// TurnRequests is the neutral Turn submission port. The provisioned owner of
// the request's Session owns every Turn admitted into it; a request for a
// Session that was never provisioned is ErrTurnRequestInvalid.
func (store *Store) TurnRequests() turnexecution.TurnRequests {
	return &turnRequests{store: store}
}

type turnRequests struct {
	store *Store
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

	hierarchy, identity, err := lockTurnRequestSessionTx(ctx, tx, canonical.SessionID)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	// A retry names a request of its own Session, and its Turn continues the
	// operation lineage of that request's Turn. The retried request has
	// ended once the Session is no longer busy, which the check below
	// requires.
	var lineageRoot *string
	if canonical.RetryOf != "" {
		var root string
		err := tx.QueryRow(ctx, `
SELECT COALESCE(turn.lineage_root_turn_id, turn.id)::text
FROM agent_turn_requests AS request
JOIN agent_turns AS turn ON turn.id = request.agent_turn_id
WHERE request.id = $1 AND request.agent_session_id = $2`, canonical.RetryOf, identity.sessionID).Scan(&root)
		if errors.Is(err, pgx.ErrNoRows) {
			return turnexecution.TurnAcceptance{}, fmt.Errorf("%w: a retry names a request of its own Session", turnexecution.ErrTurnRequestInvalid)
		}
		if err != nil {
			return turnexecution.TurnAcceptance{}, fmt.Errorf("read retried Turn request: %w", err)
		}
		lineageRoot = &root
	}
	busy, err := sessionHasUnfinishedTurnTx(ctx, tx, identity)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	if busy {
		return turnexecution.TurnAcceptance{}, turnexecution.ErrSessionBusy
	}
	turnID, err := requests.store.admitTurnRequestTx(ctx, tx, identity, hierarchy, route, lineageRoot)
	if err != nil {
		return turnexecution.TurnAcceptance{}, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_requests (id, agent_turn_id, agent_session_id, route, intent, capabilities, digest, retry_of)
VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''))`, canonical.ID, turnID, identity.sessionID, route,
		[]byte(canonical.Intent), capabilities, canonical.Digest, canonical.RetryOf); err != nil {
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

// lockTurnRequestSessionTx locks the provisioned Participant and the Session
// of a request and requires that the Session admits automation Turns.
func lockTurnRequestSessionTx(ctx context.Context, tx pgx.Tx, sessionID string) (lockedHierarchy, hierarchyIdentity, error) {
	identity := hierarchyIdentity{sessionID: sessionID}
	if !validUUID(sessionID) {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("%w: unknown Session", turnexecution.ErrTurnRequestInvalid)
	}
	err := tx.QueryRow(ctx, `SELECT agent_participant_id::text FROM agent_sessions WHERE id = $1`, sessionID).Scan(&identity.participantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("%w: unknown Session", turnexecution.ErrTurnRequestInvalid)
	}
	if err != nil {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("read Turn request Session: %w", err)
	}
	hierarchy, err := lockHierarchy(ctx, tx, identity)
	if errors.Is(err, ErrAgentTurnHierarchyInactive) {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("%w: the Session's Participant does not admit Turns", turnexecution.ErrTurnRequestInvalid)
	}
	if err != nil {
		return lockedHierarchy{}, hierarchyIdentity{}, err
	}
	if !hierarchy.allowsAcquisition() || hierarchy.controlRevision <= 0 {
		return lockedHierarchy{}, hierarchyIdentity{}, fmt.Errorf("%w: the Session does not admit Turns", turnexecution.ErrTurnRequestInvalid)
	}
	return hierarchy, identity, nil
}

// sessionHasUnfinishedTurnTx reports whether the Session has an unfinished
// Turn: accepted and not yet claimed, executing, recovering, or with a
// result pending consumption, or unsettled mutations.
func sessionHasUnfinishedTurnTx(ctx context.Context, tx pgx.Tx, identity hierarchyIdentity) (bool, error) {
	var active, recovering, mutations bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_turns WHERE agent_session_id = $1 AND active)`,
		identity.sessionID).Scan(&active); err != nil {
		return false, fmt.Errorf("check Session Turns: %w", err)
	}
	if err := tx.QueryRow(ctx, unsettledRecoveryForSessionSQL, identity.sessionID).Scan(&recovering); err != nil {
		return false, fmt.Errorf("check Session recovery: %w", err)
	}
	if err := tx.QueryRow(ctx, unsettledMutationsForSessionSQL, identity.sessionID).Scan(&mutations); err != nil {
		return false, fmt.Errorf("check Session mutations: %w", err)
	}
	return active || recovering || mutations, nil
}

// admitTurnRequestTx inserts the admitted Agent Turn of a neutral request
// with its execution job. lineageRoot is the first Turn of the operation
// lineage that a retry continues, or nil for a Turn that starts its own.
func (store *Store) admitTurnRequestTx(ctx context.Context, tx pgx.Tx, identity hierarchyIdentity, hierarchy lockedHierarchy, route AgentTurnResultRoute, lineageRoot *string) (string, error) {
	var turnNumber, executionEpoch int64
	if err := tx.QueryRow(ctx, `SELECT next_turn_number, next_execution_epoch FROM agent_sessions WHERE id = $1`,
		identity.sessionID).Scan(&turnNumber, &executionEpoch); err != nil {
		return "", fmt.Errorf("read Session Turn sequence: %w", err)
	}
	if turnNumber <= 0 || executionEpoch <= 0 {
		return "", fmt.Errorf("%w: the Session's Turn sequence is invalid", turnexecution.ErrTurnRequestInvalid)
	}
	turnID, err := randomUUID()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turns (id, agent_session_id, turn_number, execution_epoch, status, active, control_revision, result_route, lineage_root_turn_id)
VALUES ($1, $2, $3, $4, 'QUEUED', TRUE, $5, $6, $7)`,
		turnID, identity.sessionID, turnNumber, executionEpoch, hierarchy.controlRevision, route, lineageRoot); err != nil {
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
			agentParticipantID: identity.participantID, agentSessionID: identity.sessionID,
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
// unchanged.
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
	if errors.Is(err, pgx.ErrNoRows) {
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

// Queued implements turnexecution.TurnRequests. A Turn whose cancellation met a
// concurrent claim (publishUnclaimedCancellationTx) is still QUEUED, but its request
// is cancelled.
func (requests *turnRequests) Queued(ctx context.Context, requestIDs []string) (map[string]bool, error) {
	rows, err := requests.store.pool.Query(ctx, `
SELECT request.id
FROM agent_turn_requests AS request
JOIN agent_turns AS turn ON turn.id = request.agent_turn_id
WHERE request.id = ANY($1) AND turn.status = 'QUEUED' AND request.cancellation_requested_at IS NULL`, requestIDs)
	if err != nil {
		return nil, fmt.Errorf("read the queued Turn requests: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read the queued Turn requests: %w", err)
	}
	queued := make(map[string]bool, len(ids))
	for _, id := range ids {
		queued[id] = true
	}
	return queued, nil
}

// publishUnclaimedCancellationTx publishes the cancelled result of a Turn
// whose execution job is still unclaimed. The hierarchy is locked before the
// job, which is skipped when a concurrent claim holds it: that execution then
// learns of the cancellation through Refresh.
func (store *Store) publishUnclaimedCancellationTx(ctx context.Context, tx pgx.Tx, turnID string, route AgentTurnResultRoute) error {
	var identity hierarchyIdentity
	err := tx.QueryRow(ctx, `
SELECT session.agent_participant_id::text, turn.agent_session_id::text
FROM agent_turns AS turn JOIN agent_sessions AS session ON session.id = turn.agent_session_id
WHERE turn.id = $1`, turnID).Scan(&identity.participantID, &identity.sessionID)
	if err != nil {
		return fmt.Errorf("read cancelled Agent Turn: %w", err)
	}
	if _, err := lockHierarchy(ctx, tx, identity); err != nil {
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
INSERT INTO agent_turn_results (agent_turn_id, execution_epoch, route, result_job_id, technical, digest)
VALUES ($1, $2, $3, $4, $5, $6)`, turn.ID, turn.ExecutionEpoch, route, resultJobID, technicalJSON, digest); err != nil {
		return fmt.Errorf("persist cancelled Agent Turn result checkpoint: %w", err)
	}
	return nil
}

// readTurnRequestTx reads the canonical neutral request of one admitted Turn.
// A stored request that no longer canonicalizes to its recorded digest is
// corrupt durable state.
func readTurnRequestTx(ctx context.Context, tx pgx.Tx, turnID string) (turnexecution.TurnRequest, error) {
	var request turnexecution.TurnRequest
	var intent, capabilities []byte
	var digest string
	err := tx.QueryRow(ctx, `
SELECT id, agent_session_id::text, route, intent, capabilities, digest, COALESCE(retry_of, '')
FROM agent_turn_requests WHERE agent_turn_id = $1`, turnID).Scan(
		&request.ID, &request.SessionID, &request.Route, &intent, &capabilities, &digest, &request.RetryOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return turnexecution.TurnRequest{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return turnexecution.TurnRequest{}, fmt.Errorf("read Turn request: %w", err)
	}
	request.Intent = intent
	if err := json.Unmarshal(capabilities, &request.Capabilities); err != nil {
		return turnexecution.TurnRequest{}, fmt.Errorf("decode Turn request capabilities: %w", err)
	}
	canonical, err := turnexecution.Canonicalize(request)
	if err != nil || canonical.Digest != digest {
		return turnexecution.TurnRequest{}, fmt.Errorf("Turn request %s does not match its recorded digest", request.ID)
	}
	return canonical.TurnRequest, nil
}
