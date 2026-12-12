package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// RecoveredExecution is the durable identity of one fenced Turn execution
// whose mutations recovery reconciles: its owner, its execution key, and the
// neutral request it executed. Publication is the persisted publication
// record of the reservation being reconciled, which
// MutationReconciliationJobs adds for each mutation it recovers.
type RecoveredExecution struct {
	Owner       Owner
	Key         execution.Key
	Request     turnexecution.TurnRequest
	Publication mcpgithub.PublicationRecord
}

// AgentTurnRuntimeCleanupContext identifies the recovered Participant whose Runtime Process is being stopped.
type AgentTurnRuntimeCleanupContext struct {
	AssignmentID          string
	RuntimeProfileName    string
	RuntimeProfileVersion string
}

// AgentTurnRuntimeStopFailureAcknowledgement is the durable retry outcome of one stale-runtime stop attempt.
type AgentTurnRuntimeStopFailureAcknowledgement struct {
	JobID       string
	AgentTurnID string
	Attempt     int
}

// AgentTurnMutationReconciliationAcknowledgement is the durable retry or
// exhaustion outcome of one inconclusive reconciliation attempt. Escalated
// means reconciliation exhausted: the unknowable mutations were recorded
// FAILED and the recovered result was published with that technical fact.
type AgentTurnMutationReconciliationAcknowledgement struct {
	JobID                       string
	AgentTurnID                 string
	Attempt                     int
	RetryScheduled              bool
	Escalated                   bool
	UnresolvedMutationCount     int
	SuccessfulVerificationCount int
	VerificationCandidateCount  int
	Diagnostic                  string
}

// GetAgentTurnRuntimeCleanupContext returns the source Participant under the live stale-runtime stop-job fence.
func (store *Store) GetAgentTurnRuntimeCleanupContext(ctx context.Context, lease JobLease) (AgentTurnRuntimeCleanupContext, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRuntimeCleanupContext{}, fmt.Errorf("begin Agent Turn runtime cleanup context: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, StopStaleRuntimeJobKind)
	if err != nil {
		return AgentTurnRuntimeCleanupContext{}, err
	}
	cleanup := AgentTurnRuntimeCleanupContext{AssignmentID: job.AgentParticipantID}
	if err := tx.QueryRow(ctx, `
SELECT runtime_profile_name, runtime_profile_version FROM agent_participants WHERE id = $1`, job.AgentParticipantID).Scan(
		&cleanup.RuntimeProfileName, &cleanup.RuntimeProfileVersion,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AgentTurnRuntimeCleanupContext{}, ErrAgentTurnRecoveryFenceLost
		}
		return AgentTurnRuntimeCleanupContext{}, fmt.Errorf("read Agent Turn runtime cleanup Participant: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRuntimeCleanupContext{}, fmt.Errorf("commit Agent Turn runtime cleanup context: %w", err)
	}
	return cleanup, nil
}

// WithRecoveredRuntimeCleanupFence holds a live stop-job fence for the short workspace detachment.
func (store *Store) WithRecoveredRuntimeCleanupFence(ctx context.Context, lease JobLease, operation func(context.Context) error) error {
	if operation == nil {
		return errors.New("hold recovered Runtime Process cleanup fence: operation is nil")
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin recovered Runtime Process cleanup fence: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, StopStaleRuntimeJobKind); err != nil {
		return err
	}
	if err := operation(ctx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AcknowledgeRecoveredRuntimeStopFailure promptly releases a failed stop
// attempt while preserving cleanup authority. Stopping is irreversible
// recovery work: an exhausted stop job keeps retrying while its recovery is
// unsettled.
func (store *Store) AcknowledgeRecoveredRuntimeStopFailure(ctx context.Context, lease JobLease, cause error, retryDelay time.Duration) (AgentTurnRuntimeStopFailureAcknowledgement, error) {
	if cause == nil || strings.TrimSpace(cause.Error()) == "" {
		return AgentTurnRuntimeStopFailureAcknowledgement{}, errors.New("acknowledge Agent Turn runtime stop failure: cause is empty")
	}
	if retryDelay < 0 || retryDelay > maximumJobDelay {
		return AgentTurnRuntimeStopFailureAcknowledgement{}, fmt.Errorf("acknowledge Agent Turn runtime stop failure: retry delay must be between zero and %s", maximumJobDelay)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRuntimeStopFailureAcknowledgement{}, fmt.Errorf("begin Agent Turn runtime stop failure acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, StopStaleRuntimeJobKind)
	if err != nil {
		return AgentTurnRuntimeStopFailureAcknowledgement{}, err
	}
	if job.AttemptCount >= job.MaxAttempts {
		continued, err := continueIrreversibleJobAfterExhaustionTx(ctx, tx, job)
		if err != nil {
			return AgentTurnRuntimeStopFailureAcknowledgement{}, err
		}
		if !continued {
			return AgentTurnRuntimeStopFailureAcknowledgement{}, ErrAgentTurnRecoveryFenceLost
		}
		retryDelay = turnexecution.ExhaustedRetryDelay(job.AttemptCount, retryDelay)
	}
	if err := failLeasedJobTx(ctx, tx, job, cause.Error(), retryDelay); err != nil {
		return AgentTurnRuntimeStopFailureAcknowledgement{}, ErrAgentTurnRecoveryFenceLost
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRuntimeStopFailureAcknowledgement{}, fmt.Errorf("commit Agent Turn runtime stop failure acknowledgement: %w", err)
	}
	return AgentTurnRuntimeStopFailureAcknowledgement{JobID: job.ID, AgentTurnID: job.AgentTurnID, Attempt: job.AttemptCount}, nil
}

// GetRecoveredExecution reads the owner, execution key, and neutral request
// of the recovered execution under the live reconciliation-job fence after
// stale Runtime Process stop is durable.
func (store *Store) GetRecoveredExecution(ctx context.Context, lease JobLease) (RecoveredExecution, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return RecoveredExecution{}, fmt.Errorf("begin recovered execution read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, turn, err := lockAgentTurnRecoveryJob(ctx, tx, lease, ReconcileAgentTurnMutationsJobKind)
	if err != nil {
		return RecoveredExecution{}, err
	}
	if err := requireRecoveredRuntimeStopped(ctx, tx, job); err != nil {
		return RecoveredExecution{}, err
	}
	recovered := RecoveredExecution{Key: execution.Key{
		AssignmentID: job.AgentParticipantID, AgentSessionID: turn.AgentSessionID,
		AgentTurnID: turn.ID, ExecutionEpoch: turn.ExecutionEpoch,
	}}
	if err := tx.QueryRow(ctx, `
SELECT owner_kind, owner_id, runtime_profile_name, runtime_profile_version FROM agent_participants WHERE id = $1`,
		job.AgentParticipantID).Scan(&recovered.Owner.Kind, &recovered.Owner.ID,
		&recovered.Key.RuntimeProfileName, &recovered.Key.RuntimeProfileVersion); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RecoveredExecution{}, ErrAgentTurnRecoveryFenceLost
		}
		return RecoveredExecution{}, fmt.Errorf("read recovered execution owner: %w", err)
	}
	request, err := readTurnRequestTx(ctx, tx, turn.ID)
	if err != nil {
		return RecoveredExecution{}, err
	}
	recovered.Request = request
	if err := tx.Commit(ctx); err != nil {
		return RecoveredExecution{}, fmt.Errorf("commit recovered execution read: %w", err)
	}
	return recovered, nil
}

// recoveryCandidatePredicate selects the mutations of a fenced Turn execution
// that recovery reconciles: unknown ones, and successful ones whose effect
// recovery verifies again. Its parameters are the Turn and its epoch.
const recoveryCandidatePredicate = `WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
  AND state IN ('UNKNOWN', 'RECONCILING', 'SUCCEEDED')
`

// ListAgentTurnMutationsForReconciliation returns mutations that require fresh
// reconciliation in invocation order under the live recovery-job fence after stale Runtime Process stop is durable.
func (store *Store) ListAgentTurnMutationsForReconciliation(ctx context.Context, lease JobLease) ([]MutationReservation, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("begin Agent Turn mutation reconciliation list: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, ReconcileAgentTurnMutationsJobKind)
	if err != nil {
		return nil, err
	}
	if err := requireRecoveredRuntimeStopped(ctx, tx, job); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, mutationSelect+`
`+recoveryCandidatePredicate+`
ORDER BY invocation_number`, job.AgentTurnID, job.ExecutionEpoch)
	if err != nil {
		return nil, fmt.Errorf("list Agent Turn mutations for reconciliation: %w", err)
	}
	defer rows.Close()
	var mutations []MutationReservation
	for rows.Next() {
		mutation, err := scanMutation(rows)
		if err != nil {
			return nil, fmt.Errorf("scan Agent Turn mutation for reconciliation: %w", err)
		}
		mutations = append(mutations, mutation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list Agent Turn mutations for reconciliation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit Agent Turn mutation reconciliation list: %w", err)
	}
	return mutations, nil
}

// ReleaseAgentTurnMutationReconciliation releases the caller's exact leased
// reconciliation attempt, which found its recovered execution unsettled and
// proved nothing: the job is available again at once and the attempt is
// not spent, so neither a failure nor the lease's expiry counts it toward
// the job's exhaustion. A lost lease is ErrAgentTurnRecoveryFenceLost.
func (store *Store) ReleaseAgentTurnMutationReconciliation(ctx context.Context, lease JobLease) error {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin Agent Turn mutation reconciliation release: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, ReconcileAgentTurnMutationsJobKind)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
DELETE FROM job_attempts WHERE job_id = $1 AND attempt_number = $2 AND lease_token = $3 AND status = 'LEASED'`,
		job.ID, job.AttemptCount, job.LeaseToken); err != nil {
		return fmt.Errorf("release Agent Turn mutation reconciliation attempt: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE jobs
SET status = 'AVAILABLE', attempt_count = attempt_count - 1, available_at = clock_timestamp(),
    lease_owner = NULL, lease_token = NULL, leased_at = NULL, lease_expires_at = NULL,
    heartbeat_at = NULL, updated_at = clock_timestamp()
WHERE id = $1 AND lease_token = $2 AND attempt_count = $3 AND status = 'LEASED'`,
		job.ID, job.LeaseToken, job.AttemptCount); err != nil {
		return fmt.Errorf("release Agent Turn mutation reconciliation job: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Agent Turn mutation reconciliation release: %w", err)
	}
	return nil
}

// AcknowledgeAgentTurnMutationReconciliationFailure retries an inconclusive
// reconciliation within the job budget. Final exhaustion atomically records
// the unknowable mutation outcomes FAILED, completes the recovery barrier,
// and publishes that technical fact with the recovered result for the
// Turn's result route.
func (store *Store) AcknowledgeAgentTurnMutationReconciliationFailure(ctx context.Context, lease JobLease, cause error, retryDelay time.Duration) (AgentTurnMutationReconciliationAcknowledgement, error) {
	if cause == nil || strings.TrimSpace(cause.Error()) == "" {
		return AgentTurnMutationReconciliationAcknowledgement{}, errors.New("acknowledge Agent Turn mutation reconciliation failure: cause is empty")
	}
	if retryDelay < 0 || retryDelay > maximumJobDelay {
		return AgentTurnMutationReconciliationAcknowledgement{}, fmt.Errorf("acknowledge Agent Turn mutation reconciliation failure: retry delay must be between zero and %s", maximumJobDelay)
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, fmt.Errorf("begin Agent Turn mutation reconciliation failure acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, ReconcileAgentTurnMutationsJobKind)
	if err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, err
	}
	if err := requireRecoveredRuntimeStopped(ctx, tx, job); err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, err
	}
	var candidates, unresolved, succeeded int
	if err := tx.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE state IN ('UNKNOWN', 'RECONCILING')),
       count(*) FILTER (WHERE state = 'SUCCEEDED')
FROM tool_invocations
`+recoveryCandidatePredicate, job.AgentTurnID, job.ExecutionEpoch).Scan(&candidates, &unresolved, &succeeded); err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, fmt.Errorf("count recovered mutation candidates: %w", err)
	}
	if candidates == 0 {
		return AgentTurnMutationReconciliationAcknowledgement{}, ErrAgentTurnRecoveryUnsettled
	}

	acknowledgement := AgentTurnMutationReconciliationAcknowledgement{
		JobID: job.ID, AgentTurnID: job.AgentTurnID, Attempt: job.AttemptCount,
		RetryScheduled:              job.AttemptCount < job.MaxAttempts,
		UnresolvedMutationCount:     unresolved,
		SuccessfulVerificationCount: succeeded,
		VerificationCandidateCount:  candidates,
	}
	if acknowledgement.RetryScheduled {
		if err := failLeasedJobTx(ctx, tx, job, cause.Error(), retryDelay); err != nil {
			return AgentTurnMutationReconciliationAcknowledgement{}, ErrAgentTurnRecoveryFenceLost
		}
		if err := tx.Commit(ctx); err != nil {
			return AgentTurnMutationReconciliationAcknowledgement{}, fmt.Errorf("commit Agent Turn mutation reconciliation retry: %w", err)
		}
		return acknowledgement, nil
	}

	diagnostic := fmt.Sprintf("mutation verification inconclusive after %d attempts: %d unknown/reconciling mutations, %d successful effects awaiting verification (%d selected candidates): %s", job.AttemptCount, unresolved, succeeded, candidates, cause.Error())
	result, err := tx.Exec(ctx, `
UPDATE tool_invocations
SET state = 'FAILED', result = NULL, last_error = $3,
    updated_at = clock_timestamp(), finished_at = clock_timestamp(),
    duration_ms = CASE WHEN started_at IS NULL THEN NULL
        ELSE GREATEST(0, (EXTRACT(EPOCH FROM (clock_timestamp() - started_at)) * 1000)::bigint) END
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
  AND state IN ('UNKNOWN', 'RECONCILING')`, job.AgentTurnID, job.ExecutionEpoch, diagnostic)
	if err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, fmt.Errorf("escalate unresolved recovered mutations: %w", err)
	}
	if int(result.RowsAffected()) != unresolved {
		return AgentTurnMutationReconciliationAcknowledgement{}, ErrAgentTurnRecoveryFenceLost
	}

	jobResult, err := json.Marshal(map[string]any{
		"escalated": true, "diagnostic": diagnostic,
		"unresolved_mutation_count":     unresolved,
		"successful_verification_count": succeeded, "verification_candidate_count": candidates,
	})
	if err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, err
	}
	if err := completeRecoveryJobTx(ctx, tx, job, jobResult); err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, err
	}
	if err := store.completeAgentTurnRecoveryBarrierTx(ctx, tx, job, diagnostic); err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnMutationReconciliationAcknowledgement{}, fmt.Errorf("commit Agent Turn mutation reconciliation escalation: %w", err)
	}
	acknowledgement.Escalated = true
	acknowledgement.Diagnostic = diagnostic
	return acknowledgement, nil
}

// CompleteAgentTurnMutationReconciliation acknowledges that every listed
// successful mutation was freshly found and every ambiguous mutation reached a
// fenced terminal state. Closing the last recovery barrier publishes the
// recovered result for the registered result consumer instead of reducing it.
func (store *Store) CompleteAgentTurnMutationReconciliation(ctx context.Context, lease JobLease) (AgentTurnRecovery, error) {
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("begin Agent Turn mutation reconciliation completion: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, _, err := lockAgentTurnRecoveryJob(ctx, tx, lease, ReconcileAgentTurnMutationsJobKind)
	if err != nil {
		return AgentTurnRecovery{}, err
	}
	if err := requireRecoveredRuntimeStopped(ctx, tx, job); err != nil {
		return AgentTurnRecovery{}, err
	}
	var unresolved bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM tool_invocations
    WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
      AND state IN ('UNKNOWN', 'RECONCILING')
)`, job.AgentTurnID, job.ExecutionEpoch).Scan(&unresolved); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("check completed recovered mutations: %w", err)
	}
	if unresolved {
		return AgentTurnRecovery{}, ErrAgentTurnRecoveryUnsettled
	}
	if err := completeRecoveryJobTx(ctx, tx, job, json.RawMessage(`{"mutations_reconciled":true}`)); err != nil {
		return AgentTurnRecovery{}, err
	}
	if err := store.completeAgentTurnRecoveryBarrierTx(ctx, tx, job, ""); err != nil {
		return AgentTurnRecovery{}, err
	}
	recovery, err := readAgentTurnRecovery(ctx, tx, job.AgentTurnID, job.ExecutionEpoch)
	if err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("read completed mutation recovery: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnRecovery{}, fmt.Errorf("commit Agent Turn mutation reconciliation completion: %w", err)
	}
	return recovery, nil
}

func requireRecoveredRuntimeStopped(ctx context.Context, tx pgx.Tx, job Job) error {
	var stopped bool
	if err := tx.QueryRow(ctx, `
SELECT turn.runtime_stopped_at IS NOT NULL AND stop.status = 'SUCCEEDED'
FROM agent_turns AS turn
JOIN jobs AS stop ON stop.id = turn.stop_runtime_job_id
WHERE turn.id = $1 AND turn.execution_epoch = $2`, job.AgentTurnID, job.ExecutionEpoch).Scan(&stopped); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAgentTurnRecoveryFenceLost
		}
		return fmt.Errorf("inspect recovered Runtime Process stop: %w", err)
	}
	if !stopped {
		return ErrAgentTurnRecoveryUnsettled
	}
	return nil
}
