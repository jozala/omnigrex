package repositorytest

// Phase-two slice V6 review fix round 1 (C2(b), C3, C4): the conformance
// tests of Collaboration and WorkItems.Answered, so that the memory and
// PostgreSQL bindings agree on admission, routing, rounds, delivery, and
// assessment (decisions 0055 and 0062).
//
// The rules the suite pins:
//
//   - Admission (C2(b)): human input is admitted only while the Work Item
//     has an ACTIVE Attempt; otherwise AdmitHumanInput ignores it silently:
//     it returns the zero Receipt and no error, and records neither an input
//     nor a receipt, so the intake publishes nothing.
//   - Repeatable input (M8 slice S4): a refusal of it leaves no receipt, so
//     the same source may submit it again.
//   - Routing (C3): a steering message is accepted for the Participant of
//     the ACTIVE activation of the ACTIVE Attempt, whichever Participant's
//     Turn was created or prepared last; an answer is accepted for the
//     Participant that asked its round; an amendment for the Participant of
//     the input it amends.
//   - Rounds (C4): the current round is per Participant: a round one
//     Participant asks never supersedes another Participant's, and each
//     stays answerable.
//   - Delivery: Prepare delivers to a Turn only its own Participant's
//     accepted input.
//   - Assessment: Assess records the assessment of an input delivered to
//     the fenced Turn's Participant.
//   - Answered: a Work Item is answered only when pending input belongs to
//     the Participant of an activation that waits.
//
// A binding provides live Turns of its execution platform (Binding.Turns):
// the Participants the Work Item's activations name, their Turns, the
// fences the Turns' collaboration records hold, and in-flight reservations
// of the Turns' operations, as the MCP gateway leaves them before it calls
// a collaboration port.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Turn is one live Turn execution of a Participant of a Work Item on the
// binding's execution platform.
type Turn struct {
	// Participant is the Participant's identity, as activations name it.
	Participant string
	// ID is the Agent Turn's identity.
	ID string
	// Fence is the authority of the Turn's execution that its
	// collaboration records hold.
	Fence execution.AuthorityFence
	// Reserve reserves an operation of tool with arguments in the Turn's
	// mutation ledger, in flight, and returns the operation identity the
	// collaboration ports take.
	Reserve func(t *testing.T, tool string, arguments map[string]any) string
}

// Turns starts a live Turn of the Participant named participant (such as
// developer) of workItem on the binding's platform, for repositories that
// Open returned for the same test. The same name returns the same
// Participant identity within a test; the suite starts at most one Turn
// per Participant.
type Turns func(t *testing.T, repositories repository.Repositories, workItem, participant string) Turn

var controlledTurns atomic.Int64

// ControlledTurns are the Turns of a binding that validates fences under
// its own lock: Participant participant-<name>, a new Turn identity per
// call, a fence that holds, and reservations that only name the operation.
func ControlledTurns(_ *testing.T, _ repository.Repositories, _, participant string) Turn {
	number := controlledTurns.Add(1)
	turn := Turn{Participant: "participant-" + participant, ID: fmt.Sprintf("turn-%s-%d", participant, number)}
	turn.Fence = &keyedFence{key: execution.Key{AssignmentID: turn.Participant, AgentSessionID: "session-" + participant, AgentTurnID: turn.ID, ExecutionEpoch: 1}}
	var operations atomic.Int64
	turn.Reserve = func(*testing.T, string, map[string]any) string {
		return fmt.Sprintf("operation-%d-%d", number, operations.Add(1))
	}
	return turn
}

// keyedFence is a fence of a live execution with key.
type keyedFence struct {
	mutex sync.Mutex
	key   execution.Key
}

func (fence *keyedFence) Authority() execution.TurnAuthority {
	fence.mutex.Lock()
	defer fence.mutex.Unlock()
	return execution.TurnAuthority{Key: fence.key, ControlRevision: 1}
}

func (*keyedFence) Validate(context.Context) error { return nil }

const collaborationWorkItem = "work-item-1"

// collaborationDefinition is the snapshot of a Workflow whose development
// Stage is followed by a review Stage, each of which may wait for human
// input (a needs_human_input outcome), so that human input is admitted for
// the Participant of either (decision 0076, D3).
var collaborationDefinition = lazySnapshot(`version: 1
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
      needs_input:
        kind: needs_human_input
`)

// lazySnapshot is the snapshot of content, parsed on first use rather than
// during package initialization, so it never seals the Definition schema
// before the providers linked into the test binary registered their kinds.
func lazySnapshot(content string) func() repository.DefinitionSnapshot {
	return sync.OnceValue(func() repository.DefinitionSnapshot { return definitionSnapshot(content) })
}

// definitionSnapshot is the canonical snapshot of the Definition of
// Workflow x with content, as an Attempt stores it.
func definitionSnapshot(content string) repository.DefinitionSnapshot {
	parsed, err := definition.Parse(definition.Directory+"/x.yaml", []byte(content))
	if err != nil {
		panic(err)
	}
	snapshot, err := parsed.Snapshot("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil {
		panic(err)
	}
	return repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}
}

// collaborating is a Work Item with a developer and a reviewer Participant,
// each with a live Turn, and an open collaboration.
type collaborating struct {
	repositories        repository.Repositories
	item                repository.WorkItem
	developer, reviewer Turn
}

// collaborate stores a Work Item whose Attempt 1 is in state with the
// development activation activation-1 and the review activation
// activation-2. active names the activation that is ACTIVE ("development",
// "review", or "" for none); every other activation ended with a declared
// outcome. Turns are started, and with prepared also prepared, so that the
// Turn started and prepared last is never the active activation's: a
// binding that routes by the latest Turn fails.
func collaborate(t *testing.T, binding Binding, state repository.AttemptState, active string, prepared bool) collaborating {
	t.Helper()
	return collaborateOn(t, binding, collaborationDefinition(), state, active, prepared)
}

// collaborateOn is collaborate with the Attempt running snapshot, a
// Definition with the same development and review Stages.
func collaborateOn(t *testing.T, binding Binding, snapshot repository.DefinitionSnapshot, state repository.AttemptState, active string, prepared bool) collaborating {
	t.Helper()
	ctx := t.Context()
	repositories := binding.Open(t)
	if err := repositories.Snapshots.Put(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	item, err := repositories.WorkItems.Create(ctx, newWorkItem(collaborationWorkItem, "x"))
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	c := collaborating{repositories: repositories}
	if active == "review" {
		c.reviewer = binding.Turns(t, repositories, collaborationWorkItem, "reviewer")
		c.developer = binding.Turns(t, repositories, collaborationWorkItem, "developer")
	} else {
		c.developer = binding.Turns(t, repositories, collaborationWorkItem, "developer")
		c.reviewer = binding.Turns(t, repositories, collaborationWorkItem, "reviewer")
	}
	activations := []repository.Activation{
		{ID: "activation-1", Stage: "development", Trigger: "workflow.started", State: repository.ActivationEnded, Participant: c.developer.Participant, TurnRequestID: "turn-request-1"},
		{ID: "activation-2", Stage: "review", Trigger: "proposal.published", State: repository.ActivationEnded, Participant: c.reviewer.Participant, TurnRequestID: "turn-request-2"},
	}
	for index := range activations {
		if activations[index].Stage == active {
			activations[index].State = repository.ActivationActive
			continue
		}
		declare(&activations[index])
	}
	item.Attempts = []repository.Attempt{{Number: 1, Definition: snapshot.Hash, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", State: state, Activations: activations}}
	item.Participants = []repository.Participant{
		{ID: c.developer.Participant, Profile: "developer", SessionID: "session-developer"},
		{ID: c.reviewer.Participant, Profile: "reviewer", SessionID: "session-reviewer"},
	}
	c.item = saved(t, repositories, item)
	if err := repositories.Collaboration.Open(ctx, collaborationWorkItem, channelOf(1)); err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if !prepared {
		return c
	}
	first, last := c.developer, c.reviewer
	if active == "review" {
		first, last = c.reviewer, c.developer
	}
	for _, turn := range []Turn{first, last} {
		c.prepare(t, turn)
	}
	return c
}

func (c collaborating) prepare(t *testing.T, turn Turn) {
	t.Helper()
	if _, err := c.repositories.Collaboration.Prepare(t.Context(), collaborationWorkItem, turn.Participant, turn.ID); err != nil {
		t.Fatalf("Prepare(%s) error = %v", turn.Participant, err)
	}
}

var humanSources atomic.Int64

// admit admits command from a maintainer with write permission.
func (c collaborating) admit(t *testing.T, command collaboration.Command) collaboration.Receipt {
	t.Helper()
	source := fmt.Sprint(4000 + humanSources.Add(1))
	receipt, err := c.repositories.Collaboration.AdmitHumanInput(t.Context(), collaboration.HumanInput{
		WorkItemID: collaborationWorkItem, Command: command, At: time.Now(),
		Actor:  collaboration.Actor{ID: "alice", Name: "alice"},
		Source: collaboration.Source{Channel: "github_issue_comment", ID: source},
	})
	if err != nil {
		t.Fatalf("AdmitHumanInput(%+v) error = %v", command, err)
	}
	return receipt
}

// ask publishes a round of one question asked by turn.
func (c collaborating) ask(t *testing.T, turn Turn, question string) collaboration.Round {
	t.Helper()
	questions := []collaboration.Question{{ID: "question-1", Body: question}}
	operation := turn.Reserve(t, "request_clarification", map[string]any{"questions": []any{map[string]any{"id": "question-1", "body": question}}})
	round, err := c.repositories.Collaboration.Request(t.Context(), turn.Fence, collaborationWorkItem, operation, "", questions, nil)
	if err != nil {
		t.Fatalf("Request() error = %v", err)
	}
	source := collaboration.Source{Channel: "github_issue_comment", ID: fmt.Sprint(3000 + humanSources.Add(1))}
	if err := c.repositories.Collaboration.ConfirmPublication(t.Context(), collaborationWorkItem, round.ID, source); err != nil {
		t.Fatalf("ConfirmPublication() error = %v", err)
	}
	return round
}

func (c collaborating) state(t *testing.T) collaboration.State {
	t.Helper()
	state, err := c.repositories.Collaboration.Get(t.Context(), collaborationWorkItem)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	return state
}

// input is the accepted input of receipt.
func (c collaborating) input(t *testing.T, receipt collaboration.Receipt) collaboration.Input {
	t.Helper()
	if receipt.ResponseID == "" {
		t.Fatalf("receipt %+v accepted no input", receipt)
	}
	state := c.state(t)
	index := slices.IndexFunc(state.Inputs, func(input collaboration.Input) bool { return input.ID == receipt.ResponseID })
	if index < 0 {
		t.Fatalf("inputs = %+v, want input %s", state.Inputs, receipt.ResponseID)
	}
	return state.Inputs[index]
}

func steer(body string) collaboration.Command {
	return collaboration.Command{Kind: "steer", Body: body}
}

func answer(round collaboration.Round, body string) collaboration.Command {
	return collaboration.Command{Kind: "answer", Target: round.Reference, Body: body}
}

// RunCollaboration runs the conformance tests of Collaboration and of
// WorkItems.Answered.
func RunCollaboration(t *testing.T, binding Binding) {
	if binding.Turns == nil {
		t.Fatal("the binding provides no live Turns")
	}
	t.Run("InputWithoutAnActiveAttemptIsIgnoredSilently", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptCompleted, "", true)
		for _, command := range []collaboration.Command{steer("Also add a Polish greeting."), {Kind: "answer", Target: "R1", Body: "Use Polish."}} {
			receipt, err := c.repositories.Collaboration.AdmitHumanInput(t.Context(), collaboration.HumanInput{
				WorkItemID: collaborationWorkItem, Command: command, At: time.Now(),
				Actor:  collaboration.Actor{ID: "alice", Name: "alice"},
				Source: collaboration.Source{Channel: "github_issue_comment", ID: fmt.Sprint(4000 + humanSources.Add(1))},
			})
			if err != nil || receipt.ID != "" || receipt.Feedback != "" || receipt.ResponseID != "" {
				t.Errorf("AdmitHumanInput(%s) without an ACTIVE Attempt = %+v, %v, want the zero Receipt and no error", command.Kind, receipt, err)
			}
		}
		if state := c.state(t); len(state.Inputs) != 0 || len(state.Receipts) != 0 {
			t.Errorf("collaboration = %d inputs and %d receipts (%+v), want none", len(state.Inputs), len(state.Receipts), state.Receipts)
		}
	})
	t.Run("ARefusedRepeatableInputLeavesNoReceipt", func(t *testing.T) {
		// The same source answers R1 before and after it is asked. Only a
		// refusal of input that is not repeatable is stored, and returned
		// again.
		for _, repeatable := range []bool{true, false} {
			c := collaborate(t, binding, repository.AttemptActive, "development", true)
			input := collaboration.HumanInput{
				WorkItemID: collaborationWorkItem, Command: collaboration.Command{Kind: "answer", Target: "R1", Body: "Use Polish."}, At: time.Now(),
				Actor:      collaboration.Actor{ID: "alice", Name: "alice"},
				Source:     collaboration.Source{Channel: "omnigrex", ID: fmt.Sprint(4000 + humanSources.Add(1))},
				Repeatable: repeatable,
			}
			admit := func() collaboration.Receipt {
				t.Helper()
				receipt, err := c.repositories.Collaboration.AdmitHumanInput(t.Context(), input)
				if err != nil {
					t.Fatal(err)
				}
				return receipt
			}
			if refused := admit(); refused.ResponseID != "" || refused.Feedback == "" {
				t.Fatalf("an answer to no round = %+v, want it refused with feedback", refused)
			}
			want := 1
			if repeatable {
				want = 0
			}
			if receipts := c.state(t).Receipts; len(receipts) != want {
				t.Errorf("repeatable %t: receipts after the refusal = %+v, want %d", repeatable, receipts, want)
			}
			c.ask(t, c.developer, "Which language?")
			if accepted := admit().ResponseID != ""; accepted != repeatable {
				t.Errorf("repeatable %t: the same source answered the round: %t", repeatable, accepted)
			}
			if inputs := c.state(t).Inputs; len(inputs) != 1-want {
				t.Errorf("repeatable %t: inputs = %+v, want %d", repeatable, inputs, 1-want)
			}
		}
	})
	t.Run("SteeringGoesToTheParticipantOfTheActiveActivation", func(t *testing.T) {
		for _, active := range []string{"development", "review"} {
			c := collaborate(t, binding, repository.AttemptActive, active, true)
			want := c.developer.Participant
			if active == "review" {
				want = c.reviewer.Participant
			}
			if input := c.input(t, c.admit(t, steer("Please make the greeting English."))); input.ParticipantID != want {
				t.Errorf("%s active: steering accepted for %q, want the active activation's Participant %q", active, input.ParticipantID, want)
			}
		}
	})
	t.Run("AnAnswerGoesToItsRoundsParticipantAndAnAmendmentToItsInputs", func(t *testing.T) {
		// The development activation is active and the reviewer's Turn was
		// prepared last: each asker's answer and amendment still go to it.
		for _, asker := range []string{"developer", "reviewer"} {
			c := collaborate(t, binding, repository.AttemptActive, "development", true)
			turn := c.developer
			if asker == "reviewer" {
				turn = c.reviewer
			}
			round := c.ask(t, turn, "Should the greeting mention the guide?")
			answered := c.input(t, c.admit(t, answer(round, "No, keep it short.")))
			if answered.ParticipantID != turn.Participant || answered.RoundID != round.ID {
				t.Errorf("answer to the %s's %s = %+v, want it accepted for the %s and the round %s", asker, round.Reference, answered, asker, round.ID)
			}
			amended := c.input(t, c.admit(t, collaboration.Command{Kind: "amend", Target: answered.Reference, Body: "Mention it in one line."}))
			if amended.ParticipantID != turn.Participant {
				t.Errorf("amendment of the %s's %s accepted for %q, want %q", asker, answered.Reference, amended.ParticipantID, turn.Participant)
			}
		}
	})
	t.Run("RoundsArePerParticipantAndEachStaysAnswerable", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "review", true)
		developers := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		reviewers := c.ask(t, c.reviewer, "Should the greeting mention the guide?")
		state := c.state(t)
		for _, round := range state.Rounds {
			if round.ID == developers.ID && round.SupersededBy != "" || round.ID == reviewers.ID && round.Supersedes != "" {
				t.Errorf("round %s = %+v, want the reviewer's round to replace none of the developer's", round.Reference, round)
			}
		}
		for _, tc := range []struct {
			round       collaboration.Round
			participant string
		}{{developers, c.developer.Participant}, {reviewers, c.reviewer.Participant}} {
			receipt := c.admit(t, answer(tc.round, "Answered."))
			if receipt.ResponseID == "" || !strings.Contains(receipt.Feedback, "queued as") {
				t.Errorf("answer to %s = %+v, want it accepted", tc.round.Reference, receipt)
				continue
			}
			if input := c.input(t, receipt); input.ParticipantID != tc.participant || input.RoundID != tc.round.ID {
				t.Errorf("answer to %s = %+v, want it accepted for %q", tc.round.Reference, input, tc.participant)
			}
		}
	})
	t.Run("PrepareDeliversOnlyItsParticipantsInput", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "review", false)
		round := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		developers := c.admit(t, answer(round, "English."))
		reviewers := c.admit(t, steer("Check the wording too."))
		c.prepare(t, c.reviewer)
		for _, tc := range []struct {
			receipt   collaboration.Receipt
			delivered string
		}{{developers, ""}, {reviewers, c.reviewer.ID}} {
			if input := c.input(t, tc.receipt); input.DeliveredTo != tc.delivered {
				t.Errorf("input %s of %q delivered to %q, want %q", input.Reference, input.ParticipantID, input.DeliveredTo, tc.delivered)
			}
		}
	})
	t.Run("AssessRecordsTheAssessmentOfADeliveredInput", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		input := c.input(t, c.admit(t, steer("Please make the greeting English.")))
		c.prepare(t, c.developer)
		assessments := []collaboration.Assessment{{InputID: input.ID, EvidenceIDs: []string{input.ID}, Disposition: "uncertain", Explanation: "Which English variant?"}}
		operation := c.developer.Reserve(t, "assess_human_input", map[string]any{"assessments": []any{map[string]any{
			"input_id": input.ID, "evidence_ids": []any{input.ID}, "disposition": "uncertain", "explanation": "Which English variant?",
		}}})
		if err := c.repositories.Collaboration.Assess(t.Context(), c.developer.Fence, collaborationWorkItem, operation, assessments); err != nil {
			t.Fatalf("Assess() error = %v", err)
		}
		state := c.state(t)
		if !slices.ContainsFunc(state.Assessments, func(assessment collaboration.Assessment) bool {
			return assessment.InputID == input.ID && assessment.Disposition == "uncertain"
		}) {
			t.Errorf("assessments = %+v, want the uncertain assessment of %s", state.Assessments, input.Reference)
		}
		// The coordinator's human input rule reads these stored fields
		// (decision 0076 D4): the uncertain assessment is this operation's,
		// of an input of the Developer, and the Reviewer has no input.
		if !slices.ContainsFunc(state.Assessments, func(assessment collaboration.Assessment) bool {
			return assessment.InputID == input.ID && assessment.OriginOperationID == operation
		}) {
			t.Errorf("assessments = %+v, want the assessment of %s attributed to operation %s", state.Assessments, input.Reference, operation)
		}
		for _, stored := range state.Inputs {
			if stored.ParticipantID != c.developer.Participant {
				t.Errorf("input %s is for %q, want every input the Developer's", stored.Reference, stored.ParticipantID)
			}
		}
	})
	t.Run("AnsweredOnlyWhenThePendingInputIsTheWaitingParticipants", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", true)
		reviewers := c.ask(t, c.reviewer, "Should the greeting mention the guide?")
		developers := c.ask(t, c.developer, "Should the greeting be in English or in Polish?")
		item := c.item.Clone()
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

		wantAnswered := func(what string, want bool) {
			t.Helper()
			answered, err := c.repositories.WorkItems.Answered(t.Context(), 10)
			if err != nil {
				t.Fatalf("Answered() error = %v", err)
			}
			if got := slices.Contains(answered, collaborationWorkItem); got != want {
				t.Errorf("%s: Answered() = %q, want the Work Item answered %t", what, answered, want)
			}
		}
		wantAnswered("no input", false)
		c.admit(t, answer(reviewers, "No, keep it short."))
		wantAnswered("an answer for the reviewer, whose activation ended", false)
		c.admit(t, answer(developers, "English."))
		wantAnswered("an answer for the waiting developer", true)
	})
	runCollaborationAfterHandoff(t, binding)
	runCollaborationRound2(t, binding)
	runCollaborationRound3(t, binding)
	runCollaborationIntegrityRound3(t, binding)
	runCollaborationIntegrityRound4(t, binding)
	runCollaborationChannels(t, binding)
	runCollaborationOptions(t, binding)
}
