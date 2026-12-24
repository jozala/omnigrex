package configurabletarget_test

// M7 slice S5 (M7-Q25; design section 3.7): the Issue that the merged
// Change Proposal closes. GitHub closes the Issue that the Pull Request's
// body references when the merge lands on the default branch, and the
// closure must not cancel the Attempt whose merged outcome is still
// running its actions, however the closure and the merge's poll
// interleave. A human closure of the Issue while the merge Stage polls an
// unmerged Change Proposal still cancels the Attempt (Q12).

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// branchRefPath is the REST path of the Change Proposal's head branch.
const branchRefPath = "/repos/acme/widgets/git/refs/heads/" + branch

// wantIssueClosed checks that the Work Item's Issue is closed on GitHub.
func wantIssueClosed(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == workItem && issue.State != "closed" {
			t.Errorf("Issue #%d is %s, want it closed by the merge of the Change Proposal that references it", workItem, issue.State)
		}
	}
}

// wantMergedOnce checks that the Change Proposal was merged once, at
// approved, that its head branch is gone, and that the Work Item's one
// Attempt COMPLETED with one merged outcome.
func wantMergedOnce(t *testing.T, run *scenario.Run, read workItemReader, approved string) {
	t.Helper()
	wantMergedAt(t, run, approved)
	if got := merges(run); len(got) != 1 {
		t.Errorf("merge calls = %+v, want exactly one", got)
	}
	attempt := wantCompleted(t, run, read)
	if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
		t.Errorf("merge outcomes = %q, want one merged", outcomes)
	}
	wantIssueClosed(t, run)
}

// mergedComment is the comment that the merged outcome of
// commentingMergeWorkflow and lingeringMergeWorkflow posts.
const mergedComment = "Merged the Change Proposal."

var (
	// commentingMergeWorkflow is mergeWorkflow, an on_cancel hook beside,
	// whose merged outcome also comments before it completes the Attempt.
	commentingMergeWorkflow = strings.Replace(strings.Replace(mergeWorkflow,
		"      merged:\n        ends_attempt: true\n",
		"      merged:\n        ends_attempt: true\n        actions:\n          - github_comment: "+mergedComment+"\n", 1),
		"version: 1\n", "version: 1\non_cancel:\n  - github_comment: "+cancelComment+"\n", 1)

	// lingeringMergeWorkflow is commentingMergeWorkflow whose merged outcome
	// comments and does not end the Attempt.
	lingeringMergeWorkflow = strings.Replace(commentingMergeWorkflow,
		"      merged:\n        ends_attempt: true\n", "      merged:\n", 1)
)

// The merge closes the Issue, whose closure the coordinator takes in while
// the poll that merged still deletes the head branch: the closure makes
// the merge Stage poll again at once, and that poll records the merged
// outcome, whose comment still posts, and ends the Work Item, instead of
// cancelling the Attempt with merged lost. A merged outcome that ends the
// Attempt completes it; one that does not lets the closure cancel the
// Attempt after its actions, with the on_cancel hook. The poll that merged
// first records nothing.
func TestMergeStageKeepsMergedWhenTheMergeClosesTheIssueDuringBranchDeletion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		workflow  string
		state     repository.AttemptState
		cancelled bool
	}{
		"merged ends the Attempt":         {commentingMergeWorkflow, repository.AttemptCompleted, false},
		"merged does not end the Attempt": {lingeringMergeWorkflow, repository.AttemptCancelled, true},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, workflowFile(tc.workflow))
				var during repository.WorkItem
				var hookErr error
				run.GitHub().BeforeCall(http.MethodDelete, branchRefPath, func() {
					if hookErr = run.StepOthers(t.Context()); hookErr == nil {
						during, hookErr = read(t.Context())
					}
				})
				scriptProposal(run)
				approved := approveWith(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)

				if hookErr != nil {
					t.Fatal(hookErr)
				}
				if !during.Closed || len(during.Attempts) != 1 || during.Attempts[0].State != tc.state {
					t.Errorf("Work Item while the poll deleted the head branch: closed %t, Attempts %s; want it closed with its Attempt %s", during.Closed, described(during.Attempts), tc.state)
				}
				wantMergedAt(t, run, *approved)
				if got := merges(run); len(got) != 1 {
					t.Errorf("merge calls = %+v, want exactly one", got)
				}
				item := mustRead(t, read)
				if len(item.Attempts) != 1 || item.Attempts[0].State != tc.state {
					t.Fatalf("Attempts = %s, want the one Attempt %s", described(item.Attempts), tc.state)
				}
				if outcomes := outcomesOf(item.Attempts[0], "merge"); !slices.Equal(outcomes, []string{"merged"}) {
					t.Errorf("merge outcomes = %q, want one merged", outcomes)
				}
				bodies := omnigrexCommentBodies(t, run)
				if !slices.ContainsFunc(bodies, func(body string) bool { return strings.Contains(body, mergedComment) }) {
					t.Errorf("Omnigrex comments = %q, want the comment of merged", bodies)
				}
				if cancelled := slices.ContainsFunc(bodies, func(body string) bool { return strings.Contains(body, cancelComment) }); cancelled != tc.cancelled {
					t.Errorf("Omnigrex comments = %q, want the on_cancel comment: %t", bodies, tc.cancelled)
				}
				wantIssueClosed(t, run)
			})
		})
	}
}

// The merge's closure of the Issue that arrives after the merge Stage
// recorded merged, while the comment of merged still waits for a retry, ends
// nothing: the Attempt that merged ends is COMPLETED, the comment still posts,
// and the Work Item is closed after it (UI-Q30).
func TestMergeStageCompletesWhenTheIssueClosesWhileMergedStillComments(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(commentingMergeWorkflow))
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Body: mergedComment, Status: http.StatusBadGateway, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		item := mustRead(t, read)
		if hits() != 1 || item.Closed || len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("after the failed comment (%d tries): closed %t, Attempts %s; want it open with its Attempt COMPLETED", hits(), item.Closed, described(item.Attempts))
		}
		settle(run)
		wantMergedOnce(t, run, read, *approved)
		if bodies := omnigrexCommentBodies(t, run); !slices.ContainsFunc(bodies, func(body string) bool { return strings.Contains(body, mergedComment) }) {
			t.Errorf("Omnigrex comments = %q, want the comment of merged", bodies)
		}
		if item := mustRead(t, read); !item.Closed {
			t.Error("Work Item is open after the comment of merged, want it closed")
		}
	})
}

// A merge whose response GitHub lost after it merged leaves the merge Stage
// polling; the Issue's closure, which the merge caused, finds the Change
// Proposal merged at the approved head, deletes its head branch, and
// records merged without merging again.
func TestMergeStageCompletesAMergeWhoseResponseWasLost(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantMergedOnce(t, run, read, *approved)
		if _, found := run.GitHub().Branch(branch); found {
			t.Errorf("head branch %s is kept, want it deleted", branch)
		}
		if item := mustRead(t, read); !item.Closed {
			t.Errorf("Work Item is open, want it closed with its Issue")
		}
	})
}

// A human who closes the Issue while the merge Stage polls a Change
// Proposal that is not merged cancels the Attempt: nothing is merged, and
// the head branch stays.
func TestMergeStageIsCancelledWhenAHumanClosesTheIssue(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		run.Step()
		if err := run.GitHub().SetMergeability(pullRequest, "clean"); err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptCancelled {
			t.Errorf("Attempts = %s, want the one Attempt CANCELLED by the human closure", described(attempts))
		}
		wantNotMerged(t, run)
	})
}

// A merge whose response GitHub lost, on a Pull Request whose merge closes
// no Issue, is found by the next poll, which the merge's own event makes due
// (UI-Q30): it finds the Change Proposal merged at the approved head, deletes
// its head branch, and decides merged without merging again. Omnigrex then
// closes the Work Item and its Issue.
func TestMergeStageCompletesALostMergeWhoseIssueStaysOpen(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().KeepReferencedIssuesOpen()
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantMergedAt(t, run, *approved)
		if got := merges(run); len(got) != 1 {
			t.Errorf("merge calls = %+v, want exactly one", got)
		}
		attempt := wantCompleted(t, run, read)
		merge := activationsOf(attempt, "merge")
		if len(merge) != 1 || merge[0].Outcome != "merged" || !strings.Contains(merge[0].OutcomeSummary, "was merged at") {
			t.Errorf("merge activations = %+v, want merged with a summary that does not claim the merge method", merge)
		}
		if item := mustRead(t, read); !item.Closed || issueState(run) != "closed" {
			t.Errorf("Work Item closed %t, Issue %s, want both closed", item.Closed, issueState(run))
		}
	})
}

// The same for a Workflow with close_on_merge: false: the merge's event does
// nothing, so the scheduled poll alone finds the merge at the approved head. The
// Work Item and its Issue stay open.
func TestMergeStageFindsALostMergeWithItsNextPoll(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(keptOpen(mergeWorkflow)))
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s after the lost response, want the Attempt ACTIVE until the next poll", described(attempts))
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantMergedAt(t, run, *approved)
		if got := merges(run); len(got) != 1 {
			t.Errorf("merge calls = %+v, want exactly one", got)
		}
		attempt := wantCompleted(t, run, read)
		merge := activationsOf(attempt, "merge")
		if len(merge) != 1 || merge[0].Outcome != "merged" || !strings.Contains(merge[0].OutcomeSummary, "was merged at") {
			t.Errorf("merge activations = %+v, want merged with a summary that does not claim the merge method", merge)
		}
		if item := mustRead(t, read); item.Closed || issueState(run) != "open" {
			t.Errorf("Work Item closed %t, Issue %s, want both open", item.Closed, issueState(run))
		}
	})
}

// An Issue that closes after the merge Stage read it open, before it
// merges, is read again right before the merge: nothing merges, and the
// closure cancels the Attempt.
func TestMergeStageMergesNothingForAnIssueClosedJustBeforeTheMerge(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		var closeErr error
		issuePath := "/repos/acme/widgets/issues/1"
		run.GitHub().BeforeCall(http.MethodGet, issuePath, func() {
			run.GitHub().BeforeCall(http.MethodGet, issuePath, func() { closeErr = run.GitHub().CloseIssue(maintainer, issue) })
		})
		if err := run.GitHub().SetMergeability(pullRequest, "clean"); err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if issueState(run) != "closed" {
			t.Fatalf("Issue is %s, want the hook to have closed it", issueState(run))
		}
		wantNotMerged(t, run)
		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptCancelled {
			t.Errorf("Attempts = %s, want the one Attempt CANCELLED by the closure", described(attempts))
		}
	})
}

// issueState is the state of the Work Item's Issue on GitHub.
func issueState(run *scenario.Run) string {
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == workItem {
			return issue.State
		}
	}
	return ""
}

// wantCancelledWithoutHandoff checks that the Work Item's one Attempt was
// cancelled with no Human Handoff, on its merge activation, and that
// nothing merged and no Handoff was reported.
func wantCancelledWithoutHandoff(t *testing.T, run *scenario.Run, read workItemReader) {
	t.Helper()
	wantNotMerged(t, run)
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCancelled || item.Attempts[0].Handoff != nil {
		t.Fatalf("Attempts = %s, want the one Attempt CANCELLED without a Handoff", described(item.Attempts))
	}
	if merge := activationsOf(item.Attempts[0], "merge"); len(merge) != 1 || merge[0].Outcome != "" {
		t.Errorf("merge activations = %+v, want the one merge activation ended without an outcome", merge)
	}
	if bodies := omnigrexCommentBodies(t, run); slices.ContainsFunc(bodies, func(body string) bool { return strings.Contains(body, "A human needs to take over.") }) {
		t.Errorf("Omnigrex comments = %q, want no Handoff comment", bodies)
	}
	if labels := issueLabelsOf(run); slices.Contains(labels, "omnigrex:human-handoff") {
		t.Errorf("Issue labels = %q, want no Human Handoff label", labels)
	}
}

// A human who closes the Issue after the Change Proposal's head moved since
// the approval, which would hand off, cancels the Attempt instead: the
// closed Issue ends the Work Item, and no Handoff is reported.
func TestMergeStageCancelsAMovedHeadWhoseIssueClosed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and an unreviewed welcome!\n"})
		if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		run.Step()
		settle(run)

		wantCancelledWithoutHandoff(t, run, read)
	})
}

// A merge Stage without an approved head, which would hand off, on an
// Issue that closed before its first poll cancels the Attempt instead.
func TestMergeStageCancelsAnUnapprovedMergeWhoseIssueClosed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(unapprovedMergeWorkflow))
		var closeErr error
		scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
			run.GitHub().BeforeCall(http.MethodGet, "/repos/acme/widgets/issues/1", func() { closeErr = run.GitHub().CloseIssue(maintainer, issue) })
			return nil
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if closeErr != nil {
			t.Fatal(closeErr)
		}
		wantCancelledWithoutHandoff(t, run, read)
	})
}

// A head branch that GitHub already deleted, such as by its automatic
// deletion of merged head branches, leaves nothing to warn about: merged
// follows with the ordinary summary.
func TestMergeStageAcceptsAHeadBranchGitHubAlreadyDeleted(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(mergeWorkflow))
	run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodDelete, Path: branchRefPath, Status: http.StatusUnprocessableEntity, Message: "Reference does not exist", Times: -1})
	scriptProposal(run)
	approveWith(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()

	item, err := composed.items.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %s, want the one Attempt COMPLETED", described(item.Attempts))
	}
	merge := activationsOf(item.Attempts[0], "merge")
	if len(merge) != 1 || merge[0].Outcome != "merged" || !strings.Contains(merge[0].OutcomeSummary, "its head branch "+branch+" was deleted") {
		t.Errorf("merge activations = %+v, want merged with the ordinary summary", merge)
	}
	logged.mutex.Lock()
	warned := strings.Contains(logged.buffer.String(), "left something undone")
	logged.mutex.Unlock()
	if warned {
		t.Error("the coordinator warned about the head branch, want no warning")
	}
}

// A closure whose deferred poll reads the Issue closed but can then never
// read the Pull Request until the deadline ends the Work Item without an
// outcome: the Attempt is cancelled without merged, although a human merged
// the Pull Request, and nothing hands off. This is the documented residual
// of a deferred closure.
func TestMergeStageCancelsWhenThePullRequestCannotBeReadAfterTheIssueClosed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		unreadable := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: -1})
		if err := run.GitHub().MergePullRequest(maintainer, pullRequest); err != nil {
			t.Fatal(err)
		}
		run.Step()
		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s before the deadline, want the Attempt ACTIVE while the Pull Request read fails", described(attempts))
		}
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}
		settle(run)

		if unreadable() == 0 {
			t.Error("the Pull Request was never read after the closure, want its reads to fail")
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCancelled || item.Attempts[0].Handoff != nil {
			t.Fatalf("Attempts = %s, want the one Attempt CANCELLED without a Handoff", described(item.Attempts))
		}
		if merge := activationsOf(item.Attempts[0], "merge"); len(merge) != 1 || merge[0].Outcome != "" {
			t.Errorf("merge activations = %+v, want the one merge activation ended without merged", merge)
		}
	})
}
