package configurabletarget_test

// M7 slice S7, fix round 4: the publish Stage writes in two steps through
// the git data API: it records each commit before the branch points at
// it, and builds on and merges only the heads it recorded (M7-Q54). A
// refusal by a branch policy hands off at once with GitHub's answer, and a
// handoff after the Stage's own write records the head it pushed.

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
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// untrustedHead is the handoff detail of a Side Pull Request at a head that
// no activation of the Stage recorded.
const untrustedHead = "which no activation of the Stage publish_plan recorded"

// gitAPI is the path of the git data API of the scenario's repository.
const gitAPI = "/repos/" + scenario.Owner + "/" + scenario.Repository + "/git"

// createdCommits are the commits that the Developer App created through
// the git data API, in order.
func createdCommits(run *scenario.Run) []string {
	var commits []string
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Method == http.MethodPost && mutation.Path == gitAPI+"/commits" && mutation.Actor == developerBot {
			commits = append(commits, mutation.Details["sha"])
		}
	}
	return commits
}

// publishOntoOpenSidePullRequest publishes P1 without merge into a Side
// Pull Request, then replans P2 and publishes it onto that open Side Pull
// Request, after arrange, and runs past the poll interval. It returns the
// Run, the Work Item's reader, the Side Pull Request, and the Developer
// App's pushes onto its branch before P2.
func publishOntoOpenSidePullRequest(t *testing.T, target readableTarget, arrange func(*scenario.Run, fakegithub.User)) (*scenario.Run, workItemReader, fakegithub.ProjectedPullRequest, []string) {
	t.Helper()
	run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	publishCommand(run, maintainer)
	side := wantSidePulls(t, run, 1)[0]
	pushed := sidePushes(run)

	advanceDefaultBranch(run, maintainer, "redesign-two")
	run.Script(planner, planned(milestonePlanTwo))
	omnigrexCommand(run, maintainer, workItem, "replan")
	arrange(run, maintainer)
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	publishCommand(run, maintainer)
	run.AdvanceClock(publishWait)
	run.Step()
	settle(run)
	return run, read, side, pushed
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
