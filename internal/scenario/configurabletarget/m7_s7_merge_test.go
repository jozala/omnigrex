package configurabletarget_test

// M7 slice S7: the publish Stage with and without merge once it wrote:
// required checks, its deadline, conflicts, GitHub's lag in reporting the
// pushed head, retargeting, and Side Pull Requests merged at another head or
// during the write (M7-Q54, Q68).

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A required check of the default branch that fails on the pushed head
// hands off: the Stage merges nothing (M7-Q54).
func TestPublishHandsOffOnFailedRequiredCheck(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, head := publishAndWait(t, run, maintainer)
		run.SetCheckRun(head, baseline.CheckName, "completed", "failure")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		wantPublishHandoff(t, run, read, repository.HandoffPublishRefused, side.Number)
		if open := wantSidePulls(t, run, 1)[0]; open.State != "open" {
			t.Errorf("Side Pull Request %+v, want it left open for a human", open)
		}
	})
}

// A required check that never reports within the merge deadline hands off
// with the timeout cause (M7-Q54).
func TestPublishTimesOutWithoutRequiredCheck(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		wantActive(t, run, read)
		run.AdvanceClock(2 * time.Hour)
		run.Step()
		settle(run)
		wantPublishHandoff(t, run, read, repository.HandoffPublishTimedOut, side.Number)
	})
}

// A Side Pull Request that conflicts with the default branch hands off,
// although its required check passed (M7-Q54).
func TestPublishHandsOffOnConflict(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, head := publishAndWait(t, run, maintainer)
		if err := run.GitHub().SetMergeability(side.Number, "dirty"); err != nil {
			t.Fatal(err)
		}
		run.SetCheckRun(head, baseline.CheckName, "completed", "success")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		wantPublishHandoff(t, run, read, repository.HandoffPublishRefused, side.Number)
	})
}

// GitHub reports the head of a Pull Request after a push with a delay. A
// commit the Stage adds to its open Side Pull Request, which GitHub still
// reports at the head before it, is waited for, then merged (M7-Q54).
func TestPublishWaitsForGitHubToReportThePushedHead(t *testing.T) {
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
		if err := run.GitHub().LagPullRequestHead(side.Number, 1); err != nil {
			t.Fatal(err)
		}
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		second := pushedHead(t, run)
		if second == first {
			t.Fatalf("pushed head = %s, want a commit with P2 on top of %s", second, first)
		}
		item := mustRead(t, read)
		if latest := item.Attempts[len(item.Attempts)-1]; latest.State != repository.AttemptActive {
			t.Fatalf("Attempts = %s, want the latest waiting to merge; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
		}
		passChecks(run, second)
		if merges := sideMerges(run, side.Number); len(merges) != 1 || merges[0].Details["sha"] != second {
			t.Errorf("merge calls = %+v, want one of %s", merges, second)
		}
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanTwo)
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

// A no-merge Stage adds P2's commit to its open Side Pull Request, which
// GitHub still reports at P1's head for one read. The Stage waits for the
// reported head rather than hand off as a moved head, and then decides P2
// published (M7-Q54).
func TestANoMergePublishWaitsForGitHubToReportThePushedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		if err := run.GitHub().LagPullRequestHead(side.Number, 1); err != nil {
			t.Fatal(err)
		}
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, []string{"published", "published"}) {
			t.Fatalf("%s outcomes = %q, want P1 and P2 published", publishStage, outcomes)
		}
		head := pushedHead(t, run)
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
		wantPublishedFile(t, run, "the Side Pull Request", head, milestonePlanTwo)
	})
}

// A Side Pull Request that someone retargets before the merge hands off:
// the Stage merges only into the default branch (M7-Q54).
func TestPublishHandsOffWhenTheSidePullRequestIsRetargeted(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, head := publishAndWait(t, run, maintainer)
		run.PushBranch(maintainer, "release", map[string]string{"RELEASE.md": "Release notes.\n"})
		run.RetargetPullRequest(maintainer, side.Number, "release")
		run.Step()
		passChecks(run, head)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "retargeted")
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none into another branch", merges)
		}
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

// While the Stage waits to merge, a human pushes other text onto the Side
// Pull Request and merges it at that head. The Stage hands off, records no
// published revision, and starts no Dispatcher (M7-Q54, Q68).
func TestAHumanMergeAtAnotherHeadHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		run.PushBranch(maintainer, sideBranch, map[string]string{publishedPath: "Unreviewed human text.\n"})
		run.MergePullRequest(maintainer, side.Number)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		attempt := latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "was merged at")
		for _, activation := range attempt.Activations {
			if activation.PublishedRevision != 0 {
				t.Errorf("activation %s recorded P%d published, though main holds the human's text", activation.ID, activation.PublishedRevision)
			}
		}
		if dispatch := activationsOf(attempt, "dispatch"); len(dispatch) != 0 {
			t.Errorf("dispatch activations = %+v, want none: nothing was published", dispatch)
		}
		wantIssueAdmissions(t, run, "planning PLANNER #1")
	})
}

// A human merges the open Side Pull Request at P1's head between the
// Stage's read of the open Side Pull Requests and its update of the branch
// to P2's commit. The update still lands on the branch, which GitHub kept,
// but no open Side Pull Request holds P2, so the Stage without merge hands
// off rather than decide P2 published; a resume publishes P2 in a new Side
// Pull Request (M7-Q54, Q68).
func TestASidePullRequestMergedDuringTheWriteIsNotDecidedPublished(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		run.GitHub().BeforeCall(http.MethodPatch, gitAPI+"/refs/heads/"+sideBranch, func() { run.MergePullRequest(maintainer, side.Number) })
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		attempt := latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "was merged at")
		for _, activation := range activationsOf(attempt, publishStage) {
			if activation.PublishedRevision == 2 {
				t.Errorf("activation %s recorded P2 published, though no open Side Pull Request holds it", activation.ID)
			}
		}
		wantPublishedFile(t, run, "main after the human merge", run.GitHub().DefaultBranchHead(), milestonePlanOne)

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		resume(run, maintainer)
		pulls := wantSidePulls(t, run, 2)
		head := pushedHead(t, run)
		if pulls[1].State != "open" || pulls[1].HeadSHA != head {
			t.Fatalf("the new Side Pull Request = %+v, want it open at the pushed head %s", pulls[1], head)
		}
		wantPublishedFile(t, run, "the new Side Pull Request", head, milestonePlanTwo)
		item := mustRead(t, read)
		if outcomes := outcomesOf(item.Attempts[len(item.Attempts)-1], publishStage); !slices.Equal(outcomes, []string{"published"}) {
			t.Errorf("%s outcomes of the resumed Attempt = %q, want P2 published", publishStage, outcomes)
		}
	})
}

// A human merges the Side Pull Request at the head that a no-merge Stage
// just pushed, before the Stage's read of it. The default branch then
// holds the plan, so the Stage decides P2 published rather than hand off
// (M7-Q54, Q68).
func TestANoMergePublishMergedAtThePushedHeadIsPublished(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		run.GitHub().BeforeCall(http.MethodGet, pullsAPI+"/"+strconv.Itoa(side.Number), func() { run.MergePullRequest(maintainer, side.Number) })
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		attempt := wantActive(t, run, read)
		publish := activationsOf(attempt, publishStage)
		if len(publish) != 2 || publish[1].Outcome != "published" || publish[1].PublishedRevision != 2 {
			t.Fatalf("%s activations = %+v, want P2 published", publishStage, publish)
		}
		wantPublishedFile(t, run, "main after the human merge", run.GitHub().DefaultBranchHead(), milestonePlanTwo)
	})
}
