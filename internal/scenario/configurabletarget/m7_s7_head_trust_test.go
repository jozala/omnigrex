package configurabletarget_test

// M7 slice S7: the publish Stage builds on and merges only heads its
// activations recorded, including the commits they recorded before a branch
// pointed at them, and refuses every other head: foreign commits, human
// history, rewrites, renames, extra files, merge commits, mimics of its own
// commit, and commits on another Stage's head (M7-Q54, Q74). The helpers
// that only these scenarios use come first.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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

// publishedMessageOne is the Stage's commit message for P1 of #1.
const publishedMessageOne = "Add revision 1 of the plan for w-1"

// resetSideBranchToMain resets the Side Pull Request's branch to the
// default branch's head, as a human may.
func resetSideBranchToMain(t *testing.T, run *scenario.Run, maintainer fakegithub.User) {
	t.Helper()
	if err := run.GitHub().ResetBranch(maintainer, sideBranch, run.GitHub().DefaultBranchHead()); err != nil {
		t.Fatal(err)
	}
}

// untrustedHead is the handoff detail of a Side Pull Request at a head that
// no activation of the Stage recorded.
const untrustedHead = "which no activation of the Stage publish_plan recorded"

// A human pushes onto the Side Pull Request while the Stage waits to merge
// it, so the Stage hands off. A resume of the Stage neither builds on nor
// merges that foreign commit: it hands off again and tells the human to
// close the Side Pull Request and resume, which then publishes the plan
// through a new Side Pull Request from the default branch (M7-Q54).
func TestResumedPublishNeverMergesAForeignCommit(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		foreign := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		passChecks(run, foreign)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, foreign)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, recoveryAdvice)
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none of a head that carries a foreign commit", merges)
		}
		wantMainLacks(t, run, "docs/unreviewed.md")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only its first %q", sideBranch, pushes, pushed)
		}

		run.ClosePullRequest(maintainer, side.Number)
		run.Step()
		settle(run)
		resume(run, maintainer)
		fresh := wantSidePulls(t, run, 2)[1]
		head := pushedHead(t, run)
		if fresh.HeadSHA != head {
			t.Fatalf("new Side Pull Request %+v, want it at the pushed head %s", fresh, head)
		}
		passChecks(run, head)
		if merges := sideMerges(run, fresh.Number); len(merges) != 1 || merges[0].Details["sha"] != head {
			t.Errorf("merge calls of the new Side Pull Request = %+v, want one of %s", merges, head)
		}
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanOne)
		wantMainLacks(t, run, "docs/unreviewed.md")
		item := mustRead(t, read)
		if latest := item.Attempts[len(item.Attempts)-1]; !slices.Contains(outcomesOf(latest, publishStage), "published") {
			t.Errorf("Attempts = %s, want the last to publish", described(item.Attempts))
		}
	})
}

// A later revision is never added on top of a foreign commit on the Side
// Pull Request: the Stage hands off instead of pushing (M7-Q54).
func TestRepublishNeverBuildsOnAForeignCommit(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		foreign := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		passChecks(run, foreign)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		publishCommand(run, maintainer)
		passChecks(run, foreign)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, recoveryAdvice)
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q: nothing on top of the foreign commit", sideBranch, pushes, pushed)
		}
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none", merges)
		}
		wantMainLacks(t, run, "docs/unreviewed.md")
	})
}

// A push by someone else onto the Side Pull Request before the merge hands
// off: the Stage merges only the head it pushed (M7-Q54).
func TestPublishHandsOffWhenSomeoneElsePushesToTheSidePullRequest(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		moved := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/plans/notes.md": "A human note.\n"})
		run.SetCheckRun(moved, baseline.CheckName, "completed", "success")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		wantPublishHandoff(t, run, read, repository.HandoffPublishRefused, side.Number)
	})
}

// A human pushes two commits onto the Side Pull Request: other text at the
// plan's path, then the plan again. The head holds the plan, but no
// activation recorded it, so a resume refuses it rather than merge the
// human's history (M7-Q54).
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		wantNoMergeOf(t, run, side.Number, "")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human commit on the Side Pull Request that changes only the plan's
// file, to other text, is refused on resume: no activation recorded it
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		wantNoMergeOf(t, run, side.Number, "")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
	})
}

// A human resets the Side Pull Request's branch to the default branch and
// moves a file that holds the plan's text to the plan's path. The path
// holds the plan, but no activation recorded the commit, whose merge would
// delete the moved file from main, so a resume refuses it (M7-Q54).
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		wantNoMergeOf(t, run, side.Number, "")
		if got := fileAt(t, run, run.GitHub().DefaultBranchHead(), draft); got != milestonePlanOne {
			t.Errorf("main's %s = %q, want it kept", draft, got)
		}
	})
}

// publishCopy is a second repository_publish Stage of the milestone, on its
// own branch, which a human's commit on publish_plan's branch may build on.
const publishCopy = `  publish_copy:
    kind: repository_publish
    document: plan
    path: docs/plans/copy-{work_item}.md
    message: "Copy revision {revision} of the plan for {work_item}"
    triggers:
      - omnigrex_action: copy
        description: Runs copy.
    outcomes:
      published: {}
`

// A head is the Stage's own only when an activation of that Stage pushed
// it: a commit on a head that another publish Stage pushed is none of this
// Stage's, so a resume refuses it (M7-Q54).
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
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, untrustedHead)
		wantNoMergeOf(t, run, side.Number, "docs/plans/copy-w-1.md")
	})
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

// The deadline passes on the poll whose response to the opening of the Side
// Pull Request is lost, after the branch was created at the recorded
// commit, so the activation hands off PUBLISH_TIMED_OUT without a head. A
// resume finds the Side Pull Request at the commit that the earlier
// activation recorded as pending, which is the Stage's own: it publishes
// from it without another push (M7-Q54).
func TestAResumeTrustsTheCommitOfAnOpeningLostAtTheDeadline(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Comment(maintainer, workItem, "/omnigrex publish")
		run.Step()
		for range 10 {
			if len(createdCommits(run)) > 0 {
				break
			}
			run.AdvanceClock(time.Second)
			run.Step()
		}
		commits := createdCommits(run)
		if len(commits) != 1 {
			t.Fatalf("created commits = %q, want one after the first poll", commits)
		}
		opened := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: pullsAPI, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		run.AdvanceClock(20 * time.Minute)
		run.Step()
		if opened() != 1 {
			t.Fatalf("lost openings = %d, want one", opened())
		}
		latestHandoff(t, run, read, 1, repository.HandoffPublishTimedOut, "")
		side := wantSidePulls(t, run, 1)[0]
		if side.HeadSHA != commits[0] {
			t.Fatalf("Side Pull Request %+v, want it at the recorded commit %s", side, commits[0])
		}
		settle(run)

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		resume(run, maintainer)
		item := mustRead(t, read)
		latest := item.Attempts[len(item.Attempts)-1]
		if latest.Handoff != nil {
			t.Fatalf("the resume handed off on the commit the earlier activation recorded: %+v", latest.Handoff)
		}
		if outcomes := outcomesOf(latest, publishStage); !slices.Equal(outcomes, []string{"published"}) {
			t.Errorf("%s outcomes of the resumed Attempt = %q, want published", publishStage, outcomes)
		}
		if pushes := sidePushes(run); !slices.Equal(pushes, commits) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only the one of %s", sideBranch, pushes, commits[0])
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != commits[0] {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, commits[0])
		}
		wantLinkedOnIssue(t, run, side.Number)
	})
}

// The response to the branch update of P2 is lost on the poll where the
// deadline passes, so the activation hands off PUBLISH_TIMED_OUT with the
// branch at its pending commit. A replan and a resume publish P3 onto the
// same Side Pull Request, on the commit the earlier activation recorded,
// with one push for each revision (M7-Q54).
func TestAResumeTrustsTheCommitOfABranchUpdateLostAtTheDeadline(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		// The first poll creates P2's commit; the poll that updates the
		// branch runs after the deadline, so its lost response times out.
		created := len(createdCommits(run))
		run.Comment(maintainer, workItem, "/omnigrex publish")
		run.Step()
		for range 10 {
			if len(createdCommits(run)) > created {
				break
			}
			run.AdvanceClock(time.Second)
			run.Step()
		}
		if got := len(createdCommits(run)); got != created+1 {
			t.Fatalf("created commits = %d, want %d after the first poll of P2", got, created+1)
		}
		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: gitAPI + "/refs/heads/" + sideBranch, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		run.AdvanceClock(20 * time.Minute)
		run.Step()
		settle(run)
		if lost() != 1 {
			t.Fatalf("lost branch updates = %d, want one", lost())
		}
		latestHandoff(t, run, read, 1, repository.HandoffPublishTimedOut, "")
		pending := pushedHead(t, run)
		if got := fileAt(t, run, pending, publishedPath); got != milestonePlanTwo {
			t.Fatalf("%s at the branch's head %s = %q, want P2", publishedPath, pending, got)
		}

		advanceDefaultBranch(run, maintainer, "redesign-three")
		run.Script(planner, planned(milestonePlanThree))
		omnigrexCommand(run, maintainer, workItem, "replan")
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		latest := item.Attempts[len(item.Attempts)-1]
		if latest.Handoff != nil {
			t.Fatalf("the resume handed off on the commit the earlier activation recorded: %+v", latest.Handoff)
		}
		head := pushedHead(t, run)
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
		wantPublishedFile(t, run, "the Side Pull Request", head, milestonePlanThree)
		if pushes := sidePushes(run); len(pushes) != 3 || pushes[1] != pending || pushes[2] != head {
			t.Errorf("the Developer App's pushes onto %s = %q, want one each of P1, P2 (%s), and P3 (%s)", sideBranch, pushes, pending, head)
		}
		wantNeverForced(t, run)
	})
}

// The Stage pushes and opens its Side Pull Request, but GitHub refuses the
// linking comment for good, as on a locked Issue, so it hands off. The
// handoff records the head the Stage pushed, so after a replan a resume
// adds P2's commit to the Side Pull Request rather than refuse the Stage's
// own head (M7-Q54).
func TestAHandoffAfterTheStagesWriteRecordsItsHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + "/issues/" + strconv.Itoa(workItem) + "/comments",
			Body: "side-pull-request-", Status: http.StatusForbidden, Message: "Unable to create comment because issue is locked.", Times: 1,
		})
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]
		own := pushedHead(t, run)
		attempt := latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "issue is locked")
		if publish := activationsOf(attempt, publishStage); len(publish) != 1 || publish[0].Checks == nil || publish[0].Checks.Head != own {
			t.Fatalf("%s activations = %+v, want one that recorded the pushed head %s", publishStage, publish, own)
		}

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		item := mustRead(t, read)
		if latest := item.Attempts[len(item.Attempts)-1]; latest.Handoff != nil {
			t.Fatalf("the resume handed off on the Stage's own head %s: %+v", own, latest.Handoff)
		}
		head := pushedHead(t, run)
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head || head == own {
			t.Errorf("Side Pull Requests = %+v, want #%d moved from %s to P2's commit %s", pulls, side.Number, own, head)
		}
		wantPublishedFile(t, run, "the Side Pull Request", head, milestonePlanTwo)
		wantLinkedOnIssue(t, run, side.Number)
	})
}
