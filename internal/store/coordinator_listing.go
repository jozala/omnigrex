package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// List reads the whole list in one query, without the texts and the history of
// the Work Items. The rules of its columns are those of
// repository.ListedWorkItem.
func (items coordinatorWorkItems) List(ctx context.Context, filter repository.ListFilter) ([]repository.ListedWorkItem, error) {
	rows, err := items.store.pool.Query(ctx, `
SELECT item.number, repository.id, repository.owner, repository.name, text.title, COALESCE(item.workflow, ''), item.change_proposal,
       attempt.started_at, COALESCE(checks.outcome, ''), COALESCE(activation.stage, ''), COALESCE(activation.waits, false),
       attempt.state IS NOT DISTINCT FROM 'ACTIVE' AND EXISTS (
           SELECT 1 FROM coordinator_effects
           WHERE work_item_id = item.id AND attempt_number = attempt.number AND kind = $4 AND state = 'PENDING')
FROM coordinator_work_items AS item
JOIN code_repositories AS repository ON repository.id = item.repository_id
JOIN LATERAL (
    SELECT title FROM work_item_revisions WHERE work_item_id = item.id ORDER BY "position" DESC LIMIT 1
) AS text ON true
LEFT JOIN LATERAL (
    SELECT number, state, started_at FROM coordinator_attempts WHERE work_item_id = item.id ORDER BY number DESC LIMIT 1
) AS attempt ON true
LEFT JOIN LATERAL (
    SELECT candidate.stage, EXISTS (
        SELECT 1 FROM coordinator_waits AS wait
        WHERE wait.work_item_id = item.id AND wait.activation_id = candidate.id AND wait.continuation_turn_request_id IS NULL AND NOT wait.closed
    ) AS waits
    FROM coordinator_activations AS candidate
    WHERE candidate.work_item_id = item.id AND candidate.attempt_number = attempt.number AND candidate.state IN ('ACTIVE', 'PENDING')
    ORDER BY candidate.state = 'ACTIVE' DESC, candidate."position" LIMIT 1
) AS activation ON attempt.state = 'ACTIVE'
LEFT JOIN LATERAL (
    SELECT outcome FROM coordinator_activations
    WHERE work_item_id = item.id AND checks_head IS NOT NULL AND NOT checks_provider_head AND outcome = ANY($5)
    ORDER BY attempt_number DESC, "position" DESC LIMIT 1
) AS checks ON true
WHERE CASE WHEN item.closed THEN 'CLOSED' WHEN item.dormant THEN 'DORMANT' ELSE COALESCE(attempt.state, 'NOT_STARTED') END = $1
  AND ($2 = '' OR repository.owner || '/' || repository.name = $2)
  AND ($3 = '' OR item.workflow = $3)
ORDER BY item.number DESC`,
		string(filter.Standing), filter.Repository, filter.Workflow, repository.EffectKindCompleteAttempt, repository.ChecksOutcomes)
	if err != nil {
		return nil, fmt.Errorf("list the Work Items: %w", err)
	}
	listed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.ListedWorkItem, error) {
		var item repository.ListedWorkItem
		var changeProposal []byte
		var started *time.Time
		err := row.Scan(&item.Number, &item.Repository.ID, &item.Repository.Owner, &item.Repository.Name, &item.Title, &item.Workflow, &changeProposal,
			&started, &item.ChecksOutcome, &item.ActiveStage, &item.WaitsForInput, &item.Completing)
		item.ChangeProposal, item.Started = changeProposal, timeOrZero(started)
		return item, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the Work Items: %w", err)
	}
	return listed, nil
}
