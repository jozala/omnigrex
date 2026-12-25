package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Needs reads the needs of all workItems in two queries, without the rest of
// their conversations. Its rules are those of repository.WorkItem.Needs. Which
// question round is open is read from the collaborations of those that wait.
func (items coordinatorWorkItems) Needs(ctx context.Context, workItems []string) (map[string][]repository.Need, error) {
	rows, err := items.store.pool.Query(ctx, `
SELECT entry.*, attempt.number, COALESCE(attempt.handoff_cause, ''), COALESCE(attempt.handoff_activation_id, ''), COALESCE(attempt.handoff_detail, ''),
       COALESCE(activation.id, ''), COALESCE(activation.stage, ''), COALESCE(activation.outcome, ''), COALESCE(activation.outcome_operation, ''),
       COALESCE(activation.outcome_summary, ''), COALESCE(activation.outcome_summary_redacted, '')
FROM (
    SELECT work_item_id, `+entryColumns+`
    FROM work_item_conversation WHERE work_item_id = ANY ($1) AND kind IN ('QUESTIONS', 'HANDOFF', 'OUTCOME')
) AS entry
JOIN LATERAL (
    SELECT number, handoff_cause, handoff_activation_id, handoff_detail
    FROM coordinator_attempts WHERE work_item_id = entry.work_item_id ORDER BY number DESC LIMIT 1
) AS attempt ON true
LEFT JOIN coordinator_activations AS activation
    ON activation.work_item_id = entry.work_item_id AND activation.attempt_number = attempt.number AND activation.id = entry.activation_id
WHERE CASE entry.kind
    WHEN 'HANDOFF' THEN entry.attempt_number = attempt.number AND attempt.handoff_cause IS NOT NULL
    WHEN 'OUTCOME' THEN activation.outcome_operation = entry.operation
    ELSE EXISTS (
        SELECT 1 FROM coordinator_waits AS wait
        WHERE wait.work_item_id = entry.work_item_id AND wait.activation_id = entry.activation_id AND wait.continuation_turn_request_id IS NULL AND NOT wait.closed)
    END
ORDER BY entry.work_item_id, entry."position"`, workItems)
	if err != nil {
		return nil, fmt.Errorf("read the needs of the Work Items: %w", err)
	}
	needs := map[string][]repository.Need{}
	asks := map[string]bool{}
	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
		var workItem string
		var need repository.Need
		var handoff repository.Handoff
		var activation repository.Activation
		var err error
		need.Entry, err = scanEntry(needRow{row, &workItem, []any{
			&need.Attempt.Number, &handoff.Cause, &handoff.Activation, &handoff.Detail,
			&activation.ID, &activation.Stage, &activation.Outcome, &activation.OutcomeOperation, &activation.OutcomeSummary, &activation.RedactedOutcomeSummary,
		}})
		if need.Entry.Kind == repository.EntryQuestions {
			asks[workItem], need.Attempt = true, repository.Attempt{}
		} else {
			if handoff.Cause != "" {
				need.Attempt.Handoff = &handoff
			}
			if activation.ID != "" {
				need.Attempt.Activations = []repository.Activation{activation}
			}
		}
		needs[workItem] = append(needs[workItem], need)
		return struct{}{}, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the needs of the Work Items: %w", err)
	}
	if len(asks) == 0 {
		return needs, nil
	}
	return items.openRounds(ctx, needs, slices.Collect(maps.Keys(asks)))
}

// openRounds is needs with the question rounds of the Work Items asking, and
// without those that wait for no answer.
func (items coordinatorWorkItems) openRounds(ctx context.Context, needs map[string][]repository.Need, asking []string) (map[string][]repository.Need, error) {
	rows, err := items.store.pool.Query(ctx, `SELECT owner_id, state FROM work_item_collaboration WHERE owner_kind = $1 AND owner_id = ANY ($2)`, coordinator.OwnerKind, asking)
	if err != nil {
		return nil, fmt.Errorf("read the question rounds of the Work Items: %w", err)
	}
	states := map[string]collaboration.State{}
	var workItem string
	var raw []byte
	if _, err := pgx.ForEachRow(rows, []any{&workItem, &raw}, func() error {
		var state collaboration.State
		err := json.Unmarshal(raw, &state)
		states[workItem] = state
		return err
	}); err != nil {
		return nil, fmt.Errorf("read the question rounds of the Work Items: %w", err)
	}
	for _, id := range asking {
		state := states[id]
		open := needs[id][:0]
		for _, need := range needs[id] {
			if need.Entry.Kind == repository.EntryQuestions {
				var found bool
				if need.Round, found = state.OpenRound(need.Entry.Round); !found {
					continue
				}
			}
			open = append(open, need)
		}
		if needs[id] = open; len(open) == 0 {
			delete(needs, id)
		}
	}
	return needs, nil
}

// needRow is a row of an entry between the ID of its Work Item and the columns
// after it.
type needRow struct {
	pgx.CollectableRow
	workItem *string
	after    []any
}

func (row needRow) Scan(entry ...any) error {
	return row.CollectableRow.Scan(append(append([]any{row.workItem}, entry...), row.after...)...)
}
