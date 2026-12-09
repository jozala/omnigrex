package repositorytest

// Phase-two slice V6 review fix round 2: the conformance tests of
// admission, clarification requests, and WorkItems.Answered that decisions
// D3 and D5 (recorded in 0076) and the integrity review's gaps C3b and C3e
// add. Written before the fixes.
//
//   - D3: human input is admitted for a Participant only when its active
//     activation runs a Stage that defines a needs_human_input outcome, read
//     from the Attempt's Definition snapshot, or when it answers the
//     Participant's open round. Otherwise AdmitHumanInput records no input
//     and returns an explicit receipt that nothing was queued.
//   - C3b: a steer while the Work Item's ACTIVE Attempt has no active
//     activation gets an explicit rejection receipt and records no input,
//     in words that fit an Attempt between activations: no Human Handoff
//     is in sight.
//   - D5: Request without questions is always a request rejection, with
//     human input pending or without, never a round; the rejection's
//     result names complete_stage(needs_human_input) as the next action.
//   - C3e: WorkItems.Answered ignores input that was already delivered to
//     the waiting Participant, such as a steer delivered to the asking
//     Turn, so a page of such Work Items never starves a Work Item that a
//     human genuinely answered.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// unpausableDefinition is collaborationDefinition whose development Stage
// cannot pause for human input: it defines no needs_human_input outcome.
var unpausableDefinition = definitionSnapshot(`version: 1
stages:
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
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it when it is right.
    inputs: [issue, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`)

// queued is the feedback of a receipt that queued its input for an agent.
var queued = regexp.MustCompile(`(?i)queued as A\d+`)

// wantNothingQueued checks that receipt is an explicit receipt that queued
// nothing, and that the collaboration holds no input.
func (c collaborating) wantNothingQueued(t *testing.T, what string, receipt collaboration.Receipt) {
	t.Helper()
	if receipt.ID == "" || receipt.ResponseID != "" || strings.TrimSpace(receipt.Feedback) == "" || queued.MatchString(receipt.Feedback) {
		t.Errorf("%s: receipt = %+v, want an explicit receipt that nothing was queued", what, receipt)
	}
	if state := c.state(t); len(state.Inputs) != 0 {
		t.Errorf("%s: inputs = %+v, want none recorded", what, state.Inputs)
	}
}

func runCollaborationRound2(t *testing.T, binding Binding) {
	t.Run("SteeringAStageThatCannotPauseQueuesNothing", func(t *testing.T) {
		c := collaborateOn(t, binding, unpausableDefinition, repository.AttemptActive, "development", true)
		c.wantNothingQueued(t, "steer during development", c.admit(t, steer("Please make the greeting English.")))
	})
	t.Run("SteeringAStageThatCanPauseIsQueuedBesideOneThatCannot", func(t *testing.T) {
		c := collaborateOn(t, binding, unpausableDefinition, repository.AttemptActive, "review", true)
		receipt := c.admit(t, steer("Check the wording too."))
		if input := c.input(t, receipt); input.ParticipantID != c.reviewer.Participant || !queued.MatchString(receipt.Feedback) {
			t.Errorf("steer during review = %+v, receipt %+v, want it queued for the Reviewer", input, receipt)
		}
	})
	t.Run("AnAnswerToTheParticipantsOpenRoundIsAdmittedInAStageThatCannotPause", func(t *testing.T) {
		c := collaborateOn(t, binding, unpausableDefinition, repository.AttemptActive, "development", true)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		receipt := c.admit(t, answer(round, "English."))
		if input := c.input(t, receipt); input.ParticipantID != c.developer.Participant || input.RoundID != round.ID {
			t.Errorf("answer to %s = %+v, want it accepted for the Developer", round.Reference, input)
		}
	})
	t.Run("SteeringBetweenActivationsGetsAnExplicitReceipt", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "", true)
		c.wantNothingQueued(t, "steer between activations", c.admit(t, steer("Please make the greeting English.")))
	})
	t.Run("SteeringBetweenActivationsIsNotBlamedOnHumanHandoff", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "", true)
		receipt := c.admit(t, steer("Please make the greeting English."))
		if strings.Contains(receipt.Feedback, "Human Handoff") {
			t.Errorf("receipt = %q, want words that fit an ACTIVE Attempt between activations, not Human Handoff", receipt.Feedback)
		}
	})
	t.Run("ARequestWithoutQuestionsIsAlwaysRejected", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		request := func(what string) {
			t.Helper()
			operation := c.developer.Reserve(t, "request_clarification", map[string]any{"questions": []any{}})
			round, err := c.repositories.Collaboration.Request(t.Context(), c.developer.Fence, collaborationWorkItem, operation, nil, nil)
			var rejection *collaboration.RequestValidationError
			if !errors.As(err, &rejection) || round.ID != "" {
				t.Errorf("%s: Request() without questions = %+v, %v, want a request rejection and no round", what, round, err)
				return
			}
			raw, err := collaboration.RequestRejectionResult(rejection)
			if err != nil {
				t.Errorf("%s: RequestRejectionResult(%+v) error = %v", what, rejection, err)
				return
			}
			result := string(raw)
			if strings.Contains(result, "CLARIFICATION_WAIT") || !strings.Contains(result, `"status":"rejected"`) {
				t.Errorf("%s: result = %s, want a rejection, never CLARIFICATION_WAIT", what, result)
			}
			if !regexp.MustCompile(`"next_action":"[^"]*complete_stage[^"]*needs_human_input[^"]*"`).MatchString(result) {
				t.Errorf("%s: result = %s, want next_action to name complete_stage(needs_human_input)", what, result)
			}
			if !collaboration.IsRequestRejection(raw) {
				t.Errorf("%s: result = %s, want recovery to recognize it as a request rejection", what, result)
			}
		}
		request("without human input")
		c.input(t, c.admit(t, steer("Please make the greeting English.")))
		request("with human input pending")
		if state := c.state(t); len(state.Rounds) != 0 {
			t.Errorf("rounds = %+v, want none", state.Rounds)
		}
	})
	t.Run("AnsweredIgnoresInputAlreadyDeliveredToTheWaitingParticipant", func(t *testing.T) {
		repositories := binding.Open(t)
		if err := repositories.Snapshots.Put(t.Context(), collaborationDefinition); err != nil {
			t.Fatal(err)
		}
		const page = 3
		var delivered []string
		for number := 1; number <= page; number++ {
			id := fmt.Sprintf("work-item-a%d", number)
			waitingWithInput(t, binding, repositories, id, number, true)
			delivered = append(delivered, id)
		}
		answered := "work-item-z"
		waitingWithInput(t, binding, repositories, answered, page+1, false)
		got, err := repositories.WorkItems.Answered(t.Context(), page)
		if err != nil {
			t.Fatalf("Answered() error = %v", err)
		}
		if !slices.Equal(got, []string{answered}) {
			t.Errorf("Answered(%d) = %q, want only %s: input delivered to the asking Turn (%q) answers nothing", page, got, answered, delivered)
		}
	})
}

// waitingWithInput stores Work Item id, the number-th Issue, whose ACTIVE
// development activation waits, with a steer accepted for its Developer.
// With delivered, the steer was delivered to the Developer's asking Turn
// before it waited; otherwise it arrived after, and is pending.
func waitingWithInput(t *testing.T, binding Binding, repositories repository.Repositories, id string, number int, delivered bool) {
	t.Helper()
	ctx := t.Context()
	item, err := repositories.WorkItems.Create(ctx, repository.WorkItem{ID: id, Subject: subject(number), Workflow: "x"})
	if err != nil {
		t.Fatalf("Create(%s) error = %v", id, err)
	}
	turn := binding.Turns(t, repositories, id, "developer")
	item.Attempts = []repository.Attempt{{Number: 1, Definition: collaborationDefinition.Hash, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", State: repository.AttemptActive, Activations: []repository.Activation{
		{ID: "activation-1", Stage: "development", Trigger: "workflow.started", State: repository.ActivationActive, Participant: turn.Participant, TurnRequestID: "turn-request-1"},
	}}}
	item.Participants = []repository.Participant{{ID: turn.Participant, Profile: "developer", SessionID: "session-developer"}}
	saved(t, repositories, item)
	if err := repositories.Collaboration.Open(ctx, id, repository.CollaborationIssue{RepositoryID: 9123, IssueID: int64(1000 + number), IssueNumber: int64(number)}); err != nil {
		t.Fatalf("Open(%s) error = %v", id, err)
	}
	admit := func() {
		receipt, err := repositories.Collaboration.AdmitHumanInput(ctx, humanInput(id, steer("Please make the greeting English.")))
		if err != nil || receipt.ResponseID == "" {
			t.Fatalf("AdmitHumanInput(%s) = %+v, %v, want the steer accepted", id, receipt, err)
		}
	}
	if delivered {
		admit()
	}
	if _, err := repositories.Collaboration.Prepare(ctx, id, turn.Participant, turn.ID); err != nil {
		t.Fatalf("Prepare(%s) error = %v", id, err)
	}
	if !delivered {
		admit()
	}
	// An accepted input advances the Work Item's revision.
	item, err = repositories.WorkItems.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	declared := item.Clone()
	activation := &declared.Attempts[0].Activations[0]
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "needs_input", "Reading the maintainer's direction.", "operation-yield"
	declared = saved(t, repositories, declared)
	activation = &declared.Attempts[0].Activations[0]
	declared.Waits = append(declared.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: turn.ID,
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	})
	activation.Outcome, activation.OutcomeSummary, activation.OutcomeOperation = "", "", ""
	saved(t, repositories, declared)
}

// humanInput is command on Work Item workItem by a maintainer with write
// permission.
func humanInput(workItem string, command collaboration.Command) webhook.HumanInput {
	return webhook.HumanInput{
		WorkItemID: workItem, Command: command, Authorized: true, At: time.Now(),
		Actor:  collaboration.Actor{ID: "alice", Name: "alice"},
		Source: collaboration.Source{Channel: "github_issue_comment", ID: fmt.Sprint(4000 + humanSources.Add(1))},
	}
}
