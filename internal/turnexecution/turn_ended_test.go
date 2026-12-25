package turnexecution_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// endSink takes the ends of the Turns, and fails.
type endSink struct{ ended []agentevent.AgentEvent }

func (sink *endSink) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	if event.Kind == agentevent.TurnEnded && ctx.Err() == nil {
		sink.ended = append(sink.ended, event)
	}
	return errors.New("the sink fails")
}

// The Agent Event sink hears once that the execution of a Turn ended, however it did,
// and changes nothing of that (M9 slice U6).
func TestExecutionWorkerTellsTheEndOfTheTurn(t *testing.T) {
	for name, prepare := range map[string]func(*workerFixture){
		"completed":                func(*workerFixture) {},
		"its agent crashed":        func(fixture *workerFixture) { fixture.connection.err = errors.New("the agent crashed") },
		"its prompt never started": func(fixture *workerFixture) { fixture.application.refreshErr = errors.New("no prompt") },
		"its lease was lost": func(fixture *workerFixture) {
			fixture.turn.heartbeatErrAfterOperation, fixture.turn.heartbeatErr = "prompt-ready", errLaunchFenceLost
			fixture.config.HeartbeatInterval = 1e6
			fixture.connection.prompt = func(ctx context.Context) (agent.Outcome, error) {
				fixture.ops.add("prompt-ready")
				return waitForPromptCancellation(ctx)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture, sink := newWorkerFixture(), &endSink{}
			prepare(fixture)
			dependencies := fixture.dependencies()
			dependencies.AgentEventSink = sink
			worker, err := turnexecution.NewExecutionWorker(dependencies, fixture.config)
			if err != nil {
				t.Fatal(err)
			}
			if processed, err := worker.ProcessNext(t.Context()); !processed || name == "completed" && err != nil {
				t.Errorf("ProcessNext() = (%t, %v)", processed, err)
			}
			key := fixture.turn.authority.Key
			if len(sink.ended) != 1 || sink.ended[0].TurnID != key.AgentTurnID || sink.ended[0].ExecutionEpoch != uint64(key.ExecutionEpoch) {
				t.Errorf("the sink hears the ends %+v, want one of the Turn %s", sink.ended, key.AgentTurnID)
			}
		})
	}
}
