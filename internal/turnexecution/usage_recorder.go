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
	// usageTimeout is how long recording one call may take, and how long after the
	// end of the prompt the worker waits for the calls that are not recorded yet.
	usageTimeout = 5 * time.Second
)

// usageRecorder records what the model calls of one prompt used, as the agent
// reports them, and passes all events on to next, if any. Recording has a
// goroutine of its own and does not depend on the context of the prompt, so it
// neither fails nor holds up the Turn, and a cancelled Turn keeps its usage.
type usageRecorder struct {
	next agentevent.Sink
	// record keeps a call, or is nil, which keeps none. It is set before the
	// prompt starts.
	record func(context.Context, agentevent.ModelUsage) error
	logger *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	// warned holds the messages of warnOnce that the log has.
	warned sync.Map

	mutex    sync.Mutex
	calls    chan agentevent.ModelUsage
	accepted int
	// models are the models of the accepted calls.
	models   map[string]bool
	finished bool
	expired  <-chan time.Time
}

// startUsageRecorder returns the recorder of the Turn turnID, to which every event
// that the prompt emits belongs, whatever the agent runtime says. wait ends it.
func startUsageRecorder(ctx context.Context, next agentevent.Sink, turnID string) *usageRecorder {
	recorder := &usageRecorder{
		next: next, logger: slog.With("agent_turn_id", turnID),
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
		recorder.warnOnce("could not record the usage of a model call, and tells no further failure of this Turn", "error", err)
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
	if recorder.finished {
		return
	}
	if recorder.accepted == usageCallLimit {
		recorder.warnOnce("the Turn reports too many model calls, and no further one is recorded", "limit", usageCallLimit)
		return
	}
	recorder.accepted++
	if !recorder.models[usage.Model] {
		if len(recorder.models) == usageModelLimit {
			recorder.warnOnce("the Turn reports too many different models, and the calls of no further one are recorded", "limit", usageModelLimit)
			return
		}
		recorder.models[usage.Model] = true
	}
	select {
	case recorder.calls <- usage:
	default:
		recorder.warnOnce("dropped the usage of a model call, because recording is too slow, and drops further ones of this Turn without a word")
	}
}

// warnOnce logs message once for the Turn, because the runtime decides how many
// calls it reports.
func (recorder *usageRecorder) warnOnce(message string, attributes ...any) {
	if _, warned := recorder.warned.LoadOrStore(message, true); !warned {
		recorder.logger.Warn(message, attributes...)
	}
}

// close accepts no further call, and gives those that wait to be recorded
// usageTimeout from now on. The Turn goes on to its end meanwhile.
func (recorder *usageRecorder) close() {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	if recorder.finished {
		return
	}
	recorder.finished = true
	recorder.expired = time.After(usageTimeout)
	close(recorder.calls)
}

// wait closes the recorder and waits for its calls, so that a process that stops
// after the Turn keeps them. It gives up those that took too long.
func (recorder *usageRecorder) wait() {
	recorder.close()
	defer recorder.cancel()
	// The end of the Turn may have taken longer than the store.
	select {
	case <-recorder.done:
		return
	default:
	}
	select {
	case <-recorder.done:
	case <-recorder.expired:
		recorder.logger.Warn("gave up recording the usage of model calls, because recording is too slow", "waiting_calls", len(recorder.calls))
	}
}
