package scenario_test

// Scripted Turn endings on the memory target. Each terminal intent drives a
// distinct real ExecutionWorker path:
//
//   - Finish: the prompt completes and the worker publishes the result.
//   - Hang: the agent never answers. The Turn ends through the worker's
//     deadline path, scripted below the Launcher as a prompt outcome whose
//     error wraps context.DeadlineExceeded, without any wall clock and
//     without the scenario clock moving. The worker publishes a normal
//     result classified turnexecution.PromptErrorDeadline; nothing is left
//     for recovery.
//   - Crash: the Runtime Process transport fails. The worker publishes a
//     result classified turnexecution.PromptErrorFailure.
//   - WorkerLost: the worker abandons the Turn as one whose lease it lost;
//     recovery runs only after the lease expires on the scenario clock
//     (recovery_test.go).
//
// The scripted ending is the only execution-worker error a target may
// absorb: any other error of the same ProcessNext, such as a failed Runtime
// Process cleanup joined with the scripted ending, reaches Run.Step and
// fails the test.

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// capturingEnvironment builds factory's target and keeps the Environment it
// was built in.
func capturingEnvironment(factory scenario.TargetFactory, captured *scenario.Environment) scenario.TargetFactory {
	return func(environment scenario.Environment) (scenario.Target, error) {
		*captured = environment
		return factory(environment)
	}
}

// fatalRecorder is a testing.TB whose Fatal and Fatalf record the failure
// and end the calling goroutine instead of failing the test, so a test can
// assert that the driver fails.
type fatalRecorder struct {
	testing.TB
	mutex   sync.Mutex
	failure string
}

func (recorder *fatalRecorder) Fatal(args ...any) {
	recorder.record(fmt.Sprint(args...))
}

func (recorder *fatalRecorder) Fatalf(format string, args ...any) {
	recorder.record(fmt.Sprintf(format, args...))
}

func (recorder *fatalRecorder) record(message string) {
	recorder.mutex.Lock()
	recorder.failure = message
	recorder.mutex.Unlock()
	runtime.Goexit()
}

// failureOf runs play in its own goroutine and returns the fatal failure it
// reported, empty when it returned normally.
func (recorder *fatalRecorder) failureOf(play func()) string {
	done := make(chan struct{})
	go func() {
		defer close(done)
		play()
	}()
	<-done
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	return recorder.failure
}

func TestHungAgentEndsItsTurnAtTheDeadlineWithoutRecovery(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.Hang())

	// activate stepped to quiescence without moving the clock.
	if got := turnEndings(t, run, issue); !slices.Equal(got, []string{"probe:turn-deadline"}) {
		t.Fatalf("Turn endings = %v, want the published deadline result without advancing the clock", got)
	}
	want := []scriptedagent.Call{{Profile: probeProfile, Tool: mcp.ToolCommentOnIssue, Status: scriptedagent.Succeeded}}
	if got := run.AgentCalls(); !slices.Equal(got, want) {
		t.Fatalf("agent calls = %+v, want %+v", got, want)
	}

	// The deadline result is final: nothing is left for recovery.
	run.AdvanceClock(24 * time.Hour)
	run.Step()
	if got := turnEndings(t, run, issue); !slices.Equal(got, []string{"probe:turn-deadline"}) {
		t.Fatalf("Turn endings = %v after a day, want only the deadline result", got)
	}
	if admissions := run.Effects().Admissions; len(admissions) != 1 {
		t.Fatalf("admissions = %+v, want only the hung Turn", admissions)
	}
}

func TestCrashedRuntimeProcessPublishesAFailureResult(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.Crash())

	if got := turnEndings(t, run, issue); !slices.Equal(got, []string{"probe:turn-failure"}) {
		t.Fatalf("Turn endings = %v, want the published failure result without advancing the clock", got)
	}
	run.AdvanceClock(24 * time.Hour)
	run.Step()
	if got := turnEndings(t, run, issue); !slices.Equal(got, []string{"probe:turn-failure"}) {
		t.Fatalf("Turn endings = %v after a day, want only the failure result", got)
	}
}

func TestExecutionWorkerErrorsBesideTheScriptedEndingFailTheStep(t *testing.T) {
	var environment scenario.Environment
	recorder := &fatalRecorder{TB: t}
	run := scenario.New(recorder, scenario.Config{Target: capturingEnvironment(probeTarget(), &environment)})
	cleanupFailure := errors.New("scripted Runtime Process cleanup failed")
	environment.Agent.FailCleanup(cleanupFailure)

	failure := recorder.failureOf(func() {
		activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.WorkerLost())
	})
	if failure == "" {
		t.Fatal("Step absorbed a cleanup failure joined with the scripted WorkerLost ending; want it to fail the test")
	}
	if !strings.Contains(failure, cleanupFailure.Error()) {
		t.Fatalf("Step failed with %q, want the cleanup failure %q", failure, cleanupFailure)
	}
}
