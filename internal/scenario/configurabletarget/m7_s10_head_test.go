package configurabletarget_test

// M7 slice S10 (plan section 3.14; M7-Q66, Q76): which head a github_checks
// Stage on the default branch evaluates and what its timeout reports,
// beyond the scenarios of m7_s10_test.go.
//
//   - The Stage evaluates the default branch's head as it was when its
//     activation started, also when its first read of the head failed and
//     two commits landed before the read was retried
//     (TestDefaultBranchChecksKeepTheHeadAtTheStartAfterAFailedRead), when
//     the read of the branch's activity failed
//     (TestDefaultBranchChecksRetryAFailedActivityRead), and while the
//     activity lags behind the branch
//     (TestDefaultBranchChecksWaitForTheActivityToCatchUp) (M7-Q66).
//   - With no activity at all, the Stage takes a head committed before its
//     start (TestDefaultBranchChecksTakeAHeadCommittedBeforeTheStartWithoutActivity)
//     and waits for the activity of a head committed after it
//     (TestDefaultBranchChecksWaitForTheActivityOfAHeadCommittedAfterTheStart).
//   - A timeout keeps the checks that already failed: the summary of
//     timed_out names the failed and the unfinished checks
//     (TestDefaultBranchTimeoutNamesFailedAndUnfinishedChecks; M7-Q66, Q76).
//   - A resume of such a Stage starts an Attempt without a Change Proposal,
//     whose Stage evaluates the default branch's head when the resumed
//     activation starts (TestResumedDefaultBranchChecksEvaluateTheHeadAtTheResume).
//   - A queued request of such a Stage keeps no revision, so a moved Change
//     Proposal head never drops it
//     (TestAQueuedDefaultBranchChecksSurviveAMovedChangeProposalHead).
//   - An outcome of such a Stage that dequeues checks a queued request
//     against the live Change Proposal head that the coordinator reads
//     (TestADefaultBranchOutcomeDropsAStaleQueuedRequest), again on a save
//     retry (TestADefaultBranchOutcomeReadsTheLiveHeadAgainAfterAStaleSave),
//     and checks none, with a warning, when that read fails
//     (TestAnUnreadableHeadAfterADefaultBranchOutcomeChecksNoQueuedRequest)
//     (Q15).

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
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

// startWithFailedHeadRead starts main_checks on target, whose first poll,
// in the Step that starts it, cannot read the default branch's head.
func startWithFailedHeadRead(t *testing.T, target readableTarget) defaultBranchRun {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, map[string]string{".omnigrex/workflows/x.yaml": defaultBranchChecksWorkflow, ".omnigrex/team/planner.md": plannerProfile})
	run.Script(baseline.Developer, scriptedagent.Finish("resolved", "Every part of the Issue has merged."))
	run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The default branch delivers the Issue.", "## Status\n\nDelivered and accepted."))
	head := run.GitHub().DefaultBranchHead()
	// delivery's Turn reads the Issue's comments last before its outcome
	// starts main_checks, whose first poll then reads the default branch's
	// head.
	var hits func() int
	run.GitHub().BeforeCall(http.MethodGet, "/repos/acme/widgets/issues/1/comments", func() {
		hits = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/commits/main", Status: http.StatusBadGateway, Times: 1})
	})
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	defaultBranch := defaultBranchRun{Run: run, maintainer: maintainer, read: read, head: head}
	if hits == nil || hits() != 1 {
		t.Fatal("the first poll of main_checks read the default branch's head, want the read to fail")
	}
	defaultBranch.wantUnpinned(t, "after its first read of the head failed")
	return defaultBranch
}

// wantUnpinned checks that main_checks still waits without a head to
// evaluate.
func (run defaultBranchRun) wantUnpinned(t *testing.T, while string) {
	t.Helper()
	run.wantWaiting(t, while)
	checks := activationsOf(mustRead(t, run.read).Attempts[0], "main_checks")
	if checks[0].Checks == nil || checks[0].Checks.Head != "" {
		t.Fatalf("main_checks activation %s = %+v, want it without a head yet", while, checks[0])
	}
}

// landLater lands a commit on the default branch 5s after main_checks
// started, whose checks fail, while the checks of the head at the start
// pass, and returns it.
func (run defaultBranchRun) landLater() string {
	run.AdvanceClock(5 * time.Second)
	later := run.CommitDefaultBranch(run.maintainer, map[string]string{"docs/later.md": "A change that landed after main_checks started.\n"})
	run.SetCheckSuite(later, "CI", "completed", "failure")
	run.SetCheckRun(later, "check", "completed", "failure")
	run.SetCheckSuite(run.head, "CI", "completed", "success")
	run.SetCheckRun(run.head, "check", "completed", "success")
	return later
}

// wantHeadAtStart checks that main_checks passed on the head at its start
// and started acceptance, never evaluating later.
func (run defaultBranchRun) wantHeadAtStart(t *testing.T, later string) {
	t.Helper()
	run.wantAcceptance(t, "main.passed", "passed", nil, []string{later})
	if checks := activationsOf(mustRead(t, run.read).Attempts[0], "main_checks"); checks[0].Checks.Head != run.head {
		t.Errorf("main_checks evaluated %s, want the head %s at its start, not %s", checks[0].Checks.Head, run.head, later)
	}
}

// The first poll of main_checks cannot read the default branch's head, and
// two commits land on the default branch before the next poll. The retried
// read still evaluates the head as it was when main_checks started, whose
// checks pass, and neither newer one, whose checks fail (M7-Q66).
func TestDefaultBranchChecksKeepTheHeadAtTheStartAfterAFailedRead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startWithFailedHeadRead(t, target)
		later := run.landLater()
		run.AdvanceClock(5 * time.Second)
		latest := run.CommitDefaultBranch(run.maintainer, map[string]string{"docs/latest.md": "Another change that landed after main_checks started.\n"})
		run.SetCheckSuite(latest, "CI", "completed", "failure")
		run.SetCheckRun(latest, "check", "completed", "failure")
		run.poll()

		run.wantHeadAtStart(t, later)
		run.wantHeadAtStart(t, latest)
	})
}

// After a commit landed, the read of the default branch's activity, which
// tells its head at the start of main_checks, fails once: the poll pins no
// head, not even the current one, and the next poll evaluates the head at
// the start (M7-Q66).
func TestDefaultBranchChecksRetryAFailedActivityRead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startWithFailedHeadRead(t, target)
		later := run.landLater()
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/activity", Status: http.StatusBadGateway, Times: 1})
		run.poll()
		if hits() != 1 {
			t.Fatalf("activity read faults = %d, want the poll to read the activity once", hits())
		}
		run.wantUnpinned(t, "after its read of the activity failed")
		run.poll()

		run.wantHeadAtStart(t, later)
	})
}

// GitHub's activity has not recorded the commit that landed after main_checks
// started, so it does not lead to the default branch's current head: the
// poll pins no head, not even the current one, and once the activity shows
// the commit, the next poll evaluates the head at the start (M7-Q66).
func TestDefaultBranchChecksWaitForTheActivityToCatchUp(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startWithFailedHeadRead(t, target)
		release := run.GitHub().DelayActivity()
		later := run.landLater()
		run.poll()
		run.wantUnpinned(t, "while the activity lags behind the default branch")
		release()
		run.poll()

		run.wantHeadAtStart(t, later)
	})
}

// GitHub's activity records no change of the default branch, and its head
// was committed before main_checks started: the poll takes that head,
// whose checks pass (M7-Q66).
func TestDefaultBranchChecksTakeAHeadCommittedBeforeTheStartWithoutActivity(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startWithFailedHeadRead(t, target)
		run.GitHub().WithholdActivity()
		run.SetCheckSuite(run.head, "CI", "completed", "success")
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.poll()

		run.wantAcceptance(t, "main.passed", "passed", nil, nil)
		if checks := activationsOf(mustRead(t, run.read).Attempts[0], "main_checks"); checks[0].Checks.Head != run.head {
			t.Errorf("main_checks evaluated %s, want the head %s committed before its start", checks[0].Checks.Head, run.head)
		}
	})
}

// GitHub's activity records no change of the default branch, whose head
// was committed after main_checks started: the poll pins no head, not even
// the current one, and once the activity records the push, the next poll
// evaluates the head at the start (M7-Q66).
func TestDefaultBranchChecksWaitForTheActivityOfAHeadCommittedAfterTheStart(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startWithFailedHeadRead(t, target)
		release := run.GitHub().WithholdActivity()
		later := run.landLater()
		run.poll()
		run.wantUnpinned(t, "while the activity records nothing and the head was committed after the start")
		release()
		run.poll()

		run.wantHeadAtStart(t, later)
	})
}

// A check run fails while another stays in progress past the deadline:
// main_checks decides timed_out, whose summary in acceptance's event input
// names both the failed and the unfinished check, so the Planner can
// report both as gaps (M7-Q66, Q76).
func TestDefaultBranchTimeoutNamesFailedAndUnfinishedChecks(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run := startDefaultBranchChecks(t, target, defaultBranchChecksWorkflow)
		run.SetCheckRun(run.head, "check", "completed", "success")
		run.SetCheckRun(run.head, "deploy-smoke", "completed", "failure")
		run.SetCheckRun(run.head, "deploy-smoke-microsandbox", "in_progress", "")
		run.SetCheckSuite(run.head, "CI", "in_progress", "")
		run.AdvanceClock(4*time.Hour + baseline.CIPollInterval)
		run.Step()

		run.wantAcceptance(t, "main.timed_out", "timed_out", []string{"Check run deploy-smoke #", ": failure.", "Unfinished: deploy-smoke-microsandbox (check run, in_progress)"},
			[]string{"Check run check #"})
	})
}

// resumedDefaultBranchWorkflow has main_checks without a timed_out outcome,
// so its deadline hands the Attempt off, and a resume restarts it.
const resumedDefaultBranchWorkflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  delivery:
    profile: developer
    instructions: Deliver the Issue and declare resolved once every part of it has merged.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      resolved:
        kind: done
        actions:
          - omnigrex_event: work.resolved
  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 10m
    triggers:
      - omnigrex_event: work.resolved
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

// main_checks times out without a timed_out outcome, which hands the
// Attempt off with cause CHECKS_TIMED_OUT, naming the head and the
// unfinished check. Adding omnigrex:run to the Issue, which has no Change
// Proposal, resumes it: a new Attempt restarts main_checks, which evaluates
// the default branch's head when the resumed activation starts, a commit
// that landed after the handoff, and passes.
func TestResumedDefaultBranchChecksEvaluateTheHeadAtTheResume(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(resumedDefaultBranchWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish("resolved", "Every part of the Issue has merged."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		head := run.GitHub().DefaultBranchHead()
		run.SetCheckSuite(head, "Deploy", "in_progress", "")
		run.SetCheckRun(head, "deploy-smoke", "in_progress", "")
		run.AdvanceClock(10*time.Minute + baseline.CIPollInterval)
		run.Step()

		first := mustRead(t, read).Attempts[0]
		handoff := first.Handoff
		if first.State != repository.AttemptHumanHandoff || handoff == nil || handoff.Cause != repository.HandoffChecksTimedOut {
			t.Fatalf("Attempt = %+v, want Human Handoff with cause CHECKS_TIMED_OUT", first)
		}
		if !strings.Contains(handoff.Detail, head) || !strings.Contains(handoff.Detail, "deploy-smoke") {
			t.Errorf("handoff detail = %q, want it to name the head %s and the unfinished deploy-smoke", handoff.Detail, head)
		}

		run.AdvanceClock(time.Minute)
		resumed := run.CommitDefaultBranch(maintainer, map[string]string{"docs/fix.md": "The deployment fix.\n"})
		run.AddLabel(maintainer, issue, "omnigrex:run")
		run.Step()
		item := mustRead(t, read)
		if len(item.Attempts) != 2 {
			t.Fatalf("Attempts = %d, want the resume to start a second one without a Change Proposal", len(item.Attempts))
		}
		checks := activationsOf(item.Attempts[1], "main_checks")
		if len(checks) != 1 || checks[0].Checks == nil || checks[0].Checks.Head != resumed {
			t.Fatalf("resumed main_checks activations = %+v, want one evaluating the default branch's head %s at the resume", checks, resumed)
		}
		run.SetCheckSuite(resumed, "Deploy", "completed", "success")
		run.SetCheckRun(resumed, "deploy-smoke", "completed", "success")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()

		attempt := mustRead(t, read).Attempts[1]
		checks = activationsOf(attempt, "main_checks")
		if attempt.State != repository.AttemptCompleted || len(checks) != 1 || checks[0].Outcome != "passed" {
			t.Errorf("resumed Attempt = %s with main_checks %+v, want it COMPLETED by passed", attempt.State, checks)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"delivery"}) {
			t.Errorf("admitted Stages = %q, want only delivery's Turn", stages)
		}
	})
}

// queuedDefaultBranchWorkflow publishes a Change Proposal whose published
// outcome, which verifies its head, starts both ci, a github_checks Stage
// on the Change Proposal, and main_checks, a github_checks Stage on the
// default branch, which waits in the queue behind ci.
const queuedDefaultBranchWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
          - omnigrex_event: main.requested
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        ends_attempt: false
      failed:
        ends_attempt: true
  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 1h
    triggers:
      - omnigrex_event: main.requested
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

// main_checks waits in the queue behind ci while a maintainer pushes to the
// Change Proposal, so its head moves past the head the published outcome
// verified. main_checks evaluates no Change Proposal head, so the moved
// head does not drop it as stale: once ci passes, it starts, evaluates the
// default branch's head, and passes (M7-Q66).
func TestAQueuedDefaultBranchChecksSurviveAMovedChangeProposalHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(queuedDefaultBranchWorkflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		attempt := mustRead(t, read).Attempts[0]
		if checks := activationsOf(attempt, "main_checks"); len(checks) != 1 || checks[0].State != repository.ActivationPending {
			t.Fatalf("main_checks activations = %+v, want one waiting in the queue behind ci", checks)
		}

		moved := run.PushBranch(maintainer, "omnigrex/issue-1", map[string]string{"greeting.txt": "Hello, and a maintainer's welcome!\n"})
		run.SetCheckRun(moved, "ci", "completed", "success")
		head := run.GitHub().DefaultBranchHead()
		run.SetCheckSuite(head, "CI", "completed", "success")
		run.SetCheckRun(head, "check", "completed", "success")
		for range 3 {
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()
		}

		attempt = mustRead(t, read).Attempts[0]
		ci, checks := activationsOf(attempt, "ci"), activationsOf(attempt, "main_checks")
		if len(ci) != 1 || ci[0].Outcome != "passed" || ci[0].Checks.Head != moved {
			t.Fatalf("ci activations = %+v, want one that passed on the moved head %s", ci, moved)
		}
		if len(checks) != 1 || checks[0].Dropped != "" || checks[0].Outcome != "passed" || checks[0].Checks.Head != head || attempt.State != repository.AttemptCompleted {
			t.Errorf("main_checks activations = %+v in Attempt %s, want one that passed on the default branch's head %s and completed the Attempt, not dropped as stale", checks, attempt.State, head)
		}
	})
}

// reviewAfterDefaultBranchWorkflow publishes a Change Proposal whose
// published outcome starts main_checks, a github_checks Stage on the
// default branch whose passed outcome does not end the Attempt, and queues
// review behind it at the head the outcome verified.
const reviewAfterDefaultBranchWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: main.requested
          - omnigrex_event: review.requested
  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 1h
    triggers:
      - omnigrex_event: main.requested
    outcomes:
      passed:
        ends_attempt: false
      failed:
        ends_attempt: true
  review:
    profile: reviewer
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [issue, change_proposal]
    triggers:
      - omnigrex_event: review.requested
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
        ends_attempt: true
`

// queueReviewBehindDefaultBranchChecks queues review behind main_checks at
// the head that the published outcome verified, runs prepare, and lets
// main_checks pass. It returns the Attempt then.
func queueReviewBehindDefaultBranchChecks(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader, prepare func()) repository.Attempt {
	t.Helper()
	scriptProposal(run)
	scriptApproval(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	attempt := mustRead(t, read).Attempts[0]
	review := activationsOf(attempt, "review")
	if len(review) != 1 || review[0].State != repository.ActivationPending || review[0].Revision == "" {
		t.Fatalf("review activations = %+v, want one queued at the published head", review)
	}

	head := run.GitHub().DefaultBranchHead()
	run.SetCheckSuite(head, "CI", "completed", "success")
	run.SetCheckRun(head, "check", "completed", "success")
	prepare()
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()

	attempt = mustRead(t, read).Attempts[0]
	if checks := activationsOf(attempt, "main_checks"); len(checks) != 1 || checks[0].Outcome != "passed" {
		t.Fatalf("main_checks activations = %+v, want one that passed", checks)
	}
	return attempt
}

// pushToTheChangeProposal pushes a maintainer's commit to the Change
// Proposal and returns the new head.
func pushToTheChangeProposal(run *scenario.Run, maintainer fakegithub.User) string {
	return run.PushBranch(maintainer, "omnigrex/issue-1", map[string]string{"greeting.txt": "Hello, and a maintainer's welcome!\n"})
}

// review waits in the queue behind main_checks at the head that the
// published outcome verified, and a maintainer pushes to the Change
// Proposal. When main_checks passes, which evaluates no Change Proposal
// head, the coordinator reads the live Change Proposal head for the
// dequeue, so the stale review request ends dropped as STALE_REVISION
// without running, as after any other outcome (Q15).
func TestADefaultBranchOutcomeDropsAStaleQueuedRequest(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(reviewAfterDefaultBranchWorkflow))
		attempt := queueReviewBehindDefaultBranchChecks(t, run, maintainer, issue, read, func() { pushToTheChangeProposal(run, maintainer) })
		if review := activationsOf(attempt, "review"); len(review) != 1 || review[0].Dropped != repository.DropStaleRevision {
			t.Errorf("review activations = %+v, want the request dropped as STALE_REVISION", review)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want only development: the stale review never runs", stages)
		}
		if attempt.State == repository.AttemptHumanHandoff {
			t.Errorf("Attempt = %+v, want no Human Handoff from a review of a stale head", attempt)
		}
	})
}

// A read of the Change Proposal head that fails after a default-branch
// outcome checks no queued request, as a poll that could not read the Pull
// Request does: review starts at its revision, and the coordinator logs
// the failed read.
func TestAnUnreadableHeadAfterADefaultBranchOutcomeChecksNoQueuedRequest(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewAfterDefaultBranchWorkflow))
	var hits func() int
	attempt := queueReviewBehindDefaultBranchChecks(t, run, maintainer, issue, composed.items.read, func() {
		pushToTheChangeProposal(run, maintainer)
		hits = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: 1})
	})
	if hits() != 1 {
		t.Fatalf("the injected failure of the Change Proposal read was hit %d times, want once", hits())
	}
	review := activationsOf(attempt, "review")
	if len(review) != 1 || review[0].Dropped != "" {
		t.Errorf("review activations = %+v, want the request started, unchecked", review)
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
		t.Errorf("admitted Stages = %q, want development, then review", stages)
	}
	checks := activationsOf(attempt, "main_checks")
	logged.mutex.Lock()
	lines := slices.DeleteFunc(strings.Split(logged.buffer.String(), "\n"), func(line string) bool {
		return !strings.Contains(line, "the coordinator could not read the Change Proposal head for the queue after an evaluated outcome")
	})
	logged.mutex.Unlock()
	if len(lines) != 1 {
		t.Fatalf("failed head read warnings = %q, want one", lines)
	}
	for _, want := range []string{"level=WARN", "work_item=" + mustRead(t, composed.items.read).ID, "activation=" + checks[0].ID, "stage=main_checks", "error="} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("the failed head read warning %q lacks %q", lines[0], want)
		}
	}
}

// pushRacingWorkItems lets race act once, just before the coordinator
// saves the outcome of main_checks, so that save is stale when race
// changes the Work Item, and counts the stale saves.
type pushRacingWorkItems struct {
	repository.WorkItems
	mutex sync.Mutex
	race  func(ctx context.Context)
	raced bool
	stale int
}

func (items *pushRacingWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	race := items.race
	if race != nil && !items.raced && decidesMainChecks(ctx, items.WorkItems, item) {
		items.raced = true
	} else {
		race = nil
	}
	items.mutex.Unlock()
	if race != nil {
		race(ctx)
	}
	saved, err := items.WorkItems.Save(ctx, item)
	if errors.Is(err, repository.ErrStale) {
		items.mutex.Lock()
		items.stale++
		items.mutex.Unlock()
	}
	return saved, err
}

// decidesMainChecks reports whether item records an outcome of main_checks
// that the stored Work Item lacks.
func decidesMainChecks(ctx context.Context, items repository.WorkItems, item repository.WorkItem) bool {
	decided := func(item repository.WorkItem) bool {
		attempt, active := item.ActiveAttempt()
		return active && slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
			return activation.Stage == "main_checks" && activation.Outcome != ""
		})
	}
	stored, err := items.Get(ctx, item.ID)
	return err == nil && decided(item) && !decided(stored)
}

// reviewOnPushAfterDefaultBranchWorkflow also requests review on a
// maintainer's push to the Change Proposal.
var reviewOnPushAfterDefaultBranchWorkflow = strings.Replace(reviewAfterDefaultBranchWorkflow,
	"    triggers:\n      - omnigrex_event: review.requested\n", "    triggers:\n      - omnigrex_event: review.requested\n      - github_push: change_proposal\n", 1)

// Just before the coordinator saves the passed outcome of main_checks, a
// maintainer pushes to the Change Proposal, and the intake of the push
// queues a newer review request at the pushed head, which replaces the
// queued one, so the save is stale. The retry reads the Change Proposal
// head again, so the request at the live head is not dropped and review
// runs (Q15, M7-Q66).
func TestADefaultBranchOutcomeReadsTheLiveHeadAgainAfterAStaleSave(t *testing.T) {
	t.Parallel()
	if reviewOnPushAfterDefaultBranchWorkflow == reviewAfterDefaultBranchWorkflow {
		t.Fatal("the Workflow has no review trigger to extend")
	}
	racing := &pushRacingWorkItems{}
	composed := &composition{repositories: repositorymemory.New()}
	racing.WorkItems = composed.repositories.WorkItems
	composed.repositories.WorkItems = racing
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewOnPushAfterDefaultBranchWorkflow))
	var moved string
	attempt := queueReviewBehindDefaultBranchChecks(t, run, maintainer, issue, composed.items.read, func() {
		racing.mutex.Lock()
		defer racing.mutex.Unlock()
		racing.race = func(ctx context.Context) {
			moved = pushToTheChangeProposal(run, maintainer)
			if err := run.StepOthers(ctx); err != nil {
				t.Errorf("take the push in while main_checks' outcome is saved: %v", err)
			}
		}
	})
	racing.mutex.Lock()
	raced, stale := racing.raced, racing.stale
	racing.mutex.Unlock()
	if !raced || stale == 0 {
		t.Fatalf("raced = %t with %d stale saves, want the save of main_checks' outcome made stale", raced, stale)
	}
	review := activationsOf(attempt, "review")
	if len(review) != 2 || review[0].Dropped != repository.DropSuperseded || review[1].Dropped != "" || review[1].Revision != moved {
		t.Errorf("review activations = %+v, want the first request superseded by one at the live head %s, which started", review, moved)
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
		t.Errorf("admitted Stages = %q, want development, then review", stages)
	}
}
