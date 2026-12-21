package configurabletarget_test

// M7 slice S7: a human recovers a publish Stage that handed off: a resume
// after a human merge, after a human merged a changed plan, and through a
// new Side Pull Request for an out-of-date one (M7-Q54).

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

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

// A Side Pull Request behind a default branch that requires up-to-date
// branches cannot merge: the Stage hands off and says to close it and
// resume, which publishes the plan through a new Side Pull Request from the
// default branch's head (M7-Q54).
func TestAnOutOfDateSidePullRequestRecoversThroughANewOne(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
			t.Fatal(err)
		}
		side, head := publishAndWait(t, run, maintainer)
		advanceDefaultBranch(run, maintainer, "moved-on")
		if err := run.GitHub().SetMergeability(side.Number, "behind"); err != nil {
			t.Fatal(err)
		}
		passChecks(run, head)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		run.ClosePullRequest(maintainer, side.Number)
		run.Step()
		settle(run)
		resume(run, maintainer)
		fresh := wantSidePulls(t, run, 2)[1]
		passChecks(run, fresh.HeadSHA)
		if merges := sideMerges(run, fresh.Number); len(merges) != 1 || merges[0].Details["sha"] != fresh.HeadSHA {
			t.Errorf("merge calls of the new Side Pull Request = %+v, want one of %s", merges, fresh.HeadSHA)
		}
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanOne)
	})
}
