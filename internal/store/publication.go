package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// ListAgentTurnPublicationReads snapshots the execution's successful
// publication evidence under the live fence without requiring mutation
// admission to be closed.
func (store *Store) ListAgentTurnPublicationReads(ctx context.Context, lease AgentTurnLease) ([]MutationReservation, error) {
	var mutations []MutationReservation
	err := store.withLockedAgentTurnLeaseOptions(ctx, lease, "read Agent Turn publication target", false, true, func(tx pgx.Tx, _ lockedTurn) error {
		rows, err := tx.Query(ctx, mutationSelect+`
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION'
  AND state = 'SUCCEEDED' AND tool_name IN ('publish_changes', 'open_pr')
ORDER BY invocation_number`, lease.ID, lease.ExecutionEpoch)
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
