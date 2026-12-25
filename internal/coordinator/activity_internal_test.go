package coordinator

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// readWorkItems counts the reads of the Work Items, whose numbers are 7.
type readWorkItems struct {
	repository.WorkItems
	reads int
}

func (items *readWorkItems) Get(_ context.Context, id string) (repository.WorkItem, error) {
	items.reads++
	if id == "gone" {
		return repository.WorkItem{}, repository.ErrNotFound
	}
	return repository.WorkItem{ID: id, Number: 7}, nil
}

// runningItem is a Work Item whose activation a1 is active with the Turn request
// request.
func runningItem(request string) repository.WorkItem {
	return repository.WorkItem{ID: "item", Number: 7, Attempts: []repository.Attempt{{
		State: repository.AttemptActive, Activations: []repository.Activation{{ID: "a1", State: repository.ActivationActive, TurnRequestID: request}},
	}}}
}

func activationOf(item repository.WorkItem) activationState {
	return activationState{item: item, activation: &item.Attempts[0].Activations[0]}
}

// tells takes what listener tells, as the changed references and the tools of the
// running Turns.
func tells(t *testing.T, listener *Listener) string {
	t.Helper()
	changed, running, err := listener.Take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var tools []string
	for _, turn := range running {
		tools = append(tools, turn.WorkItem+":"+turn.Tool+":"+string(turn.ToolStatus))
	}
	return fmt.Sprint(changed, tools)
}

// People see a Turn only while Omnigrex holds it as running: neither one that the
// store does not hold as such, nor one whose execution ended or whose activation goes
// on without it, whatever its agent still reports.
func TestOnlyWhatRunsIsShown(t *testing.T) {
	started := func(tool, call string) agentevent.OperationalMetadata {
		return agentevent.OperationalMetadata{ToolName: tool, ToolCallID: call}
	}
	key := execution.Key{AgentTurnID: "turn", ExecutionEpoch: 2}
	for name, test := range map[string]struct {
		request string
		after   func(*activity)
		want    string
	}{
		"while it runs":                        {"r1", func(*activity) {}, "[] [W-7:bash:running]"},
		"for a request that is not the item's": {"r0", func(*activity) {}, "[] []"},
		"after its execution ended": {"r1", func(activity *activity) {
			_ = activity.Emit(t.Context(), agentevent.AgentEvent{TurnID: "turn", ExecutionEpoch: 2, Kind: agentevent.TurnEnded})
		}, "[] []"},
		"after another execution of it ended": {"r1", func(activity *activity) {
			_ = activity.Emit(t.Context(), agentevent.AgentEvent{TurnID: "turn", ExecutionEpoch: 1, Kind: agentevent.TurnEnded})
		}, "[] [W-7:bash:running]"},
		"after its activation went on with another Turn": {"r1", func(activity *activity) {
			next := runningItem("r2")
			activity.changed(next.ID, &next)
		}, "[W-7] []"},
		"after its activation ended": {"r1", func(activity *activity) {
			ended := runningItem("r1")
			ended.Attempts[0].Activations[0].State = repository.ActivationEnded
			activity.changed(ended.ID, &ended)
		}, "[W-7] []"},
		"after its Work Item changed": {"r1", func(activity *activity) {
			same := runningItem("r1")
			activity.changed(same.ID, &same)
		}, "[W-7] [W-7:bash:running]"},
	} {
		activity := newActivity(repository.Repositories{WorkItems: &readWorkItems{}})
		listener := (&Coordinator{activity: activity}).Listen()
		activity.begin(key, test.request, activationOf(runningItem("r1")))
		event := agentevent.AgentEvent{TurnID: "turn", ExecutionEpoch: 2, Kind: "activity", Metadata: started("bash", "1")}
		_ = activity.Emit(t.Context(), event)
		test.after(activity)
		_ = activity.Emit(t.Context(), event)
		if got := tells(t, listener); got != test.want {
			t.Errorf("%s the stream tells %s, want %s", name, got, test.want)
		}
	}
}

// The tool that is shown is the one that the agent called last, also when an earlier
// one ends after it.
func TestTheLastToolIsShown(t *testing.T) {
	activity := newActivity(repository.Repositories{WorkItems: &readWorkItems{}})
	listener := (&Coordinator{activity: activity}).Listen()
	activity.begin(execution.Key{AgentTurnID: "turn", ExecutionEpoch: 1}, "r1", activationOf(runningItem("r1")))
	starts := func(tool, call string) agentevent.OperationalMetadata {
		return agentevent.OperationalMetadata{ToolName: tool, ToolCallID: call}
	}
	ends := func(tool, call string, failed bool) agentevent.OperationalMetadata {
		return agentevent.OperationalMetadata{ToolCallID: call, ToolObservation: &agentevent.ToolObservation{Name: tool, Error: failed}}
	}
	for index, step := range []struct {
		metadata agentevent.OperationalMetadata
		want     string
	}{
		{ends("ls", "0", false), "ls:succeeded"},
		{starts("read", "1"), "read:running"},
		{starts("read", "2"), "read:running"},
		{ends("read", "1", true), "read:running"},
		{agentevent.OperationalMetadata{Status: "running"}, "read:running"},
		{ends("read", "2", false), "read:succeeded"},
		{starts("bash", ""), "bash:running"},
		{ends("bash", "", true), "bash:failed"},
	} {
		if err := activity.Emit(t.Context(), agentevent.AgentEvent{TurnID: "turn", ExecutionEpoch: 1, Metadata: step.metadata}); err != nil {
			t.Fatal(err)
		}
		if got, want := tells(t, listener), "[] [W-7:"+step.want+"]"; got != want {
			t.Errorf("after the event %d the stream tells %s, want %s", index+1, got, want)
		}
	}
}

// Without a listener nothing is read or remembered. A listener reads the reference of
// a Work Item once, however often that changes, and hears nothing after it left.
func TestNobodyWhoListensCausesNoReads(t *testing.T) {
	items := &readWorkItems{}
	activity := newActivity(repository.Repositories{WorkItems: items})
	activity.changed("item", nil)
	listener := (&Coordinator{activity: activity}).Listen()
	if got := tells(t, listener); got != "[] []" || items.reads != 0 {
		t.Errorf("a new listener is told %s after %d reads, want nothing", got, items.reads)
	}
	for range 3 {
		activity.changed("item", nil)
		activity.changed("gone", nil)
		if got := tells(t, listener); got != "[W-7] []" {
			t.Errorf("a listener is told %s, want W-7", got)
		}
	}
	if items.reads != 4 {
		t.Errorf("three changes of two Work Items cause %d reads, want one of the one, and three of the one that is gone", items.reads)
	}
	listener.Leave()
	activity.changed("item", nil)
	if len(listener.changed) != 0 || len(activity.listeners) != 0 {
		t.Error("who left is still told")
	}
	if got := []int{compareReferences("W-9", "W-10"), compareReferences("W-21", "W-10"), compareReferences("W-3", "W-3")}; got[0] >= 0 || got[1] <= 0 || got[2] != 0 || slices.Contains(got[:2], 0) {
		t.Errorf("the references are ordered as %v", got)
	}
}
