package configurabletarget_test

// M7 slice S3 (M7-Q78; design section 3.5): work_item.closed reaches the
// source from every way a Started Work Item's Issue ends, beside the human
// closures of closed-started-item-wakes-source (m7_s3_test.go). A Started
// Work Item settled CLOSED by S1, because its Issue was closed before its
// binding or is gone, has no Work Item to close, and the event still
// reaches the source. A merged Change Proposal, merged by the
// coordinator's github_merge Stage (S5), closes the Issue it references,
// a closure Omnigrex itself caused, and the event reaches the source too.

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// closedFiles are the S3 milestone, which wakes for work_item.closed, and
// the slice Workflow.
func closedFiles() map[string]string {
	return s3Files(s3Milestone(5, workItemClosed), s3Slice(startedBy(byMilestone)), nil)
}

// wantSettledClosed checks that the link of S1 is settled CLOSED.
func wantSettledClosed(t *testing.T, links *recordedLinks) {
	t.Helper()
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartClosed {
		t.Fatalf("the link of S1 = (%+v, %v), want it CLOSED", link, err)
	}
}

// The call is cut off after it recorded the link and before the binding,
// and a human closes the Issue before the Dispatcher's Turn ends, so the
// effect worker settles the link CLOSED and binds no Work Item. The
// Started Work Item's Issue closed, so work_item.closed wakes the source.
func TestStartedItemClosedBeforeItsBindingWakesSource(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &cutWorkItems{WorkItems: repositories.WorkItems}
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
	run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
	startMilestone(t, run, maintainer, source)
	settleForADay(run)

	wantSettledClosed(t, links)
	dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
	wantIssueAdmissions(t, run, dispatch, dispatch)
	wantSourceWoken(t, run, source, workItemClosed, source+1, "slice")
}

// The call is cut off after it recorded the link and before the binding,
// and the Issue is then deleted or transferred, so GitHub answers 404 for
// good and the effect worker settles the link CLOSED. The Started Work
// Item's Issue is gone, so work_item.closed wakes the source.
func TestGoneStartedItemWakesSource(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &cutWorkItems{WorkItems: repositories.WorkItems}
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), closedFiles())
	run.Script(dispatcher,
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath + "/" + strconv.Itoa(source+1), Status: http.StatusNotFound, Times: -1})
			return nil
		}),
		scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
	startMilestone(t, run, maintainer, source)
	run.AdvanceClock(reservedLookup)
	run.Step()
	settleForADay(run)

	wantSettledClosed(t, links)
	dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
	wantIssueAdmissions(t, run, dispatch, dispatch)
	wantSourceWoken(t, run, source, workItemClosed, source+1, "slice")
}

// The slice Workflow is the change loop of S5 (mergeWorkflow): the
// Developer opens a Change Proposal that references the Started Work
// Item's Issue, the Reviewer approves it, and the github_merge Stage
// merges it, which closes the Issue on GitHub. The closure that the merge
// caused still wakes the source with work_item.closed.
func TestMergedStartedItemWakesSource(t *testing.T) {
	t.Parallel()
	mergingSlice := strings.Replace(mergeWorkflow, "version: 1\n", "version: 1\n"+startedBy(byMilestone), 1)
	if mergingSlice == mergeWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, workItemClosed), mergingSlice, nil))
		started := source + 1
		dispatchOne(run, "dispatched", 1)
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		startMilestone(t, run, maintainer, source)
		settle(run)

		for _, issue := range run.GitHub().Projection().Issues {
			if issue.Number == started && issue.State != "closed" {
				t.Fatalf("the Started Work Item's Issue #%d is %s, want it closed by the merge; Omnigrex reported %q", started, issue.State, omnigrexCommentBodies(t, run))
			}
		}
		wantIssueAdmissions(t, run,
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("development DEVELOPER #%d", started),
			fmt.Sprintf("review REVIEWER #%d", started),
			fmt.Sprintf("dispatch DISPATCHER #%d", source))
		wantSourceWoken(t, run, source, workItemClosed, started, "slice")
	})
}
