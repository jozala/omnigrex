package configurabletarget_test

// Phase-two slice V5 review fix round 3, on the readable targets: F2 (a
// merged Pull Request of the Work Item's branch), F3 (a reactivation on a
// closed association), the nits N1-N4, and the integrity gaps J5-J7 and
// J9. They are written before the fixes; the pins hold on the current code
// and fail under the mutation each names.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// wantRefused checks that the trigger started no Attempt after the first,
// that a Developer App comment refusing it says why with text, and that
// label, if any, was consumed.
func wantRefused(t *testing.T, run *scenario.Run, read workItemReader, admitted int, text, label string) {
	t.Helper()
	if item := mustRead(t, read); len(item.Attempts) != 1 {
		t.Errorf("Attempts = %s, want no Attempt 2", described(item.Attempts))
	}
	if got := len(run.Effects().Admissions); got != admitted {
		t.Errorf("admissions grew from %d to %d, want no Turn", admitted, got)
	}
	refusals := developerComments(t, run, refusedAttempt)
	if len(refusals) != 1 || !strings.Contains(refusals[0], text) {
		t.Errorf("Developer App refusals = %q, want one that says %q", refusals, text)
	}
	if label != "" && slices.Contains(issueLabelsOf(run), label) {
		t.Errorf("Issue labels = %q, want %s consumed", issueLabelsOf(run), label)
	}
}

// F2: a merged Pull Request of the Work Item's branch is handled like a
// merged association, though the list endpoint reports it in the
// pull-request-simple shape, with merged_at and no merged field.
// Development opens Pull Request #2 and ends without an outcome, so no
// association is recorded; a maintainer merges #2. omnigrex:run is refused
// with the merged comment, and no Turn works on the merged branch.
func TestAResumeAfterTheBranchsPullRequestWasMergedIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, keptOpen(v5ResumeWorkflow))
		handOffDevelopment(t, run, maintainer, issue, read)
		if _, found := association(t, mustRead(t, read)); found {
			t.Fatal("development recorded an association, want none before the merge")
		}
		run.MergePullRequest(maintainer, pullRequest)
		run.Step()

		scriptPublication(run, "Wrote the greeting in English.")
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "merged", legacyStartLabel)
	})
}

// F2: the same for a reactivation. Development of v5Redo opens Pull Request
// #2 and ends without an outcome; a maintainer merges #2. work:redo, which
// reactivates, is refused with the merged comment and consumed.
func TestAReactivationAfterTheBranchsPullRequestWasMergedIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, keptOpen(v5Redo(true)))
		handOffDevelopment(t, run, maintainer, issue, read)
		run.MergePullRequest(maintainer, pullRequest)
		run.Step()

		scriptPublication(run, "Redid the greeting.")
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "merged", redoLabel)
	})
}

// N4 (pin): the merged refusal applies to a reactivating trigger from a
// COMPLETED Attempt as well as to a resume. Development completes the
// Attempt on Pull Request #2, which a maintainer merges; work:redo is
// refused with the merged comment and consumed. Pins against restricting
// the refusal to an Attempt in Human Handoff.
func TestAReactivationOfAMergedChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, keptOpen(v5Redo(true)))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		run.MergePullRequest(maintainer, pullRequest)
		run.Step()

		scriptPublication(run, "Redid the greeting.")
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "merged", redoLabel)
	})
}

// F3: a reactivating trigger that matches an association whose Pull
// Request was closed without being merged starts no Attempt: review of
// v5Workflow reactivates on a push to the Change Proposal. The approval
// completes Attempt 1 on Pull Request #2, which a maintainer closes and then
// pushes to omnigrex/w-1. The push is refused with a comment that says
// the Pull Request is closed.
func TestAReactivatingPushOnAClosedChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Workflow)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()

		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		humanPush(run, maintainer, "human.txt")
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "closed", "")
	})
}

// v5GatedTimeout is v5GatedFix whose ci has a timed_out outcome, which
// goes on to review, so a deadline with unreadable checks dequeues.
var v5GatedTimeout = strings.Replace(v5GatedFix,
	"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n",
	"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n      timed_out:\n        actions:\n          - omnigrex_event: ci.passed\n", 1)

// passCIDeadline lets ci's deadline pass, polling as it goes.
func passCIDeadline(run *scenario.Run) {
	for range 14 {
		run.AdvanceClock(5 * time.Minute)
		run.Step()
	}
}

// wantCITimedOut checks that ci ended with its timed_out outcome.
func wantCITimedOut(t *testing.T, attempt repository.Attempt) {
	t.Helper()
	if ci := activationsOf(attempt, "ci"); len(ci) != 1 || ci[0].State != repository.ActivationEnded || ci[0].Outcome != "timed_out" {
		t.Fatalf("ci activations = %+v, want one ended timed_out", ci)
	}
}

// N1: the CI gate's dequeue checks a queued request against the head its
// poll read whenever the Pull Request read succeeded, even when other
// evidence was unavailable. A changes request on commit-1 queues human_fix
// during the CI wait, and a maintainer pushes commit-2; the check runs of
// commit-2 cannot be read, so ci times out. human_fix is dropped
// STALE_REVISION: the poll read commit-2 as the head.
func TestTheCIGateChecksTheReadHeadWhenOnlyTheChecksAreUnavailable(t *testing.T) {
	t.Parallel()
	if v5GatedTimeout == v5GatedFix {
		t.Fatal("the Workflow's ci has no outcomes to extend")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5GatedTimeout))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		pushed := humanPush(run, maintainer, "human.txt")
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodGet, Path: "/repos/acme/widgets/commits/" + pushed + "/check-runs", Status: http.StatusBadGateway, Times: -1,
		})
		run.Step()
		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		passCIDeadline(run)

		attempt := mustRead(t, read).Attempts[0]
		wantCITimedOut(t, attempt)
		if fix := activationsOf(attempt, "human_fix"); len(fix) != 1 || fix[0].Dropped != repository.DropStaleRevision {
			t.Errorf("human_fix activations = %+v, want one dropped %s: the poll read commit-2 as the head", fix, repository.DropStaleRevision)
		}
	})
}

// J9 (pin, E3 unavailable guard): a poll whose Pull Request read failed
// read no head, so its dequeue checks no request against the head it
// recorded earlier. ci records commit-1; a maintainer pushes commit-2 and
// requests changes on it, which queues human_fix at commit-2; every read of
// Pull Request #2 then fails, so ci times out on commit-1's record. human_fix
// is not dropped. Pins against checking the recorded head after a failed
// Pull Request read.
func TestTheCIGateChecksNoHeadWhenThePullRequestReadFailed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5GatedTimeout))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		first := pullRequestHead(run)
		pushed := humanPush(run, maintainer, "human.txt")
		run.Step()
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		queued := mustRead(t, read).Attempts[0]
		if fix := activationsOf(queued, "human_fix"); len(fix) != 1 || fix[0].State != repository.ActivationPending || fix[0].Revision != pushed {
			t.Fatalf("human_fix activations = %+v, want one queued at the pushed %s", fix, pushed)
		}
		if ci := activationsOf(queued, "ci"); len(ci) != 1 || ci[0].Checks == nil || ci[0].Checks.Head != first {
			t.Fatalf("ci activations = %+v, want one that recorded %s", ci, first)
		}
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: -1})
		passCIDeadline(run)

		attempt := mustRead(t, read).Attempts[0]
		wantCITimedOut(t, attempt)
		if fix := activationsOf(attempt, "human_fix"); len(fix) != 1 || fix[0].Dropped != "" {
			t.Errorf("human_fix activations = %+v, want one not dropped: the failed poll read no head", fix)
		}
	})
}

// A CI gate's outcome after one failed Pull Request read also checks no
// queued request, not even against a head that the coordinator could read
// after the poll: only a Stage that evaluates no Change Proposal head reads
// the live head for its outcome (M7-Q66). ci records commit-1; a maintainer
// pushes commit-2 and requests changes on it, which queues human_fix at
// commit-2; ci's polls read commit-2 until just before its deadline, a
// maintainer pushes commit-3, and the deadline's poll alone cannot read
// Pull Request #2, so ci times out. human_fix is not dropped.
func TestTheCIGateChecksNoHeadAfterOneFailedPullRequestRead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v5GatedTimeout))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		pushed := humanPush(run, maintainer, "human.txt")
		run.Step()
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		if fix := activationsOf(mustRead(t, read).Attempts[0], "human_fix"); len(fix) != 1 || fix[0].State != repository.ActivationPending || fix[0].Revision != pushed {
			t.Fatalf("human_fix activations = %+v, want one queued at the pushed %s", fix, pushed)
		}
		for range 11 {
			run.AdvanceClock(5 * time.Minute)
			run.Step()
		}
		if ci := activationsOf(mustRead(t, read).Attempts[0], "ci"); len(ci) != 1 || ci[0].State != repository.ActivationActive {
			t.Fatalf("ci activations = %+v, want one still waiting before its deadline", ci)
		}
		latest := humanPush(run, maintainer, "later.txt")
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Status: http.StatusBadGateway, Times: 1})
		scriptPublication(run, "Wrote the greeting in English.")
		scriptApproval(run)
		run.AdvanceClock(10 * time.Minute)
		run.Step()

		attempt := mustRead(t, read).Attempts[0]
		wantCITimedOut(t, attempt)
		if hits() != 1 {
			t.Fatalf("Pull Request read faults = %d, want the deadline's poll to fail its read once", hits())
		}
		if fix := activationsOf(attempt, "human_fix"); len(fix) != 1 || fix[0].Dropped != "" {
			t.Errorf("human_fix activations = %+v, want one not dropped against %s: the deadline's poll read no head", fix, latest)
		}
	})
}

// N2: a resumed Stage that takes change_proposal and whose Role cannot
// open a Pull Request is refused with a comment when no Change Proposal is
// open, as a resume at the CI gate is. Development publishes Pull Request
// #2, and review ends without an outcome; a maintainer closes #2.
// omnigrex:run, which would resume review, is refused and consumed.
func TestAResumedReviewWithoutAnOpenChangeProposalIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		if review := activationsOf(attempt, "review"); len(review) != 1 || attempt.Handoff.Interrupted != review[0].ID {
			t.Fatalf("Handoff = %+v, want it to interrupt review", attempt.Handoff)
		}
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()

		scriptApproval(run)
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "no open Change Proposal", legacyStartLabel)
	})
}

// waitingOnAnOpenProposal binds the Issue on v5Triggers, whose development
// opens Pull Request #2 and waits for an answer, which records no
// association, and answers it; the continuation publishes and review
// approves. It returns the continuation's prompt.
func waitingOnAnOpenProposal(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) string {
	t.Helper()
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	item := mustRead(t, read)
	if len(item.Waits) != 1 || !item.Waits[0].Open() {
		t.Fatalf("Work Item = %+v, want development waiting", item)
	}
	if _, found := association(t, item); found {
		t.Fatal("development recorded an association, want none while it waits")
	}

	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.PublishChanges("Wrote the greeting in English."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	scriptApproval(run)
	run.Comment(maintainer, issue, baseline.Answer)
	run.Step()
	settle(run)
	prompts := profilePrompts(run, baseline.Developer)
	if len(prompts) != 2 {
		t.Fatalf("Developer prompts = %d, want the asking Turn's and the continuation's", len(prompts))
	}
	return prompts[1]
}

// N3: a Turn without an association adopts the Change Proposal that the
// Developer App opened from omnigrex/w-1 with the Work Item's marker
// before it is scoped, so its prompt and open_pr agree. The continuation of
// development, which opened Pull Request #2 and waited, does not say that
// the Work Item has no open Change Proposal.
func TestAContinuationWithoutAnAssociationWorksOnTheOpenChangeProposal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		if continuation := waitingOnAnOpenProposal(t, run, maintainer, issue, read); strings.Contains(continuation, "no open Change Proposal") {
			t.Errorf("continuation prompt = %q, want it not to deny the open Pull Request #2", continuation)
		}
	})
}

// J5 (pin, E5j): a Turn's prompt never names an open Pull Request of the
// branch as closed. Pins against dropping the open state from the filter of
// the closed Pull Requests.
func TestAnOpenPullRequestIsNeverNamedClosed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		if continuation := waitingOnAnOpenProposal(t, run, maintainer, issue, read); strings.Contains(continuation, "Pull Request #2 from it was closed") {
			t.Errorf("continuation prompt = %q, want the open Pull Request #2 never named as closed", continuation)
		}
	})
}

// J5 (pin, E5 option A): a resumed Turn without an association works on
// the Work Item's existing branch. Development opens Pull Request #2 and
// ends without an outcome; a maintainer closes #2. The resumed Turn's prompt
// renders the branch at its head and names #2 as closed without being
// merged; the Turn checks out the branch head, so its publication continues
// the branch, and its new Pull Request completes the Attempt. Pins against
// dropping the branch from the prompt (E5g), the closed Pull Requests from
// it (E5f), and the branch head from the checkout (E5d).
func TestAResumeWorksOnTheExistingBranch(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		handOffDevelopment(t, run, maintainer, issue, read)
		head := pullRequestHead(run)
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		pushed := len(branchPushes(run, changeProposalBranch))

		run.Script(baseline.Developer,
			scriptedagent.PublishChanges("Wrote the greeting in English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting in English."),
			scriptedagent.Finish(baseline.OutcomePublished, "Opened a new Change Proposal."))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		prompts := profilePrompts(run, baseline.Developer)
		if len(prompts) != 2 {
			t.Fatalf("Developer prompts = %d, want the interrupted and the resumed Turn's", len(prompts))
		}
		resumed := prompts[1]
		if !strings.Contains(resumed, "branch "+changeProposalBranch+" already exists at head "+head) {
			t.Errorf("resumed prompt = %q, want the branch %s at head %s", resumed, changeProposalBranch, head)
		}
		if !strings.Contains(resumed, "Pull Request #2 from it was closed without being merged") {
			t.Errorf("resumed prompt = %q, want #2 named as closed without being merged", resumed)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 2 COMPLETED", described(item.Attempts))
		}
		if adopted, found := association(t, item); !found || adopted.Number == pullRequest {
			t.Errorf("association = %+v (%t), want the new Pull Request", adopted, found)
		}
		if pushes := branchPushes(run, changeProposalBranch); len(pushes) <= pushed || pushes[pushed]["before"] != head {
			t.Errorf("pushes of %s = %v, want the resumed Turn's first publication to continue head %s", changeProposalBranch, pushes, head)
		}
		if checkouts := run.AgentCheckouts(); len(checkouts) != 2 || checkouts[1] != head {
			t.Errorf("Turn checkouts = %q, want the resumed Turn to check out the branch head %s", checkouts, head)
		}
	})
}

// branchPushes returns the details of every push of branch, in order.
func branchPushes(run *scenario.Run, branch string) []map[string]string {
	var pushes []map[string]string
	for _, mutation := range run.Effects().Mutations {
		if mutation.Method == "PUSH" && mutation.Details["branch"] == branch {
			pushes = append(pushes, mutation.Details)
		}
	}
	return pushes
}

// v5RefusedPolish is a Workflow whose polish runs once on
// proposal.published and emits it again, so its second activation is
// refused by its budget on the event path, while notes, requested during
// polish, is queued.
const v5RefusedPolish = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: notes
        description: Runs notes.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// J6 (pin): a resume of a budget refusal on the event path restarts the
// refused Stage, even when the handoff interrupted another activation
// (decision 6 of the V5 tests). /omnigrex notes queues notes while polish
// runs; polish's publication emits proposal.published, whose activation of
// polish the budget refuses. omnigrex:run starts Attempt 2 at polish, not at
// notes. Pins against the Occurrence condition of resumedStage (E4d).
func TestAResumeOfAnEventBudgetRefusalRestartsTheRefusedStage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5RefusedPolish)
		scriptProposal(run)
		scriptPublication(run, "Polished the greeting.", meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "polish" || attempt.Handoff.Occurrence != "" || attempt.Handoff.Interrupted == "" {
			t.Fatalf("Handoff = %+v, want polish refused on the event path, interrupting notes", attempt.Handoff)
		}

		scriptPublication(run, "Polished the greeting again.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "polish" {
			t.Errorf("Attempts = %s, want Attempt 2 restarting the refused polish", described(item.Attempts))
		}
	})
}

// J7 (D10): a reactivating trigger of a finished Attempt whose default
// branch no longer defines the Work Item's Workflow is refused with a
// comment and its label consumed. The Attempt COMPLETED; a maintainer
// replaces x.yaml by y.yaml on the default branch, and work:redo is
// refused. Pins the "defines no Workflow" refusal (N4b).
func TestAReactivationOnADefaultBranchWithoutTheWorkflowIsRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Redo(true))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/y.yaml": v5Redo(true)})
		run.RemoveDefaultBranchFiles(maintainer, ".omnigrex/workflows/x.yaml")
		run.Step()

		scriptPublication(run, "Redid the greeting.")
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)
		wantRefused(t, run, read, admitted, "defines no Workflow", redoLabel)
	})
}
