package turnexecution_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// usagePrompt runs one Turn whose agent reports count calls of so many models in
// turn, the last of them after the prompt ended as end says, which may be a cancellation, and returns the calls that record was asked to keep, and the time
// that the Turn took.
func usagePrompt(t *testing.T, count, models int, record func(ctx context.Context, call int) error, end func(ctx context.Context) error, prepare ...func(*workerFixture)) (kept []string, fixture *workerFixture, took time.Duration) {
	t.Helper()
	fixture = newWorkerFixture()
	fixture.application.description.RecordUsage = func(ctx context.Context, usage agentevent.ModelUsage) error {
		if err := record(ctx, len(kept)); err != nil {
			return err
		}
		kept = append(kept, usage.Call)
		return nil
	}
	fixture.connection.prompt = func(ctx context.Context) (agent.Outcome, error) {
		report := func(ctx context.Context, call int) {
			// The runtime names another Turn, which counts for nothing.
			event := agentevent.AgentEvent{Kind: "activity", TurnID: "another", Metadata: agentevent.OperationalMetadata{
				ModelUsage: &agentevent.ModelUsage{Call: fmt.Sprint(call), Model: fmt.Sprintf("openai/gpt-%d", call%models), InputTokens: 1},
			}}
			if err := fixture.connection.sink.Emit(ctx, event); err != nil {
				t.Errorf("Emit() error = %v, want recording to fail no event", err)
			}
			synctest.Wait()
		}
		for call := range count - 1 {
			report(ctx, call)
		}
		err := end(ctx)
		report(context.WithoutCancel(ctx), count-1)
		if err != nil {
			return agent.Outcome{Admitted: true, Status: agent.Unknown}, err
		}
		return fixture.connection.response, nil
	}
	for _, prepare := range prepare {
		prepare(fixture)
	}
	started := time.Now()
	if processed, err := fixture.processNext(t, t.Context()); !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want a Turn", processed, err)
	}
	took = time.Since(started)
	synctest.Wait()
	return kept, fixture, took
}

func completes(context.Context) error { return nil }

func TestUsageIsRecordedWhateverBecomesOfTheTurn(t *testing.T) {
	for name, end := range map[string]func(context.Context) error{
		"completed": completes,
		"failed":    func(context.Context) error { return agent.ErrTransport },
		"timed out": func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				kept, _, _ := usagePrompt(t, 2, 1, func(ctx context.Context, _ int) error { return ctx.Err() }, end)
				if len(kept) != 2 {
					t.Errorf("the calls %v are recorded, want both", kept)
				}
			})
		})
	}
}

func TestAStoreThatFailsOrStallsNeitherFailsNorHoldsTheTurn(t *testing.T) {
	t.Run("fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			failures := 0
			kept, fixture, took := usagePrompt(t, 3, 1, func(context.Context, int) error {
				if failures++; failures == 1 {
					return errors.New("the store is away")
				}
				return nil
			}, completes)
			if result := fixture.published(t); result.PromptResponse == nil || result.PromptResponse.Status != agent.Completed || took > 0 {
				t.Errorf("the Turn ends with %+v after %s, want it completed at once", result, took)
			}
			if len(kept) != 2 {
				t.Errorf("the calls %v are recorded, want those after the failure", kept)
			}
		})
	})
	// The result is published before the store answers, and the worker then waits
	// for the store, but not forever.
	for name, tc := range map[string]struct {
		answers func(ctx context.Context) error
		kept    int
		took    time.Duration
	}{
		"is slow": {func(context.Context) error { time.Sleep(3 * time.Second); return nil }, 1, 3 * time.Second},
		"stalls":  {func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, 0, 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var before []string
				var ops *recordedOperations
				kept, fixture, took := usagePrompt(t, 1, 1, func(ctx context.Context, _ int) error {
					err := tc.answers(ctx)
					before = ops.list()
					return err
				}, completes, func(fixture *workerFixture) { ops = fixture.ops })
				if result := fixture.published(t); result.PromptResponse == nil || result.PromptResponse.Status != agent.Completed {
					t.Errorf("the Turn ends with %+v, want it completed", result)
				}
				if !containsOperation(before, "publish") {
					t.Errorf("before the store answered, the worker did %v, want it to publish the result", before)
				}
				if len(kept) != tc.kept || took != tc.took {
					t.Errorf("the calls %v are recorded and the worker took %s, want %d and %s", kept, took, tc.kept, tc.took)
				}
			})
		})
	}
}

func TestATurnRecordsABoundedNumberOfCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kept, _, _ := usagePrompt(t, 10_005, 1, func(context.Context, int) error { return nil }, completes)
		if len(kept) != 10_000 {
			t.Errorf("%d calls are recorded, want 10000", len(kept))
		}
	})
}

// The pages list every model, and the container chooses the names.
func TestATurnRecordsABoundedNumberOfModels(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	synctest.Test(t, func(t *testing.T) {
		// Two rounds of 23 models: the calls of the first 20 count in both.
		kept, _, _ := usagePrompt(t, 46, 23, func(context.Context, int) error { return nil }, completes)
		if len(kept) != 40 {
			t.Errorf("%d calls are recorded, want the 40 of the first 20 models: %v", len(kept), kept)
		}
	})
	if lines := strings.Count(logs.String(), "too many different models"); lines != 1 {
		t.Errorf("%d log lines tell of too many models, want 1:\n%s", lines, &logs)
	}
}

// The log of the agent events still has each one beside the recorder.
func TestTheEventSinkGetsEveryEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var heard []string
		usagePrompt(t, 3, 1, func(context.Context, int) error { return errors.New("the store is away") }, completes, func(fixture *workerFixture) {
			fixture.events = eventSink(func(event agentevent.AgentEvent) { heard = append(heard, event.Metadata.ModelUsage.Call) })
		})
		if want := []string{"0", "1", "2"}; !slices.Equal(heard, want) {
			t.Errorf("the sink hears of the calls %v, want %v", heard, want)
		}
	})
}

type eventSink func(agentevent.AgentEvent)

func (sink eventSink) Emit(_ context.Context, event agentevent.AgentEvent) error {
	sink(event)
	return nil
}
