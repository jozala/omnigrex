package configurabletarget_test

// M7 slice S3 (M7-Q78; design section 3.5), below the closure scenarios of
// m7_s3_closure_test.go: a Started Work Item whose Issue closed before its
// binding has no Work Item, so the settlement of its link delivers
// work_item.closed to the source itself. The create_work_item call cut off
// before the binding leaves the Dispatcher's Turn recovering, which the
// memory target cannot reconcile, so these tests read the source's record
// of the event rather than wait for its next Turn.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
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
	if err != nil || link.Settled != repository.StartClosed {
		t.Fatalf("the link of S1 = (%+v, %v), want it CLOSED", link, err)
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

func TestSettlingAClosedStartedWorkItemDeliversWorkItemClosed(t *testing.T) {
	t.Parallel()
	repositories, links, _ := closedBeforeBinding(t, func(items repository.WorkItems) repository.WorkItems { return items })
	wantClosedReceived(t, repositories, links)
}

// A delivery that fails leaves the link unsettled with a warning, and the
// effect worker reads the Issue again and delivers the event once before
// it settles the link.
func TestAFailedClosedDeliveryIsRetriedBeforeTheLinkSettles(t *testing.T) {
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
