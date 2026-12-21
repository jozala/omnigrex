package configurabletarget_test

// M7 slice S3 (M7-Q78, Q12, Q25): the closure of an Issue that a merge
// Stage's poll defers ends the Work Item even when that poll never runs,
// because a Human Handoff ended the merge activation first. The Issue is
// read again for that, unless the poll itself handed off, and an Issue
// that is gone by then fails the read for good at once.

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

const (
	// approvalComment is the comment that the approved outcome of
	// commentingApprovalWorkflow posts.
	approvalComment = "Approved for the merge."

	// issuePath is the REST path of the Work Item's Issue.
	issuePath = "/repos/acme/widgets/issues/1"

	// applyIssueState is the kind of the effect that reads the Issue again
	// after a Human Handoff ended the merge Stage before its poll.
	applyIssueState = "apply_issue_state"
)

// commentingApprovalWorkflow is mergeWorkflow whose approved outcome
// comments before it starts the merge Stage.
var commentingApprovalWorkflow = strings.Replace(mergeWorkflow,
	"          - omnigrex_event: review.approved\n",
	"          - github_comment: "+approvalComment+"\n          - omnigrex_event: review.approved\n", 1)

// failingIssueReads fails every read of the Issue with status while it is
// on, after it skipped the number of reads it was turned on with.
type failingIssueReads struct {
	run    *scenario.Run
	status int
	on     atomic.Bool
	skip   atomic.Int32
}

// failIssueReads hooks the reads of the Issue on run, initially off.
func failIssueReads(run *scenario.Run, status int) *failingIssueReads {
	reads := &failingIssueReads{run: run, status: status}
	reads.hook()
	return reads
}

func (reads *failingIssueReads) hook() {
	reads.run.GitHub().BeforeCall(http.MethodGet, issuePath, func() {
		if reads.on.Load() && reads.skip.Add(-1) < 0 {
			reads.run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuePath, Status: reads.status, Times: 1})
		}
		reads.hook()
	})
}

// start fails the reads after the next skip ones.
func (reads *failingIssueReads) start(skip int32) {
	reads.skip.Store(skip)
	reads.on.Store(true)
}

func (reads *failingIssueReads) stop() { reads.on.Store(false) }

// handOffBeforeThePoll runs commentingApprovalWorkflow until the comment of
// approved fails while the merge Stage polls an unknown mergeability, then
// closes the Issue while the merge Stage polls, so the closure waits for
// that poll; the comment's last try, due by then, fails for good in the
// drain that takes the closure in, which runs the effects before the poll,
// and its Human Handoff ends the merge activation. The clock passes the
// merge Stage's deadline before the closure without a poll, so only the
// comment's failure ends the merge activation. beforeLastTry, if any, runs
// right before that last try reaches GitHub.
func handOffBeforeThePoll(t *testing.T, target readableTarget, beforeLastTry func(run *scenario.Run)) (*scenario.Run, workItemReader) {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, workflowFile(commentingApprovalWorkflow))
	run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: issuePath + "/comments", Body: approvalComment, Status: http.StatusBadGateway, Times: -1,
	})
	scriptProposal(run)
	approveWith(run, setMergeability(run, "unknown"))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	// The comment's second to seventh tries fail, the last 63 minutes
	// after the first.
	for retry := range 6 {
		run.AdvanceClock(time.Minute << retry)
		run.Step()
	}
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive || len(activationsOf(item.Attempts[0], "merge")) != 1 {
		t.Fatalf("Attempts = %s before the closure, want the Attempt ACTIVE, its merge Stage polling", described(item.Attempts))
	}
	if beforeLastTry != nil {
		run.GitHub().BeforeCall(http.MethodPost, issuePath+"/comments", func() { beforeLastTry(run) })
	}
	// The comment's eighth and last try is due 127 minutes after the
	// first.
	run.AdvanceClock(time.Minute << 6)
	if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
		t.Fatal(err)
	}
	run.Step()
	return run, read
}

// appliedIssueStates are the effects of item that read its Issue again
// after a Human Handoff.
func appliedIssueStates(item repository.WorkItem) []repository.Effect {
	return slices.DeleteFunc(slices.Clone(item.Effects), func(effect repository.Effect) bool { return effect.Kind != applyIssueState })
}

// The closure still ends the Work Item after the Handoff ended the merge
// Stage before its poll.
func TestADeferredClosureEndsTheWorkItemWhenAHandoffEndsTheMergeFirst(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read := handOffBeforeThePoll(t, target, nil)
		settle(run)

		item := mustRead(t, read)
		wantHandoff(t, item, repository.HandoffEffectFailed)
		if !item.Closed {
			t.Error("Work Item is open, want the closure that waited for the merge Stage's poll to end it after the Handoff ended that Stage")
		}
		wantNotMerged(t, run)
	})
}

// An Issue that is gone when the Issue is read again after the Handoff,
// which GitHub answers with 404, fails that read for good at once instead
// of holding the effect queue through its retries. The Work Item stays
// open in Human Handoff.
func TestAGoneIssueFailsTheReadAfterTheHandoffAtOnce(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		_, read := handOffBeforeThePoll(t, target, func(run *scenario.Run) { failIssueReads(run, http.StatusNotFound).start(0) })

		item := mustRead(t, read)
		wantHandoff(t, item, repository.HandoffEffectFailed)
		if effects := appliedIssueStates(item); len(effects) != 1 || effects[0].State != repository.EffectFailed || effects[0].Tries != 1 {
			t.Errorf("%s effects = %+v, want one FAILED after its first try", applyIssueState, effects)
		}
		if item.Closed {
			t.Error("Work Item is closed, want it open: its Issue could not be read again")
		}
	})
}

// The merge Stage's poll reads the Issue, so when its reads of the Issue
// fail until the deadline after a closure waited for it, its own
// MERGE_TIMED_OUT Handoff queues no read of the Issue again: the closure
// ends nothing, as decision 0099 records, also after GitHub recovers.
func TestAMergeTimedOutOnIssueReadsReadsTheIssueNoMore(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		reads := failIssueReads(run, http.StatusBadGateway)
		// The closure's own read of the Issue succeeds, so the closure
		// waits for the merge Stage's poll, whose reads then fail.
		reads.start(1)
		if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		run.Step()
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}
		wantHandoff(t, mustRead(t, read), repository.HandoffMergeTimedOut)
		reads.stop()
		settle(run)

		item := mustRead(t, read)
		if item.Closed {
			t.Error("Work Item is closed, want it open in Human Handoff after the poll's own MERGE_TIMED_OUT")
		}
		if effects := appliedIssueStates(item); len(effects) != 0 {
			t.Errorf("%s effects = %+v, want none after the poll's own Handoff", applyIssueState, effects)
		}
	})
}
