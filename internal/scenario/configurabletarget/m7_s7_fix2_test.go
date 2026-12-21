package configurabletarget_test

// M7 slice S7, fix round 2: the publish Stage accepts a head that no
// activation recorded only as its own lost write, one commit that adds or
// modifies only the plan's file on a head it pushed or on a commit of the
// default branch (M7-Q54); a human merge after a handoff publishes on
// resume; and a pinned_plan publish marks none of the Work Item's own
// revisions published (M7-Q68).

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// wantNoMergeOf checks that no Omnigrex App merged the Side Pull Request
// number, and that main never got path.
func wantNoMergeOf(t *testing.T, run *scenario.Run, number int, path string) {
	t.Helper()
	if merges := sideMerges(run, number); len(merges) != 0 {
		t.Errorf("merge calls = %+v, want none of a head no activation pushed", merges)
	}
	if path != "" {
		wantMainLacks(t, run, path)
	}
}

// A human pushes two commits onto the Side Pull Request: other text at the
// plan's path, then the plan again. The head changes only the plan's file
// and holds the plan, but no activation pushed it, nor its parent, so a
// resume refuses it rather than merge the human's history (M7-Q54).
func TestResumedPublishRefusesAHumanHistoryThatRestoresThePlan(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		run.PushBranch(maintainer, sideBranch, map[string]string{publishedPath: "Unreviewed human text.\n"})
		human := run.PushBranch(maintainer, sideBranch, map[string]string{publishedPath: milestonePlanOne})
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, human)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "neither a head the Stage pushed nor a commit of the default branch")
		wantNoMergeOf(t, run, side.Number, "")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human commit on the Side Pull Request that changes only the plan's
// file, to other text, is refused on resume: the file there is not the plan
// (M7-Q54).
func TestResumedPublishRefusesAHumanCommitThatRewritesThePlan(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		human := run.PushBranch(maintainer, sideBranch, map[string]string{publishedPath: "Unreviewed human text.\n"})
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, human)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "there is not the plan")
		wantNoMergeOf(t, run, side.Number, "")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human resets the Side Pull Request's branch to the default branch and
// moves a file that holds the plan's text to the plan's path. The commit is
// one on a commit of the default branch and the path holds the plan, but it
// renames rather than adds or modifies, and its merge would delete the
// moved file from main, so a resume refuses it (M7-Q54).
func TestResumedPublishRefusesARenameIntoThePlansPath(t *testing.T) {
	t.Parallel()
	const draft = "docs/draft.md"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		main := run.CommitDefaultBranch(maintainer, map[string]string{draft: milestonePlanOne})
		run.Step()
		side, _ := publishAndWait(t, run, maintainer)
		if err := run.GitHub().ResetBranch(maintainer, sideBranch, main); err != nil {
			t.Fatal(err)
		}
		moved, err := run.GitHub().RenameFile(maintainer, sideBranch, draft, publishedPath)
		if err != nil {
			t.Fatal(err)
		}
		passChecks(run, moved)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, moved)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "changes more than adding or modifying")
		wantNoMergeOf(t, run, side.Number, "")
		if got := fileAt(t, run, run.GitHub().DefaultBranchHead(), draft); got != milestonePlanOne {
			t.Errorf("main's %s = %q, want it kept", draft, got)
		}
	})
}

// GitHub loses the response to the write of P2 onto the open Side Pull
// Request, whose path names the revision, so the Side Pull Request holds
// two files. The next poll finds the commit, one that adds only the plan's
// file on the head the Stage pushed, and goes on: a write that fails for
// now only delays the Stage (M7-Q54).
func TestPublishRetriesALostWriteOntoItsOpenSidePullRequest(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{issue}.md", "path: docs/plans/milestone-{issue}-{revision}.md", 1)
		run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + "/contents/docs/plans/milestone-1-2.md",
			Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		if lost() != 1 {
			t.Fatalf("lost write responses = %d, want one", lost())
		}
		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, []string{"published", "published"}) {
			t.Errorf("%s outcomes = %q, want P1 and P2 published", publishStage, outcomes)
		}
		head := pushedHead(t, run)
		if got := fileAt(t, run, head, "docs/plans/milestone-1-2.md"); got != milestonePlanTwo {
			t.Errorf("milestone-1-2.md on the Side Pull Request = %q, want P2", got)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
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
    inputs: [issue]
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: workflow.started
      - github_command: replan
    outcomes:
      planned:
        kind: plan_published
  publish_pin:
    kind: repository_publish
    document: pinned_plan
    path: docs/plans/{source_issue}/task-{issue}.md
    message: "Publish the plan of #{source_issue} for #{issue}"
    triggers:
      - github_command: publish
    outcomes:
      published:
        actions:
          - omnigrex_event: pin.published
  check:
    profile: task-dispatcher
    instructions: Read the plan.
    inputs: [issue]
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

// After a handoff, a human merges the Side Pull Request at the head the
// Stage pushed. Nothing ends until a resume, which finds the plan on the
// default branch and ends published, so the Dispatcher runs and the
// revision becomes the current plan (M7-Q54, Q68).
func TestAHumanMergeAfterAHandoffPublishesOnResume(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, head := publishAndWait(t, run, maintainer)
		run.SetCheckRun(head, baseline.CheckName, "completed", "failure")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "merge it yourself and resume")

		run.MergePullRequest(maintainer, side.Number)
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff {
			t.Fatalf("Attempts after the human merge = %s, want the handoff kept until a resume", described(item.Attempts))
		}

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		resume(run, maintainer)
		item := mustRead(t, read)
		latest := item.Attempts[len(item.Attempts)-1]
		publish := activationsOf(latest, publishStage)
		if len(publish) != 1 || publish[0].Outcome != "published" || publish[0].PublishedRevision != 1 {
			t.Errorf("%s activations of the resumed Attempt = %+v, want P1 published", publishStage, publish)
		}
		if outcomes := outcomesOf(latest, "dispatch"); !slices.Equal(outcomes, []string{"dispatched"}) {
			t.Errorf("dispatch outcomes = %q in %s, want the Dispatcher to run after published", outcomes, described(item.Attempts))
		}
		if pulls := sidePulls(run); len(pulls) != 1 {
			t.Errorf("Side Pull Requests = %+v, want no new one", pulls)
		}
	})
}

// publishCopy is a second repository_publish Stage of the milestone, on its
// own branch, which a human's commit on publish_plan's branch may build on.
const publishCopy = `  publish_copy:
    kind: repository_publish
    document: plan
    path: docs/plans/copy-{issue}.md
    message: "Copy revision {revision} of the plan for #{issue}"
    triggers:
      - github_command: copy
    outcomes:
      published: {}
`

// A head is the Stage's own only when an activation of that Stage pushed
// it: a commit on a head that another publish Stage pushed is no lost write
// of this one, so a resume refuses it (M7-Q54).
func TestResumedPublishRefusesACommitOnAnotherStagesHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge, publishCopy), milestonePlanOne)
		omnigrexCommand(run, maintainer, workItem, "copy")
		copyBranch := strings.TrimSuffix(sideBranch, publishStage) + "publish_copy"
		copied, found := run.GitHub().Branch(copyBranch)
		if !found {
			t.Fatalf("no branch %s of publish_copy; Omnigrex reported %q", copyBranch, omnigrexCommentBodies(t, run))
		}
		side, _ := publishAndWait(t, run, maintainer)
		if err := run.GitHub().ResetBranch(maintainer, sideBranch, copied); err != nil {
			t.Fatal(err)
		}
		human := run.PushBranch(maintainer, sideBranch, map[string]string{publishedPath: milestonePlanOne})
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, human)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "neither a head the Stage pushed nor a commit of the default branch")
		wantNoMergeOf(t, run, side.Number, "docs/plans/copy-1.md")
	})
}

// A Side Pull Request that someone retargeted gets no commit of a later
// revision: without merge, the Stage hands off rather than publish into
// another branch (M7-Q54).
func TestRepublishRefusesARetargetedSidePullRequest(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]
		pushed := sidePushes(run)
		run.PushBranch(maintainer, "release", map[string]string{"RELEASE.md": "Release notes.\n"})
		run.RetargetPullRequest(maintainer, side.Number, "release")
		run.Step()

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		publishCommand(run, maintainer)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "instead of the default branch")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q: no commit onto a Pull Request into another branch", sideBranch, pushes, pushed)
		}
	})
}

// GitHub reports the head of a Pull Request after a push within seconds.
// A head that stays at the one the Stage wrote onto for longer, as a branch
// that someone reset to it does, hands off once the short lag window has
// passed, well before the Stage's deadline (M7-Q54).
func TestPublishStopsWaitingForTheReportedHeadAfterTheLagWindow(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(withMerge), milestonePlanOne)
		side, first := publishAndWait(t, run, maintainer)
		run.SetCheckRun(first, baseline.CheckName, "completed", "failure")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "")

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		if err := run.GitHub().LagPullRequestHead(side.Number, 1000); err != nil {
			t.Fatal(err)
		}
		publishCommand(run, maintainer)
		for range 3 {
			run.AdvanceClock(publishWait)
			run.Step()
			settle(run)
		}
		attempt := latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "moved from")
		if attempt.Handoff.Cause == repository.HandoffPublishTimedOut {
			t.Errorf("Handoff %+v, want no wait until the deadline", attempt.Handoff)
		}
	})
}
