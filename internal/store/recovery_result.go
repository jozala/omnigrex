package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/providerauth"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// recoverySettlementDiagnostic is the legacy terminal diagnostic of a
// recovered execution without more specific recorded prompt evidence.
const recoverySettlementDiagnostic = "Agent Turn execution was interrupted during recovery"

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
// consumer and applies no business reduction: the Turn stays inactive with
// its recovery pending until the result is consumed or retired. While Issue
// closure already owns the recovered Turn, it instead retires the recovery
// with its recorded stop and mutation proofs and publishes nothing. exhaustion
// is the mutation-reconciliation exhaustion fact, if the caller recorded one.
func completeAgentTurnRecoveryBarrierTx(ctx context.Context, tx pgx.Tx, authority Job, exhaustion string) error {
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
	switch state.continuation {
	case recoveryContinuationPendingInfrastructure:
		closureRetires, err := closureRetiresAgentTurnRecoveryTx(ctx, tx, authority.WorkflowID, turn.WorkflowAttemptID)
		if err != nil {
			return err
		}
		if closureRetires {
			return retireAgentTurnRecoveryForClosureTx(ctx, tx, turn.ID, turn.ExecutionEpoch)
		}
	case recoveryContinuationDefinitionHandoff:
		// The event that fenced the Turn already applied its Human Handoff;
		// the published result carries that continuation to the consumer.
	default:
		return ErrAgentTurnRecoveryFenceLost
	}
	return publishRecoveredAgentTurnResultTx(ctx, tx, authority, turn, state, AgentTurnRecoveryEnding{
		RuntimeOOM: state.runtimeOOM, MutationReconciliationExhausted: exhaustion != "",
		MutationReconciliationDiagnostic: exhaustion,
	})
}

// publishRecoveredAgentTurnResultTx inserts the immutable recovered result
// checkpoint and its result-ready job. The checkpoint keeps the original
// execution authority and the acknowledging recovery job as provenance.
func publishRecoveredAgentTurnResultTx(ctx context.Context, tx pgx.Tx, authority Job, turn lockedTurn, state recoveredAgentTurnState, ending AgentTurnRecoveryEnding) error {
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
  AND execution.workflow_id = $2 AND execution.workflow_attempt_id = $3
  AND execution.agent_participant_id = $4 AND execution.agent_session_id = $5
  AND execution.agent_turn_id = $6 AND execution.execution_epoch = $7
  AND execution.status IN ('SUCCEEDED', 'FAILED')`, identity.ExecutionJobID,
		authority.WorkflowID, authority.WorkflowAttemptID, authority.AgentParticipantID,
		authority.AgentSessionID, authority.AgentTurnID, authority.ExecutionEpoch).Scan(
		&executionAttempt, &executionLeaseOwner, &executionLeaseToken,
	); err != nil {
		return ErrAgentTurnRecoveryFenceLost
	}
	route, err := agentTurnResultRouteTx(ctx, tx, turn.ID)
	if err != nil {
		return err
	}
	kind, registered := agentTurnResultJobKinds[route]
	if !registered {
		return fmt.Errorf("%w: %s", ErrAgentTurnResultRouteUnregistered, route)
	}
	payload, err := json.Marshal(map[string]any{
		"agent_turn_id": turn.ID, "execution_epoch": turn.ExecutionEpoch, "route": route,
	})
	if err != nil {
		return err
	}
	resultJobID, err := insertJobTx(ctx, tx, jobInsert{
		queue: AgentTurnResultQueue, kind: kind, payload: payload,
		priority: agentTurnResultJobPriority, maxAttempts: agentTurnResultJobMaxAttempts,
		idempotencyKey: fmt.Sprintf("agent-turn-result:%s:%d", turn.ID, turn.ExecutionEpoch),
		scope: jobInsertScope{
			workflowID: authority.WorkflowID, workflowAttemptID: authority.WorkflowAttemptID,
			agentParticipantID: authority.AgentParticipantID, agentSessionID: authority.AgentSessionID,
			agentTurnID: turn.ID, executionEpoch: turn.ExecutionEpoch,
		},
	})
	if err != nil {
		return fmt.Errorf("enqueue recovered Agent Turn result delivery: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO agent_turn_results (
    agent_turn_id, execution_epoch, workflow_id, route, result_job_id,
    execution_job_id, execution_job_attempt_number, execution_job_lease_owner,
    execution_job_lease_token, execution_owner_id, execution_owner_token_sha256,
    technical, digest, recovery_job_id, recovery_job_kind, recovery_job_attempt_number,
    recovery_job_lease_owner, recovery_job_lease_token
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
		turn.ID, turn.ExecutionEpoch, authority.WorkflowID, route, resultJobID,
		identity.ExecutionJobID, executionAttempt, executionLeaseOwner, executionLeaseToken,
		state.originalOwnerID, state.originalOwnerHash, technicalJSON, digest,
		authority.ID, authority.Kind, authority.AttemptCount, authority.LeaseOwner, authority.LeaseToken); err != nil {
		return fmt.Errorf("persist recovered Agent Turn result checkpoint: %w", err)
	}
	return nil
}

// retireAgentTurnRecoveryForClosureTx retires a recovery that Issue closure
// owns with its recorded stop and mutation proofs. It writes no settlement and
// applies no reducer event, so it creates no successor, infrastructure-budget
// charge, or Human Handoff.
func retireAgentTurnRecoveryForClosureTx(ctx context.Context, tx pgx.Tx, turnID string, epoch int64) error {
	result, err := tx.Exec(ctx, `
UPDATE agent_turns
SET status = 'INTERRUPTED', recovery_settled_at = clock_timestamp(), recovery_continuation = $3
WHERE id = $1 AND execution_epoch = $2 AND recovery_settled_at IS NULL
  AND recovery_continuation = $4 AND runtime_stopped_at IS NOT NULL`, turnID, epoch,
		recoveryContinuationClosureCancelled, recoveryContinuationPendingInfrastructure)
	if err != nil {
		return fmt.Errorf("retire Agent Turn recovery for closure: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrAgentTurnRecoveryFenceLost
	}
	return nil
}

// settleRecoveredHandoffTx finalizes a recovery whose Human Handoff applied,
// recording the continuation that applied it.
func settleRecoveredHandoffTx(ctx context.Context, tx pgx.Tx, turnID string, epoch int64, from, to string) error {
	result, err := tx.Exec(ctx, `
UPDATE agent_turns
SET status = 'INTERRUPTED', recovery_settled_at = clock_timestamp(), recovery_continuation = $4
WHERE id = $1 AND execution_epoch = $2 AND recovery_settled_at IS NULL
  AND recovery_continuation = $3 AND runtime_stopped_at IS NOT NULL`, turnID, epoch, from, to)
	if err != nil {
		return fmt.Errorf("settle Human Handoff Agent Turn recovery: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrAgentTurnRecoveryFenceLost
	}
	return nil
}

// retireRecoveredAgentTurnResultsForClosureTx retires every recovered result
// of the closing Workflow that no consumer has interpreted. Its delivery is
// cancelled, its checkpoint is kept as evidence, and its recovery settles
// without business reduction. The caller holds the Workflow lock.
func retireRecoveredAgentTurnResultsForClosureTx(ctx context.Context, tx pgx.Tx, workflowID string) error {
	rows, err := tx.Query(ctx, `
SELECT result.agent_turn_id::text, result.execution_epoch, result.result_job_id::text
FROM agent_turn_results AS result
JOIN jobs AS delivery ON delivery.id = result.result_job_id
WHERE result.workflow_id = $1 AND result.recovery_job_id IS NOT NULL
  AND delivery.status IN ('AVAILABLE', 'LEASED')
ORDER BY result.agent_turn_id`, workflowID)
	if err != nil {
		return fmt.Errorf("read recovered Agent Turn results for closure: %w", err)
	}
	type pendingResult struct {
		turnID, resultJobID string
		epoch               int64
	}
	var pending []pendingResult
	for rows.Next() {
		var result pendingResult
		if err := rows.Scan(&result.turnID, &result.epoch, &result.resultJobID); err != nil {
			rows.Close()
			return fmt.Errorf("scan recovered Agent Turn result for closure: %w", err)
		}
		pending = append(pending, result)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("read recovered Agent Turn results for closure: %w", err)
	}
	for _, result := range pending {
		if _, err := lockAgentTurn(ctx, tx, result.turnID); err != nil {
			return err
		}
		state, err := readRecoveredAgentTurnStateTx(ctx, tx, result.turnID, result.epoch)
		if err != nil {
			return err
		}
		if state.settled || !state.barriersClosed() {
			return ErrClosureSettlementFenceLost
		}
		if _, err := cancelAgentTurnResultDeliveryTx(ctx, tx, result.resultJobID, "Issue closure retired the pending Agent Turn result", ErrClosureSettlementFenceLost); err != nil {
			return err
		}
		switch state.continuation {
		case recoveryContinuationPendingInfrastructure:
			err = retireAgentTurnRecoveryForClosureTx(ctx, tx, result.turnID, result.epoch)
		case recoveryContinuationDefinitionHandoff:
			err = settleRecoveredHandoffTx(ctx, tx, result.turnID, result.epoch, state.continuation, state.continuation)
		default:
			err = ErrClosureSettlementFenceLost
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ConsumeRecoveredAgentTurnResult is the legacy result consumer's transaction
// for a result published by fenced recovery. Under the exact live delivery
// lease of its result-ready job it applies the legacy recovery policy from
// the checkpoint and the durable recovery evidence, never from a fresh
// business reading, settles the recovery barrier, and acknowledges delivery
// atomically:
//   - a recovery begun by a definition-incompatible Human Handoff finishes
//     without another reduction;
//   - while Issue closure owns the Turn, the recovery retires without
//     reduction;
//   - mutation-reconciliation exhaustion applies its Human Handoff;
//   - an eligible recorded terminal intent is handed to terminal
//     corroboration, whose record bound to the result-ready job is the
//     delivery receipt;
//   - otherwise one RECOVERY settlement, bound to the result-ready job and
//     keeping the original execution and acknowledging recovery job as
//     provenance, applies the infrastructure-failure policy.
//
// A replay by the delivery attempt that consumed the result returns the
// settled recovery; any other delivery attempt is refused.
func (store *Store) ConsumeRecoveredAgentTurnResult(ctx context.Context, lease JobLease) (AgentTurnRecovery, error) {
	if !validAgentTurnResultLease(lease) {
		return AgentTurnRecovery{}, ErrJobLeaseLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin recovered Agent Turn result consumption: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fmt.Sprintf("agent-turn-settlement:%s:%d", lease.AgentTurnID, lease.ExecutionEpoch)); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("serialize recovered Agent Turn result consumption: %w", err)
	}
	var consumed bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turn_results AS result
    JOIN job_attempts AS delivery ON delivery.job_id = result.result_job_id
    WHERE result.result_job_id = $1 AND result.agent_turn_id = $2 AND result.execution_epoch = $3
      AND result.workflow_id = $4 AND result.recovery_job_id IS NOT NULL
      AND delivery.attempt_number = $5 AND delivery.lease_owner = $6
      AND delivery.lease_token = $7 AND delivery.status = 'SUCCEEDED'
)`, lease.ID, lease.AgentTurnID, lease.ExecutionEpoch, lease.WorkflowID, lease.Attempt,
		lease.LeaseOwner, lease.LeaseToken).Scan(&consumed); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("read prior recovered Agent Turn result consumption: %w", err)
	}
	if !consumed {
		delivery, err := lockAgentTurnResultDeliveryTx(ctx, tx, lease)
		if err != nil {
			return AgentTurnRecovery{}, err
		}
		if !delivery.result.recovered() || delivery.turn.active ||
			delivery.turn.Status != AgentTurnInterrupted && delivery.turn.Status != AgentTurnReconciling {
			return AgentTurnRecovery{}, ErrAgentTurnFenceLost
		}
		state, err := readRecoveredAgentTurnStateTx(ctx, tx, delivery.turn.ID, delivery.turn.ExecutionEpoch)
		if err != nil {
			return AgentTurnRecovery{}, err
		}
		if state.settled || !state.barriersClosed() || state.originalOwnerID != delivery.result.executionOwnerID ||
			!bytes.Equal(state.originalOwnerHash, delivery.result.executionOwnerHash) {
			return AgentTurnRecovery{}, ErrAgentTurnFenceLost
		}
		receipt, err := store.applyRecoveredAgentTurnResultTx(ctx, tx, delivery, state)
		if err != nil {
			return AgentTurnRecovery{}, err
		}
		if err := completeAgentTurnResultDeliveryTx(ctx, tx, delivery.job, receipt); err != nil {
			return AgentTurnRecovery{}, err
		}
	}
	recovery, err := readAgentTurnRecovery(ctx, tx, lease.AgentTurnID, lease.ExecutionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("read consumed Agent Turn recovery: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("commit recovered Agent Turn result consumption: %w", err)
	}
	return recovery, nil
}

// applyRecoveredAgentTurnResultTx applies the legacy recovery mapping and
// returns the delivery receipt.
func (store *Store) applyRecoveredAgentTurnResultTx(ctx context.Context, tx pgx.Tx, delivery lockedAgentTurnResultDelivery, state recoveredAgentTurnState) (json.RawMessage, error) {
	turn := delivery.turn
	receipt := func(continuation string) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"recovery_continuation": continuation})
	}
	switch state.continuation {
	case recoveryContinuationDefinitionHandoff:
		if err := settleRecoveredHandoffTx(ctx, tx, turn.ID, turn.ExecutionEpoch, state.continuation, state.continuation); err != nil {
			return nil, err
		}
		return receipt(state.continuation)
	case recoveryContinuationPendingInfrastructure:
	default:
		return nil, ErrAgentTurnFenceLost
	}
	closureRetires, err := closureRetiresAgentTurnRecoveryTx(ctx, tx, delivery.job.WorkflowID, turn.WorkflowAttemptID)
	if err != nil {
		return nil, err
	}
	if closureRetires {
		if err := retireAgentTurnRecoveryForClosureTx(ctx, tx, turn.ID, turn.ExecutionEpoch); err != nil {
			return nil, err
		}
		return receipt(recoveryContinuationClosureCancelled)
	}
	if delivery.result.Technical.Recovery.MutationReconciliationExhausted {
		continuation, err := store.applyRecoveredMutationExhaustionTx(ctx, tx, delivery)
		if err != nil {
			return nil, err
		}
		if err := settleRecoveredHandoffTx(ctx, tx, turn.ID, turn.ExecutionEpoch, state.continuation, continuation); err != nil {
			return nil, err
		}
		return receipt(continuation)
	}
	return store.applyRecoveredInfrastructureFailureTx(ctx, tx, delivery, state)
}

// applyRecoveredMutationExhaustionTx applies the reducer-owned Human Handoff
// for exhausted mutation reconciliation, or the definition-incompatible Human
// Handoff when the deployed Workflow Definition no longer knows the Turn's
// Stage, and returns the recovery continuation that applied.
func (store *Store) applyRecoveredMutationExhaustionTx(ctx context.Context, tx pgx.Tx, delivery lockedAgentTurnResultDelivery) (string, error) {
	execution, source := delivery.execution, delivery.result
	snapshot, err := rehydrateWorkflow(ctx, tx, execution.WorkflowID)
	if err != nil {
		return "", fmt.Errorf("rehydrate mutation reconciliation Workflow: %w", err)
	}
	if snapshot.CurrentAttempt == nil {
		return "", ErrAgentTurnFenceLost
	}
	var role workflow.Role
	if err := tx.QueryRow(ctx, `SELECT role FROM agent_participants WHERE id = $1 AND workflow_id = $2`,
		execution.AgentParticipantID, execution.WorkflowID).Scan(&role); err != nil {
		return "", ErrAgentTurnFenceLost
	}
	stage, stageKnown := store.reducer.Definition().Stage(snapshot.CurrentAttempt.CurrentStage)
	definitionCompatible := store.reducer.DefinitionCompatible(snapshot) && stageKnown && stage.Role == role
	decision := store.reducer.DefinitionIncompatible(snapshot)
	continuation := recoveryContinuationDefinitionHandoff
	if definitionCompatible {
		diagnostic := source.Technical.Recovery.MutationReconciliationDiagnostic
		if source.Technical.Recovery.RuntimeOOM {
			diagnostic = fmt.Sprintf("%s %s", diagnostic, turnexecution.RuntimeOOMDiagnostic)
		}
		decision = store.reducer.Reduce(snapshot, workflow.AgentTurnMutationReconciliationExhaustedEvent{
			EventMetadata: workflow.EventMetadata{
				ID: source.recoveryJobID, ObservedAt: source.PublishedAt, WorkItem: snapshot.WorkItem,
				ExpectedRevision: snapshot.Revision,
			},
			Role: role, Diagnostic: diagnostic,
		})
		continuation = recoveryContinuationMutationHandoff
	}
	if err := validateWorkflowDecision(snapshot, decision); err != nil ||
		decision.Disposition != workflow.DispositionApplied ||
		definitionCompatible && decision.Reason != workflow.ReasonAgentTurnMutationReconciliationExhausted ||
		!definitionCompatible && decision.Reason != workflow.ReasonWorkflowDefinitionIncompatible {
		return "", fmt.Errorf("%w: mutation reconciliation exhaustion decision %s/%s (validation %v)",
			ErrAgentTurnSettlementRejected, decision.Disposition, decision.Reason, err)
	}
	if err := persistAppliedDecision(ctx, tx, "", execution.WorkflowID, snapshot, decision,
		"agent-turn-mutation-reconciliation:"+source.recoveryJobID); err != nil {
		return "", err
	}
	return continuation, nil
}

// applyRecoveredInfrastructureFailureTx hands an eligible recorded terminal
// intent to terminal corroboration, or records the RECOVERY settlement of the
// interrupted execution through the infrastructure-failure policy.
func (store *Store) applyRecoveredInfrastructureFailureTx(ctx context.Context, tx pgx.Tx, delivery lockedAgentTurnResultDelivery, state recoveredAgentTurnState) (json.RawMessage, error) {
	execution, turn, source := delivery.execution, delivery.turn, delivery.result
	var role workflow.Role
	if err := tx.QueryRow(ctx, `SELECT role FROM agent_participants WHERE id = $1 AND workflow_id = $2`,
		execution.AgentParticipantID, execution.WorkflowID).Scan(&role); err != nil {
		return nil, ErrAgentTurnFenceLost
	}
	var changeProposalID int64
	if turn.ChangeProposalID != "" {
		if err := tx.QueryRow(ctx, `SELECT pull_request_id FROM change_proposals WHERE id = $1 AND workflow_id = $2`,
			turn.ChangeProposalID, execution.WorkflowID).Scan(&changeProposalID); err != nil {
			return nil, ErrAgentTurnFenceLost
		}
	}
	snapshot, err := rehydrateWorkflow(ctx, tx, execution.WorkflowID)
	if err != nil {
		return nil, fmt.Errorf("rehydrate recovered Agent Turn Workflow: %w", err)
	}
	if snapshot.ActiveTurn != nil || snapshot.CurrentAttempt == nil || snapshot.CurrentAttempt.ID != turn.WorkflowAttemptID {
		return nil, ErrAgentTurnFenceLost
	}
	compatible := store.reducer.DefinitionCompatible(snapshot)
	if compatible && (snapshot.State == workflow.StatePlanning || snapshot.State == workflow.StateDeveloping || snapshot.State == workflow.StateReviewing) {
		begun, err := beginRecoveredTerminalCorroborationTx(ctx, tx, execution, turn, role,
			state.originalOwnerID, state.originalOwnerHash, delivery.job.ID)
		if err != nil {
			return nil, err
		}
		if begun {
			return json.RawMessage(`{"pending_terminal_corroboration":true}`), nil
		}
	}
	guard := workflow.TurnGuard{
		TurnID: turn.ID, RetryOfTurnID: turn.RetryOfTurnID, SessionID: turn.AgentSessionID, AttemptID: turn.WorkflowAttemptID,
		Stage: turn.Stage, Role: role, Epoch: uint64(turn.ExecutionEpoch), ControlRevision: uint64(turn.ControlRevision),
		ChangeProposalID: changeProposalID, ExpectedHeadSHA: turn.ExpectedHeadSHA,
	}
	snapshot.ActiveTurn = &workflow.ActiveTurn{
		ID: guard.TurnID, SessionID: guard.SessionID, AttemptID: guard.AttemptID,
		Stage: guard.Stage, Role: guard.Role, Epoch: guard.Epoch, ControlRevision: guard.ControlRevision,
		ChangeProposalID: guard.ChangeProposalID, ExpectedHeadSHA: guard.ExpectedHeadSHA,
	}
	pending, err := derivePendingEventsObservation(ctx, tx, execution.WorkflowID, turn.ID)
	if err != nil {
		return nil, err
	}
	var recordedOutcome json.RawMessage
	var recordedDiagnostic, promptError string
	if err := tx.QueryRow(ctx, `SELECT outcome, COALESCE(last_error, ''), COALESCE(prompt_error_class, '') FROM agent_turns WHERE id = $1`, turn.ID).Scan(&recordedOutcome, &recordedDiagnostic, &promptError); err != nil {
		return nil, err
	}
	diagnostic := recoverySettlementDiagnostic
	if source.Technical.Recovery.RuntimeOOM {
		diagnostic = turnexecution.RuntimeOOMDiagnostic
	}
	if strings.HasPrefix(recordedDiagnostic, "Agent prompt was cancelled") || strings.HasPrefix(recordedDiagnostic, "Agent prompt returned an invalid outcome") {
		diagnostic = recordedDiagnostic
	}
	outcome, terminalStatus := workflow.TurnOutcomeInfrastructureFailed, AgentTurnInterrupted
	switch promptError {
	case "SUBSCRIPTION_QUOTA":
		outcome, terminalStatus, diagnostic = workflow.TurnOutcomePrerequisiteFailed, AgentTurnFailed, providerauth.ErrQuota.Error()
	case "SUBSCRIPTION_AUTH":
		outcome, terminalStatus, diagnostic = workflow.TurnOutcomePrerequisiteFailed, AgentTurnFailed, providerauth.ErrAuthentication.Error()
	case "SUBSCRIPTION_CONFIGURATION":
		outcome, terminalStatus, diagnostic = workflow.TurnOutcomePrerequisiteFailed, AgentTurnFailed, providerauth.ErrConfiguration.Error()
	}
	observation, observationJSON, observationHash, err := canonicalizeAgentTurnSettlementObservation(AgentTurnSettlementObservation{
		ObservedAt: state.recoveryStartedAt, Outcome: outcome, Diagnostic: diagnostic,
		Completion: AgentTurnCompletion{Status: terminalStatus, Outcome: recordedOutcome, LastError: diagnostic},
	})
	if err != nil {
		return nil, err
	}
	settlementID, err := randomUUID()
	if err != nil {
		return nil, fmt.Errorf("generate recovered Agent Turn settlement identity: %w", err)
	}
	var publicationProof *settlementPublication
	if compatible {
		publicationProof, err = deriveSettlementPublicationTx(ctx, tx, execution, turn, role, snapshot, nil)
		if err != nil {
			return nil, err
		}
	}
	decision := store.reducer.DefinitionIncompatible(snapshot)
	if compatible {
		decision = store.reducer.Reduce(snapshot, workflow.TurnSettledEvent{
			EventMetadata: workflow.EventMetadata{
				ID: settlementID, ObservedAt: observation.ObservedAt,
				WorkItem: snapshot.WorkItem, ExpectedRevision: snapshot.Revision,
			},
			Turn: guard, Outcome: outcome, PublicationAssociation: publicationProof.projection(),
			PendingEvents: pending, Diagnostic: observation.Diagnostic,
		})
	}
	if err := validateWorkflowDecision(snapshot, decision); err != nil {
		return nil, fmt.Errorf("validate recovered Agent Turn settlement decision: %w", err)
	}
	if decision.Disposition != workflow.DispositionApplied {
		return nil, fmt.Errorf("%w: disposition %s, reason %s", ErrAgentTurnSettlementRejected, decision.Disposition, decision.Reason)
	}
	proposalID := turn.ChangeProposalID
	if publicationProof != nil {
		proposalID, err = insertInitialSettlementChangeProposal(ctx, tx, settlementID, execution, turn, publicationProof.Proposal)
		if err != nil {
			return nil, err
		}
	}
	result := delivery.job
	_, err = tx.Exec(ctx, `
INSERT INTO agent_turn_settlements (
    id, workflow_id, workflow_attempt_id, agent_participant_id, agent_session_id,
    agent_turn_id, execution_epoch, control_revision, authority, execution_job_id,
    job_attempt_number, job_lease_owner, job_lease_token, owner_id, owner_token_sha256,
    recovery_job_id, recovery_job_kind, recovery_job_attempt_number,
    recovery_job_lease_owner, recovery_job_lease_token,
    observation, observation_sha256, workflow_outcome, terminal_turn_status,
    terminal_turn_outcome, terminal_last_error, pending_event_count,
    latest_observed_head_sha, disposition, reason, workflow_state,
    workflow_revision, change_proposal_id, result_job_id, result_job_attempt_number,
    result_job_lease_owner, result_job_lease_token
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'RECOVERY', $9, $10, $11, $12, $13,
        $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26,
        $27, $28, $29, $30, $31, $32, $33, $34, $35, $36)`, settlementID, execution.WorkflowID,
		execution.WorkflowAttemptID, execution.AgentParticipantID, execution.AgentSessionID,
		turn.ID, turn.ExecutionEpoch, turn.ControlRevision, source.executionJobID,
		source.executionAttempt, source.executionLeaseOwner, source.executionLeaseToken,
		source.executionOwnerID, source.executionOwnerHash, source.recoveryJobID, source.recoveryJobKind,
		source.recoveryJobAttempt, source.recoveryJobLeaseOwner, source.recoveryJobLeaseToken,
		observationJSON, observationHash[:], outcome, terminalStatus, nullableJSON(observation.TerminalOutcome),
		diagnostic, int64(pending.Count), nullableString(pending.LatestObservedHeadSHA),
		decision.Disposition, decision.Reason, decision.Snapshot.State,
		int64(decision.Snapshot.Revision), nullableString(proposalID),
		result.ID, result.AttemptCount, result.LeaseOwner, result.LeaseToken)
	if err != nil {
		return nil, fmt.Errorf("persist recovered Agent Turn settlement provenance: %w", err)
	}
	if err := persistAppliedSettlementDecision(ctx, tx, settlementID, execution.WorkflowID, snapshot, decision); err != nil {
		return nil, err
	}
	settlement := AgentTurnSettlement{
		ID: settlementID, WorkflowID: execution.WorkflowID, AgentTurnID: turn.ID,
		ExecutionEpoch: turn.ExecutionEpoch, Authority: AgentTurnSettlementRecovery,
		RecoveryJobID: source.recoveryJobID, RecoveryJobKind: source.recoveryJobKind,
		Disposition: decision.Disposition, Reason: decision.Reason,
		State: decision.Snapshot.State, Revision: decision.Snapshot.Revision,
		TerminalStatus: terminalStatus, ChangeProposalID: proposalID,
		PendingEventCount: pending.Count, LatestObservedHeadSHA: pending.LatestObservedHeadSHA,
	}
	if err := resolveSettlementActionJobs(ctx, tx, settlementID, &settlement); err != nil {
		return nil, err
	}
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&settlement.SettledAt); err != nil {
		return nil, fmt.Errorf("timestamp recovered Agent Turn settlement: %w", err)
	}
	settlement.SettledAt = settlement.SettledAt.UTC()
	settlementJSON, err := encodeSettlementResult(settlement, publicationProof)
	if err != nil {
		return nil, fmt.Errorf("encode recovered Agent Turn settlement result: %w", err)
	}
	turnResult, err := tx.Exec(ctx, `
UPDATE agent_turns AS turn
SET status = $6, last_error = $3,
    completed_at = COALESCE(completed_at, $4), recovery_settled_at = $4,
    recovery_continuation = 'INFRASTRUCTURE_FAILURE_APPLIED', recovery_settlement_id = $5
WHERE turn.id = $1 AND turn.execution_epoch = $2
  AND turn.recovery_continuation = 'PENDING_INFRASTRUCTURE_FAILURE'
  AND turn.recovery_settled_at IS NULL AND turn.runtime_stopped_at IS NOT NULL`,
		turn.ID, turn.ExecutionEpoch, diagnostic, settlement.SettledAt, settlementID, terminalStatus)
	if err != nil || turnResult.RowsAffected() != 1 {
		return nil, ErrAgentTurnFenceLost
	}
	updated, err := tx.Exec(ctx, `
UPDATE agent_turn_settlements
SET successor_job_id = $2, reconciliation_job_id = $3, result = $4, settled_at = $5
WHERE id = $1 AND settled_at IS NULL`, settlementID, nullableString(settlement.SuccessorJobID),
		nullableString(settlement.ReconciliationJobID), settlementJSON, settlement.SettledAt)
	if err != nil {
		return nil, fmt.Errorf("complete recovered Agent Turn settlement provenance: %w", err)
	}
	if updated.RowsAffected() != 1 {
		return nil, ErrAgentTurnSettlementConflict
	}
	return json.Marshal(map[string]any{
		"agent_turn_settlement_id": settlementID, "turn_status": terminalStatus, "workflow_outcome": outcome,
		"recovery_continuation": recoveryContinuationInfrastructureApplied,
	})
}
