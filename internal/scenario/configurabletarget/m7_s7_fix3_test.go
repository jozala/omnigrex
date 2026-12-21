package configurabletarget_test

// M7 slice S7, fix round 3, as fix round 4 amends it: the publish Stage
// refuses every head that no activation recorded, whatever its shape and
// message (M7-Q54, Q74). A resume after a human merged a changed plan
// publishes the stored plan anew. A human merge at another head hands off.
// A write that a stale list of Pull Requests aimed at an earlier head is
// built again on the recorded head the branch moved to, and a branch whose
// name another branch blocks hands off.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// publishedMessageOne is the Stage's commit message for P1 of #1.
const publishedMessageOne = "Add revision 1 of the plan for #1"

// resetSideBranchToMain resets the Side Pull Request's branch to the
// default branch's head, as a human may.
func resetSideBranchToMain(t *testing.T, run *scenario.Run, maintainer fakegithub.User) {
	t.Helper()
	if err := run.GitHub().ResetBranch(maintainer, sideBranch, run.GitHub().DefaultBranchHead()); err != nil {
		t.Fatal(err)
	}
}

// A human resets the Side Pull Request's branch to main and pushes one
// commit that adds only the plan, with a message of their own. No
// activation recorded it, so a resume refuses it rather than merge the
// human's message into main (M7-Q54, Q74).
func TestResumedPublishRefusesAMimicCommitWithAnotherMessage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		resetSideBranchToMain(t, run, maintainer)
		human, err := run.GitHub().PushCommit(maintainer, sideBranch, "Closes #7: the plan", map[string]string{publishedPath: milestonePlanOne})
		if err != nil {
			t.Fatal(err)
		}
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, human)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none of the human's commit", merges)
		}
	})
}

// A human resets the Side Pull Request's branch to main and pushes one
// commit of exactly the shape and message of the Stage's own write: the
// plan alone, on the default branch's head, with the Stage's message. No
// activation recorded it, so a resume refuses it: the Stage tells its own
// commits by its records, not by their content (M7-Q54, Q74).
func TestResumedPublishRefusesAMimicCommitOfTheStagesShapeAndMessage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		resetSideBranchToMain(t, run, maintainer)
		human, err := run.GitHub().PushCommit(maintainer, sideBranch, publishedMessageOne, map[string]string{publishedPath: milestonePlanOne})
		if err != nil {
			t.Fatal(err)
		}
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, human)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		wantNoMergeOf(t, run, side.Number, "")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human resets the Side Pull Request's branch to main and pushes one
// commit, with the Stage's message, that adds the plan and another file.
// No activation recorded it, so a resume refuses it rather than merge the
// extra file into main (M7-Q54).
func TestResumedPublishRefusesAPlanCommitWithAnExtraFile(t *testing.T) {
	t.Parallel()
	const extra = "zz-unreviewed.txt"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		resetSideBranchToMain(t, run, maintainer)
		human, err := run.GitHub().PushCommit(maintainer, sideBranch, publishedMessageOne, map[string]string{publishedPath: milestonePlanOne, extra: "Unreviewed code.\n"})
		if err != nil {
			t.Fatal(err)
		}
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, human)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		wantNoMergeOf(t, run, side.Number, extra)
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human resets the Side Pull Request's branch to main and merges into it,
// with the Stage's message, a branch that adds only the plan. No activation
// recorded the merge commit, so a resume refuses it (M7-Q54).
func TestResumedPublishRefusesAMergeCommitThatAddsOnlyThePlan(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		run.PushBranch(maintainer, "human-plan", map[string]string{publishedPath: milestonePlanOne})
		resetSideBranchToMain(t, run, maintainer)
		merge, err := run.GitHub().MergeBranch(maintainer, sideBranch, "human-plan", publishedMessageOne)
		if err != nil {
			t.Fatal(err)
		}
		passChecks(run, merge)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, merge)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none of the merge commit", merges)
		}
	})
}

// After a handoff, a human pushes their own text of the plan onto the Side
// Pull Request and merges it. What was merged does not hold the stored
// plan, so the resume publishes the stored plan anew in a new Side Pull
// Request and, with merge, merges it over the human's text: to change the
// plan, replan instead (M7-Q54).
func TestAResumeAfterAHumanMergedAChangedPlanPublishesTheStoredPlanAnew(t *testing.T) {
	t.Parallel()
	const humanText = "Human fix of the plan.\n"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		human := run.PushBranch(maintainer, sideBranch, map[string]string{publishedPath: humanText})
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)
		run.MergePullRequest(maintainer, side.Number)
		run.Step()
		settle(run)
		if got := fileAt(t, run, run.GitHub().DefaultBranchHead(), publishedPath); got != humanText {
			t.Fatalf("main after the human merge holds %q, want the human's text", got)
		}

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		resume(run, maintainer)
		pulls := wantSidePulls(t, run, 2)
		head := pushedHead(t, run)
		if pulls[1].State != "open" || pulls[1].HeadSHA != head {
			t.Fatalf("the new Side Pull Request = %+v, want it open at the pushed head %s", pulls[1], head)
		}
		wantPublishedFile(t, run, "the new Side Pull Request", head, milestonePlanOne)
		passChecks(run, head)
		wantPublishedFile(t, run, "main after the resume", run.GitHub().DefaultBranchHead(), milestonePlanOne)
		item := mustRead(t, read)
		latest := item.Attempts[len(item.Attempts)-1]
		if publish := activationsOf(latest, publishStage); len(publish) != 1 || publish[0].Outcome != "published" || publish[0].PublishedRevision != 1 {
			t.Errorf("%s activations of the resumed Attempt = %+v, want P1 published anew", publishStage, publish)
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

// publishThree publishes P1, P2, and P3 of milestone in turn without merge,
// with a list of Pull Requests that reports the Side Pull Request's head
// after P1 for one read after it moved: the publish of P3 aims its write at
// the head of P1. It returns the Run and the Work Item's reader.
func publishThree(t *testing.T, target readableTarget, milestone string) (*scenario.Run, workItemReader) {
	t.Helper()
	run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	publishCommand(run, maintainer)
	side := wantSidePulls(t, run, 1)[0]
	if err := run.GitHub().LagPullRequestListHead(side.Number, 1); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ name, plan string }{{"redesign-two", milestonePlanTwo}, {"redesign-three", milestonePlanThree}} {
		advanceDefaultBranch(run, maintainer, step.name)
		run.Script(planner, planned(step.plan))
		omnigrexCommand(run, maintainer, workItem, "replan")
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
	}
	return run, read
}

// wantThreePublished checks that P1, P2, and P3 were published, P3 at the
// head of the one Side Pull Request.
func wantThreePublished(t *testing.T, run *scenario.Run, read workItemReader, path string) {
	t.Helper()
	attempt := wantActive(t, run, read)
	if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, []string{"published", "published", "published"}) {
		t.Errorf("%s outcomes = %q in %s, want P1, P2, and P3 published; Omnigrex reported %q", publishStage, outcomes, described(mustRead(t, read).Attempts), omnigrexCommentBodies(t, run))
	}
	pulls := wantSidePulls(t, run, 1)
	if got := fileAt(t, run, pulls[0].HeadSHA, path); got != milestonePlanThree {
		t.Errorf("%s at the Side Pull Request's head = %q, want P3", path, got)
	}
}

// A stale list of Pull Requests reports the head of P1 while the branch is
// at the head of P2. The Stage creates P3's commit on the head of P1, and
// GitHub refuses to move the branch to it as not a fast forward; the branch
// is at the head of P2, which the Stage recorded, so the Stage builds P3's
// commit again on it and moves the branch there, never by force, rather
// than hand off (M7-Q54).
func TestAWriteAimedByAStaleListIsBuiltAgainOnTheRecordedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read := publishThree(t, target, s7Milestone(""))
		wantThreePublished(t, run, read, publishedPath)
		commits, tried, moved := 0, 0, 0
		for _, request := range run.GitHub().Requests() {
			switch {
			case request.Method == http.MethodPost && strings.HasSuffix(request.Path, "/git/commits"):
				commits++
			case request.Method == http.MethodPatch && strings.HasSuffix(request.Path, "/git/refs/heads/"+sideBranch):
				tried++
			}
		}
		for _, mutation := range run.GitHub().Mutations() {
			if mutation.Method == http.MethodPatch && strings.HasSuffix(mutation.Path, "/git/refs/heads/"+sideBranch) {
				moved++
			}
		}
		if commits != 4 || tried != 3 || moved != 2 {
			t.Errorf("commits created %d, branch updates tried %d, done %d; want 4 created, 3 tried, and 2 done: P3's first commit, on the stale head, refused",
				commits, tried, moved)
		}
		wantNeverForced(t, run)
	})
}

// A stale list of Pull Requests reports the head of P1 while the branch is
// at the head of P2. The write of P3 to a new path of its revision lands on
// the head of P2, which the Stage pushed, so it is the Stage's own write
// (M7-Q54).
func TestAWriteOfANewFileOnAnotherPushedHeadIsTheStagesOwn(t *testing.T) {
	t.Parallel()
	const pathThree = "docs/plans/milestone-1-r3.md"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{issue}.md", "path: docs/plans/milestone-{issue}-r{revision}.md", 1)
		run, read := publishThree(t, target, milestone)
		wantThreePublished(t, run, read, pathThree)
	})
}

// A human branch whose name git cannot hold beside the Stage's branch, such
// as omnigrex/publish or omnigrex/publish/issue-1, makes GitHub refuse to
// create the Stage's branch. With no branch of the Stage's name, the Stage
// hands off and names the conflict rather than wait for its deadline.
func TestABranchNameConflictHandsOff(t *testing.T) {
	t.Parallel()
	for _, blocking := range []string{"omnigrex/publish", "omnigrex/publish/issue-1"} {
		t.Run(blocking, func(t *testing.T) {
			t.Parallel()
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
				run.PushBranch(maintainer, blocking, map[string]string{"NOTES.md": "Human notes.\n"})
				publishCommand(run, maintainer)
				latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "another branch's name conflicts with it")
				if pulls := sidePulls(run); len(pulls) != 0 {
					t.Errorf("Side Pull Requests = %+v, want none", pulls)
				}
			})
		})
	}
}
