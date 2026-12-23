package configurabletarget_test

// M7 slice S7: the publish Stage writes in two polls through the git data
// API: lost responses, a crash before the commit is recorded, pushes that
// race the write, stale lists of Pull Requests, and a plan the default
// branch already holds (M7-Q54).

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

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

// GitHub loses the response to the creation of P2's commit and then the
// response to the branch update, at the fixed path, so the plan's file is
// modified. The first loss leaves a commit that no branch reaches, which
// the next poll creates again; the second leaves the branch at the commit
// the Stage recorded, which the next poll finds. P2 is published with one
// push and without a false handoff (M7-Q54).
func TestALostResponseAtEitherStepOfTheWritePublishesOnce(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		var committed, updated func() int
		run, read, side, pushed := publishOntoOpenSidePullRequest(t, target, func(run *scenario.Run, _ fakegithub.User) {
			committed = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: gitAPI + "/commits", Status: http.StatusBadGateway, AfterApply: true, Times: 1})
			updated = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: gitAPI + "/refs/heads/" + sideBranch, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		})
		if committed() != 1 || updated() != 1 {
			t.Fatalf("lost responses = (commit %d, update %d), want one of each", committed(), updated())
		}
		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, []string{"published", "published"}) {
			t.Errorf("%s outcomes = %q, want P1 and P2 published", publishStage, outcomes)
		}
		head := pushedHead(t, run)
		if pushes := sidePushes(run); !slices.Equal(pushes, append(pushed, head)) {
			t.Errorf("the Developer App's pushes onto %s = %q, want %q and one push of P2", sideBranch, pushes, pushed)
		}
		commits := createdCommits(run)
		if len(commits) != 3 || commits[2] != head || slices.Contains(sidePushes(run), commits[1]) {
			t.Errorf("created commits = %q, want P1's, P2's lost one that no branch reaches, and P2's pushed %s", commits, head)
		}
		if got := fileAt(t, run, head, publishedPath); got != milestonePlanTwo {
			t.Errorf("%s on the Side Pull Request = %q, want P2", publishedPath, got)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
		wantNeverForced(t, run)
	})
}

// GitHub loses the response to the update of the open Side Pull Request's
// branch to P2's commit, whose path names the revision, so the Side Pull
// Request holds two files. The next poll finds the branch at the commit the
// Stage recorded and goes on: a write that fails for now only delays the
// Stage (M7-Q54).
func TestPublishRetriesALostWriteOntoItsOpenSidePullRequest(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{work_item}.md", "path: docs/plans/milestone-{work_item}-{revision}.md", 1)
		run, maintainer, read := s7Run(t, target, milestone, milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + "/git/refs/heads/" + sideBranch,
			Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		if lost() != 1 {
			t.Fatalf("lost branch update responses = %d, want one", lost())
		}
		attempt := wantActive(t, run, read)
		if outcomes := outcomesOf(attempt, publishStage); !slices.Equal(outcomes, []string{"published", "published"}) {
			t.Errorf("%s outcomes = %q, want P1 and P2 published", publishStage, outcomes)
		}
		head := pushedHead(t, run)
		if got := fileAt(t, run, head, "docs/plans/milestone-w-1-2.md"); got != milestonePlanTwo {
			t.Errorf("milestone-w-1-2.md on the Side Pull Request = %q, want P2", got)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number || pulls[0].HeadSHA != head {
			t.Errorf("Side Pull Requests = %+v, want #%d at %s", pulls, side.Number, head)
		}
	})
}

// The process stops after GitHub created the plan's commit and before the
// poll recorded it. The next poll, which does not know the commit, creates
// another, so the first stays a commit that no branch reaches, and the
// Stage publishes once, from the commit it recorded (M7-Q54).
func TestACrashBeforeTheCommitIsRecordedLeavesADanglingCommitAndPublishesOnce(t *testing.T) {
	t.Parallel()
	crashing := &crashingWorkItems{}
	target := func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
		repositories := repositorymemory.New()
		items := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
		crashing.WorkItems = items
		repositories.WorkItems = crashing
		return configurabletarget.MemoryObserved(repositories, observed), items.read
	}
	run, maintainer, read := s7Run(t, target, s7Milestone(""), milestonePlanOne)
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	run.GitHub().BeforeCall(http.MethodPost, gitAPI+"/commits", crashing.arm)
	run.Comment(maintainer, workItem, "/omnigrex publish")
	for range 24 {
		if err := run.StepOthers(t.Context()); err != nil && !strings.Contains(err.Error(), errStopped.Error()) {
			t.Fatal(err)
		}
		run.AdvanceClock(5 * time.Minute)
	}
	if crashing.crashed() != 1 {
		t.Fatalf("the injected stop was hit %d times, want once after the commit's creation", crashing.crashed())
	}
	commits := createdCommits(run)
	head := pushedHead(t, run)
	if len(commits) != 2 || commits[1] != head {
		t.Errorf("created commits = %q, want the unrecorded one and the pushed %s", commits, head)
	}
	if pushes := sidePushes(run); !slices.Equal(pushes, []string{head}) {
		t.Errorf("the Developer App's pushes onto %s = %q, want one, of %s", sideBranch, pushes, head)
	}
	if pulls := wantSidePulls(t, run, 1); pulls[0].HeadSHA != head {
		t.Errorf("Side Pull Request %+v, want it at %s", pulls[0], head)
	}
	wantPublishedFile(t, run, "the pushed head", head, milestonePlanOne)
	if outcomes := outcomesOf(wantActive(t, run, read), publishStage); !slices.Equal(outcomes, []string{"published"}) {
		t.Errorf("%s outcomes = %q, want one published", publishStage, outcomes)
	}
}

// A push onto the open Side Pull Request that races the Stage's write
// lands between the creation of P2's commit and the branch update: GitHub
// refuses the update as not a fast forward, and the branch is at a head no
// activation recorded, so the Stage hands off rather than build on it, and
// never forces (M7-Q54).
func TestPublishHandsOffAWriteThatAPushRaced(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]
		pushed := sidePushes(run)

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		path := "/repos/" + scenario.Owner + "/" + scenario.Repository + "/git/refs/heads/" + sideBranch
		run.GitHub().BeforeCall(http.MethodPatch, path, func() {
			run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		})
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "Someone pushed onto the branch")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number {
			t.Errorf("Side Pull Requests = %+v, want only #%d", pulls, side.Number)
		}
		wantNeverForced(t, run)
		wantMainLacks(t, run, "docs/unreviewed.md")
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
	const pathThree = "docs/plans/milestone-w-1-r3.md"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		milestone := strings.Replace(s7Milestone(""), "path: docs/plans/milestone-{work_item}.md", "path: docs/plans/milestone-{work_item}-r{revision}.md", 1)
		run, read := publishThree(t, target, milestone)
		wantThreePublished(t, run, read, pathThree)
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
