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

// HasOwnerPublishedHead reports, under the live fence, whether a succeeded
// publication of any Turn of the lease's owner, over all its Participants,
// moved the branch to head.
func (store *Store) HasOwnerPublishedHead(ctx context.Context, lease AgentTurnLease, head string) (bool, error) {
	published := false
	err := store.withLockedAgentTurnLease(ctx, lease, "find a published head", func(tx pgx.Tx, turn lockedTurn) error {
		return tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM agent_turns AS self
    JOIN agent_sessions AS own ON own.id = self.agent_session_id
    JOIN agent_participants AS participant ON participant.id = own.agent_participant_id
    JOIN agent_participants AS publisher ON publisher.owner_kind = participant.owner_kind AND publisher.owner_id = participant.owner_id
    JOIN agent_sessions AS session ON session.agent_participant_id = publisher.id
    JOIN agent_turns AS turn ON turn.agent_session_id = session.id
    JOIN tool_invocations AS publication ON publication.agent_turn_id = turn.id
    WHERE self.id = $1 AND publication.kind = 'MUTATION' AND publication.tool_name = 'publish_changes'
      AND publication.state = 'SUCCEEDED' AND publication.result @> jsonb_build_object('changed', true, 'head', $2::text)
)`, turn.ID, head).Scan(&published)
	})
	return published, err
}
