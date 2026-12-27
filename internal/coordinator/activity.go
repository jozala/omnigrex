package coordinator

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// What goes on now, for the event stream of the UI (M9 slice U6, UI-Q23, Q36): which
// Work Items change, and what the agent of each running Turn does.

// RunningTurn is what the agent of a running Turn does now (decision 0039): the Work
// Item by its reference, the Stage, and the tool that the agent called last, or no
// Tool before the first one, with whether it runs, succeeded, or failed. StepsUsed is
// nil until the agent reports it, and StepLimit, too, or when there is no limit.
type RunningTurn struct {
	WorkItem, Stage      string
	Tool                 string
	ToolStatus           ToolStatus
	StepsUsed, StepLimit *uint64
}

// ToolStatus is how a tool that an agent called goes.
type ToolStatus string

const (
	ToolRunning   ToolStatus = "running"
	ToolSucceeded ToolStatus = "succeeded"
	ToolFailed    ToolStatus = "failed"
)

// activity knows what goes on now, in memory alone, and wakes the listeners when that
// changes. Nothing waits for a listener, and without one nothing is read or kept but
// the running Turns.
type activity struct {
	workItems repository.WorkItems

	mutex sync.Mutex
	// turns are the running Turns by their IDs. A Turn is here from its prompt
	// until its execution or its activation ended, whichever comes first.
	turns     map[string]*activeTurn
	listeners map[*Listener]struct{}
	// references are those of Work Items that changed, by their IDs, which never
	// change.
	references map[string]string
}

// activeTurn is a running Turn, with the activation and the request that it runs for
// and the execution epoch of its events.
type activeTurn struct {
	RunningTurn
	workItem, activation, request string
	// revision is that of the Work Item in which the turn was found running.
	revision int64
	epoch    int64
	// call is the ID of the call of the Tool, or "".
	call string
}

// maxReferences bounds the references that are kept.
const maxReferences = 10_000

func newActivity(repositories repository.Repositories) *activity {
	activity := &activity{workItems: repositories.WorkItems, turns: map[string]*activeTurn{}, listeners: map[*Listener]struct{}{}, references: map[string]string{}}
	repositories.Changes.Listen(activity.changed)
	return activity
}

// begin adds the Turn of key, which runs request for state, as one whose agent did
// nothing yet. Writes from after state was read may be told already, so the Work Item is
// read again once the Turn is there.
func (activity *activity) begin(ctx context.Context, key execution.Key, request string, state activationState) error {
	turn := &activeTurn{
		RunningTurn: RunningTurn{WorkItem: repository.WorkItemName(state.item.Number), Stage: state.stage.Name()},
		workItem:    state.item.ID, activation: state.activation.ID, request: request,
		revision: state.item.Revision, epoch: key.ExecutionEpoch,
	}
	if !turn.runsFor(state.item) {
		return nil
	}
	activity.mutex.Lock()
	activity.turns[key.AgentTurnID] = turn
	activity.wake()
	activity.mutex.Unlock()
	now, err := activity.workItems.Get(ctx, state.item.ID)
	if err != nil {
		return fmt.Errorf("read whether the Turn %s still runs: %w", key.AgentTurnID, err)
	}
	activity.settle(now)
	return nil
}

// settle removes the Turns that item, as it is stored, does not run any more. Two
// writes can be told in another order than they were stored, so an item from before a
// Turn began tells nothing of that Turn. One that ended never runs again, so any later
// item counts.
func (activity *activity) settle(item repository.WorkItem) {
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	before := len(activity.turns)
	maps.DeleteFunc(activity.turns, func(_ string, turn *activeTurn) bool {
		return turn.workItem == item.ID && turn.revision < item.Revision && !turn.runsFor(item)
	})
	if len(activity.turns) != before {
		activity.wake()
	}
}

// runsFor reports whether the activation of turn in item is active with its request.
func (turn *activeTurn) runsFor(item repository.WorkItem) bool {
	attempt, active := item.ActiveAttempt()
	return active && slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.ID == turn.activation && activation.State == repository.ActivationActive && activation.TurnRequestID == turn.request
	})
}

// changed listens to the writes to the Work Items (repository.Changes).
func (activity *activity) changed(workItem string, saved *repository.WorkItem) {
	if saved != nil {
		activity.settle(*saved)
	}
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	if len(activity.listeners) == 0 || workItem == "" {
		return
	}
	if saved != nil {
		activity.refer(workItem, repository.WorkItemName(saved.Number))
	}
	for listener := range activity.listeners {
		listener.changed[workItem] = struct{}{}
	}
	activity.wake()
}

// refer keeps the reference of workItem. Callers hold the mutex.
func (activity *activity) refer(workItem, reference string) {
	if len(activity.references) >= maxReferences {
		clear(activity.references)
	}
	activity.references[workItem] = reference
}

// wake tells every listener that there is news. Callers hold the mutex.
func (activity *activity) wake() {
	for listener := range activity.listeners {
		select {
		case listener.news <- struct{}{}:
		default:
			// It did not take the last news yet, and then takes this one, too.
		}
	}
}

// Emit implements agentevent.Sink. Only what people see of a Turn is kept of its
// events, and what no longer runs has none.
func (activity *activity) Emit(_ context.Context, event agentevent.AgentEvent) error {
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	turn, runs := activity.turns[event.TurnID]
	if !runs || uint64(turn.epoch) != event.ExecutionEpoch {
		return nil
	}
	if event.Kind == agentevent.TurnEnded {
		delete(activity.turns, event.TurnID)
	} else if !turn.observe(event.Metadata) {
		return nil
	}
	activity.wake()
	return nil
}

// observe takes over what metadata tells of the turn, and reports whether that is
// anything that people see. A tool that ends after another one was called is not the
// last one any more.
func (turn *activeTurn) observe(metadata agentevent.OperationalMetadata) bool {
	switch ended := metadata.ToolObservation; {
	case ended != nil && (turn.Tool == "" || turn.Tool == ended.Name && turn.call == metadata.ToolCallID):
		turn.Tool, turn.ToolStatus, turn.call = ended.Name, ToolSucceeded, metadata.ToolCallID
		if ended.Error {
			turn.ToolStatus = ToolFailed
		}
	case ended == nil && metadata.ToolName != "":
		turn.Tool, turn.ToolStatus, turn.call = metadata.ToolName, ToolRunning, metadata.ToolCallID
	case metadata.StepBudget != nil:
		used, limit := metadata.StepBudget.Used, metadata.StepBudget.Limit
		turn.StepsUsed, turn.StepLimit = &used, nil
		if limit.Finite() {
			steps := uint64(limit.Steps())
			turn.StepLimit = &steps
		}
	default:
		return false
	}
	return true
}

// AgentEvents takes what the execution platform observes of the running Turns
// (M9 slice U6), from which people see what each agent does. It never fails, since
// its error would end the Turn, and waits for nothing.
func (coordinator *Coordinator) AgentEvents() agentevent.Sink { return coordinator.activity }

// Listener hears what goes on from its start on, until it leaves. It remembers which
// Work Items changed and not how often, so one that is slow misses only what came to
// nothing.
type Listener struct {
	activity *activity
	news     chan struct{}
	// changed are the IDs of the Work Items that changed since the last Take, and
	// told the running Turns of that one. The mutex of activity guards changed.
	changed map[string]struct{}
}

// Listen starts a Listener, which has to Leave.
func (coordinator *Coordinator) Listen() *Listener {
	listener := &Listener{activity: coordinator.activity, news: make(chan struct{}, 1), changed: map[string]struct{}{}}
	listener.activity.mutex.Lock()
	defer listener.activity.mutex.Unlock()
	listener.activity.listeners[listener] = struct{}{}
	return listener
}

// Leave ends the listening.
func (listener *Listener) Leave() {
	listener.activity.mutex.Lock()
	defer listener.activity.mutex.Unlock()
	delete(listener.activity.listeners, listener)
}

// News receives once something happened since the last Take.
func (listener *Listener) News() <-chan struct{} { return listener.news }

// Take returns the references of the Work Items that changed since the last Take, or
// since the start, and all Turns that run now, both in the order of their Work Items.
func (listener *Listener) Take(ctx context.Context) ([]string, []RunningTurn, error) {
	activity := listener.activity
	activity.mutex.Lock()
	changed := slices.Collect(maps.Keys(listener.changed))
	clear(listener.changed)
	running := make([]RunningTurn, 0, len(activity.turns))
	for _, turn := range activity.turns {
		running = append(running, turn.RunningTurn)
	}
	activity.mutex.Unlock()
	references := make([]string, 0, len(changed))
	for _, workItem := range changed {
		reference, err := activity.referenceOf(ctx, workItem)
		if errors.Is(err, repository.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read which Work Item changed: %w", err)
		}
		references = append(references, reference)
	}
	slices.SortFunc(references, compareReferences)
	slices.SortFunc(running, func(left, right RunningTurn) int { return compareReferences(left.WorkItem, right.WorkItem) })
	return references, running, nil
}

// compareReferences orders references by their numbers, which have no leading zeros.
func compareReferences(left, right string) int {
	if len(left) != len(right) {
		return len(left) - len(right)
	}
	return strings.Compare(left, right)
}

// referenceOf is the reference of workItem, which is read once.
func (activity *activity) referenceOf(ctx context.Context, workItem string) (string, error) {
	activity.mutex.Lock()
	reference, known := activity.references[workItem]
	activity.mutex.Unlock()
	if known {
		return reference, nil
	}
	item, err := activity.workItems.Get(ctx, workItem)
	if err != nil {
		return "", err
	}
	reference = repository.WorkItemName(item.Number)
	activity.mutex.Lock()
	defer activity.mutex.Unlock()
	activity.refer(workItem, reference)
	return reference, nil
}
