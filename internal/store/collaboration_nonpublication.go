package store

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/collaboration"
)

// SaveCollaborationArtifact commits exact bytes before the first external POST.
// It is not permitted to replace a payload when a renderer changes on restart.
func (s *Store) SaveCollaborationArtifact(ctx context.Context, lease AgentTurnLease, id string, artifact collaboration.RenderedPublication) error {
	return s.withLockedAgentTurnLease(ctx, lease, "freeze collaboration publication", func(tx pgx.Tx, turn lockedTurn) error {
		if !turn.MutationAdmissionOpen || turn.Status != AgentTurnRunning {
			return ErrMutationAdmissionClosed
		}
		state, err := readCollaborationTx(ctx, tx, turn.owner.ID)
		if err != nil {
			return err
		}
		var target **collaboration.RenderedPublication
		for i := range state.Rounds {
			r := &state.Rounds[i]
			if r.ID == id && r.TurnID == turn.ID && r.ParticipantID == turn.AgentParticipantID && !r.PublicationFailed {
				target = &r.Artifact
			}
		}
		if target == nil || artifact.Body == "" || artifact.Marker == "" {
			return collaboration.ErrInvalid
		}
		if *target != nil {
			if **target == artifact {
				return nil
			}
			return ErrMutationOperationConflict
		}
		*target = &artifact
		return saveCollaborationTx(ctx, tx, turn.owner.ID, state)
	})
}

// ReconcileClarificationNonPublication proves absence of an external effect
// only after stopping and fencing the exact old Turn of the owner. A
// persisted artifact means a POST may have started and must stay on
// exact-artifact reconciliation. The recovered Turn is locked before the
// owner's collaboration, as Turn-fenced writers lock them.
func (s *Store) ReconcileClarificationNonPublication(ctx context.Context, ownerID, turnID, operation string) (bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var stopped bool
	if err = tx.QueryRow(ctx, `
SELECT t.runtime_stopped_at IS NOT NULL AND NOT t.mutation_admission_open AND t.mutation_admission_closed_at IS NOT NULL
FROM agent_turns t
JOIN agent_sessions session ON session.id = t.agent_session_id
JOIN agent_participants participant ON participant.id = session.agent_participant_id
JOIN tool_invocations i ON i.agent_turn_id = t.id AND i.execution_epoch = t.execution_epoch
WHERE participant.owner_id = $1 AND t.id = $2 AND i.id = $3
  AND i.tool_name = 'request_clarification' AND i.state IN ('UNKNOWN', 'RECONCILING')
FOR UPDATE OF t, i`, ownerID, turnID, operation).Scan(&stopped); errors.Is(err, pgx.ErrNoRows) {
		// Only an unresolved request of the owner's Turn can be proved absent;
		// a succeeded one is reconciled from its exact published round.
		return false, nil
	} else if err != nil {
		return false, err
	}
	if !stopped {
		return false, ErrAgentTurnRecoveryUnsettled
	}
	state, err := readCollaborationTx(ctx, tx, ownerID)
	if err != nil {
		return false, err
	}
	for _, r := range state.Rounds {
		if r.ID == "R"+operation && (r.Published || r.Artifact != nil) {
			return false, nil
		}
	}
	for _, r := range state.Rounds {
		if r.ID == "R"+operation {
			if r.TurnID != turnID {
				return false, collaboration.ErrInvalid
			}
			if err = state.FailPublication(r.ID); err != nil {
				return false, err
			}
		}
	}
	if err = saveCollaborationTx(ctx, tx, ownerID, state); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
