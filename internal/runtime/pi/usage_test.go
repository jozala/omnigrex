package pi_test

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/pi"
)

func reportedUsage(call string, changes map[string]any) map[string]any {
	usage := map[string]any{"call": call, "model": "openai/gpt", "input": 10, "output": 20, "cacheRead": 30, "cacheWrite": 40, "cost": 1.0000000000000001e-7}
	for name, value := range changes {
		usage[name] = value
	}
	return usage
}

func finishedCall(runtime net.Conn, usage any) {
	writeRecord(runtime, map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "toolUse"}, "usage": usage})
}

// usageSink keeps the calls that it hears of.
type usageSink struct {
	mutex sync.Mutex
	calls []agentevent.ModelUsage
}

func (sink *usageSink) Emit(_ context.Context, event agentevent.AgentEvent) error {
	sink.mutex.Lock()
	defer sink.mutex.Unlock()
	if usage := event.Metadata.ModelUsage; usage != nil {
		sink.calls = append(sink.calls, *usage)
	}
	return nil
}

func (sink *usageSink) names() []string {
	sink.mutex.Lock()
	defer sink.mutex.Unlock()
	var names []string
	for _, call := range sink.calls {
		names = append(names, call.Call)
	}
	return names
}

func TestUsageOfModelCallsIsReadAndTheMalformedIsDropped(t *testing.T) {
	malformed := []any{
		"SENTINEL", []any{}, map[string]any{},
		reportedUsage("", nil), reportedUsage("SENTINEL call", nil), reportedUsage(strings.Repeat("a", 129), nil),
		reportedUsage("a", map[string]any{"model": "SENTINEL"}), reportedUsage("a", map[string]any{"model": "openai/SENTINEL\n"}),
		reportedUsage("a", map[string]any{"model": "openai/" + strings.Repeat("a", 129)}),
		reportedUsage("a", map[string]any{"input": -1}), reportedUsage("a", map[string]any{"output": 1.5}), reportedUsage("a", map[string]any{"cacheRead": "SENTINEL"}),
		reportedUsage("a", map[string]any{"cacheWrite": 100_000_001}), reportedUsage("a", map[string]any{"input": 1e300}),
		reportedUsage("a", map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}),
		reportedUsage("a", map[string]any{"cost": -0.1}), reportedUsage("a", map[string]any{"cost": 10_001}), reportedUsage("a", map[string]any{"cost": "1"}),
	}
	var logs bytes.Buffer
	options := pi.Options{Logger: slog.New(slog.NewTextHandler(&logs, nil)), EventContext: agentevent.Context{TurnID: "turn-7"}}
	c, ctx := fixture(t, options, func(runtime net.Conn, id string) {
		admit(runtime, id)
		for _, usage := range malformed {
			finishedCall(runtime, usage)
		}
		finishedCall(runtime, reportedUsage("priced", nil))
		writeRecord(runtime, map[string]any{"type": "compaction_end", "reason": "threshold", "usage": reportedUsage("unpriced", map[string]any{"cost": 0})})
		settle(runtime, "stop")
	})
	sink := &usageSink{}
	if outcome, err := c.Prompt(ctx, "work", sink); err != nil || outcome.Status != agent.Completed {
		t.Fatalf("Prompt() = %+v, %v, want it completed whatever the usage", outcome, err)
	}
	call := agentevent.ModelUsage{Call: "priced", Model: "openai/gpt", InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40, CostUSD: "0.00000010000000000000001"}
	unpriced := call
	unpriced.Call, unpriced.CostUSD = "unpriced", ""
	if want := []agentevent.ModelUsage{call, unpriced}; !reflect.DeepEqual(sink.calls, want) {
		t.Errorf("usage = %+v, want %+v", sink.calls, want)
	}
	if got := strings.Count(logs.String(), `without a word" agent_turn_id=turn-7`); got != 1 {
		t.Errorf("%d log lines name the Turn, want one for all the malformed usages:\n%s", got, &logs)
	}
	if strings.Contains(logs.String(), "SENTINEL") {
		t.Errorf("the log quotes what the runtime said:\n%s", &logs)
	}
}

// The call that a cancellation aborts is reported after the prompt's context has
// ended.
func TestACancelledTurnKeepsTheUsageOfItsCalls(t *testing.T) {
	c, ctx := fixture(t, pi.Options{PromptTimeout: 50 * time.Millisecond}, func(runtime net.Conn, id string) {
		admit(runtime, id)
		finishedCall(runtime, reportedUsage("finished", nil))
	}, func(runtime net.Conn, id string) {
		finishedCall(runtime, reportedUsage("aborted", nil))
		settle(runtime, "aborted")
		writeRecord(runtime, map[string]any{"type": "response", "id": id, "command": "abort", "success": true})
	})
	sink := &usageSink{}
	if outcome, _ := c.Prompt(ctx, "work", sink); outcome.Status != agent.Unknown {
		t.Fatalf("Prompt() = %+v, want it interrupted", outcome)
	}
	if got := sink.names(); !slices.Equal(got, []string{"finished", "aborted"}) {
		t.Errorf("the usage of the calls %v is delivered, want finished and aborted", got)
	}
}

// interruptedSink loses its first call to the end of the prompt, as a delivery
// that a cancellation interrupts.
type interruptedSink struct {
	usageSink
	interrupted bool
}

func (sink *interruptedSink) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	if event.Metadata.ModelUsage != nil && !sink.interrupted {
		sink.interrupted = true
		<-ctx.Done()
		return ctx.Err()
	}
	return sink.usageSink.Emit(ctx, event)
}

func TestTheCallWhoseDeliveryWasInterruptedIsDeliveredAgain(t *testing.T) {
	c, ctx := fixture(t, pi.Options{PromptTimeout: 50 * time.Millisecond}, func(runtime net.Conn, id string) {
		admit(runtime, id)
		finishedCall(runtime, reportedUsage("interrupted", nil))
		finishedCall(runtime, reportedUsage("waiting", nil))
	})
	sink := &interruptedSink{}
	if outcome, _ := c.Prompt(ctx, "work", sink); outcome.Status != agent.Unknown {
		t.Fatalf("Prompt() = %+v, want it interrupted", outcome)
	}
	if got := sink.names(); !slices.Equal(got, []string{"interrupted", "waiting"}) {
		t.Errorf("the usage of the calls %v is delivered, want interrupted and waiting", got)
	}
}

// A sink may take a moment to return after its context ended, and no other call
// comes meanwhile.
func TestTheRemainingUsageWaitsForTheInterruptedDelivery(t *testing.T) {
	c, ctx := fixture(t, pi.Options{PromptTimeout: 50 * time.Millisecond}, func(runtime net.Conn, id string) {
		admit(runtime, id)
		finishedCall(runtime, reportedUsage("interrupted", nil))
		finishedCall(runtime, reportedUsage("waiting", nil))
	})
	sink := &lingeringSink{overlapped: make(chan struct{})}
	if outcome, _ := c.Prompt(ctx, "work", sink); outcome.Status != agent.Unknown {
		t.Fatalf("Prompt() = %+v, want it interrupted", outcome)
	}
	select {
	case <-sink.overlapped:
		t.Error("a call is delivered while the delivery of another one still goes on")
	default:
	}
	if got := sink.names(); !slices.Equal(got, []string{"interrupted", "waiting"}) {
		t.Errorf("the usage of the calls %v is delivered, want interrupted and waiting", got)
	}
}

// lingeringSink returns from its first call only some time after its context
// ended, or once another call overlaps it.
type lingeringSink struct {
	usageSink
	active     atomic.Int32
	seen       atomic.Bool
	overlap    sync.Once
	overlapped chan struct{}
}

func (sink *lingeringSink) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	if event.Metadata.ModelUsage == nil {
		return nil
	}
	if sink.active.Add(1) > 1 {
		sink.overlap.Do(func() { close(sink.overlapped) })
	}
	defer sink.active.Add(-1)
	if sink.seen.CompareAndSwap(false, true) {
		<-ctx.Done()
		select {
		case <-sink.overlapped:
		case <-time.After(300 * time.Millisecond):
		}
		return ctx.Err()
	}
	return sink.usageSink.Emit(ctx, event)
}

func TestASinkThatBlocksOnUsageCannotHoldThePrompt(t *testing.T) {
	c, ctx := fixture(t, pi.Options{PromptTimeout: 50 * time.Millisecond, CancellationTimeout: 50 * time.Millisecond}, func(runtime net.Conn, id string) {
		admit(runtime, id)
		finishedCall(runtime, reportedUsage("finished", nil))
	})
	release := make(chan struct{})
	defer close(release)
	sink := eventSinkFunc(func(event agentevent.AgentEvent) {
		if event.Metadata.ModelUsage != nil {
			<-release
		}
	})
	started := time.Now()
	if outcome, err := c.Prompt(ctx, "work", sink); err == nil || time.Since(started) > time.Second {
		t.Errorf("Prompt() = %+v, %v after %s, want it interrupted soon", outcome, err, time.Since(started))
	}
}

func TestCallTimingIsOptionalAndInvalidValuesLoseOnlyTheirMeasurement(t *testing.T) {
	started := time.UnixMilli(1798175865005).UTC()
	var logs bytes.Buffer
	c, ctx := fixture(t, pi.Options{Logger: slog.New(slog.NewTextHandler(&logs, nil))}, func(runtime net.Conn, id string) {
		admit(runtime, id)
		finishedCall(runtime, reportedUsage("timed", map[string]any{"startedAt": started.UnixMilli(), "durationMs": 1250}))
		finishedCall(runtime, reportedUsage("zero", map[string]any{"startedAt": 0, "durationMs": 0}))
		finishedCall(runtime, reportedUsage("old", nil))
		for _, bad := range []any{-1, "SENTINEL", 1.5, 1e300, map[string]any{}, true} {
			finishedCall(runtime, reportedUsage("bad-duration", map[string]any{"startedAt": started.UnixMilli(), "durationMs": bad}))
			finishedCall(runtime, reportedUsage("bad-start", map[string]any{"startedAt": bad, "durationMs": 1250}))
		}
		writeRecord(runtime, map[string]any{"type": "compaction_end", "usage": reportedUsage("summary", nil)})
		settle(runtime, "stop")
	})
	sink := &usageSink{}
	if outcome, err := c.Prompt(ctx, "work", sink); err != nil || outcome.Status != agent.Completed {
		t.Fatalf("Prompt() = %+v, %v", outcome, err)
	}
	if len(sink.calls) != 16 {
		t.Fatalf("got %d calls, want all 16 despite malformed timing", len(sink.calls))
	}
	for _, call := range sink.calls {
		switch call.Call {
		case "timed":
			if call.StartedAt == nil || !call.StartedAt.Equal(started) || call.DurationMS == nil || *call.DurationMS != 1250 {
				t.Errorf("timing = %+v", call)
			}
		case "zero":
			if call.StartedAt == nil || !call.StartedAt.Equal(time.UnixMilli(0)) || call.DurationMS == nil || *call.DurationMS != 0 {
				t.Errorf("explicit zero timing = %+v", call)
			}
		case "old", "summary":
			if call.StartedAt != nil || call.DurationMS != nil {
				t.Errorf("unknown timing = %+v", call)
			}
		case "bad-duration":
			if call.StartedAt == nil || !call.StartedAt.Equal(started) || call.DurationMS != nil {
				t.Errorf("bad duration = %+v", call)
			}
		case "bad-start":
			if call.StartedAt != nil || call.DurationMS == nil || *call.DurationMS != 1250 {
				t.Errorf("bad start = %+v", call)
			}
		}
	}
	if strings.Contains(logs.String(), "SENTINEL") || strings.Count(logs.String(), "without a word") != 1 {
		t.Errorf("malformed timing must log once without payloads: %s", &logs)
	}
}
