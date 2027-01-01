package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type coordinatorModelCalls struct{ store *Store }

func (calls coordinatorModelCalls) Record(ctx context.Context, call repository.ModelCall) error {
	if err := repository.ValidateModelCall(call); err != nil {
		return err
	}
	if _, err := calls.store.pool.Exec(ctx, `
INSERT INTO coordinator_model_calls (turn_id, call_id, work_item_id, stage, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, started_at, duration_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::numeric, $11, $12)
ON CONFLICT (turn_id, call_id) DO NOTHING`, call.Turn, call.Call, call.WorkItem, call.Stage, call.Model,
		call.Usage.InputTokens, call.Usage.OutputTokens, call.Usage.CacheReadTokens, call.Usage.CacheWriteTokens, call.Usage.CostUSD, call.StartedAt, call.DurationMS); err != nil {
		return fmt.Errorf("store a model call of Work Item %s: %w", call.WorkItem, err)
	}
	return nil
}

func (calls coordinatorModelCalls) Sum(ctx context.Context, workItems []int64) ([]repository.ModelUsage, error) {
	rows, err := calls.store.pool.Query(ctx, `
SELECT item.number, call.stage, call.model, sum(call.input_tokens)::bigint, sum(call.output_tokens)::bigint,
       sum(call.cache_read_tokens)::bigint, sum(call.cache_write_tokens)::bigint, COALESCE(trim_scale(sum(call.cost_usd))::text, '')
FROM coordinator_model_calls AS call JOIN coordinator_work_items AS item ON item.id = call.work_item_id
WHERE item.number = ANY($1)
GROUP BY item.number, call.stage, call.model
ORDER BY item.number, call.stage COLLATE "C", call.model COLLATE "C"`, workItems)
	if err != nil {
		return nil, fmt.Errorf("sum the model calls: %w", err)
	}
	sums, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (repository.ModelUsage, error) {
		var sum repository.ModelUsage
		err := row.Scan(&sum.WorkItem, &sum.Stage, &sum.Model, &sum.Usage.InputTokens, &sum.Usage.OutputTokens,
			&sum.Usage.CacheReadTokens, &sum.Usage.CacheWriteTokens, &sum.Usage.CostUSD)
		return sum, err
	})
	if err != nil {
		return nil, fmt.Errorf("sum the model calls: %w", err)
	}
	return sums, nil
}
