package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// recoveredAgentTurnState is the durable recovery barrier of a fenced Turn.
type recoveredAgentTurnState struct {
	stopJobID, reconcileJobID, continuation string
	originalOwnerID                         string
	originalOwnerHash                       []byte
	recoveryStartedAt                       time.Time
	settled, runtimeStopped, runtimeOOM     bool
	unsettledMutations                      bool
	stopStatus, reconcileStatus             JobStatus
}

func readRecoveredAgentTurnStateTx(ctx context.Context, tx pgx.Tx, turnID string, epoch int64) (recoveredAgentTurnState, error) {
	var state recoveredAgentTurnState
	err := tx.QueryRow(ctx, `
SELECT turn.stop_runtime_job_id::text, COALESCE(turn.reconcile_mutations_job_id::text, ''),
       turn.recovery_continuation, turn.recovery_started_at, turn.recovery_settled_at IS NOT NULL,
       turn.runtime_stopped_at IS NOT NULL, turn.runtime_oom_resource_ref IS NOT NULL,
       COALESCE(turn.recovery_original_owner_id, ''),
       COALESCE(turn.recovery_original_owner_token_sha256, ''::bytea),
       (SELECT status FROM jobs WHERE id = turn.stop_runtime_job_id),
       COALESCE((SELECT status FROM jobs WHERE id = turn.reconcile_mutations_job_id), 'SUCCEEDED'),
       EXISTS (SELECT 1 FROM tool_invocations
               WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch
                 AND kind = 'MUTATION' AND state IN ('RESERVED', 'IN_FLIGHT', 'UNKNOWN', 'RECONCILING'))
FROM agent_turns AS turn
WHERE turn.id = $1 AND turn.execution_epoch = $2 AND turn.recovery_started_at IS NOT NULL`, turnID, epoch).Scan(
		&state.stopJobID, &state.reconcileJobID, &state.continuation, &state.recoveryStartedAt,
		&state.settled, &state.runtimeStopped, &state.runtimeOOM, &state.originalOwnerID,
		&state.originalOwnerHash, &state.stopStatus, &state.reconcileStatus, &state.unsettledMutations)
	if errors.Is(err, pgx.ErrNoRows) {
		return recoveredAgentTurnState{}, ErrAgentTurnRecoveryFenceLost
	}
	if err != nil {
		return recoveredAgentTurnState{}, fmt.Errorf("inspect Agent Turn recovery barrier: %w", err)
	}
	return state, nil
}

// barriersClosed reports whether the stop and mutation-reconciliation
// barriers both succeeded and every recovered mutation is terminal.
func (state recoveredAgentTurnState) barriersClosed() bool {
	return state.runtimeStopped && state.stopStatus == JobSucceeded && state.reconcileStatus == JobSucceeded &&
		!state.unsettledMutations
}

// completeAgentTurnRecoveryBarrierTx runs in the transaction that succeeded
// the caller's exact stop or mutation-reconciliation recovery job. When that
// acknowledgment closes the last recovery barrier, it publishes the recovered
// technical result with its result-ready job for the Turn's registered result
// consumer: the Turn stays inactive with its recovery pending until the
// result is consumed. exhaustion is the mutation-reconciliation exhaustion
// fact, if the caller recorded one.
func (store *Store) completeAgentTurnRecoveryBarrierTx(ctx context.Context, tx pgx.Tx, authority Job, exhaustion string) error {
	if authority.Kind != StopStaleRuntimeJobKind && authority.Kind != ReconcileAgentTurnMutationsJobKind ||
		exhaustion != "" && authority.Kind != ReconcileAgentTurnMutationsJobKind {
		return ErrAgentTurnRecoveryFenceLost
	}
	turn, err := lockAgentTurn(ctx, tx, authority.AgentTurnID)
	if err != nil {
		return err
	}
	state, err := readRecoveredAgentTurnStateTx(ctx, tx, turn.ID, authority.ExecutionEpoch)
	if err != nil {
		return err
	}
	if state.settled {
		return nil
	}
	registeredAuthority := authority.Kind == StopStaleRuntimeJobKind && authority.ID == state.stopJobID ||
		authority.Kind == ReconcileAgentTurnMutationsJobKind && authority.ID == state.reconcileJobID
	if !registeredAuthority || authority.Status != JobLeased || authority.AttemptCount <= 0 ||
		authority.LeaseOwner == "" || authority.LeaseToken == "" {
		return ErrAgentTurnRecoveryFenceLost
	}
	var authorityAttemptOwner, authorityAttemptToken, authorityAttemptStatus string
	if err := tx.QueryRow(ctx, `
SELECT lease_owner, lease_token::text, status
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2`,
		authority.ID, authority.AttemptCount).Scan(
		&authorityAttemptOwner, &authorityAttemptToken, &authorityAttemptStatus,
	); err != nil || authorityAttemptOwner != authority.LeaseOwner ||
		authorityAttemptToken != authority.LeaseToken || authorityAttemptStatus != string(JobSucceeded) {
		return ErrAgentTurnRecoveryFenceLost
	}
	if !state.barriersClosed() {
		if exhaustion != "" {
			return ErrAgentTurnRecoveryFenceLost
		}
		return nil
	}
	if state.continuation != recoveryContinuationPendingResult {
		return ErrAgentTurnRecoveryFenceLost
	}
	return store.publishRecoveredAgentTurnResultTx(ctx, tx, authority, turn, state, AgentTurnRecoveryEnding{
		RuntimeOOM: state.runtimeOOM, MutationReconciliationExhausted: exhaustion != "",
		MutationReconciliationDiagnostic: exhaustion,
	})
}

// publishRecoveredAgentTurnResultTx inserts the immutable recovered result
// checkpoint and its result-ready job. The checkpoint keeps the original
// execution authority and the acknowledging recovery job as provenance.
func (store *Store) publishRecoveredAgentTurnResultTx(ctx context.Context, tx pgx.Tx, authority Job, turn lockedTurn, state recoveredAgentTurnState, ending AgentTurnRecoveryEnding) error {
	if state.originalOwnerID == "" || len(state.originalOwnerHash) != sha256.Size {
		return ErrAgentTurnRecoveryFenceLost
	}
	var identity recoveryJobIdentity
	if err := json.Unmarshal(authority.Payload, &identity); err != nil ||
		identity.ExecutionJobID == "" || identity.OwnerID != state.originalOwnerID ||
		identity.OwnerTokenSHA256 != hex.EncodeToString(state.originalOwnerHash) {
		return ErrAgentTurnRecoveryFenceLost
	}
	_, technicalJSON, err := encodeAgentTurnTechnicalResult(AgentTurnTechnicalResult{Recovery: &ending})
	if err != nil {
		return err
	}
	digest, err := agentTurnResultDigest(turn.ID, turn.ExecutionEpoch, technicalJSON)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAgentTurnResultInvalid, err)
	}
	existing, err := readAgentTurnResultTx(ctx, tx, `WHERE agent_turn_id = $1 AND execution_epoch = $2`, turn.ID, turn.ExecutionEpoch)
	if err == nil {
		// Only the same recovered result may already be published; any other
		// checkpoint for this Turn/epoch is a conflict, never replaced.
		if !existing.recovered() || existing.executionJobID != identity.ExecutionJobID ||
			!bytes.Equal(existing.digest, digest) {
			return ErrAgentTurnResultConflict
		}
		return nil
	}
	if !errors.Is(err, ErrAgentTurnResultNotFound) {
		return err
	}
	var executionAttempt int
	var executionLeaseOwner, executionLeaseToken string
	if err := tx.QueryRow(ctx, `
SELECT execution.attempt_count, attempt.lease_owner, attempt.lease_token::text
FROM jobs AS execution
JOIN job_attempts AS attempt ON attempt.job_id = execution.id
    AND attempt.attempt_number = execution.attempt_count
WHERE execution.id = $1 AND execution.kind = 'RUN_AGENT_TURN'
  AND execution.agent_participant_id = $2 AND execution.agent_session_id = $3
  AND execution.agent_turn_id = $4 AND execution.execution_epoch = $5
  AND execution.status IN ('SUCCEEDED', 'FAILED')`, identity.ExecutionJobID,
		authority.AgentParticipantID, authority.AgentSessionID, authority.AgentTurnID, authority.ExecutionEpoch).Scan(
		&executionAttempt, &executionLeaseOwner, &executionLeaseToken,
	); err != nil {
		return ErrAgentTurnRecoveryFenceLost
	}
	route, err := agentTurnResultRouteTx(ctx, tx, turn.ID)
	if err != nil {
		return err
	}
	resultJobID, err := store.enqueueAgentTurnResultDeliveryTx(ctx, tx, authority, route)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_results (
    agent_turn_id, execution_epoch, route, result_job_id,
    execution_job_id, execution_job_attempt_number, execution_job_lease_owner,
    execution_job_lease_token, execution_owner_id, execution_owner_token_sha256,
    technical, digest, recovery_job_id, recovery_job_kind, recovery_job_attempt_number,
    recovery_job_lease_owner, recovery_job_lease_token
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
		turn.ID, turn.ExecutionEpoch, route, resultJobID,
		identity.ExecutionJobID, executionAttempt, executionLeaseOwner, executionLeaseToken,
		state.originalOwnerID, state.originalOwnerHash, technicalJSON, digest,
		authority.ID, authority.Kind, authority.AttemptCount, authority.LeaseOwner, authority.LeaseToken); err != nil {
		return fmt.Errorf("persist recovered Agent Turn result checkpoint: %w", err)
	}
	return nil
}
