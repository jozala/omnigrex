package configurabletarget_test

// M7 slice S7, fix round 3: the publish Stage accepts a head that no
// activation recorded only as a commit of its lost write's exact shape and
// message, whoever pushed it: one commit, with the Stage's message, on a
// single parent, that adds or modifies only the plan's file (M7-Q54, Q74).
// A resume after a human merged a changed plan publishes the stored plan
// anew. A human merge at another head hands off. A write that a stale list
// of Pull Requests aimed at an earlier head waits for the next poll, and a
// branch whose name another branch blocks hands off.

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
// commit that adds only the plan, with a message of their own. It has the
// shape of the Stage's lost write but not its message, so a resume refuses
// it rather than merge the human's message into main (M7-Q54, Q74).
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "its commit message is not the Stage's message")
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none of the human's commit", merges)
		}
	})
}

// The rule cannot tell the Stage's lost write from a human's commit of the
// same shape and message, so it accepts such a commit, whoever pushed it:
// it carries only the plan and the Stage's message (M7-Q54, Q74).
func TestResumedPublishAcceptsACommitOfTheLostWritesShapeAndMessage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		resetSideBranchToMain(t, run, maintainer)
		human, err := run.GitHub().PushCommit(maintainer, sideBranch, publishedMessageOne, map[string]string{publishedPath: milestonePlanOne})
		if err != nil {
			t.Fatal(err)
		}
		passChecks(run, human)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		resume(run, maintainer)
		passChecks(run, human)
		if merges := sideMerges(run, side.Number); len(merges) != 1 || merges[0].Details["sha"] != human {
			t.Errorf("merge calls = %+v, want one of %s", merges, human)
		}
		item := mustRead(t, read)
		if publish := activationsOf(item.Attempts[len(item.Attempts)-1], publishStage); len(publish) != 1 || publish[0].Outcome != "published" {
			t.Errorf("%s activations of the resumed Attempt = %+v, want published", publishStage, publish)
		}
	})
}

// A human resets the Side Pull Request's branch to main and pushes one
// commit, with the Stage's message, that adds the plan and another file.
// The head is one commit on a default-branch commit and the path holds the
// plan, but the commit changes two files, so a resume refuses it rather
// than merge the extra file into main (M7-Q54).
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "changes more than adding or modifying")
		wantNoMergeOf(t, run, side.Number, extra)
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human resets the Side Pull Request's branch to main and merges into it,
// with the Stage's message, a branch that adds only the plan. The merge
// commit's change from its first parent is only the plan, but it has two
// parents, so a resume refuses it (M7-Q54).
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, "it is not one commit on a single parent")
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

// The lost write of P2 onto the open Side Pull Request at the fixed path,
// the documented default, modifies the plan's file. The next poll accepts
// the unrecorded head as the Stage's own write (M7-Q54).
func TestALostWriteOfAModifiedPlanFileIsTheStagesOwn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + "/contents/" + publishedPath,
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
		if got := fileAt(t, run, head, publishedPath); got != milestonePlanTwo {
			t.Errorf("%s on the Side Pull Request = %q, want P2", publishedPath, got)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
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
// at the head of P2. The write of P3 at the fixed path names the blob of
// P1's file, which GitHub refuses with 409, and the next poll lists the
// Side Pull Request again and writes P3 on the head of P2, rather than hand
// off.
func TestAWriteAimedByAStaleListWaitsForTheNextPoll(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read := publishThree(t, target, s7Milestone(""))
		wantThreePublished(t, run, read, publishedPath)
		isWrite := func(method, path string) bool {
			return method == http.MethodPut && strings.HasSuffix(path, "/contents/"+publishedPath)
		}
		tried, written := 0, 0
		for _, request := range run.GitHub().Requests() {
			if isWrite(request.Method, request.Path) {
				tried++
			}
		}
		for _, mutation := range run.GitHub().Mutations() {
			if isWrite(mutation.Method, mutation.Path) {
				written++
			}
		}
		if tried != 4 || written != 3 {
			t.Errorf("writes of %s tried %d, done %d; want 4 tried and 3 done: one aimed at the stale head refused", publishedPath, tried, written)
		}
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
