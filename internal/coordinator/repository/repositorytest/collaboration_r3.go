package repositorytest

// Phase-two slice V6 review fix round 3: decision D8 (recorded in 0076),
// one admission rule for every human input command. Written before the
// fix.
//
//   - request_clarification in a Stage that defines no needs_human_input
//     outcome is a request rejection; no round is recorded, and the
//     rejection's next action is to go on without asking, never to wait.
//   - Steer, answer, and amend follow the same route rule. When the input
//     is for the Participant of the ACTIVE activation, it is queued only
//     while that Stage can pause for human input and the activation has
//     declared no other outcome; otherwise nothing is queued and the
//     receipt says why.
//   - Input for a Participant that is not the active one is queued, and
//     its receipt says it is delivered when that agent next runs on this
//     Work Item.
//
// Guard: an answer to the round of the activation that waits is queued.

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// reviewCannotPauseDefinition is collaborationDefinition whose review
// Stage cannot pause for human input.
var reviewCannotPauseDefinition = lazySnapshot(`version: 1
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
`)

// nextRuns is the promise of a receipt for a Participant that is not
// running.
var nextRuns = regexp.MustCompile(`(?i)next runs`)

// current reads the stored Work Item.
func (c collaborating) current(t *testing.T) repository.WorkItem {
	t.Helper()
	item, err := c.repositories.WorkItems.Get(t.Context(), collaborationWorkItem)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	return item
}

// moveOn ends the ACTIVE activation with a declared outcome and starts
// activation-3 of stage for participant, ACTIVE.
func (c collaborating) moveOn(t *testing.T, stage, participant string) {
	t.Helper()
	item := c.current(t)
	attempt := &item.Attempts[0]
	for index := range attempt.Activations {
		if activation := &attempt.Activations[index]; activation.State == repository.ActivationActive {
			declare(activation)
			activation.State = repository.ActivationEnded
		}
	}
	attempt.Activations = append(attempt.Activations, repository.Activation{
		ID: "activation-3", Stage: stage, Trigger: "proposal.published", State: repository.ActivationActive, Participant: participant, TurnRequestID: "turn-request-3",
	})
	saved(t, c.repositories, item)
}

// wantNotQueued checks that receipt queued nothing and that the
// collaboration still holds only inputs earlier inputs.
func (c collaborating) wantNotQueued(t *testing.T, what string, receipt collaboration.Receipt, inputs int) {
	t.Helper()
	if receipt.ID == "" || receipt.ResponseID != "" || strings.TrimSpace(receipt.Feedback) == "" || queued.MatchString(receipt.Feedback) {
		t.Errorf("%s: receipt = %+v, want an explicit receipt that nothing was queued", what, receipt)
	}
	if state := c.state(t); len(state.Inputs) != inputs {
		t.Errorf("%s: inputs = %+v, want still %d", what, state.Inputs, inputs)
	}
}

func runCollaborationRound3(t *testing.T, binding Binding) {
	t.Run("ARequestInAStageThatCannotPauseIsRejected", func(t *testing.T) {
		c := collaborateOn(t, binding, unpausableDefinition(), repository.AttemptActive, "development", false)
		questions := []collaboration.Question{{ID: "question-1", Body: "Should the greeting be in English or in Polish?"}}
		operation := c.developer.Reserve(t, "request_clarification", map[string]any{"questions": []any{map[string]any{"id": "question-1", "body": questions[0].Body}}})
		round, err := c.repositories.Collaboration.Request(t.Context(), c.developer.Fence, collaborationWorkItem, operation, "", questions, nil)
		var rejection *collaboration.RequestValidationError
		if !errors.As(err, &rejection) || round.ID != "" {
			t.Fatalf("Request() in a Stage that cannot pause = %+v, %v, want a request rejection and no round", round, err)
		}
		raw, err := collaboration.RequestRejectionResult(rejection)
		if err != nil {
			t.Fatalf("RequestRejectionResult(%+v) error = %v", rejection, err)
		}
		result := string(raw)
		if !strings.Contains(result, `"status":"rejected"`) || strings.Contains(result, "needs_human_input") || !collaboration.IsRequestRejection(raw) {
			t.Errorf("result = %s, want a recognized rejection whose next action never waits for human input", result)
		}
		if state := c.state(t); len(state.Rounds) != 0 {
			t.Errorf("rounds = %+v, want none", state.Rounds)
		}
	})
	t.Run("AnswersAndAmendmentsForAnActiveStageThatCannotPauseAreNotQueued", func(t *testing.T) {
		c := collaborateOn(t, binding, reviewCannotPauseDefinition(), repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		steered := c.input(t, c.admit(t, steer("Please make the greeting English.")))
		c.moveOn(t, "review", c.developer.Participant)
		c.wantNotQueued(t, "answer", c.admit(t, answer(round, "English.")), 1)
		c.wantNotQueued(t, "amendment", c.admit(t, collaboration.Command{Kind: "amend", Target: steered.Reference, Body: "British English."}), 1)
	})
	t.Run("AnswersAndAmendmentsForADeclaredActivationAreNotQueued", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		steered := c.input(t, c.admit(t, steer("Please make the greeting English.")))
		item := c.current(t)
		declare(&item.Attempts[0].Activations[0])
		saved(t, c.repositories, item)
		c.wantNotQueued(t, "answer", c.admit(t, answer(round, "English.")), 1)
		c.wantNotQueued(t, "amendment", c.admit(t, collaboration.Command{Kind: "amend", Target: steered.Reference, Body: "British English."}), 1)
	})
	t.Run("InputForAParticipantThatIsNotRunningIsQueuedUntilItNextRuns", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "review", true)
		round := c.ask(t, c.reviewer, "Should the greeting mention the guide?")
		c.moveOn(t, "development", c.developer.Participant)
		receipt := c.admit(t, answer(round, "No, keep it short."))
		if input := c.input(t, receipt); input.ParticipantID != c.reviewer.Participant {
			t.Errorf("answer to the Reviewer's %s = %+v, want it queued for the Reviewer", round.Reference, input)
		}
		if !nextRuns.MatchString(receipt.Feedback) {
			t.Errorf("receipt = %q, want it to say the input is delivered when that agent next runs", receipt.Feedback)
		}
	})
	t.Run("AnAnswerToTheWaitingActivationsRoundIsQueued", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		item := c.current(t)
		activation := &item.Attempts[0].Activations[0]
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Which greeting?", "operation-ask"
		item = saved(t, c.repositories, item)
		activation = &item.Attempts[0].Activations[0]
		item.Waits = append(item.Waits, repository.Wait{
			Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: c.developer.ID,
			Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
		})
		activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
		saved(t, c.repositories, item)
		receipt := c.admit(t, answer(round, "English."))
		if input := c.input(t, receipt); input.ParticipantID != c.developer.Participant || input.RoundID != round.ID || !queued.MatchString(receipt.Feedback) {
			t.Errorf("answer to the waiting %s = %+v, receipt %+v, want it queued for the Developer", round.Reference, input, receipt)
		}
	})
}
