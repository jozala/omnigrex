package configurabletarget_test

// M7 slice S7: the publish Stage hands off at once for what a later poll
// cannot cure: a policy's refusal of a write, a Pull Request it did not open
// on its branch, a retargeted Side Pull Request, which it refuses before it
// writes, a branch-name conflict, a path under an existing file, and a
// placeholder without a value (M7-Q43, Q54).

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A write of the plan that GitHub refuses, as a branch policy does, hands
// off and opens no Side Pull Request (M7-Q54).
func TestPublishHandsOffOnARefusedWrite(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + "/git/refs",
			Status: http.StatusUnprocessableEntity, Message: "Changes must be made through a pull request with a signed commit.", Times: -1,
		})
		publishCommand(run, maintainer)
		wantPublishHandoff(t, run, read, repository.HandoffPublishRefused, 0)
		if pulls := sidePulls(run); len(pulls) != 0 {
			t.Errorf("Side Pull Requests = %+v, want none", pulls)
		}
	})
}

// A branch policy refuses the Stage's write with 409, as a ruleset and
// push protection do, or with 403 or 422. The Stage hands off at once with
// GitHub's answer rather than wait for its deadline, and retries nothing
// (M7-Q43, Q54).
func TestAPolicyThatRefusesTheWriteHandsOffAtOnce(t *testing.T) {
	t.Parallel()
	for name, fault := range map[string]fakegithub.Fault{
		"a ruleset on the branch creation": {Method: http.MethodPost, Path: gitAPI + "/refs", Status: http.StatusConflict,
			Message: "Repository rule violations found\n\nCannot create ref due to creations being restricted."},
		"push protection on the branch creation": {Method: http.MethodPost, Path: gitAPI + "/refs", Status: http.StatusConflict,
			Message: "Repository rule violations found\n\nPush cannot contain secrets."},
		"a ruleset on the commit": {Method: http.MethodPost, Path: gitAPI + "/commits", Status: http.StatusConflict,
			Message: "Repository rule violations found\n\nCommits must have verified signatures."},
		"push protection on the blob": {Method: http.MethodPost, Path: gitAPI + "/blobs", Status: http.StatusConflict,
			Message: "Secret detected in content."},
		"a forbidden tree": {Method: http.MethodPost, Path: gitAPI + "/trees", Status: http.StatusForbidden,
			Message: "Resource not accessible by integration"},
		"an invalid commit": {Method: http.MethodPost, Path: gitAPI + "/commits", Status: http.StatusUnprocessableEntity,
			Message: "Invalid request."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
				fault.Times = -1
				refused := run.GitHub().InjectFault(fault)
				publishCommand(run, maintainer)
				first, _, _ := strings.Cut(fault.Message, "\n")
				latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "GitHub answered HTTP "+strconv.Itoa(fault.Status)+" "+first)
				if refused() != 1 {
					t.Errorf("refused calls = %d, want one: a policy's refusal is not retried", refused())
				}
				if pulls := sidePulls(run); len(pulls) != 0 {
					t.Errorf("Side Pull Requests = %+v, want none", pulls)
				}
			})
		})
	}
}

// Push protection refuses to move the open Side Pull Request's branch to
// P2's commit with 409. The Stage hands off at once with GitHub's answer,
// and the branch stays at P1's head (M7-Q43, Q54).
func TestAPolicyThatRefusesTheBranchUpdateHandsOffAtOnce(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		var refused func() int
		run, read, side, pushed := publishOntoOpenSidePullRequest(t, target, func(run *scenario.Run, _ fakegithub.User) {
			refused = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: gitAPI + "/refs/heads/" + sideBranch, Status: http.StatusConflict,
				Message: "Repository rule violations found\n\nPush cannot contain secrets.", Times: -1})
		})
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "GitHub answered HTTP 409 Repository rule violations found")
		if refused() != 1 {
			t.Errorf("refused branch updates = %d, want one", refused())
		}
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].HeadSHA != side.HeadSHA {
			t.Errorf("Side Pull Request %+v, want it left at %s", pulls[0], side.HeadSHA)
		}
	})
}

// A Pull Request that someone else opened from the Stage's branch is not
// its Side Pull Request: the Stage hands off and writes nothing (M7-Q54).
func TestPublishRefusesAPullRequestItDidNotOpenOnItsBranch(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		human := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		number, err := run.GitHub().OpenPullRequest(maintainer, sideBranch, "main", "A human's notes", "Notes.")
		if err != nil {
			t.Fatal(err)
		}
		run.Step()
		settle(run)
		publishCommand(run, maintainer)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "not its Side Pull Request")
		if pushes := sidePushes(run); len(pushes) != 0 {
			t.Errorf("the Developer App's pushes onto %s = %q, want none", sideBranch, pushes)
		}
		if kept, _ := run.GitHub().Branch(sideBranch); kept != human {
			t.Errorf("branch %s = %s, want the human's %s kept", sideBranch, kept, human)
		}
		if merges := sideMerges(run, number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none", merges)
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

// A human branch whose name git cannot hold beside the Stage's branch, such
// as omnigrex/publish or omnigrex/publish/w-1, makes GitHub refuse to
// create the Stage's branch. With no branch of the Stage's name, the Stage
// hands off and names the conflict rather than wait for its deadline.
func TestABranchNameConflictHandsOff(t *testing.T) {
	t.Parallel()
	for _, blocking := range []string{"omnigrex/publish", "omnigrex/publish/w-1"} {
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

// A rendered path under a file of the default branch names a directory
// that git cannot hold beside that file, so GitHub refuses the tree with
// 422, and the Stage hands off with GitHub's answer rather than wait
// (M7-Q43, Q54).
func TestAPathUnderAnExistingFileHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{work_item}.md", "path: docs/notes.md/milestone-{work_item}.md", 1)
		run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
		run.CommitDefaultBranch(maintainer, map[string]string{"docs/notes.md": "Notes.\n"})
		publishCommand(run, maintainer)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "GitHub answered HTTP 422 GitError")
		if pulls := sidePulls(run); len(pulls) != 0 {
			t.Errorf("Side Pull Requests = %+v, want none", pulls)
		}
	})
}

// A path with {source_work_item} on a Work Item that no Dispatcher started has
// no value for it, so the Stage hands off and writes nothing (M7-Q43).
func TestPublishWithoutASourceIssueHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{work_item}.md", "path: docs/plans/{source_work_item}/slice-{work_item}.md", 1)
		run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
		publishCommand(run, maintainer)
		wantPublishHandoff(t, run, read, repository.HandoffPublishRefused, 0)
		if _, found := run.GitHub().Branch(sideBranch); found {
			t.Errorf("branch %s exists, want nothing written", sideBranch)
		}
		if item := mustRead(t, read); !strings.Contains(item.Attempts[0].Handoff.Detail, "source_work_item") {
			t.Errorf("Handoff detail %q, want it to name the placeholder {source_work_item}", item.Attempts[0].Handoff.Detail)
		}
	})
}
