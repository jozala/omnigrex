package configurabletarget_test

// M7 S1 fix round 1 (I1): a create_work_item call cut off after it
// recorded the Started Work Item's link and before it bound the Work Item
// is not reported as a success. The call stays unresolved, and the agent's
// next call with the same key binds the Work Item the link records,
// without creating a second Issue. The PostgreSQL part, which also shows
// mutation reconciliation of the cut call, is in
// m7_s1_fix_integration_test.go.

import (
	"context"
	"fmt"
	"regexp"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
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
