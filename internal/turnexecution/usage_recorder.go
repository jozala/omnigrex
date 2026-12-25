package turnexecution

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

const (
	// usageBacklog is how many finished model calls may wait to be recorded.
	usageBacklog = 256
	// usageCallLimit is how many calls of one Turn are recorded. The container
	// that reports them runs an agent, and no Turn makes so many.
	usageCallLimit = 10_000
	// usageModelLimit is how many different models one Turn may name. The pages
	// of the UI list every model, and the container chooses the names.
	usageModelLimit = 20
	// usageTimeout is how long recording one call may take, and how long an ended
	// prompt waits for the calls that are not recorded yet.
	usageTimeout = 5 * time.Second
)

// usageRecorder records what the model calls of one prompt used, as the agent
// reports them, and passes all events on to next, if any. Recording has a
// goroutine of its own and does not depend on the context of the prompt, so it
// neither fails nor holds up the Turn, and a cancelled Turn keeps its usage.
type usageRecorder struct {
	next   agentevent.Sink
	record func(context.Context, agentevent.ModelUsage) error
	logger *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mutex    sync.Mutex
	calls    chan agentevent.ModelUsage
	accepted int
	// models are the models of the accepted calls.
	models        map[string]bool
	modelsDropped bool
	finished      bool
}

// startUsageRecorder starts recording the calls of the Turn turnID with record,
// or none when record is nil. Every event that the prompt emits belongs to that
// Turn, whatever the agent runtime says. finish ends the recorder.
func startUsageRecorder(ctx context.Context, next agentevent.Sink, record func(context.Context, agentevent.ModelUsage) error, turnID string) *usageRecorder {
	recorder := &usageRecorder{
		next: next, record: record, logger: slog.With("agent_turn_id", turnID),
		done: make(chan struct{}), calls: make(chan agentevent.ModelUsage, usageBacklog),
		models: map[string]bool{},
	}
	recorder.ctx, recorder.cancel = context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		defer close(recorder.done)
		for usage := range recorder.calls {
			if recorder.ctx.Err() != nil {
				return
			}
			recorder.recordOne(usage)
		}
	}()
	return recorder
}

func (recorder *usageRecorder) recordOne(usage agentevent.ModelUsage) {
	ctx, cancel := context.WithTimeout(recorder.ctx, usageTimeout)
	defer cancel()
	if err := recorder.record(ctx, usage); err != nil {
		recorder.logger.WarnContext(ctx, "record the usage of a model call", "error", err)
	}
}

func (recorder *usageRecorder) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	if usage := event.Metadata.ModelUsage; usage != nil && recorder.record != nil {
		recorder.accept(*usage)
	}
	if recorder.next == nil {
		return nil
	}
	return recorder.next.Emit(ctx, event)
}

func (recorder *usageRecorder) accept(usage agentevent.ModelUsage) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	if recorder.finished || recorder.accepted > usageCallLimit {
		return
	}
	if recorder.accepted++; recorder.accepted > usageCallLimit {
		recorder.logger.Warn("the Turn reports too many model calls, and no further one is recorded", "limit", usageCallLimit)
		return
	}
	if !recorder.models[usage.Model] {
		if len(recorder.models) == usageModelLimit {
			if !recorder.modelsDropped {
				recorder.modelsDropped = true
				recorder.logger.Warn("the Turn reports too many different models, and the calls of no further one are recorded", "limit", usageModelLimit)
			}
			return
		}
		recorder.models[usage.Model] = true
	}
	select {
	case recorder.calls <- usage:
	default:
		recorder.logger.Warn("dropped the usage of a model call, because recording is too slow")
	}
}

// finish waits until the accepted calls are recorded, but not longer than
// usageTimeout, after which the others are given up.
func (recorder *usageRecorder) finish() {
	recorder.mutex.Lock()
	recorder.finished = true
	close(recorder.calls)
	recorder.mutex.Unlock()
	defer recorder.cancel()
	timeout := time.NewTimer(usageTimeout)
	defer timeout.Stop()
	select {
	case <-recorder.done:
	case <-timeout.C:
		recorder.logger.Warn("gave up recording the usage of model calls, because recording is too slow", "waiting_calls", len(recorder.calls))
	}
}
