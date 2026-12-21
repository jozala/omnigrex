package configurabletarget_test

// M7 slice S7, fix round 5: a later activation trusts the commits that
// earlier activations of the Stage recorded as pending, so a step-2
// response lost at the deadline never makes a resume refuse the Stage's own
// commit (M7-Q54). A Side Pull Request that was merged or closed during the
// write is never decided published without merge, and a path under an
// existing file hands off.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// pullsAPI is the path of the Pull Requests of the scenario's repository.
const pullsAPI = "/repos/" + scenario.Owner + "/" + scenario.Repository + "/pulls"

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

// A rendered path under a file of the default branch names a directory
// that git cannot hold beside that file, so GitHub refuses the tree with
// 422, and the Stage hands off with GitHub's answer rather than wait
// (M7-Q43, Q54).
func TestAPathUnderAnExistingFileHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{issue}.md", "path: docs/notes.md/milestone-{issue}.md", 1)
		run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
		run.CommitDefaultBranch(maintainer, map[string]string{"docs/notes.md": "Notes.\n"})
		publishCommand(run, maintainer)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "GitHub answered HTTP 422 GitError")
		if pulls := sidePulls(run); len(pulls) != 0 {
			t.Errorf("Side Pull Requests = %+v, want none", pulls)
		}
	})
}
