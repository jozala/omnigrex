package turnexecution_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// usageRun is one Turn whose agent reports model calls. The zero value of a field
// but calls is the ordinary case.
type usageRun struct {
	// calls is how many calls the agent reports, the last of them after the
	// prompt ended, as the adapter does after a cancellation.
	calls int
	// models is how many different models the calls have in turn, 1 if 0.
	models int
	// record is what the store does with the call that it is given.
	record func(ctx context.Context) error
	// end ends the prompt. stop cancels the context of the worker.
	end func(ctx context.Context, stop func()) error
	// prepare changes the worker.
	prepare func(*workerFixture)
}

// ended is what became of a usageRun.
type ended struct {
	*workerFixture
	kept []string
	took time.Duration
	logs string
}

func (run usageRun) play(t *testing.T) ended {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	fixture := newWorkerFixture()
	var kept []string
	fixture.application.description.RecordUsage = func(ctx context.Context, usage agentevent.ModelUsage) error {
		if run.record != nil {
			if err := run.record(ctx); err != nil {
				return err
			}
		}
		kept = append(kept, usage.Call)
		return nil
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	fixture.connection.prompt = func(ctx context.Context) (agent.Outcome, error) {
		report := func(ctx context.Context, call int) {
			// The runtime names another Turn, which counts for nothing.
			event := agentevent.AgentEvent{Kind: "activity", TurnID: "another", Metadata: agentevent.OperationalMetadata{
				ModelUsage: &agentevent.ModelUsage{Call: fmt.Sprint(call), Model: fmt.Sprintf("openai/gpt-%d", call%max(run.models, 1)), InputTokens: 1},
			}}
			if err := fixture.connection.sink.Emit(ctx, event); err != nil {
				t.Errorf("Emit() error = %v, want recording to fail no event", err)
			}
			synctest.Wait()
		}
		for call := range run.calls - 1 {
			report(ctx, call)
		}
		var err error
		if run.end != nil {
			err = run.end(ctx, stop)
		}
		report(context.WithoutCancel(ctx), run.calls-1)
		if err != nil {
			return agent.Outcome{Admitted: true, Status: agent.Unknown}, err
		}
		return fixture.connection.response, nil
	}
	if run.prepare != nil {
		run.prepare(fixture)
	}
	started := time.Now()
	if processed, err := fixture.processNext(t, ctx); !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want a Turn", processed, err)
	}
	took := time.Since(started)
	synctest.Wait()
	return ended{workerFixture: fixture, kept: kept, took: took, logs: logs.String()}
}

func (turn ended) wantCompleted(t *testing.T) {
	t.Helper()
	if result := turn.published(t); result.PromptResponse == nil || result.PromptResponse.Status != agent.Completed {
		t.Errorf("the Turn ends with %+v, want it completed", result)
	}
}

func (turn ended) wantOneLine(t *testing.T, message string) {
	t.Helper()
	if lines := strings.Count(turn.logs, message); lines != 1 {
		t.Errorf("%d log lines say %q, want 1", lines, message)
	}
}

// slowly is a store that takes its time, and gives up when it is told to.
func slowly(ctx context.Context) error {
	select {
	case <-time.After(time.Second):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func stalls(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// However a Turn ends, all of its calls are recorded. Its end is told once, when it no
// longer runs, and not only after the store took the last call.
func TestUsageIsRecordedWhateverBecomesOfTheTurn(t *testing.T) {
	untilStopped := func(ctx context.Context, _ func()) error { <-ctx.Done(); return ctx.Err() }
	for name, run := range map[string]usageRun{
		"completed": {},
		"failed":    {end: func(context.Context, func()) error { return agent.ErrTransport }},
		"timed out": {end: untilStopped},
		// The process stops while the calls wait for the store.
		"stopped with the worker": {end: func(ctx context.Context, stop func()) error { stop(); return untilStopped(ctx, stop) }},
		"without its lease": {end: untilStopped, prepare: func(fixture *workerFixture) {
			fixture.turn.heartbeatErrAfterOperation, fixture.turn.heartbeatErr = "prompt", errLaunchFenceLost
			fixture.config.HeartbeatInterval = time.Millisecond
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var stored atomic.Int64
				var atEnd []int64
				prepare := run.prepare
				run.calls = 3
				run.record = func(ctx context.Context) error {
					defer stored.Add(1)
					return slowly(ctx)
				}
				run.prepare = func(fixture *workerFixture) {
					if prepare != nil {
						prepare(fixture)
					}
					fixture.events = eventSink(func(event agentevent.AgentEvent) {
						if event.Kind == agentevent.TurnEnded {
							atEnd = append(atEnd, stored.Load())
						}
					})
				}
				turn := run.play(t)
				if len(turn.kept) != 3 {
					t.Errorf("the calls %v are recorded, want all 3", turn.kept)
				}
				if len(atEnd) != 1 || atEnd[0] == 3 {
					t.Errorf("the end of the Turn is told after %v stored calls, want it once and before the last", atEnd)
				}
				if name != "without its lease" {
					turn.published(t)
				} else if containsOperation(turn.ops.list(), "publish") {
					t.Error("the Turn published a result without its lease")
				}
			})
		})
	}
}

func TestAStoreThatFailsNeitherFailsNorHoldsTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failures := 0
		turn := usageRun{calls: 4, record: func(context.Context) error {
			if failures++; failures <= 2 {
				return errors.New("the store is away")
			}
			return nil
		}}.play(t)
		turn.wantCompleted(t)
		if len(turn.kept) != 2 || turn.took > 0 {
			t.Errorf("the calls %v are recorded and the worker took %s, want those after the failures at once", turn.kept, turn.took)
		}
		turn.wantOneLine(t, "could not record the usage")
	})
}

// The result is published before the store answers, and the worker then waits for
// the store, but not forever.
func TestASlowStoreDelaysNoResult(t *testing.T) {
	for name, tc := range map[string]struct {
		calls   int
		answers func(ctx context.Context) error
		kept    int
		took    time.Duration
		says    string
	}{
		"slow":    {1, slowly, 1, time.Second, ""},
		"stalled": {1000, stalls, 0, 5 * time.Second, "drops further ones of this Turn"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var before []string
				var ops *recordedOperations
				turn := usageRun{calls: tc.calls, record: func(ctx context.Context) error {
					err := tc.answers(ctx)
					before = ops.list()
					return err
				}, prepare: func(fixture *workerFixture) { ops = fixture.ops }}.play(t)
				turn.wantCompleted(t)
				if !containsOperation(before, "publish") {
					t.Errorf("before the store answered, the worker did %v, want it to publish the result", before)
				}
				if len(turn.kept) != tc.kept || turn.took != tc.took {
					t.Errorf("the calls %v are recorded and the worker took %s, want %d and %s", turn.kept, turn.took, tc.kept, tc.took)
				}
				if tc.says != "" {
					turn.wantOneLine(t, tc.says)
				}
			})
		})
	}
}

// Whether a Turn that ended slowly gave up its usage does not depend on chance,
// so many Turns tell.
func TestASlowEndOfTheTurnGivesUpNoUsage(t *testing.T) {
	for range 20 {
		synctest.Test(t, func(t *testing.T) {
			turn := usageRun{calls: 1, prepare: func(fixture *workerFixture) {
				fixture.config.CleanupTimeout = time.Minute
				release := make(chan struct{})
				fixture.runtime.closeRelease = release
				time.AfterFunc(10*time.Second, func() { close(release) })
			}}.play(t)
			if turn.took != 10*time.Second || len(turn.kept) != 1 {
				t.Fatalf("the calls %v are recorded after %s, want one after 10s", turn.kept, turn.took)
			}
			if strings.Contains(turn.logs, "gave up") {
				t.Errorf("the log says that usage was given up:\n%s", turn.logs)
			}
		})
	}
}

func TestATurnRecordsABoundedNumberOfCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turn := usageRun{calls: 10_005}.play(t)
		if len(turn.kept) != 10_000 {
			t.Errorf("%d calls are recorded, want 10000", len(turn.kept))
		}
		turn.wantOneLine(t, "too many model calls")
	})
}

// The pages list every model, and the container chooses the names.
func TestATurnRecordsABoundedNumberOfModels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Two rounds of 23 models: the calls of the first 20 count in both.
		turn := usageRun{calls: 46, models: 23}.play(t)
		if len(turn.kept) != 40 {
			t.Errorf("%d calls are recorded, want the 40 of the first 20 models: %v", len(turn.kept), turn.kept)
		}
		turn.wantOneLine(t, "too many different models")
	})
}

// The log of the agent events still has each one beside the recorder.
func TestTheEventSinkGetsEveryEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var heard []string
		usageRun{calls: 3, record: stalls, prepare: func(fixture *workerFixture) {
			fixture.events = eventSink(func(event agentevent.AgentEvent) {
				if event.Kind == agentevent.TurnEnded {
					heard = append(heard, "the end")
				} else {
					heard = append(heard, event.Metadata.ModelUsage.Call)
				}
			})
		}}.play(t)
		if want := []string{"0", "1", "2", "the end"}; !slices.Equal(heard, want) {
			t.Errorf("the sink hears of the calls %v, want %v", heard, want)
		}
	})
}

type eventSink func(agentevent.AgentEvent)

func (sink eventSink) Emit(_ context.Context, event agentevent.AgentEvent) error {
	sink(event)
	return nil
}
