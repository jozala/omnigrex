//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// The reads and the rewrite below exist only for the test coordinator of the
// Pi gates (internal/store/testcoordinator) and are compiled only into
// integration binaries. A production coordinator keeps its own owner state.

// UpdateCollaboration rewrites the owner's open collaboration in one
// transaction. The test coordinator uses it only to seed already-delivered
// history.
func (s *Store) UpdateCollaboration(ctx context.Context, owner Owner, change func(*collaboration.State) error) error {
	if !owner.Valid() {
		return ErrInvalidOwner
	}
	return s.updateCollaboration(ctx, owner.ID, change)
}

// OwnerSucceededMutations returns the succeeded mutations of the named tools
// that any Turn of the owner's Participants performed, in Turn creation and
// invocation order.
func (s *Store) OwnerSucceededMutations(ctx context.Context, owner Owner, tools ...string) ([]MutationReservation, error) {
	if !owner.Valid() {
		return nil, ErrInvalidOwner
	}
	rows, err := s.pool.Query(ctx, mutationSelect+`
WHERE kind = 'MUTATION' AND state = 'SUCCEEDED' AND tool_name = ANY($3)
  AND agent_turn_id IN (
      SELECT turn.id FROM agent_turns AS turn
      JOIN agent_sessions AS session ON session.id = turn.agent_session_id
      JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
      WHERE participant.owner_kind = $1 AND participant.owner_id = $2)
ORDER BY (SELECT created_at FROM agent_turns WHERE agent_turns.id = tool_invocations.agent_turn_id), agent_turn_id, invocation_number`,
		owner.Kind, owner.ID, tools)
	if err != nil {
		return nil, fmt.Errorf("list owner mutations: %w", err)
	}
	defer rows.Close()
	var mutations []MutationReservation
	for rows.Next() {
		mutation, err := scanMutation(rows)
		if err != nil {
			return nil, fmt.Errorf("scan owner mutation: %w", err)
		}
		mutations = append(mutations, mutation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list owner mutations: %w", err)
	}
	return mutations, nil
}

// ExecutionMutation returns one mutation of the exact Turn execution with its
// complete publication evidence.
func (s *Store) ExecutionMutation(ctx context.Context, key execution.Key, id string) (MutationReservation, error) {
	if !validUUID(id) || !validUUID(key.AgentTurnID) || key.ExecutionEpoch <= 0 {
		return MutationReservation{}, errors.New("read execution mutation: invalid identity")
	}
	mutation, err := scanMutation(s.pool.QueryRow(ctx, mutationSelect+`
WHERE id = $1 AND agent_turn_id = $2 AND execution_epoch = $3 AND kind = 'MUTATION'`, id, key.AgentTurnID, key.ExecutionEpoch))
	if err != nil {
		return MutationReservation{}, fmt.Errorf("read execution mutation: %w", err)
	}
	return mutation, nil
}
