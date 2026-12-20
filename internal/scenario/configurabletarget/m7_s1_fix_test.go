package configurabletarget_test

// M7 S1 fix round 1 (I1, N2, N3): a create_work_item call cut off after it
// recorded the Started Work Item's link and before it bound the Work Item
// is not reported as a success. The call stays unresolved, and the agent's
// next call with the same key binds the Work Item the link records,
// without creating a second Issue. The PostgreSQL part, which also shows
// mutation reconciliation of the cut call, is in
// m7_s1_fix_integration_test.go. A call that loses its key's reservation,
// and a call of a reserved key that cannot go on, never claim that nothing
// was created.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// cutWorkItems cuts off the creation of the second Work Item, the Started
// Work Item after the Source Work Item, once: the creation reports an
// unknown commit outcome without storing it, so the call that creates it
// stops after it recorded the link and before the binding.
type cutWorkItems struct {
	repository.WorkItems
	mutex   sync.Mutex
	creates int
}

func (items *cutWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	items.creates++
	cut := items.creates == 2
	items.mutex.Unlock()
	if cut {
		return repository.WorkItem{}, fmt.Errorf("commit Work Item %s: the connection was lost: %w", item.ID, repository.ErrOutcomeUnknown)
	}
	return items.WorkItems.Create(ctx, item)
}

func (items *cutWorkItems) createCount() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.creates
}

// unresolvedCall matches the gateway's answer to a mutation whose outcome
// it does not know yet.
var unresolvedCall = regexp.MustCompile(`(?i)unresolved`)

func TestCreateWorkItemCutBeforeBindingBindsOnRetry(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	cut := &cutWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = cut
	target := func(_ testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		return configurabletarget.MemoryObserved(repositories, observed)
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		scriptedagent.Invoke(toolCreateWorkItem, withOperation("dispatch-s1", createArguments("S1", "slice", sliceTitle, sliceBody, sliceWorkLabel))),
		scriptedagent.Retry(),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	if creates := cut.createCount(); creates < 2 {
		t.Fatalf("Work Item creations = %d, want the Started Work Item's creation cut off", creates)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall, unresolvedCall, nil)
	if !mentionsIssue(created.Number).MatchString(calls[2].Text) {
		t.Errorf("create_work_item for S1 again = %q, want the Started Work Item #%d", calls[2].Text, created.Number)
	}
	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}

// racedStartedWorkItems lets a concurrent call win the reservation of the
// first key reserved: it reserves the same link first, so the call's own
// reservation finds it reserved.
type racedStartedWorkItems struct {
	repository.StartedWorkItems
	mutex sync.Mutex
	raced bool
}

func (links *racedStartedWorkItems) Reserve(ctx context.Context, link repository.StartedWorkItem, limit int) (repository.StartedWorkItem, bool, error) {
	links.mutex.Lock()
	race := !links.raced
	links.raced = true
	links.mutex.Unlock()
	if race {
		if _, _, err := links.StartedWorkItems.Reserve(ctx, link, limit); err != nil {
			return repository.StartedWorkItem{}, false, err
		}
	}
	return links.StartedWorkItems.Reserve(ctx, link, limit)
}

// unavailableCall matches the answer of a create_work_item call that could
// not finish now and is to be made again with the same key.
var unavailableCall = regexp.MustCompile(`(?i)could not finish create_work_item now.*same key`)

// M7 S1 fix round 1 (N2): a call that loses the reservation of its key to
// a concurrent call creates no Issue, since the winner may be creating it,
// and is unavailable. The call again with the same key creates the one
// Issue and binds it.
func TestCreateWorkItemLosingTheReservationCreatesNothing(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.StartedWorkItems = &racedStartedWorkItems{StartedWorkItems: repositories.StartedWorkItems}
	target := func(_ testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		return configurabletarget.MemoryObserved(repositories, observed)
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	var creationsAfterLoss int
	run.Script(dispatcher,
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			creationsAfterLoss = len(issueCreations(run))
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	if creationsAfterLoss != 0 {
		t.Errorf("Issue creations after the lost reservation = %d, want none", creationsAfterLoss)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, nil)
	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}

// pendingCall matches the answer of a call of a reserved key that cannot
// go on now: it never says that nothing was created and tells the agent to
// call again with the same key.
var pendingCall = regexp.MustCompile(`(?is)did not finish the Work Item.*may already exist.*defines no Workflow ` + "`slice`" + `.*same key`)

// M7 S1 fix round 1 (N3): an earlier call reserved S1 and failed before
// GitHub created its Issue, and the default branch then lost the slice
// Workflow. A call again with the same key is refused as pending, never
// with "created no Work Item", since an earlier call of a reserved key may
// already have created its Issue. Once the Workflow is back, the call
// again creates the one Issue and binds it.
func TestCreateWorkItemOfAReservedKeyIsRefusedAsPending(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], m7Files(startedBy(byMilestone), nil))
	slicePath := ".omnigrex/workflows/slice.yaml"
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1})
			return nil
		}),
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.RemoveDefaultBranchFiles(maintainer, slicePath)
			return nil
		}),
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.CommitDefaultBranch(maintainer, map[string]string{slicePath: sliceDefinition(startedBy(byMilestone))})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, pendingCall, nil)
	if strings.Contains(calls[1].Text, "created no Work Item") {
		t.Errorf("the pending refusal = %q, want no claim that nothing was created", calls[1].Text)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}
