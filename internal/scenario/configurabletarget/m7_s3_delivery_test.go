package configurabletarget_test

// M7 slice S3 (M7-Q78; design section 3.5), below the closure scenarios of
// m7_s3_closure_test.go: a Started Work Item whose Issue closed before its
// binding has no Work Item, so its link records the closure, settled
// CLOSED, and then reports work_item.closed to the source itself. In the
// first two tests the create_work_item call is cut off before the binding,
// which leaves the Dispatcher's Turn recovering, which the memory target
// cannot reconcile, so they read the source's record of the event rather
// than wait for its next Turn.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// failedDeliveries fails the first save of a received event on the
// source, as on a lost connection, and counts the saves that received one.
type failedDeliveries struct {
	repository.WorkItems
	mutex    sync.Mutex
	received int
}

func (items *failedDeliveries) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if slices.ContainsFunc(item.Events, func(event repository.Event) bool { return event.Sender != "" }) {
		stored, err := items.WorkItems.Get(ctx, item.ID)
		if err == nil && !slices.ContainsFunc(stored.Events, func(event repository.Event) bool { return event.Sender != "" }) {
			items.mutex.Lock()
			items.received++
			first := items.received == 1
			items.mutex.Unlock()
			if first {
				return repository.WorkItem{}, errors.New("save Work Item: the connection was lost")
			}
		}
	}
	return items.WorkItems.Save(ctx, item)
}

// closedBeforeBinding runs the S3 milestone whose Dispatcher's
// create_work_item call is cut off before the binding, and whose Started
// Work Item's Issue a human closes before the Turn ends.
func closedBeforeBinding(t *testing.T, wrap func(repository.WorkItems) repository.WorkItems) (repository.Repositories, *recordedLinks, *configurabletarget.Intake) {
	t.Helper()
	repositories := repositorymemory.New()
	repositories.WorkItems = wrap(&cutWorkItems{WorkItems: repositories.WorkItems})
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), closedFiles())
	run.Script(dispatcher,
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.CloseIssue(maintainer, source+1)
			return nil
		}),
		scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)
	settleForADay(run)
	return repositories, links, intake
}

// wantClosedReceived checks that the source holds work_item.closed from
// the Started Work Item of S1 once, as the request of its dispatch Stage.
func wantClosedReceived(t *testing.T, repositories repository.Repositories, links *recordedLinks) {
	t.Helper()
	link, err := links.link(t, "S1")
	if err != nil || link.Settled != repository.StartClosed || !link.Reported {
		t.Fatalf("the link of S1 = (%+v, %v), want it CLOSED and reported", link, err)
	}
	source, err := repositories.WorkItems.Get(t.Context(), link.Source)
	if err != nil {
		t.Fatal(err)
	}
	var received []repository.Event
	for _, event := range source.Events {
		if event.Sender != "" {
			received = append(received, event)
		}
	}
	if len(received) != 1 || received[0].Name != workItemClosed || received[0].Sender != link.WorkItem || received[0].Activation == "" {
		t.Fatalf("received events = %+v, want work_item.closed from %s once, requesting a Stage", received, link.WorkItem)
	}
	activations := source.Attempts[len(source.Attempts)-1].Activations
	if index := slices.IndexFunc(activations, func(activation repository.Activation) bool { return activation.ID == received[0].Activation }); index < 0 ||
		activations[index].Stage != "dispatch" || activations[index].Trigger != workItemClosed {
		t.Errorf("activations = %+v, want the request of dispatch by work_item.closed", activations)
	}
}

// receivedFault fails the first write that records an event from a
// Started Work Item on its source, as a database that fails once does, and
// counts the writes it failed.
type receivedFault struct {
	mutex  sync.Mutex
	failed int
}

func received(item repository.WorkItem) int {
	count := 0
	for _, event := range item.Events {
		if event.Sender != "" {
			count++
		}
	}
	return count
}

func (fault *receivedFault) fail(stored, next repository.WorkItem) error {
	if received(next) <= received(stored) {
		return nil
	}
	fault.mutex.Lock()
	defer fault.mutex.Unlock()
	fault.failed++
	if fault.failed == 1 {
		return errors.New("save Work Item: the database is unavailable")
	}
	return nil
}

// faultySaves fails the writes of Work Items that fault fails.
type faultySaves struct {
	repository.WorkItems
	fault func(stored, next repository.WorkItem) error
}

func (items faultySaves) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	stored, err := items.WorkItems.Get(ctx, item.ID)
	if err != nil {
		return repository.WorkItem{}, err
	}
	if err := items.fault(stored, item); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.Save(ctx, item)
}

// closedFailedAndReopened runs the S3 milestone whose Started Work Item's
// Issue a human closes just before the call reads it for the binding, so
// the call settles its link CLOSED, the first delivery of work_item.closed
// fails, and the human reopens the Issue before the Dispatcher's Turn
// ends. The closure was recorded, so the effect worker delivers the event
// without binding the reopened Issue (M7-Q78).
func closedFailedAndReopened(t *testing.T, target newTarget, link func(*testing.T) (repository.StartedWorkItem, error), fault *receivedFault) {
	t.Helper()
	run, maintainer, source := m7Run(t, target, closedFiles())
	started := source + 1
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().BeforeCall(http.MethodGet, issuesPath+"/"+strconv.Itoa(started), func() { run.CloseIssue(maintainer, started) })
			return nil
		}),
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.ReopenIssue(maintainer, started)
			return nil
		}),
		scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)
	settleForADay(run)

	if fault.failed == 0 {
		t.Fatal("no delivery failed: the scenario tests nothing")
	}
	dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
	wantIssueAdmissions(t, run, dispatch, dispatch)
	wantSourceWoken(t, run, source, workItemClosed, started, "slice")
	if got, err := link(t); err != nil || got.Settled != repository.StartClosed || !got.Reported {
		t.Fatalf("the link of S1 = (%+v, %v), want it CLOSED and reported", got, err)
	}
}

func TestAClosureRecordedBeforeAFailedDeliveryStillReachesTheSource(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	fault := &receivedFault{}
	repositories.WorkItems = faultySaves{WorkItems: repositories.WorkItems, fault: fault.fail}
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	closedFailedAndReopened(t, observingMemory(repositories, &intake), func(t *testing.T) (repository.StartedWorkItem, error) { return links.link(t, "S1") }, fault)
}

func TestSettlingAClosedStartedWorkItemDeliversWorkItemClosed(t *testing.T) {
	t.Parallel()
	repositories, links, _ := closedBeforeBinding(t, func(items repository.WorkItems) repository.WorkItems { return items })
	wantClosedReceived(t, repositories, links)
}

// A delivery that fails leaves the CLOSED link unreported with a warning,
// and the effect worker delivers the event once and then reports it.
func TestAFailedClosedDeliveryIsRetriedUntilItIsReported(t *testing.T) {
	t.Parallel()
	var failing *failedDeliveries
	repositories, links, intake := closedBeforeBinding(t, func(items repository.WorkItems) repository.WorkItems {
		failing = &failedDeliveries{WorkItems: items}
		return failing
	})
	wantClosedReceived(t, repositories, links)
	if failing.received < 2 {
		t.Errorf("deliveries = %d, want the failed one and the one that succeeded", failing.received)
	}
	const warning = "the closure of a Started Work Item that was never bound did not reach its Source Work Item; the effect worker delivers it"
	if records := logged(intake, warning, "S1"); len(records) != 1 {
		t.Errorf("coordinator log records %q = %+v, want one", warning, records)
	}
}
