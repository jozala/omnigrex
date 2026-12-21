package telemetry

// Phase-two slice V13 (plan section 3.15, LL4 and LL6; decision 0053):
// observability of the configurable coordinator, at the exporter. The
// coordinator core records through its neutral telemetry port, which
// Coordinator implements here, and the store supplies the durable counts
// through DurableState. Written from the plan before the implementation.
//
// Expected API of package telemetry:
//
//	// DurableState gains the Attempt counts: the latest Attempt of each
//	// Work Item, by its state.
//	Attempts map[string]int64
//
//	// The fixed operation vocabulary gains the coordinator's operations.
//	CoordinatorSubmitTurn    OperationName = "coordinator.submit_turn"
//	CoordinatorConsumeResult OperationName = "coordinator.consume_result"
//	CoordinatorProcessEffect OperationName = "coordinator.process_effect"
//
//	// Coordinator implements the coordinator core's telemetry port
//	// (coordinator.Telemetry) without the core importing this package.
//	type Coordinator struct{}
//	func (Coordinator) StartOperation(ctx context.Context, name string) (context.Context, func(error))
//	func (Coordinator) RecordHandoff(ctx context.Context, cause, role string)
//
// The instruments:
//
//   - omnigrex.coordinator.attempts: observable gauge, unit {attempt},
//     attribute state, one of the coordinator's Attempt states ACTIVE,
//     COMPLETED, HUMAN_HANDOFF, and CANCELLED, every state emitted on every
//     successful snapshot (zero when empty) and none on a failed one.
//   - omnigrex.coordinator.handoffs: counter, unit {handoff}, attributes
//     cause, one of the coordinator's Human Handoff causes, and role, the
//     Role of the Handoff's activation (DEVELOPER, REVIEWER, PLANNER,
//     DISPATCHER), none for an activation that runs no Turn, and unknown for any other
//     Role. A record with an unknown cause exports nothing. It replaces
//     omnigrex.agent_turn.budget_handoffs, which stays gone.
//   - the operations coordinator.submit_turn, coordinator.consume_result,
//     and coordinator.process_effect: spans plus omnigrex.operation.attempts
//     and omnigrex.operation.duration.
//   - the pending categories coordinator_results (due Turn results awaiting
//     the coordinator) and coordinator_effects (due coordinator effects) of
//     omnigrex.work.pending and omnigrex.work.oldest_pending_age.
//
// No coordinator series carries a Workflow, Stage, repository, Issue, or
// Work Item attribute.

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// v13AttemptStates are the coordinator's Attempt states.
var v13AttemptStates = []string{
	string(repository.AttemptActive), string(repository.AttemptCompleted),
	string(repository.AttemptHumanHandoff), string(repository.AttemptCancelled),
}

// v13HandoffCauses are every cause of a Human Handoff the coordinator
// records.
var v13HandoffCauses = []repository.HandoffCause{
	repository.HandoffLimitExhausted, repository.HandoffEffectFailed, repository.HandoffNoOutcome,
	repository.HandoffStepBudgetExhausted, repository.HandoffPromptFailed, repository.HandoffTurnFailed,
	repository.HandoffMutationsUnreconciled, repository.HandoffBlocked, repository.HandoffChecksTimedOut,
	repository.HandoffChangeProposalChanged, repository.HandoffChecksUnreadable, repository.HandoffMergeRefused,
	repository.HandoffMergeTimedOut, repository.HandoffPublishRefused, repository.HandoffPublishTimedOut,
}

// v13Roles are the role values of the Human Handoff counter.
var v13Roles = []string{"DEVELOPER", "REVIEWER", "PLANNER", "DISPATCHER", "none", "unknown"}

// v13ForbiddenAttributes are the attribute keys no coordinator series
// carries (LL4: Workflow and Stage names are no metric attributes; the
// series budget admits no repository, Issue, or Work Item either).
var v13ForbiddenAttributes = []attribute.Key{
	"workflow", "workflow_name", "stage", "stage_name", "repository", "repository_id", "issue", "issue_number",
	"work_item", "work_item_id", "attempt", "activation", "turn_request",
}

// v13Reader installs a manual reader on the application view, as Init does.
func v13Reader(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	cleanEnvironment(t)
	return budgetReader(t)
}

func v13Collect(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	instruments := map[string]metricdata.Metrics{}
	for _, scope := range data.ScopeMetrics {
		for _, instrument := range scope.Metrics {
			instruments[instrument.Name] = instrument
		}
	}
	return instruments
}

// attempt-state-gauge, at the exporter: every Attempt state is a series of
// omnigrex.coordinator.attempts, zero when empty, with only the state
// attribute; an unknown state exports nothing, and a failed snapshot omits
// the gauge.
func TestAttemptStateGaugeExportsEveryCoordinatorState(t *testing.T) {
	reader := v13Reader(t)
	snapshot := DurableState{Attempts: map[string]int64{
		"ACTIVE": 3, "COMPLETED": 5, "HUMAN_HANDOFF": 2, "CANCELLED": 1, "UNKNOWN_STATE": 9,
	}}
	fail := false
	unregister, err := RegisterStateObserver(func(context.Context) (DurableState, error) {
		if fail {
			return DurableState{}, errors.New("database unavailable")
		}
		return snapshot, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()

	attempts := func() map[string]int64 {
		t.Helper()
		instrument, ok := v13Collect(t, reader)["omnigrex.coordinator.attempts"]
		if !ok {
			return nil
		}
		if instrument.Unit != "{attempt}" {
			t.Errorf("omnigrex.coordinator.attempts unit = %q, want {attempt}", instrument.Unit)
		}
		gauge, ok := instrument.Data.(metricdata.Gauge[int64])
		if !ok {
			t.Fatalf("omnigrex.coordinator.attempts is %T, want an int64 gauge", instrument.Data)
		}
		got := map[string]int64{}
		for _, point := range gauge.DataPoints {
			if point.Attributes.Len() != 1 {
				t.Errorf("an Attempt state point carries %v, want only its state", point.Attributes.ToSlice())
			}
			state, _ := point.Attributes.Value("state")
			got[state.AsString()] = point.Value
		}
		return got
	}

	if got, want := attempts(), map[string]int64{"ACTIVE": 3, "COMPLETED": 5, "HUMAN_HANDOFF": 2, "CANCELLED": 1}; !maps.Equal(got, want) {
		t.Fatalf("omnigrex.coordinator.attempts = %v, want %v", got, want)
	}
	snapshot = DurableState{}
	if got, want := attempts(), map[string]int64{"ACTIVE": 0, "COMPLETED": 0, "HUMAN_HANDOFF": 0, "CANCELLED": 0}; !maps.Equal(got, want) {
		t.Fatalf("omnigrex.coordinator.attempts of an empty snapshot = %v, want every state at zero", got)
	}
	fail = true
	if got := attempts(); len(got) != 0 {
		t.Fatalf("a failed snapshot exported Attempt states %v, want none", got)
	}
}

// handoff-counter-by-cause-and-role, at the exporter: one increment per
// record, by cause and role, with a fixed vocabulary.
func TestHandoffCounterCountsByCauseAndRole(t *testing.T) {
	reader := v13Reader(t)
	ctx := context.Background()
	port := Coordinator{}
	port.RecordHandoff(ctx, string(repository.HandoffStepBudgetExhausted), "DEVELOPER")
	port.RecordHandoff(ctx, string(repository.HandoffStepBudgetExhausted), "DEVELOPER")
	port.RecordHandoff(ctx, string(repository.HandoffChecksTimedOut), "none")
	port.RecordHandoff(ctx, string(repository.HandoffBlocked), "REVIEWER")
	// A Role outside the fixed vocabulary is unknown; an unknown cause is
	// never a series.
	port.RecordHandoff(ctx, string(repository.HandoffTurnFailed), "sentinel-custom-role")
	port.RecordHandoff(ctx, "SENTINEL_CAUSE", "DEVELOPER")

	instruments := v13Collect(t, reader)
	instrument, ok := instruments["omnigrex.coordinator.handoffs"]
	if !ok {
		t.Fatalf("omnigrex.coordinator.handoffs is not exported; exported: %v", keys(instruments))
	}
	if instrument.Unit != "{handoff}" {
		t.Errorf("omnigrex.coordinator.handoffs unit = %q, want {handoff}", instrument.Unit)
	}
	sum, ok := instrument.Data.(metricdata.Sum[int64])
	if !ok || !sum.IsMonotonic {
		t.Fatalf("omnigrex.coordinator.handoffs is %T, want a monotonic int64 counter", instrument.Data)
	}
	got := map[string]int64{}
	for _, point := range sum.DataPoints {
		if point.Attributes.Len() != 2 {
			t.Errorf("a Handoff point carries %v, want only cause and role", point.Attributes.ToSlice())
		}
		cause, _ := point.Attributes.Value("cause")
		role, _ := point.Attributes.Value("role")
		got[cause.AsString()+"/"+role.AsString()] = point.Value
	}
	want := map[string]int64{
		"STEP_BUDGET_EXHAUSTED/DEVELOPER": 2,
		"CHECKS_TIMED_OUT/none":           1,
		"BLOCKED/REVIEWER":                1,
		"TURN_FAILED/unknown":             1,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("omnigrex.coordinator.handoffs = %v, want %v", got, want)
	}
	if _, legacy := instruments["omnigrex.agent_turn.budget_handoffs"]; legacy {
		t.Fatal("the removed omnigrex.agent_turn.budget_handoffs is exported again")
	}
}

// Every Human Handoff cause of the coordinator is in the counter's
// vocabulary, so a cause the coordinator records is never dropped.
func TestHandoffCounterKnowsEveryCoordinatorCause(t *testing.T) {
	reader := v13Reader(t)
	for _, cause := range v13HandoffCauses {
		Coordinator{}.RecordHandoff(context.Background(), string(cause), "DEVELOPER")
	}
	instrument := v13Collect(t, reader)["omnigrex.coordinator.handoffs"]
	sum, _ := instrument.Data.(metricdata.Sum[int64])
	recorded := map[string]bool{}
	for _, point := range sum.DataPoints {
		cause, _ := point.Attributes.Value("cause")
		recorded[cause.AsString()] = true
	}
	for _, cause := range v13HandoffCauses {
		if !recorded[string(cause)] {
			t.Errorf("the Human Handoff cause %s is not counted", cause)
		}
	}
}

// coordinator-operations-recorded, at the exporter: each coordinator
// operation started through the port is a span and one attempt and one
// duration of its operation, with its outcome.
func TestCoordinatorOperationsAreSpansAttemptsAndDurations(t *testing.T) {
	reader := v13Reader(t)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })

	names := []string{"coordinator.submit_turn", "coordinator.consume_result", "coordinator.process_effect"}
	for index, name := range []OperationName{CoordinatorSubmitTurn, CoordinatorConsumeResult, CoordinatorProcessEffect} {
		if string(name) != names[index] {
			t.Fatalf("operation name = %q, want %q", name, names[index])
		}
	}
	port := Coordinator{}
	for _, name := range names {
		_, finish := port.StartOperation(context.Background(), name)
		finish(nil)
		_, finish = port.StartOperation(context.Background(), name)
		finish(errors.New("sentinel-effect-failure"))
	}

	spans := map[string]int{}
	for _, span := range recorder.Ended() {
		spans[span.Name()]++
		for _, value := range span.Attributes() {
			if value.Value.Type() == attribute.STRING && value.Value.AsString() == "sentinel-effect-failure" {
				t.Errorf("span %s records the error text", span.Name())
			}
		}
	}
	instruments := v13Collect(t, reader)
	attempts := map[string]int64{}
	if sum, ok := instruments["omnigrex.operation.attempts"].Data.(metricdata.Sum[int64]); ok {
		for _, point := range sum.DataPoints {
			operation, _ := point.Attributes.Value("operation")
			outcome, _ := point.Attributes.Value("outcome")
			attempts[operation.AsString()+"/"+outcome.AsString()] = point.Value
		}
	}
	durations := map[string]uint64{}
	if histogram, ok := instruments["omnigrex.operation.duration"].Data.(metricdata.Histogram[float64]); ok {
		for _, point := range histogram.DataPoints {
			operation, _ := point.Attributes.Value("operation")
			durations[operation.AsString()] = point.Count
		}
	}
	for _, name := range names {
		if spans[name] != 2 {
			t.Errorf("spans of %s = %d, want 2", name, spans[name])
		}
		if attempts[name+"/success"] != 1 || attempts[name+"/failure"] != 1 {
			t.Errorf("attempts of %s = success %d, failure %d, want one each", name, attempts[name+"/success"], attempts[name+"/failure"])
		}
		if durations[name] != 2 {
			t.Errorf("durations of %s = %d, want 2", name, durations[name])
		}
	}
}

// coordinator-pending-work-reported, at the exporter: due coordinator
// results and effects are pending categories with their oldest age.
func TestCoordinatorPendingCategoriesAreExported(t *testing.T) {
	reader := v13Reader(t)
	unregister, err := RegisterStateObserver(func(context.Context) (DurableState, error) {
		return DurableState{Pending: map[string]PendingWork{
			"coordinator_results": {Count: 2, OldestSeconds: 30},
			"coordinator_effects": {Count: 5, OldestSeconds: 600},
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()
	instruments := v13Collect(t, reader)
	counts, ages := map[string]int64{}, map[string]float64{}
	if gauge, ok := instruments["omnigrex.work.pending"].Data.(metricdata.Gauge[int64]); ok {
		for _, point := range gauge.DataPoints {
			category, _ := point.Attributes.Value("queue_category")
			counts[category.AsString()] = point.Value
		}
	}
	if gauge, ok := instruments["omnigrex.work.oldest_pending_age"].Data.(metricdata.Gauge[float64]); ok {
		for _, point := range gauge.DataPoints {
			category, _ := point.Attributes.Value("queue_category")
			ages[category.AsString()] = point.Value
		}
	}
	if counts["coordinator_results"] != 2 || ages["coordinator_results"] != 30 {
		t.Errorf("coordinator_results = %d items, %v s, want 2 items, 30 s", counts["coordinator_results"], ages["coordinator_results"])
	}
	if counts["coordinator_effects"] != 5 || ages["coordinator_effects"] != 600 {
		t.Errorf("coordinator_effects = %d items, %v s, want 5 items, 600 s", counts["coordinator_effects"], ages["coordinator_effects"])
	}
}

// No coordinator series carries a Workflow, Stage, repository, Issue, or
// Work Item attribute, even when a caller supplies one: on the operation's
// span context, or on the instruments directly.
func TestCoordinatorSeriesCarryNoWorkflowStageRepositoryOrIssue(t *testing.T) {
	reader := v13Reader(t)
	ctx := context.Background()
	unregister, err := RegisterStateObserver(func(context.Context) (DurableState, error) {
		return DurableState{
			Attempts: map[string]int64{"ACTIVE": 1},
			Pending:  map[string]PendingWork{"coordinator_effects": {Count: 1}, "coordinator_results": {Count: 1}},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()
	domain := []attribute.KeyValue{}
	for _, key := range v13ForbiddenAttributes {
		domain = append(domain, key.String("sentinel-"+string(key)))
	}
	for _, name := range []OperationName{CoordinatorSubmitTurn, CoordinatorConsumeResult, CoordinatorProcessEffect} {
		_, operation := StartOperation(ctx, name, domain...)
		operation.Finish(new(error))
	}
	Coordinator{}.RecordHandoff(ctx, string(repository.HandoffNoOutcome), "DEVELOPER")
	meter := otel.Meter(Scope)
	handoffs, _ := meter.Int64Counter("omnigrex.coordinator.handoffs", metric.WithUnit("{handoff}"))
	handoffs.Add(ctx, 1, metric.WithAttributes(append([]attribute.KeyValue{
		attribute.String("cause", "NO_OUTCOME"), attribute.String("role", "DEVELOPER"),
	}, domain...)...))
	attempts, _ := meter.Int64Counter("omnigrex.operation.attempts", metric.WithUnit("{attempt}"))
	attempts.Add(ctx, 1, metric.WithAttributes(append([]attribute.KeyValue{
		attribute.String("operation", "coordinator.process_effect"), attribute.String("outcome", "success"),
	}, domain...)...))

	for name, instrument := range v13Collect(t, reader) {
		for _, set := range pointAttributes(instrument) {
			for _, key := range v13ForbiddenAttributes {
				if set.HasValue(key) {
					t.Errorf("%s exports the attribute %s", name, key)
				}
			}
		}
	}
}

func pointAttributes(instrument metricdata.Metrics) []attribute.Set {
	var sets []attribute.Set
	switch data := instrument.Data.(type) {
	case metricdata.Gauge[int64]:
		for _, point := range data.DataPoints {
			sets = append(sets, point.Attributes)
		}
	case metricdata.Gauge[float64]:
		for _, point := range data.DataPoints {
			sets = append(sets, point.Attributes)
		}
	case metricdata.Sum[int64]:
		for _, point := range data.DataPoints {
			sets = append(sets, point.Attributes)
		}
	case metricdata.Histogram[float64]:
		for _, point := range data.DataPoints {
			sets = append(sets, point.Attributes)
		}
	}
	return sets
}

func keys(instruments map[string]metricdata.Metrics) []string {
	names := make([]string, 0, len(instruments))
	for name := range instruments {
		names = append(names, name)
	}
	return names
}

// v13RecordEveryCoordinatorSeries records every possible coordinator
// series for the series budget: every Handoff cause with every role.
func v13RecordEveryCoordinatorSeries(ctx context.Context) {
	for _, cause := range v13HandoffCauses {
		for _, role := range v13Roles {
			Coordinator{}.RecordHandoff(ctx, string(cause), role)
		}
	}
}
