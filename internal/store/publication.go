package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// ListAgentTurnPublicationReads snapshots the execution's successful
// publication evidence under the live fence without requiring mutation
// admission to be closed.
func (store *Store) ListAgentTurnPublicationReads(ctx context.Context, lease AgentTurnLease) ([]MutationReservation, error) {
	return store.listPublicationReads(ctx, lease, `
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
  AND state = 'SUCCEEDED' AND tool_name IN ('publish_changes', 'open_pr')
ORDER BY invocation_number`)
}

// ListAgentTurnLineagePublicationReads snapshots, as
// ListAgentTurnPublicationReads does, the successful publication evidence of
// the execution's whole operation lineage: the publications of the retried
// Turns it continues, which it replays, in Turn order, then its own.
func (store *Store) ListAgentTurnLineagePublicationReads(ctx context.Context, lease AgentTurnLease) ([]MutationReservation, error) {
	return store.listPublicationReads(ctx, lease, `
WHERE agent_turn_id IN (`+operationLineageSQL+`) AND kind = 'MUTATION'
  AND state = 'SUCCEEDED' AND tool_name IN ('publish_changes', 'open_pr')
  AND (agent_turn_id <> $1 OR execution_epoch = $2)
ORDER BY (SELECT turn_number FROM agent_turns WHERE agent_turns.id = tool_invocations.agent_turn_id), invocation_number`)
}

func (store *Store) listPublicationReads(ctx context.Context, lease AgentTurnLease, selection string) ([]MutationReservation, error) {
	var mutations []MutationReservation
	err := store.withLockedAgentTurnLeaseOptions(ctx, lease, "read Agent Turn publication target", false, true, func(tx pgx.Tx, _ lockedTurn) error {
		rows, err := tx.Query(ctx, mutationSelect+selection, lease.ID, lease.ExecutionEpoch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			mutation, err := scanMutation(rows)
			if err != nil {
				return err
			}
			mutations = append(mutations, mutation)
		}
		return rows.Err()
	})
	return mutations, err
}
