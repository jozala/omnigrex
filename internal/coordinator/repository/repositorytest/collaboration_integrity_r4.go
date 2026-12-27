package repositorytest

// Phase-two slice V6 integrity review round 4: conformance pins of the
// survivors it found.
//
//   - Refusal scope (D8): a refusal of human input applies only to the
//     Participant that runs. An answer to the Reviewer's open round is
//     queued until the Reviewer next runs while the Developer runs a
//     review-fix Stage that cannot pause, and between activations. A steer
//     refused there names answering the other agent's open question.
//   - Activation.Settling: it is recorded only on an ACTIVE activation
//     without a declaration, is never cleared, never changes on an ENDED
//     activation, and is stored and read back by the binding.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// fixCannotPauseDefinition is collaborationDefinition with a fix Stage of
// the Developer, run after the review requests changes, that cannot pause
// for human input.
var fixCannotPauseDefinition = lazySnapshot(`version: 1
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
      needs_input:
        kind: needs_human_input
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it when it is right.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
        actions:
          - omnigrex_event: review.changes_requested
      needs_input:
        kind: needs_human_input
  fix:
    profile: developer
    instructions: Address the requested changes.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: review.changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
`)

// otherAgentsQuestion is the hint of a refusal that another agent's open
// question can still be answered.
const otherAgentsQuestion = "answer another agent's open question"

// wantQueuedForTheReviewer checks that receipt queued its answer for the
// Reviewer until it next runs.
func (c collaborating) wantQueuedForTheReviewer(t *testing.T, what string, receipt collaboration.Receipt) {
	t.Helper()
	if receipt.ResponseID == "" || !nextRuns.MatchString(receipt.Feedback) {
		t.Errorf("%s: receipt = %+v, want the answer queued until the Reviewer next runs", what, receipt)
		return
	}
	if input := c.input(t, receipt); input.ParticipantID != c.reviewer.Participant || input.DeliveredTo != "" {
		t.Errorf("%s: input = %+v, want it queued, undelivered, for the Reviewer", what, input)
	}
}

func runCollaborationIntegrityRound4(t *testing.T, binding Binding) {
	t.Run("AnAnswerToTheReviewersRoundIsQueuedWhileTheDeveloperRunsAStageThatCannotPause", func(t *testing.T) {
		c := collaborateOn(t, binding, fixCannotPauseDefinition(), repository.AttemptActive, "review", true)
		round := c.ask(t, c.reviewer, "Should the greeting mention the guide?")
		c.moveOn(t, "fix", c.developer.Participant)
		c.wantQueuedForTheReviewer(t, "answer during fix", c.admit(t, answer(round, "No, keep it short.")))
		steered := c.admit(t, steer("Please make the greeting English."))
		c.wantNotQueued(t, "steer during fix", steered, 1)
		if !strings.Contains(steered.Feedback, otherAgentsQuestion) {
			t.Errorf("steer during fix: receipt = %q, want it to say the Reviewer's open question can still be answered", steered.Feedback)
		}
	})
	t.Run("AnAnswerToTheReviewersRoundIsQueuedBetweenActivations", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "review", true)
		round := c.ask(t, c.reviewer, "Should the greeting mention the guide?")
		item := c.current(t)
		review := &item.Attempts[0].Activations[1]
		declare(review)
		review.State = repository.ActivationEnded
		saved(t, c.repositories, item)
		c.wantQueuedForTheReviewer(t, "answer between activations", c.admit(t, answer(round, "No, keep it short.")))
	})
	t.Run("AStageThatCannotPauseRefusesASteerWithoutAHintWhenNoOtherQuestionIsOpen", func(t *testing.T) {
		c := collaborateOn(t, binding, fixCannotPauseDefinition(), repository.AttemptActive, "review", true)
		c.moveOn(t, "fix", c.developer.Participant)
		steered := c.admit(t, steer("Please make the greeting English."))
		c.wantNotQueued(t, "steer during fix", steered, 0)
		if strings.Contains(steered.Feedback, otherAgentsQuestion) {
			t.Errorf("steer during fix: receipt = %q, want no hint: no other agent has an open question", steered.Feedback)
		}
	})
}

// runSettling checks the rules of Activation.Settling and that the binding
// stores it.
func runSettling(t *testing.T, binding Binding) {
	open := binding.Open
	pending := func(item *repository.WorkItem) {
		activation := &item.Attempts[0].Activations[0]
		activation.State = repository.ActivationEnded
		declare(activation)
		item.Attempts[0].Activations = append(item.Attempts[0].Activations, repository.Activation{
			ID: "activation-2", Stage: "development", Trigger: "workflow.started", State: repository.ActivationPending, Participant: activation.Participant,
		})
	}
	settling := func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
		item = activeAttempt(repositories, t, item)
		item.Attempts[0].Activations[0].Settling = true
		return saved(t, repositories, item)
	}
	undeclaredEnd := func(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
		item = activeAttempt(repositories, t, item)
		item.Attempts[0].Activations[0].State = repository.ActivationEnded
		return saved(t, repositories, item)
	}
	for _, tc := range []struct {
		name  string
		start func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		// allowed is the change without the Settling it adds or removes,
		// which Save accepts; change is the change Save refuses.
		allowed, change func(*repository.WorkItem)
	}{
		{"SettlingOfAPendingActivation", activeAttempt, pending, func(item *repository.WorkItem) {
			pending(item)
			item.Attempts[0].Activations[1].Settling = true
		}},
		{"SettlingOfADeclaredActivation", activeAttempt, func(item *repository.WorkItem) { declare(&item.Attempts[0].Activations[0]) }, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].Settling = true
		}},
		{"ClearingSettling", settling, func(item *repository.WorkItem) { item.Attempts[0].Activations[0].State = repository.ActivationEnded }, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Settling = false
		}},
		{"SettlingOfAnEndedActivation", undeclaredEnd, func(*repository.WorkItem) {}, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Settling = true
		}},
	} {
		t.Run("SaveAccepts"+tc.name+"Control", func(t *testing.T) {
			repositories := open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			changed := cloneWorkItem(item)
			tc.allowed(&changed)
			saved(t, repositories, changed)
		})
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			before := cloneWorkItem(item)
			changed := cloneWorkItem(item)
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", got, before)
		})
	}
	t.Run("SettlingIsStoredAndReadBack", func(t *testing.T) {
		repositories := open(t)
		item := activeAttempt(repositories, t, create(t, repositories, "work-item-1"))
		item.Attempts[0].Activations[0].Settling = true
		saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if activation := got.Attempts[0].Activations[0]; !activation.Settling || activation.State != repository.ActivationActive {
			t.Fatalf("activation after Save() = %+v, want it ACTIVE and settling", activation)
		}
		got.Attempts[0].Activations[0].State = repository.ActivationEnded
		saved(t, repositories, got)
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if activation := again.Attempts[0].Activations[0]; !activation.Settling || activation.State != repository.ActivationEnded {
			t.Errorf("activation after it ended = %+v, want it ENDED and still settling", activation)
		}
	})
}
