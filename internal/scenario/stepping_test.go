package scenario_test

// Turns are slow, everything else is fast (F0b review). In production every
// worker polls on its own, about once a second, while a Turn takes minutes,
// so all the work that an event creates outside Turns, such as a label
// reconcile, completes long before the agent of the Turn it admits acts.
// A Step that runs one ProcessNext of each worker per round in the target's
// order would instead let a Turn run before work that was queued earlier,
// whenever its worker comes first. The driver therefore steps by a
// target-neutral rule:
//
//   - A target marks each worker that runs Agent Turns with
//     scenario.RunsTurns(worker) in its Workers.
//   - Before every ProcessNext of a marked worker, Step runs the fake GitHub
//     dispatcher and every unmarked worker to quiescence, so the Turn
//     starts only once nothing else is left to do.
//   - Unmarked workers keep Step's order among themselves, and a round in
//     which no Turn is ready behaves as before.
//
// Both the memory target and the legacy target mark their Turn execution
// worker. StepOthers follows the same rule for the workers it runs.

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// orderingTarget handles each webhook in two unmarked stages, first and
// second. Its second stage turns an issues.labeled webhook into a Turn and
// a follow-up item for the first stage, as a coordinator queues a label
// reconcile with a Turn. Its Turn worker, which the target lists first,
// records the log it sees when it runs a Turn.
type orderingTarget struct {
	mutex       sync.Mutex
	first       []string
	second      []string
	turns       int
	log         []string
	seenByTurns [][]string
}

func (target *orderingTarget) Webhooks() http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		action := "unknown"
		if index := strings.Index(string(body), `"action":"`); index >= 0 {
			rest := string(body)[index+len(`"action":"`):]
			action = rest[:strings.Index(rest, `"`)]
		}
		target.mutex.Lock()
		target.first = append(target.first, request.Header.Get("X-GitHub-Event")+"."+action)
		target.mutex.Unlock()
		response.WriteHeader(http.StatusAccepted)
	})
}

func (target *orderingTarget) Workers() []scenario.Worker {
	return []scenario.Worker{
		scenario.RunsTurns(scenario.WorkerFunc(func(context.Context) (bool, error) {
			target.mutex.Lock()
			defer target.mutex.Unlock()
			if target.turns == 0 {
				return false, nil
			}
			target.turns--
			target.log = append(target.log, "turn")
			target.seenByTurns = append(target.seenByTurns, slices.Clone(target.log))
			return true, nil
		})),
		scenario.WorkerFunc(func(context.Context) (bool, error) {
			target.mutex.Lock()
			defer target.mutex.Unlock()
			if len(target.first) == 0 {
				return false, nil
			}
			item := target.first[0]
			target.first = target.first[1:]
			target.log = append(target.log, "first:"+item)
			target.second = append(target.second, item)
			return true, nil
		}),
		scenario.WorkerFunc(func(context.Context) (bool, error) {
			target.mutex.Lock()
			defer target.mutex.Unlock()
			if len(target.second) == 0 {
				return false, nil
			}
			item := target.second[0]
			target.second = target.second[1:]
			target.log = append(target.log, "second:"+item)
			if item == "issues.labeled" {
				target.turns++
				target.first = append(target.first, "reconcile")
			}
			return true, nil
		}),
	}
}

func (target *orderingTarget) Admissions() []scenario.Admission { return nil }
func (target *orderingTarget) Receipts() []scenario.Receipt     { return nil }
func (target *orderingTarget) AdvanceClock(time.Duration) error { return nil }
func (target *orderingTarget) Close() error                     { return nil }

func TestStepRunsEveryOtherWorkerToQuiescenceBeforeATurn(t *testing.T) {
	target := &orderingTarget{}
	run := scenario.New(t, scenario.Config{Target: func(scenario.Environment) (scenario.Target, error) { return target, nil }})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Ordering", "Turns come last.")
	run.AddLabel(alice, issue, "go")
	run.Step()

	want := []string{
		"first:issues.opened", "second:issues.opened",
		"first:issues.labeled", "second:issues.labeled",
		"first:reconcile", "second:reconcile",
		"turn",
	}
	if len(target.seenByTurns) != 1 || !slices.Equal(target.seenByTurns[0], want) {
		t.Fatalf("log when the Turn ran = %q, want every other worker quiescent first %q", target.seenByTurns, want)
	}
}

func TestStepOthersRunsOtherWorkersToQuiescenceBeforeATurn(t *testing.T) {
	target := &orderingTarget{}
	run := scenario.New(t, scenario.Config{Target: func(scenario.Environment) (scenario.Target, error) { return target, nil }})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Ordering", "Turns come last.")
	run.AddLabel(alice, issue, "go")
	if err := run.StepOthers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(target.seenByTurns) != 1 || !slices.Contains(target.seenByTurns[0], "second:reconcile") {
		t.Fatalf("log when the Turn ran = %q, want the reconcile handled first", target.seenByTurns)
	}
}

func TestRunsTurnsKeepsTheWorker(t *testing.T) {
	calls := 0
	worker := scenario.RunsTurns(scenario.WorkerFunc(func(context.Context) (bool, error) {
		calls++
		return true, nil
	}))
	if done, err := worker.ProcessNext(t.Context()); !done || err != nil || calls != 1 {
		t.Fatalf("ProcessNext() = %v, %v after %d calls, want the marked worker's own result", done, err, calls)
	}
}
