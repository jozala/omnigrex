package configurabletarget_test

// M7 slice S7: a pinned_plan publish writes the nearest pin under the Source
// Issue and marks none of the Work Item's own revisions published (M7-Q43,
// Q68).

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// s7PinTask is a task Workflow that the slice starts: it plans its own
// plan, then publishes its nearest Pinned plan, the slice's, under the
// slice's reference with {source_work_item} (M7-Q43).
const s7PinTask = `version: 1
started_by:
  - workflow: slice
    max_per_source: 5
stages:
  planning:
    profile: task-planner
    instructions: Plan the task.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - omnigrex_event: plan.ready
  publish_pin:
    kind: repository_publish
    document: pinned_plan
    path: docs/plans/{source_work_item}/task-{work_item}.md
    message: "Publish the plan of {source_work_item} for {work_item}"
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        ends_attempt: true
`

// A task with a plan of its own that pins the slice's plan and, farther,
// the milestone's publishes its nearest Pinned plan, the slice's, to the
// path its {source_work_item} names, the slice's reference (M7-Q43).
func TestPublishOfThePinnedPlanWritesTheNearestPinUnderTheSourceIssue(t *testing.T) {
	t.Parallel()
	const taskPlanner = "task-planner"
	const taskPlanOne = "## Task\n\nTask plan one: split the greeting file.\n"
	onTargets(t, func(t *testing.T, target newTarget) {
		files := s6Files()
		files[".omnigrex/team/task-planner.md"] = strings.Replace(plannerProfile, "name: "+planner+"\n", "name: "+taskPlanner+"\n", 1)
		files[".omnigrex/workflows/task.yaml"] = s7PinTask
		run, maintainer, source := m7Run(t, target, files)
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		run.Script(sliceDispatcher, createWorkItem("T1", "task", "T1: The greeting task", "Split the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(taskPlanner, planned(taskPlanOne))
		omnigrexCommand(run, maintainer, slice, "dispatch")
		task := createdNumber(t, run, "T1: The greeting task")

		var pulls []fakegithub.ProjectedPullRequest
		for _, pull := range run.GitHub().Projection().PullRequests {
			if pull.Author == developerBot {
				pulls = append(pulls, pull)
			}
		}
		if len(pulls) != 1 {
			t.Fatalf("Pull Requests of the Developer App = %+v, want the task's one Side Pull Request; Omnigrex reported %q", pulls, omnigrexCommentBodies(t, run))
		}
		path := fmt.Sprintf("docs/plans/w-%d/task-w-%d.md", slice, task)
		if got := fileAt(t, run, pulls[0].HeadSHA, path); got != slicePlanOne {
			t.Errorf("%s = %q, want the nearest Pinned plan, the slice's %q", path, got, slicePlanOne)
		}
		wantCommitMessage(t, run, pulls[0].HeadSHA, regexp.MustCompile("^"+regexp.QuoteMeta(fmt.Sprintf("Publish the plan of w-%d for w-%d", slice, task))+"$"))
	})
}

// s7PinTaskQ68 is a task Workflow that plans its own plan, again on
// /omnigrex replan, publishes its nearest Pinned plan on /omnigrex
// publish, and then reads get_plan in a Stage of the task-dispatcher.
const s7PinTaskQ68 = `version: 1
started_by:
  - workflow: slice
    max_per_source: 5
stages:
  planning:
    profile: task-planner
    instructions: Plan the task.
    inputs: [work_item]
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: replan
        description: Runs replan.
    outcomes:
      planned:
        kind: plan_published
  publish_pin:
    kind: repository_publish
    document: pinned_plan
    path: docs/plans/{source_work_item}/task-{work_item}.md
    message: "Publish the plan of {source_work_item} for {work_item}"
    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      published:
        actions:
          - omnigrex_event: pin.published
  check:
    profile: task-dispatcher
    instructions: Read the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: pin.published
    outcomes:
      checked:
        kind: done
`

// A pinned_plan publish of the slice's P1 publishes none of the task's own
// revisions: its own P1 is not marked published, and its current plan stays
// its latest own revision, P2 (M7-Q68).
func TestAPinnedPlanPublishMarksNoOwnRevisionPublished(t *testing.T) {
	t.Parallel()
	const taskPlanner = "task-planner"
	const taskPlanOne = "## Task\n\nTask plan one: split the greeting file.\n"
	const taskPlanTwo = "## Task\n\nTask plan two: split and test the greeting file.\n"
	onTargets(t, func(t *testing.T, target newTarget) {
		files := s6Files()
		files[".omnigrex/team/task-planner.md"] = strings.Replace(plannerProfile, "name: "+planner+"\n", "name: "+taskPlanner+"\n", 1)
		files[".omnigrex/workflows/task.yaml"] = s7PinTaskQ68
		run, maintainer, source := m7Run(t, target, files)
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		run.Script(sliceDispatcher, createWorkItem("T1", "task", "T1: The greeting task", "Split the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(taskPlanner, planned(taskPlanOne))
		omnigrexCommand(run, maintainer, slice, "dispatch")
		task := createdNumber(t, run, "T1: The greeting task")

		advanceDefaultBranch(run, maintainer, "task-replan")
		run.Script(taskPlanner, planned(taskPlanTwo))
		omnigrexCommand(run, maintainer, task, "replan")
		run.Script(taskDispatcher, getPlan(nil), scriptedagent.Finish("checked", "Read the plan."))
		omnigrexCommand(run, maintainer, task, "publish")

		calls := wantPlanCalls(t, run, taskDispatcher, 1)
		wantPublishMarks(t, "after the pinned plan was published", calls[0], nil, []string{"P1", "P2"})
		wantPlanText(t, "after the pinned plan was published", calls[0], taskPlanTwo, taskPlanOne)
	})
}
