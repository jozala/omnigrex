package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// PublicationTips records the proposed Git tip of a publish_changes
// reservation of a live execution of the configurable coordinator, by its
// execution key. The execution's RUN_AGENT_TURN job is unique per Turn and
// execution epoch and runs at most once, so the key names exactly one claim;
// the tip is recorded only while that claim still holds its complete lease
// chain, as the ledger of the claim itself records it.
func (store *Store) PublicationTips() coordinator.PublicationTips {
	return publicationTips{store: store}
}

type publicationTips struct{ store *Store }

func (tips publicationTips) RecordProposedPublicationTip(ctx context.Context, key execution.Key, mutationID, tip string) error {
	lease, err := tips.store.heldAgentTurnLease(ctx, key)
	if err != nil {
		return portError(err)
	}
	return portError(tips.store.RecordProposedPublicationTip(ctx, lease, mutationID, tip))
}

// heldAgentTurnLease reads the lease currently held by the claim of key. It
// takes no locks: whoever uses the lease validates it again under its locks.
func (store *Store) heldAgentTurnLease(ctx context.Context, key execution.Key) (AgentTurnLease, error) {
	if !validUUID(key.AgentTurnID) || !validUUID(key.AgentSessionID) || !validUUID(key.AssignmentID) || key.ExecutionEpoch <= 0 {
		return AgentTurnLease{}, ErrAgentTurnFenceLost
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return AgentTurnLease{}, fmt.Errorf("begin held agent turn lease read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, err := scanJob(tx.QueryRow(ctx, jobSelect+`
WHERE kind = $1 AND agent_turn_id = $2 AND execution_epoch = $3 AND status = 'LEASED'`,
		RunAgentTurnJobKind, key.AgentTurnID, key.ExecutionEpoch))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnLease{}, ErrAgentTurnFenceLost
	}
	if err != nil {
		return AgentTurnLease{}, fmt.Errorf("read held agent turn job: %w", err)
	}
	turn, err := lockAgentTurnWithLock(ctx, tx, key.AgentTurnID, "")
	if err != nil {
		return AgentTurnLease{}, err
	}
	lease := AgentTurnLease{
		AgentTurn: turn.AgentTurn, JobLease: JobLease{Job: job, Attempt: job.AttemptCount},
		OwnerID: turn.ownerID, OwnerToken: turn.ownerToken,
	}
	lease.AgentParticipantID = job.AgentParticipantID
	if err := tx.QueryRow(ctx, `SELECT runtime_profile_name, runtime_profile_version FROM agent_participants WHERE id = $1`,
		job.AgentParticipantID).Scan(&lease.RuntimeProfileName, &lease.RuntimeProfileVersion); errors.Is(err, pgx.ErrNoRows) {
		return AgentTurnLease{}, ErrAgentTurnFenceLost
	} else if err != nil {
		return AgentTurnLease{}, fmt.Errorf("read held agent turn runtime profile: %w", err)
	}
	if lease.ExecutionKey() != key {
		return AgentTurnLease{}, ErrAgentTurnFenceLost
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentTurnLease{}, fmt.Errorf("commit held agent turn lease read: %w", err)
	}
	return lease, nil
}
