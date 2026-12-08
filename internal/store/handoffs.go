package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// GetReviewHandoff returns the latest completed review handoff that any
// Participant of the owner made for an exact repository, Pull Request, and
// head. ownerID is the owner correlation of the reading Turn's scope.
func (store *Store) GetReviewHandoff(ctx context.Context, ownerID string, repositoryID, pullRequestID int64, head string) (*mcpgithub.ReviewHandoff, error) {
	if strings.TrimSpace(ownerID) == "" || repositoryID <= 0 || pullRequestID <= 0 || strings.TrimSpace(head) == "" {
		return nil, errors.New("invalid handoff scope")
	}
	var handoff mcpgithub.ReviewHandoff
	err := store.pool.QueryRow(ctx, `
SELECT invocation.id, invocation.expected_sha, invocation.request->>'summary',
       invocation.external_service = 'github', invocation.admitted_at
FROM tool_invocations AS invocation
JOIN agent_turns AS turn ON turn.id = invocation.agent_turn_id
JOIN agent_sessions AS session ON session.id = turn.agent_session_id
JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
WHERE participant.owner_id = $1
  AND split_part(invocation.external_resource_id, ':', 1) = $2::bigint::text
  AND invocation.kind = 'MUTATION' AND invocation.tool_name = 'request_review'
  AND invocation.state = 'SUCCEEDED' AND invocation.external_service IN ('github', 'omnigrex')
  AND invocation.expected_sha = $4 AND invocation.result->>'head_sha' = $4
  AND invocation.result->>'pull_request_id' = $3
  AND invocation.result->>'outcome' = 'REVIEW_REQUESTED'
  AND length(btrim(invocation.request->>'summary')) > 0
ORDER BY invocation.admitted_at DESC, invocation.id DESC
LIMIT 1`, ownerID, repositoryID, strconv.FormatInt(pullRequestID, 10), head).Scan(
		&handoff.ID, &handoff.HeadSHA, &handoff.Summary, &handoff.PublicationConfirmed, &handoff.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read scoped review handoff: %w", err)
	}
	return &handoff, nil
}
