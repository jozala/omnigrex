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

// A human closes the Started Work Item's Issue right after GitHub created
// it, before the create_work_item call reads whether it is open for its
// binding: the call settles the link CLOSED and binds no Work Item, and
// it succeeds, so the Dispatcher's Turn ends. The Started Work Item's
// Issue closed, so work_item.closed reaches the source, whose dispatch
// Stage it requests and which runs once the Dispatcher's Turn has ended.
func TestStartedItemClosedBeforeItsBindingWakesSource(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), closedFiles())
	closed := false
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().BeforeCall(http.MethodGet, issuesPath+"/"+strconv.Itoa(source+1), func() {
				run.CloseIssue(maintainer, source+1)
				closed = true
			})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
	startMilestone(t, run, maintainer, source)
	settleForADay(run)

	if !closed {
		t.Fatal("the Started Work Item's Issue was never read, so the setup closed nothing before its binding")
	}
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)
	wantSettledClosed(t, links)
	dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
	wantIssueAdmissions(t, run, dispatch, dispatch)
	wantSourceWoken(t, run, source, workItemClosed, source+1, "slice")
}

// The Started Work Item's Issue is deleted or transferred right after
// GitHub created it, so GitHub answers 404 to every read of it: the
// create_work_item call fails as unavailable and binds nothing, so the
// Dispatcher's Turn ends, and the effect worker settles the link CLOSED
// once the call can no longer be live and a second read found the Issue
// gone. The Started Work Item's Issue is gone, so work_item.closed reaches
// the source, whose dispatch Stage it requests and which runs.
func TestGoneStartedItemWakesSource(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), closedFiles())
	var gone func() int
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			gone = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath + "/" + strconv.Itoa(source+1), Status: http.StatusNotFound, Times: -1})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
	startMilestone(t, run, maintainer, source)
	run.AdvanceClock(reservedLookup)
	run.Step()
	settleForADay(run)

	if hits := gone(); hits < 2 {
		t.Fatalf("reads of the gone Issue = %d, want the call's and at least one of the effect worker", hits)
	}
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall)
	if creations := issueCreations(run); len(creations) != 1 {
		t.Errorf("the Developer App's Issue creations = %+v, want one", creations)
	}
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
