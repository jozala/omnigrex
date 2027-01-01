//go:build integration

package store_test

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func TestPostgresModelCallTimingIsNullableQueryableAndImmutableOnReplay(t *testing.T) {
	t.Parallel()
	database, pool := openCleanStore(t, conformanceRoute)
	repositories := database.CoordinatorRepositories()
	item := coordinatorWorkItem(t, repositories)
	started := time.UnixMilli(1798175865005).UTC()
	timed := repository.ModelCall{WorkItem: item.ID, Stage: "develop", Turn: "turn", Call: "timed", Model: "p/m",
		Usage: repository.Usage{InputTokens: 1}, StartedAt: &started, DurationMS: new(int64(1250))}
	old := timed
	old.Call, old.StartedAt, old.DurationMS = "old", nil, nil
	zero := timed
	zero.Call, zero.DurationMS = "zero", new(int64(0))
	for _, call := range []repository.ModelCall{timed, old, zero} {
		if err := repositories.ModelCalls.Record(t.Context(), call); err != nil {
			t.Fatal(err)
		}
	}
	// An event replay cannot replace known timing, nor fill in unknown timing.
	replay := timed
	replay.StartedAt, replay.DurationMS = new(started.Add(time.Hour)), new(int64(9000))
	if err := repositories.ModelCalls.Record(t.Context(), replay); err != nil {
		t.Fatal(err)
	}
	replay.Call = "old"
	if err := repositories.ModelCalls.Record(t.Context(), replay); err != nil {
		t.Fatal(err)
	}
	var gotStart *time.Time
	var gotDuration *int64
	if err := pool.QueryRow(t.Context(), `SELECT started_at, duration_ms FROM coordinator_model_calls WHERE turn_id = 'turn' AND call_id = 'timed'`).Scan(&gotStart, &gotDuration); err != nil {
		t.Fatal(err)
	}
	if gotStart == nil || !gotStart.Equal(started) || gotDuration == nil || *gotDuration != 1250 {
		t.Fatalf("stored timing = %v, %v", gotStart, gotDuration)
	}
	if err := pool.QueryRow(t.Context(), `SELECT started_at, duration_ms FROM coordinator_model_calls WHERE turn_id = 'turn' AND call_id = 'old'`).Scan(&gotStart, &gotDuration); err != nil {
		t.Fatal(err)
	}
	if gotStart != nil || gotDuration != nil {
		t.Fatalf("old timing = %v, %v, want unknown", gotStart, gotDuration)
	}
	// The operator query keeps unknown counts separate and includes measured zero.
	var workItem, calls, known, duration int64
	var stage, model string
	if err := pool.QueryRow(t.Context(), `SELECT item.number, call.stage, call.model, count(*), count(call.duration_ms), sum(call.duration_ms)
 FROM coordinator_model_calls call JOIN coordinator_work_items item ON item.id = call.work_item_id
 WHERE item.number = $1 GROUP BY item.number, call.stage, call.model`, item.Number).Scan(&workItem, &stage, &model, &calls, &known, &duration); err != nil {
		t.Fatal(err)
	}
	if workItem != item.Number || stage != "develop" || model != "p/m" || calls != 3 || known != 2 || duration != 1250 {
		t.Fatalf("query = %d %q %q calls=%d known=%d duration=%d", workItem, stage, model, calls, known, duration)
	}
}
