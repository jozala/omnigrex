package configurabletarget_test

// Phase-two slice V6 review fix round 3: decision D8 (recorded in 0076),
// one admission rule for every human input command, and the nit N-1.
// Written before the fixes, on the memory and the PostgreSQL target unless
// a test says otherwise.
//
//   - Scenario (a) of the review: a Developer asks in a Stage that cannot
//     pause. request_clarification is rejected with a non-error result
//     whose next action is to go on without asking; no round is published,
//     so no answer can dead-end the Stage in a Human Handoff.
//   - Scenario (b): an answer arrives after the activation declared its
//     outcome and before the outcome settles. It is not queued, and its
//     receipt says so.
//   - An answer that arrives after the Turn ended and before its result
//     settles (the Stage is finishing) is not queued either.
//   - Input for a Participant that is not the active one is queued, and its
//     receipt says it is delivered when that agent next runs.
//   - N-1: an exact retry of a submit_review that succeeded returns its
//     recorded result, even when human input arrived in between: the
//     coordinator's review admission runs only for a new reservation.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// fixLoopClarifying is the V3 change loop whose review Stage may wait.
const fixLoopClarifying = "version: 1\n" + formerDefaultStates + `stages:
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
  review:
    profile: reviewer
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [work_item, change_proposal]
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
        actions:
          - omnigrex_event: review.changes_requested
      waiting:
        kind: needs_human_input
  review_fix:
    profile: developer
    instructions: Address the requested changes on the Change Proposal.
    inputs: [work_item, change_proposal, event]
    triggers:
      - omnigrex_event: review.changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
      waiting:
        kind: needs_human_input
`

// D8, scenario (a): the Developer asks in a Stage that cannot pause, and
// the maintainer answers while the Turn runs. The request is rejected and
// no round is published; the answer has nothing to answer and queues
// nothing; the Developer publishes, and the Attempt completes.
func TestAskingInAStageThatCannotPauseIsRejected(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(walkingSkeleton))
		run.Script(baseline.Developer,
			scriptedagent.Ask("question-1", baseline.Question),
			commentLive(run, maintainer, issue, baseline.Answer),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		requests := toolResults(run, baseline.Developer, "request_clarification")
		if len(requests) != 1 || requests[0].Status != scriptedagent.Succeeded {
			t.Fatalf("request_clarification calls = %+v, want one non-error result", requests)
		}
		var result clarificationRejection
		if err := json.Unmarshal([]byte(requests[0].Text), &result); err != nil {
			t.Fatalf("request_clarification result %q: %v", requests[0].Text, err)
		}
		if result.Status != "rejected" || result.NextAction == "" || strings.Contains(requests[0].Text, "CLARIFICATION_WAIT") || strings.Contains(result.NextAction, "needs_human_input") {
			t.Errorf("request_clarification = %s, want it rejected with a next action that goes on without asking", requests[0].Text)
		}
		for _, comment := range omnigrexCommentBodies(t, run) {
			if strings.Contains(comment, "/omnigrex answer R") {
				t.Errorf("Omnigrex comment %q, want no question round published by a Stage that cannot pause", comment)
			}
		}
		wantNotQueuedReceipt(t, run, baseline.Answer)
		if declarations := toolResults(run, baseline.Developer, "complete_stage"); len(declarations) != 1 || declarations[0].Status != scriptedagent.Succeeded {
			t.Errorf("complete_stage calls = %+v, want published declared", declarations)
		}
		wantCompletedWithoutHandoff(t, run)
	})
}

// D8, scenario (b): the Developer asks in a Stage that can pause, goes on
// without waiting, and declares published; the maintainer answers its round
// before the outcome settles. The activation will not read it: the answer
// is not queued, and its receipt says so.
func TestAnAnswerAfterTheDeclarationBeforeSettlementIsNotQueued(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, workflow string }{
		{"ending the Attempt", yieldingWorkflow},
		{"starting the next Stage", clarifyingChain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(tc.workflow))
				run.Script(baseline.Developer,
					scriptedagent.Ask("question-1", baseline.Question),
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
					scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."),
					commentLive(run, maintainer, issue, baseline.Answer),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()

				if declarations := toolResults(run, baseline.Developer, "complete_stage"); len(declarations) == 0 || declarations[0].Status != scriptedagent.Succeeded {
					t.Fatalf("complete_stage calls = %+v, want the first declaration recorded", declarations)
				}
				wantNotQueuedReceipt(t, run, baseline.Answer)
				if delivered := deliveredAdmissions(t, run); len(delivered) != 0 {
					t.Errorf("admissions delivering human input = %q, want none", delivered)
				}
			})
		})
	}
}

// admissionAtSettlement admits one human input through the Collaboration
// repository just before the first write that ends an ACTIVE activation:
// after its Turn ended, before its result settles.
type admissionAtSettlement struct {
	repository.WorkItems
	collaboration repository.Collaboration
	command       collaboration.Command

	mutex   sync.Mutex
	receipt *collaboration.Receipt
	err     error
}

func (items *admissionAtSettlement) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	admit := items.receipt == nil
	items.mutex.Unlock()
	if admit {
		if stored, err := items.WorkItems.Get(ctx, item.ID); err == nil && endsAnActivation(stored, item) {
			receipt, err := items.collaboration.AdmitHumanInput(ctx, collaboration.HumanInput{
				WorkItemID: item.ID, Command: items.command, At: time.Now(),
				Actor:  collaboration.Actor{ID: "maintainer", Name: baseline.Maintainer},
				Source: collaboration.Source{Channel: "github", ID: "at-settlement"},
			})
			items.mutex.Lock()
			items.receipt, items.err = &receipt, err
			items.mutex.Unlock()
		}
	}
	return items.WorkItems.Save(ctx, item)
}

// endsAnActivation reports whether next ends an activation that is ACTIVE
// in stored.
func endsAnActivation(stored, next repository.WorkItem) bool {
	for attempt := range min(len(stored.Attempts), len(next.Attempts)) {
		before, after := stored.Attempts[attempt].Activations, next.Attempts[attempt].Activations
		for index := range min(len(before), len(after)) {
			if before[index].State == repository.ActivationActive && after[index].State == repository.ActivationEnded {
				return true
			}
		}
	}
	return false
}

// D8 (N-7): the Developer asks in a Stage that can pause and its Turn ends
// without an outcome. The maintainer's answer arrives after the Turn ended
// and before its result settles: the Stage is finishing, so the answer is
// not queued, and the receipt says so. Memory only: the composed target is
// the one whose settlement a test can interleave.
func TestAnAnswerWhileTheStageIsFinishingIsNotQueued(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	items := &admissionAtSettlement{
		WorkItems: repositories.WorkItems, collaboration: repositories.Collaboration,
		command: collaboration.Command{Kind: "answer", Target: "R1", Body: "Use English."},
	}
	repositories.WorkItems = items
	run, maintainer, issue := composedRun(t, &composition{repositories: repositories}, workflowFile(yieldingWorkflow))
	run.Script(baseline.Developer, scriptedagent.Ask("question-1", baseline.Question), scriptedagent.Crash())
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()

	items.mutex.Lock()
	receipt, err := items.receipt, items.err
	items.mutex.Unlock()
	if receipt == nil || err != nil {
		t.Fatalf("admission at settlement = %v, %v, want one", receipt, err)
	}
	if receipt.ResponseID != "" || strings.TrimSpace(receipt.Feedback) == "" || queuedReceipt.MatchString(receipt.Feedback) {
		t.Errorf("receipt = %+v, want an explicit receipt that nothing was queued while the Stage finishes", *receipt)
	}
}

// D8: the Reviewer asks without waiting and requests changes; while the
// Developer's fix Turn runs, the maintainer answers the Reviewer's round.
// The Reviewer is not running, so the answer is queued for it, and the
// receipt promises no more than delivery when that agent next runs.
func TestAnAnswerForAParticipantThatIsNotRunningIsQueuedUntilItNextRuns(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(fixLoopClarifying))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			scriptedagent.Ask("question-1", "Should the greeting mention the contributing guide?"),
			scriptedagent.Finish(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."))
		run.Script(baseline.Developer, commentLive(run, maintainer, issue, baseline.Answer), scriptedagent.Crash())
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		receipt := receiptOf(t, run, baseline.Answer)
		if !queuedReceipt.MatchString(receipt) || !strings.Contains(strings.ToLower(receipt), "next runs") {
			t.Errorf("receipt = %q, want it queued, delivered when that agent next runs", receipt)
		}
	})
}

// N-1: the Reviewer's submit_review succeeds and its response is lost; the
// maintainer steers before the Reviewer retries the exact call. The retry
// returns the recorded success, and GitHub has the one approval.
func TestARetriedReviewReturnsItsRecordedResultAfterInputArrives(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingChain))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			scriptedagent.Review(baseline.OutcomeApproved, "The greeting is right."),
			commentLive(run, maintainer, issue, steering),
			scriptedagent.Retry(),
			scriptedagent.Crash())
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		reviews := toolResults(run, baseline.Reviewer, "submit_review")
		if len(reviews) != 2 || reviews[0].Status != scriptedagent.Succeeded {
			t.Fatalf("submit_review calls = %+v, want the review and its retry", reviews)
		}
		if reviews[1].Status != scriptedagent.Succeeded || reviews[1].Text != reviews[0].Text {
			t.Errorf("retried submit_review = %s %q, want the recorded result %q", reviews[1].Status, reviews[1].Text, reviews[0].Text)
		}
		approvals := 0
		for _, review := range changeProposal(t, run.Effects()).Reviews {
			if review.State == "APPROVED" {
				approvals++
			}
		}
		if approvals != 1 {
			t.Errorf("reviews = %+v, want the one approval", changeProposal(t, run.Effects()).Reviews)
		}
	})
}
