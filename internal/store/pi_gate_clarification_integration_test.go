//go:build integration

package store_test

// Phase-two V6 (plan section 6.6, carry-over 2): the configurable coordinator
// drives the clarification paths of the Pi workflow and recovery gates
// (clarification, clarification-large-history, and clarification-restart),
// which ran on the test coordinator until V6. The gate binds its Issue to
// piGateClarificationDefinition, the development and review chain whose
// Stages may each wait for a human answer. Real Pi asks through
// request_clarification and declares the needs_input outcome through
// complete_stage (agent/pi/qualification/turn.mjs, Stage mode); the
// maintainer answers with a signed issue_comment webhook,
// "/omnigrex answer R<n>", through the real webhook Handler, the durable
// inbox, and the webhook Processor with the production collaboration
// handler (webhook.IssueCollaboration over the Store, as cmd/omnigrex
// composes it). The answer ends the wait and the coordinator requests the
// waiting activation's next Turn in the same Participant and Agent Session.
//
// Every platform assertion of the moved paths stays: Participant and
// Session continuity across three Turns of each Role, no Runtime Process
// and no Turn while a question waits, bounded get_collaboration_record
// retrieval past more than 1 MiB of history with durable delivery, the
// rejection round of requireClarificationRejectionRound, exactly one
// publication and one native review, and, for clarification-restart, a
// recovered published question that waits without retry or Runtime Process
// until the human's answer schedules the retained-Session continuation with
// a greater execution epoch. testdata/pi-gate-assertion-map.md records the
// move.
//
// The gate settles the configurable coordinator's webhook intake and
// effects with the webhook Processor and Coordinator.ProcessEffects, the
// workers that V2 composes; a V6 worker that schedules the continuation
// belongs in settleConfigurable.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	// piGateClarificationWorkflow is the V6 Workflow of the clarification
	// paths.
	piGateClarificationWorkflow     = "clarification"
	piGateClarificationWorkflowPath = ".omnigrex/workflows/" + piGateClarificationWorkflow + ".yaml"

	// piGateClarificationDefinition is the V2 development and review chain
	// whose development and review Stages may each wait for a human answer
	// (Q13, Q18).
	piGateClarificationDefinition = `version: 1
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal; ask the maintainer when a choice is unclear.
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
    instructions: Review the controlled Change Proposal; ask the maintainer when a choice is unclear, and approve it when it is right.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`
)

// piGateCredentials is the Developer App's repository credential of the
// gate, which the collaboration handler checks the answering actor and
// posts its receipt with.
type piGateCredentials struct{}

func (piGateCredentials) RepositoryCredential(context.Context, string, string, int64) (string, error) {
	return "developer-token", nil
}

// testClarification runs two question and answer rounds in each of the
// retained Developer and Reviewer Sessions on the configurable coordinator,
// with more than 1 MiB of already delivered history when largeHistory is set.
func (f *piWorkflowFixture) testClarification(t *testing.T, largeHistory bool) {
	t.Helper()
	f.github.workflow = piGateClarificationWorkflow
	for _, agentProfile := range []string{"developer", "reviewer"} {
		var first piGateTurn
		for round := 0; round < 3; round++ {
			var turn piGateTurn
			if round == 0 && agentProfile == "developer" {
				turn = f.bind(t)
			} else {
				turn = f.requestedTurn(t, agentProfile)
			}
			if round == 0 {
				first = turn
			}
			if turn.participant != first.participant {
				t.Fatal("clarification replaced Participant or Session continuity")
			}
			if round > 0 {
				f.requireContinuation(t, first, turn)
			}
			f.runTurn(t)
			f.requireCompleted(t, turn)
			if largeHistory && round > 0 {
				var reads int
				if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='get_collaboration_record' AND state='SUCCEEDED'`, turn.turnID).Scan(&reads); err != nil || reads == 0 {
					t.Fatalf("bounded retrieval not exercised: %d %v", reads, err)
				}
				for _, input := range f.workItemCollaboration(t, turn.workItem).Inputs {
					if input.DeliveredTo == turn.turnID && input.DeliveryPending {
						t.Fatalf("real Pi reads did not durably deliver batch: %+v", input)
					}
				}
			}
			if round == 2 {
				if agentProfile == "developer" {
					f.requireStageOutcome(t, turn, "published", false)
				} else {
					f.requireStageOutcome(t, turn, "approved", true)
				}
				break
			}
			// The question ended the Turn, not the activation: no Runtime
			// Process is kept and no Turn is requested while the Session
			// waits, and the Session admits the next Turn once the answer
			// arrives.
			f.requireWaiting(t, turn)
			f.requireRuntimeRemoved(t, turn)
			f.settleConfigurable(t)
			f.requireNoTurnRequested(t)
			if largeHistory && round == 0 {
				// Seed durable, already-delivered historical fixture records. The actual next
				// prompt must traverse Pi RPC and retrieve the new answer despite >1 MiB history.
				owner := store.Owner{Kind: coordinator.OwnerKind, ID: turn.workItem}
				if err := f.database.UpdateCollaboration(f.ctx, owner, func(state *collaboration.State) error {
					for i := 0; i < 20; i++ {
						id := fmt.Sprintf("archive-%s-%d", agentProfile, i)
						state.Assessments = append(state.Assessments, collaboration.Assessment{OriginOperationID: "historical-fixture", InputID: id, EvidenceIDs: []string{id}, Disposition: "unchanged", Explanation: "Already interpreted historical fixture context."})
						state.Inputs = append(state.Inputs, collaboration.Input{ID: id, Kind: "steer", Body: strings.Repeat("old context ", 5500), Actor: collaboration.Actor{ID: "fixture-maintainer"}, Source: collaboration.Source{Channel: "qualification", ID: id}, ParticipantID: turn.participant.ID, DeliveredTo: turn.turnID, AcceptedAt: time.Now()})
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			rounds := f.participantRounds(t, turn)
			f.answer(t, rounds[len(rounds)-1].Reference, "Use option one.")
		}
	}
	if f.github.openCalls != 1 || f.github.reviewCalls != 1 {
		t.Fatalf("publication/review after clarification: opened=%d reviews=%d", f.github.openCalls, f.github.reviewCalls)
	}
	state := f.workItemCollaboration(t, f.developer.workItem)
	for _, agentProfile := range []string{"developer", "reviewer"} {
		participant := f.participant(t, agentProfile)
		requireClarificationRejectionRound(t, state, participant)
		f.requireSecretFreeHistory(t, participant)
	}
	t.Log("PASS: two question/answer rounds in each retained Developer/Reviewer Session of the configurable coordinator, no Runtime Process or Turn while waiting, normal publication and native review")
	t.Log("PASS: authoritative count admission, durable request and resolution rejections replayed through Pi, no invented interpretation origin, correction provenance")
}

// testClarificationRestart crashes after real Pi completed its prompt,
// published a question, and declared needs_input, before execution
// settlement. No live orchestrator state is reused by recovery: the
// recovered question waits without a retry, a Turn, or a Runtime Process,
// and only the human's answer schedules the retained-Session continuation.
func (f *piWorkflowFixture) testClarificationRestart(t *testing.T, agentProfile string) {
	t.Helper()
	f.github.workflow = piGateClarificationWorkflow
	var turn piGateTurn
	if agentProfile == "reviewer" {
		f.fault.mode = ""
		developer := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
		f.runTurn(t)
		f.requireCompleted(t, developer)
		f.requireStageOutcome(t, developer, "published", false)
		f.fault.mode = "clarification-restart"
		turn = f.requestedTurn(t, "reviewer")
	} else {
		turn = f.bind(t)
	}
	launched := f.launchRequested(t, turn)
	outcome, err := f.prompt(t, launched, nil)
	if err != nil || !outcome.Admitted || outcome.Status != agent.Completed {
		t.Fatal(outcome, err)
	}
	if err = launched.claim.Turn.CloseMutationAdmissionWithPromptEvidence(f.ctx, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := expireCoordinatorExecution(f.ctx, f.pool(t), launched.key()); err != nil {
		t.Fatal(err)
	}
	_ = launched.handle.AgentConnection().Close()
	f.restart(t)
	f.recover(t, turn, false)
	f.reconcileMutations(t)
	f.requireRecovered(t, turn)
	var rounds int
	if err = f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='request_clarification'`, turn.turnID).Scan(&rounds); err != nil || rounds != 1 {
		t.Fatalf("restart invented or lost the question: publications=%d %v", rounds, err)
	}
	f.requireWaiting(t, turn)
	// Recovery never schedules a retry by itself: no Turn is requested,
	// nothing is claimable, and no Runtime Process is kept while the
	// question waits.
	f.settleConfigurable(t)
	f.requireNoTurnRequested(t)
	if retry, claimed, err := f.database.TurnSource(f.applications()).Claim(f.ctx, "clarification-restart", time.Minute, 2); err != nil || claimed {
		t.Fatalf("restart invented retry %#v: %t %v", retry, claimed, err)
	}
	if observation, err := f.backend.Cleaner.ObserveKeyExit(f.ctx, f.fault.executions[len(f.fault.executions)-1].key); err != nil || observation.Running {
		t.Fatalf("Runtime Process retained during wait: %+v %v", observation, err)
	}
	asked := f.participantRounds(t, turn)
	if len(asked) != 1 || !asked[0].Published || asked[0].Reference != "R1" {
		t.Fatal("restart lost the permanent published target", asked)
	}
	answer := f.answer(t, asked[0].Reference, "Use option one.")
	next := f.requestedTurn(t, agentProfile)
	if next.participant != turn.participant {
		t.Fatalf("the continuation replaced the retained Participant: %+v, want %+v", next.participant, turn.participant)
	}
	f.requireContinuation(t, turn, next)
	claim, claimed, err := f.database.TurnSource(f.applications()).Claim(f.ctx, "clarification-continuation", time.Minute, 2)
	if err != nil || !claimed {
		t.Fatalf("answer did not admit the continuation: %t %v", claimed, err)
	}
	key := claim.Turn.Authority().Key
	if key.AgentTurnID != next.turnID || key.AgentSessionID != turn.participant.SessionID || key.ExecutionEpoch <= launched.key().ExecutionEpoch {
		t.Fatalf("recovered response lost retained ownership: %+v", key)
	}
	renderer, err := claim.Application.Refresh(f.ctx, turnexecution.PromptRefresh{DefaultRevision: f.head})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renderer.Render(); err != nil {
		t.Fatal(err)
	}
	var delivered []collaboration.Input
	for _, input := range f.workItemCollaboration(t, next.workItem).Inputs {
		if input.DeliveredTo == next.turnID {
			delivered = append(delivered, input)
		}
	}
	if len(delivered) != 1 || delivered[0].Kind != "answer" || delivered[0].Source.ID != fmt.Sprint(answer) || delivered[0].RoundID != asked[0].ID {
		t.Fatalf("continuation lost the recovered answer: %+v", delivered)
	}
	t.Logf("%s: recovered published clarification waits without retry or Runtime Process; only the human reply schedules retained-Session continuation", agentProfile)
}

// applications binds claimed executions and their mutation recoveries to
// the configurable coordinator through the production binding
// store.CoordinatorExecutions, as cmd/omnigrex composes it. It only
// observes, without changing, the MCP registration issued to each launched
// Turn, so that requireSecretFreeHistory checks every issued bearer token,
// including one its agent never presented.
func (f *piWorkflowFixture) applications() observedExecutions {
	return observedExecutions{CoordinatorExecutions: store.CoordinatorExecutions{Coordinator: f.configurable}, bearers: &f.bearers}
}

// observedExecutions is the production binding with its launched Turns'
// registrations observed.
type observedExecutions struct {
	store.CoordinatorExecutions
	bearers *observedBearers
}

func (executions observedExecutions) Bind(claimed store.TurnExecution) (turnexecution.TurnApplication, error) {
	application, err := executions.CoordinatorExecutions.Bind(claimed)
	if err != nil || application == nil {
		return application, err
	}
	return observedApplication{TurnApplication: application, bearers: executions.bearers}, nil
}

type observedApplication struct {
	turnexecution.TurnApplication
	bearers *observedBearers
}

func (application observedApplication) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	intent, err := application.TurnApplication.Launch(ctx)
	if intent.Hooks != nil {
		intent.Hooks = observedHooks{LaunchHooks: intent.Hooks, bearers: application.bearers}
	}
	return intent, err
}

type observedHooks struct {
	turnexecution.LaunchHooks
	bearers *observedBearers
}

func (hooks observedHooks) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	registration, err := hooks.LaunchHooks.RegisterCapabilities(expiresAt)
	hooks.bearers.issue(registration.Registration)
	return registration, err
}

// launchRequested claims the configurable coordinator's requested Turn
// through the production TurnSource and launches it with the production
// Launcher, so that a fault can be placed inside its prompt.
func (f *piWorkflowFixture) launchRequested(t *testing.T, turn piGateTurn) piLaunchedTurn {
	t.Helper()
	claim, claimed, err := f.database.TurnSource(f.applications()).Claim(f.ctx, "failure-qualification", time.Minute, 2)
	if err != nil || !claimed || claim.Turn.Authority().Key.AgentTurnID != turn.turnID {
		t.Fatalf("claim Turn %s: %t %v", turn.turnID, claimed, err)
	}
	repository, err := claim.Application.Prerequisites(f.ctx, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	launched := piLaunchedTurn{piGateTurn: turn, claim: claim}
	launched.handle, err = f.launcher.Launch(f.ctx, turnexecution.LaunchRequest{
		Turn: claim.Turn, Application: claim.Application, LeaseDuration: time.Minute, Repository: repository,
		ProviderCredentialJSON: json.RawMessage(`{"controlled":{"type":"api_key","key":"` + piGateProviderKey + `"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return launched
}

// coordinatorTurns returns the configurable coordinator's Turn requests by
// Turn id.
func (f *piWorkflowFixture) coordinatorTurns(t *testing.T) map[string]coordinator.Turn {
	t.Helper()
	rows, err := f.pool(t).Query(f.ctx, `SELECT agent_turn_id, intent FROM agent_turn_requests WHERE route=$1`, string(coordinator.ResultRoute))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	turns := map[string]coordinator.Turn{}
	for rows.Next() {
		var turnID string
		var intent json.RawMessage
		if err := rows.Scan(&turnID, &intent); err != nil {
			t.Fatal(err)
		}
		turn, err := coordinator.DecodeTurn(intent)
		if err != nil {
			t.Fatal(err)
		}
		turns[turnID] = turn
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return turns
}

// knownTurns are the coordinator Turns the gate already took.
func (f *piWorkflowFixture) knownTurns() []string {
	known := slices.Clone(f.taken)
	for _, turn := range []*piGateTurn{f.developer, f.reviewer} {
		if turn != nil {
			known = append(known, turn.turnID)
		}
	}
	return known
}

// requestedTurn takes the one Turn request of the configurable coordinator
// that the gate has not taken yet, which must be agentProfile's: the
// continuation of a waiting activation, or the review Stage's first Turn.
func (f *piWorkflowFixture) requestedTurn(t *testing.T, agentProfile string) piGateTurn {
	t.Helper()
	known := f.knownTurns()
	var turnID string
	var requested coordinator.Turn
	for id, turn := range f.coordinatorTurns(t) {
		if slices.Contains(known, id) {
			continue
		}
		if turnID != "" {
			t.Fatalf("the configurable coordinator requested more than one new Turn: %s and %s", turnID, id)
		}
		turnID, requested = id, turn
	}
	if turnID == "" {
		t.Fatalf("the configurable coordinator requested no new %s Turn", agentProfile)
	}
	if requested.Profile != agentProfile {
		t.Fatalf("the new Turn request = %+v, want the %s's", requested, agentProfile)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	participant, found := item.Participant(requested.Profile)
	if !found {
		t.Fatalf("Work Item %s has no %s Participant: %+v", item.ID, requested.Profile, item.Participants)
	}
	turn := piGateTurn{
		participant: piGateParticipant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
		turnID:      turnID, route: coordinator.ResultRoute, workItem: item.ID,
	}
	f.taken = append(f.taken, turnID)
	if f.reviewer == nil && agentProfile == "reviewer" {
		f.reviewer = &turn
	}
	return turn
}

// requireNoTurnRequested requires that the configurable coordinator
// requested no Turn that the gate has not taken.
func (f *piWorkflowFixture) requireNoTurnRequested(t *testing.T) {
	t.Helper()
	known := f.knownTurns()
	for id, turn := range f.coordinatorTurns(t) {
		if !slices.Contains(known, id) {
			t.Fatalf("the configurable coordinator requested Turn %s %+v while the question waits", id, turn)
		}
	}
}

// requireContinuation requires that next continues asked's activation: a
// new Turn request of the same Work Item, Attempt, activation, and Stage
// (decision 0055), in the same Participant and Agent Session (Q22).
func (f *piWorkflowFixture) requireContinuation(t *testing.T, asked, next piGateTurn) {
	t.Helper()
	turns := f.coordinatorTurns(t)
	first, continued := turns[asked.turnID], turns[next.turnID]
	if next.turnID == asked.turnID || continued.WorkItem != first.WorkItem || continued.Attempt != first.Attempt || continued.Activation != first.Activation || continued.Stage != first.Stage {
		t.Fatalf("Turn %s %+v does not continue the activation of Turn %s %+v", next.turnID, continued, asked.turnID, first)
	}
	if next.participant != asked.participant {
		t.Fatalf("the continuation's Participant %+v, want %+v", next.participant, asked.participant)
	}
}

// requireWaiting requires that a Turn of the configurable coordinator asked
// and waits: real Pi published a question through request_clarification and
// declared needs_input through complete_stage, which succeeded exactly once,
// and the activation and its Attempt are still open (decision 0055: waiting
// is a successful Turn settlement in the same Stage).
func (f *piWorkflowFixture) requireWaiting(t *testing.T, turn piGateTurn) {
	t.Helper()
	var asked int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='request_clarification' AND state='SUCCEEDED'`, turn.turnID).Scan(&asked); err != nil || asked == 0 {
		t.Fatalf("Turn %s published no question: %d %v", turn.turnID, asked, err)
	}
	var declarations int
	var declared string
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*), COALESCE(max(result->>'outcome'), '') FROM tool_invocations
WHERE agent_turn_id=$1 AND tool_name='complete_stage' AND kind='MUTATION' AND state='SUCCEEDED'`, turn.turnID).Scan(&declarations, &declared); err != nil || declarations != 1 || declared != "needs_input" {
		t.Fatalf("complete_stage of Turn %s: succeeded %d times with outcome %q, err %v; want exactly one needs_input declaration", turn.turnID, declarations, declared, err)
	}
	requested := f.coordinatorTurns(t)[turn.turnID]
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range item.Attempts {
		if attempt.Number != requested.Attempt {
			continue
		}
		if attempt.State != repository.AttemptActive {
			t.Fatalf("Attempt %d = %s while the question waits, want ACTIVE", attempt.Number, attempt.State)
		}
		for _, activation := range attempt.Activations {
			if activation.ID == requested.Activation {
				if activation.State == repository.ActivationEnded {
					t.Fatalf("activation %+v ended while its question waits", activation)
				}
				return
			}
		}
		t.Fatalf("Attempt %d has no activation %s: %+v", attempt.Number, requested.Activation, attempt.Activations)
	}
	t.Fatalf("Work Item %s has no Attempt %d", item.ID, requested.Attempt)
}

// workItemCollaboration is the Work Item owner's collaboration state.
func (f *piWorkflowFixture) workItemCollaboration(t *testing.T, workItem string) collaboration.State {
	t.Helper()
	state, err := f.database.GetCollaboration(f.ctx, workItem)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// participantRounds are the clarification rounds of the Turn's Participant.
func (f *piWorkflowFixture) participantRounds(t *testing.T, turn piGateTurn) []collaboration.Round {
	t.Helper()
	var rounds []collaboration.Round
	for _, round := range f.workItemCollaboration(t, turn.workItem).Rounds {
		if round.ParticipantID == turn.participant.ID {
			rounds = append(rounds, round)
		}
	}
	if len(rounds) == 0 {
		t.Fatalf("Participant %s published no clarification round", turn.participant.ID)
	}
	return rounds
}

// answer posts the maintainer's answer to the round reference on the gate's
// Issue as a signed issue_comment webhook, has the webhook Processor apply
// it, settles the coordinator, and returns the comment id.
func (f *piWorkflowFixture) answer(t *testing.T, reference, body string) int64 {
	t.Helper()
	f.answers++
	comment := int64(7000 + f.answers)
	delivery := uuid.NewString()
	payload := map[string]any{
		"action":       "created",
		"installation": map[string]any{"id": 77},
		"sender":       map[string]any{"id": piGateMaintainerID, "login": piGateMaintainer},
		"repository":   map[string]any{"id": piGateRepository, "name": "repo", "owner": map[string]any{"login": "owner"}},
		"issue":        map[string]any{"id": f.issue.ID, "number": f.issue.Number, "state": "open", "title": "Scoped controlled Work Item"},
		"comment": map[string]any{
			"id": comment, "body": "/omnigrex answer " + reference + "\n" + body,
			"html_url":   fmt.Sprintf("https://github.com/owner/repo/issues/%d#issuecomment-%d", f.issue.Number, comment),
			"created_at": time.Now().UTC().Format(time.RFC3339),
			"user":       map[string]any{"id": piGateMaintainerID, "login": piGateMaintainer, "type": "User"},
		},
	}
	if status := postSignedWebhook(t, f.webhooks, []byte(piGateWebhookSecret), delivery, "issue_comment", payload); status != http.StatusAccepted {
		t.Fatalf("answer delivery status = %d, want 202", status)
	}
	f.settleConfigurable(t)
	var status string
	if err := f.pool(t).QueryRow(f.ctx, `SELECT status FROM webhook_deliveries WHERE delivery_id=$1`, delivery).Scan(&status); err != nil || (status != "PROCESSED" && status != "IGNORED") {
		t.Fatalf("answer delivery = %s, %v; want it applied", status, err)
	}
	return comment
}

// settleConfigurable runs the configurable coordinator's webhook intake and
// effect workers until neither has work.
func (f *piWorkflowFixture) settleConfigurable(t *testing.T) {
	t.Helper()
	for range 100 {
		processed, err := f.processor.ProcessNext(f.ctx)
		if err != nil {
			t.Fatalf("webhook Processor: %v", err)
		}
		effected, err := f.configurable.ProcessEffects(f.ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("coordinator effects: %v", err)
		}
		if !processed && !effected {
			return
		}
	}
	t.Fatal("the configurable coordinator did not settle")
}
