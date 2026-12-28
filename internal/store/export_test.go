package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// UpdateCollaboration rewrites the owner's open collaboration in one
// transaction. It is fixture setup for the Pi clarification gate, which
// seeds already-delivered history; production keeps no such rewrite. It
// exists only in test builds.
func (store *Store) UpdateCollaboration(ctx context.Context, owner Owner, change func(*collaboration.State) error) error {
	if !owner.Valid() {
		return ErrInvalidOwner
	}
	return store.updateCollaboration(ctx, owner.ID, change)
}

// AgentTurnSlotsLockID is the advisory lock that guards the slots.
const AgentTurnSlotsLockID = agentTurnSlotsLockID

// StaleRuntimeStopForTest binds the stop platform to an already claimed
// stale-runtime stop job lease, exactly as ClaimStaleRuntimeStop does.
func StaleRuntimeStopForTest(store *Store, lease JobLease) turnexecution.StopJob {
	return &staleRuntimeStop{store: store, lease: lease}
}

// FinishLiveAgentTurnForTest ends a live, drained Agent Turn and succeeds its
// execution job without publishing an execution-result checkpoint or
// interpreting any result. It is fixture setup for store tests that only need
// a terminal Turn, for example to prepare a retry or successor; production
// ends a live Turn only through result publication and consumption
// (decision 0074). It exists only in test builds.
func FinishLiveAgentTurnForTest(ctx context.Context, store *Store, lease AgentTurnLease, completion AgentTurnCompletion) error {
	switch completion.Status {
	case AgentTurnSucceeded, AgentTurnFailed, AgentTurnInterrupted, AgentTurnTimedOut:
	default:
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
