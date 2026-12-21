package configurabletarget_test

// M7 slice S7, implementation: the failure paths and retries of a
// repository_publish Stage (M7-Q43, Q54) beyond the ATDD scenarios of
// m7_s7_test.go. Failed required checks, a conflict, a push by someone
// else onto the Side Pull Request, and a write GitHub refuses hand off
// with PUBLISH_REFUSED; a deadline that passes first hands off with
// PUBLISH_TIMED_OUT; responses that GitHub lost after it applied a write
// are retried without a second Side Pull Request or merge; and a plan the
// default branch already holds is published without a Side Pull Request.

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

// wantPublishHandoff checks that the Work Item's one Attempt handed off with
// cause on its one publish activation, and that nothing merged the Side
// Pull Request number.
func wantPublishHandoff(t *testing.T, run *scenario.Run, read workItemReader, cause repository.HandoffCause, number int) {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil {
		t.Fatalf("Attempts = %s, want one in HUMAN_HANDOFF; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
	}
	attempt := item.Attempts[0]
	publish := activationsOf(attempt, publishStage)
	if attempt.Handoff.Cause != cause || len(publish) != 1 || attempt.Handoff.Activation != publish[0].ID {
		t.Errorf("Handoff %+v, %s activations %+v: want cause %s on the publish activation", attempt.Handoff, publishStage, publish, cause)
	}
	if number != 0 {
		if merges := sideMerges(run, number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none", merges)
		}
	}
	wantOnlyMergedIntoMain(t, run, 0)
}

// publishAndWait publishes P1 with merge and returns the Side Pull Request
// and the head the Stage pushed, while the required check ci has not
// reported.
func publishAndWait(t *testing.T, run *scenario.Run, maintainer fakegithub.User) (fakegithub.ProjectedPullRequest, string) {
	t.Helper()
	publishCommand(run, maintainer)
	return wantSidePulls(t, run, 1)[0], pushedHead(t, run)
}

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

// Responses that GitHub lost after it created the plan's commit, created
// the branch at it, opened the Side Pull Request, and merged it, and a
// linking comment that failed, are retried by later polls, which find what
// the lost calls did: a commit that no branch reaches, the branch at the
// recorded commit, one Side Pull Request holding the plan, linked from the
// Issue, one merge of it, and published (M7-Q54).
func TestPublishRetriesLostResponses(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		api := "/repos/" + scenario.Owner + "/" + scenario.Repository
		committed := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: api + "/git/commits", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		created := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: api + "/git/refs", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		opened := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: api + "/pulls", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		linked := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: api + "/issues/" + strconv.Itoa(workItem) + "/comments", Body: "side-pull-request-", Status: http.StatusBadGateway, Times: 1,
		})
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]
		head := pushedHead(t, run)
		if committed() != 1 || created() != 1 || opened() != 1 || linked() != 1 {
			t.Fatalf("failed calls = (commit %d, branch %d, open %d, link %d), want one of each", committed(), created(), opened(), linked())
		}
		// The poll after the lost creation of the branch creates it again
		// at the same recorded commit.
		if pushes := sidePushes(run); !slices.Equal(pushes, []string{head, head}) {
			t.Errorf("the Developer App's pushes onto %s = %q, want two, both of the recorded commit %s", sideBranch, pushes, head)
		}
		wantPublishedFile(t, run, "the pushed head", head, milestonePlanOne)
		if side.HeadSHA != head {
			t.Errorf("Side Pull Request %+v, want it at the pushed head %s", side, head)
		}
		wantLinkedOnIssue(t, run, side.Number)

		merged := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPut, Path: api + "/pulls/" + strconv.Itoa(side.Number) + "/merge", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		run.SetCheckRun(head, baseline.CheckName, "completed", "success")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		if merged() != 1 {
			t.Fatalf("lost merge responses = %d, want one", merged())
		}
		if merges := sideMerges(run, side.Number); len(merges) < 1 || slices.ContainsFunc(merges, func(merge fakegithub.Mutation) bool { return merge.Details["sha"] != head }) {
			t.Errorf("merge calls = %+v, want only merges of the pushed head %s", merges, head)
		}
		wantOnlyMergedIntoMain(t, run, 1)
		if _, found := run.GitHub().Branch(sideBranch); found {
			t.Errorf("branch %s still exists after the merge, want it deleted", sideBranch)
		}
		wantPublishedWithoutTurn(t, wantActive(t, run, read), "published")
	})
}

// A plan that the default branch already holds at the path, as a human's
// merge of the earlier Side Pull Request left it, is published without a
// new Side Pull Request (M7-Q54).
func TestPublishOfAPlanTheDefaultBranchHoldsOpensNoSidePullRequest(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		first := wantSidePulls(t, run, 1)[0]
		run.MergePullRequest(maintainer, first.Number)
		run.Step()
		settle(run)

		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		wantSidePulls(t, run, 1)
		wantPublishedWithoutTurn(t, wantActive(t, run, read), "published", "published")
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanOne)
	})
}

// A path with {source_issue} on a Work Item that no Dispatcher started has
// no value for it, so the Stage hands off and writes nothing (M7-Q43).
func TestPublishWithoutASourceIssueHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{issue}.md", "path: docs/plans/{source_issue}/slice-{issue}.md", 1)
		run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
		publishCommand(run, maintainer)
		wantPublishHandoff(t, run, read, repository.HandoffPublishRefused, 0)
		if _, found := run.GitHub().Branch(sideBranch); found {
			t.Errorf("branch %s exists, want nothing written", sideBranch)
		}
		if item := mustRead(t, read); !strings.Contains(item.Attempts[0].Handoff.Detail, "source_issue") {
			t.Errorf("Handoff detail %q, want it to name the placeholder {source_issue}", item.Attempts[0].Handoff.Detail)
		}
	})
}
