package scenario_test

// Acting while a Turn is live (F0b review). In production the webhook
// Processor and the other workers run concurrently with a Turn's execution,
// so a human action during a Turn, such as closing the Issue, takes effect
// while the Turn is still running. Step runs workers one at a time, so a
// scriptedagent.Hook that only mutates the fake GitHub leaves the resulting
// webhooks queued until the Turn's worker returns. Run.StepOthers(ctx)
// closes that gap:
//
//   - It runs rounds of the fake GitHub's webhook dispatcher and of every
//     target worker that is not inside ProcessNext at the time, in Step's
//     order, until a round processes nothing. A worker whose ProcessNext is
//     running, such as the execution worker running the Turn whose hook calls
//     StepOthers, is skipped and never re-entered.
//   - It never fails the test itself: it returns an error, wrapping the
//     worker's, when a worker fails or the target does not quiesce, so a
//     hook may call it on whatever goroutine runs the Turn.
//   - Outside a Step it is Step's rounds returning an error.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// liveTarget has a busy worker, which runs during once as its one item as
// if it were the Turn's execution, and a handling worker, which handles
// every webhook the target received, one per ProcessNext.
type liveTarget struct {
	mutex    sync.Mutex
	during   func(context.Context) error
	started  int
	pending  []string
	handled  []string
	failWith error
}

func (target *liveTarget) Webhooks() http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		target.mutex.Lock()
		target.pending = append(target.pending, request.Header.Get("X-GitHub-Event"))
		target.mutex.Unlock()
		response.WriteHeader(http.StatusAccepted)
	})
}

func (target *liveTarget) Workers() []scenario.Worker {
	return []scenario.Worker{
		scenario.WorkerFunc(func(ctx context.Context) (bool, error) {
			target.mutex.Lock()
			during := target.during
			target.during = nil
			if during != nil {
				target.started++
			}
			target.mutex.Unlock()
			if during == nil {
				return false, nil
			}
			return true, during(ctx)
		}),
		scenario.WorkerFunc(func(context.Context) (bool, error) {
			target.mutex.Lock()
			defer target.mutex.Unlock()
			if len(target.pending) == 0 {
				return false, nil
			}
			if target.failWith != nil {
				return true, target.failWith
			}
			target.handled = append(target.handled, target.pending[0])
			target.pending = target.pending[1:]
			return true, nil
		}),
	}
}

func (target *liveTarget) snapshot() (started int, handled []string) {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	return target.started, slices.Clone(target.handled)
}

func (target *liveTarget) Admissions() []scenario.Admission { return nil }
func (target *liveTarget) Receipts() []scenario.Receipt     { return nil }
func (target *liveTarget) AdvanceClock(time.Duration) error { return nil }
func (target *liveTarget) Close() error                     { return nil }

func liveRun(t *testing.T) (*scenario.Run, *liveTarget) {
	t.Helper()
	target := &liveTarget{}
	run := scenario.New(t, scenario.Config{Target: func(scenario.Environment) (scenario.Target, error) { return target, nil }})
	return run, target
}

func TestStepOthersHandlesAnActionWhileAWorkerIsBusy(t *testing.T) {
	run, target := liveRun(t)
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Live", "Close me mid-Turn.")
	run.Step()

	var startedDuring int
	var handledDuring []string
	target.during = func(ctx context.Context) error {
		if err := run.GitHub().CloseIssue(alice, issue); err != nil {
			return err
		}
		if err := run.StepOthers(ctx); err != nil {
			return err
		}
		startedDuring, handledDuring = target.snapshot()
		return nil
	}
	run.Step()

	if want := []string{"issues", "issues"}; !slices.Equal(handledDuring, want) {
		t.Fatalf("webhooks handled while the busy worker ran = %v, want the opened and the closed Issue %v", handledDuring, want)
	}
	if startedDuring != 1 {
		t.Fatalf("busy worker started %d times while it ran, want once: StepOthers re-entered it", startedDuring)
	}
	if started, handled := target.snapshot(); started != 1 || len(handled) != 2 {
		t.Fatalf("after Step the busy worker started %d times and %v were handled, want once and nothing more", started, handled)
	}
}

func TestStepOthersReturnsWorkerFailuresInsteadOfFailingTheTest(t *testing.T) {
	run, target := liveRun(t)
	alice := run.User("alice", fakegithub.Write)
	failure := errors.New("handler failed")
	var stepErr error
	target.during = func(ctx context.Context) error {
		if _, err := run.GitHub().CreateIssue(alice, "Live", "Fail while busy."); err != nil {
			return err
		}
		target.mutex.Lock()
		target.failWith = failure
		target.mutex.Unlock()
		// On another goroutine, as a Turn's own goroutine may be.
		done := make(chan error)
		go func() { done <- run.StepOthers(ctx) }()
		stepErr = <-done
		target.mutex.Lock()
		target.failWith, target.pending = nil, nil
		target.mutex.Unlock()
		return nil
	}
	run.Step()
	if !errors.Is(stepErr, failure) {
		t.Fatalf("StepOthers() error = %v, want the handling worker's %v", stepErr, failure)
	}
}

func TestStepOthersOutsideAStepRunsEveryWorker(t *testing.T) {
	run, target := liveRun(t)
	alice := run.User("alice", fakegithub.Write)
	run.OpenIssue(alice, "Idle", "Nothing is busy.")
	if err := run.StepOthers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, handled := target.snapshot(); !slices.Equal(handled, []string{"issues"}) {
		t.Fatalf("handled = %v, want the opened Issue", handled)
	}
}
