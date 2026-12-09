package coordinator

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// The coordinator's own effect kinds, beside the GitHub action kinds of the
// Definition (definition.ActionLabelAdd, ActionLabelRemove, and
// ActionComment).
const (
	// effectSubmitTurn provisions the Session and submits the Turn
	// request of an active activation. Its value is the operator's step
	// budget fallback when the activation started, so that every try
	// requests the budget resolved then (decision 0045).
	effectSubmitTurn = "submit_turn"
	// effectCompleteAttempt completes the Attempt of an outcome with
	// ends_attempt. It is queued after the outcome's actions, so the
	// Attempt completes only once every one of them took effect (Q28).
	effectCompleteAttempt = "complete_attempt"
	// effectStopTurn stops the Turn of the Turn request its value names,
	// which the closure of the Issue cancelled with its Attempt (Q12).
	effectStopTurn = "stop_turn"
	// effectRetainParticipants schedules the Participant retention of the
	// Work Item whose Issue was closed, with the collection deadline its
	// value records (RFC 3339), under its own ID as the retention token
	// (Q12).
	effectRetainParticipants = "retain_participants"
	// effectReleaseParticipants cancels the Participant retention that the
	// retain_participants effect its value names scheduled, before a
	// binding's next Attempt uses the Participants again (Q12).
	effectReleaseParticipants = "release_participants"
	// effectRetireRounds retires the clarification rounds of the Work
	// Item's earlier Attempts before the first Turn of its next Attempt
	// (collaboration.State.Retire); human input admission refuses answers
	// to any round while it is pending (repository.HumanInputRoute).
	effectRetireRounds = repository.EffectRetireRounds
)

// The effect lists of an activation, which name its effects' idempotency
// keys: the start and end steps, the on_start hook, the outcome actions,
// and the hooks of a Human Handoff that the activation caused.
const (
	listStart            = "start"
	listOnStart          = "on_start"
	listEnd              = "end"
	listOutcome          = "outcome"
	listOnLimitExhausted = "on_limit_exhausted"
	listOnHandoff        = "on_handoff"
	// listCancel names the effects of the closure that cancelled an
	// Attempt, on its latest activation: the stop of its live Turn and
	// the Workflow's on_cancel hook.
	listCancel   = "cancel"
	listOnCancel = "on_cancel"
	// listRetain names the Participant retention of a closure, with the
	// closure's ordinal among the Work Item's closures from 1, and
	// listRelease its cancellation by a binding's next Attempt.
	listRetain  = "retain.%d"
	listRelease = "release"
	listRetire  = "retire"
	// listRetry names the Turn submission of a retry, with the retry
	// request's suffix after the activation's ID.
	listRetry = "retry%s"
	// listContinue names the effects of the continuation of an activation's
	// nth wait, with the wait's ordinal from 1: its Turn submission.
	listContinue = "continue.%d"
)

// engine changes one Attempt of a Work Item aggregate by the Attempt's
// Definition. Every change it makes is committed in one write of the
// aggregate, so an emitted event, the activation it creates, the effects
// they queue, and a Human Handoff they cause commit atomically with the
// change that caused them (Q4, Q12, Q14).
type engine struct {
	item       *repository.WorkItem
	attempt    int // the Attempt's index
	definition definition.Definition
	// stepBudget is the operator's step budget fallback of the Turns that
	// the change requests.
	stepBudget stepbudget.Limit

	// completing is set while the outcome that ends the Attempt emits its
	// events, which activate nothing (Q28).
	completing bool
	// exhausted is the first event of the change whose activation the
	// Stage's budget refused (Q11), if any.
	exhausted *repository.Event
}

func (engine *engine) current() *repository.Attempt { return &engine.item.Attempts[engine.attempt] }

// enqueue appends an effect of an activation's list to the queue. Its ID,
// the activation's ID, the list, and the index, is its deterministic
// idempotency key, which a comment's Omnigrex marker carries.
func (engine *engine) enqueue(activation, list string, index int, kind, value string) {
	engine.item.Effects = append(engine.item.Effects, repository.Effect{
		ID: fmt.Sprintf("%s:%s:%d", activation, list, index), Attempt: engine.current().Number, Activation: activation,
		Kind: kind, Value: value, State: repository.EffectPending,
	})
}

// enqueueAction appends the effect of a Definition action, which records
// whether the action ignores its failure (Q14).
func (engine *engine) enqueueAction(activation, list string, index int, action definition.Action) {
	engine.enqueue(activation, list, index, action.Kind, action.Value)
	engine.item.Effects[len(engine.item.Effects)-1].IgnoreFailure = action.IgnoreFailure
}

// project requests the projection of the changed state on the Issue
// (Q19).
func (engine *engine) project() { requestProjection(engine.item) }

// start starts a pending activation: it becomes active, its status label is
// projected, its on_start hook queues in order, with its events emitted
// now, and its Turn submission follows with the operator's step budget
// fallback of now (Q19). An event of the hook that the budget refuses
// hands the Attempt off instead of submitting the Turn (Q11).
func (engine *engine) start(index int) {
	activation := &engine.current().Activations[index]
	activation.State = repository.ActivationActive
	id, stageName := activation.ID, activation.Stage
	stage, _ := engine.definition.Stage(stageName)
	engine.project()
	for position, action := range stage.OnStart() {
		if action.Kind == definition.ActionEvent {
			engine.emit(id, stageName, listOnStart, position, action.Value, "", nil)
			continue
		}
		engine.enqueueAction(id, listOnStart, position, action)
	}
	if engine.handOffExhausted() {
		return
	}
	engine.enqueue(id, listStart, 0, effectSubmitTurn, engine.stepBudget.String())
}

// startNext starts the earliest pending activation of the Attempt when no
// activation is active (Q15).
func (engine *engine) startNext() {
	attempt := engine.current()
	if attempt.State != repository.AttemptActive || slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationActive
	}) {
		return
	}
	if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationPending
	}); index >= 0 {
		engine.start(index)
	}
}

// eventPayload is the payload of an event that an outcome's action emits:
// the outcome and its summary, which is reported text and never parsed as
// a command or trigger (Q18).
type eventPayload struct {
	Outcome string `json:"outcome"`
	Summary string `json:"summary"`
}

// emit records the event that action position of an activation's list
// emits, with its provenance and revision, and activates the Stage that
// subscribes to it as a pending activation. An event that the outcome
// completing the Attempt emits activates nothing, and neither does one
// whose Stage used up its activation budget in the Attempt (Q11): the
// event records why, and the first refusal of the budget hands the
// Attempt off once the change queued its effects. An event already
// recorded is not emitted again.
func (engine *engine) emit(source, sourceStage, list string, position int, name, revision string, payload json.RawMessage) {
	id := fmt.Sprintf("%s:%s:%d", source, list, position)
	if slices.ContainsFunc(engine.item.Events, func(event repository.Event) bool { return event.ID == id }) {
		return
	}
	attempt := engine.current()
	event := repository.Event{
		ID: id, Attempt: attempt.Number, Name: name, SourceActivation: source, SourceStage: sourceStage, Revision: revision, Payload: payload,
	}
	if stage, subscribed := engine.definition.Activated(name); subscribed {
		switch {
		case attempt.State != repository.AttemptActive || engine.completing:
			event.Refusal = repository.RefusalAttemptCompleted
		case engine.budgetUsed(stage.Name()) >= stage.MaxActivationsPerAttempt():
			event.Refusal = repository.RefusalBudgetExhausted
			if engine.exhausted == nil {
				engine.exhausted = &event
			}
		default:
			event.Activation = engine.activate(stage, name)
		}
	}
	engine.item.Events = append(engine.item.Events, event)
}

// budgetUsed counts the activations of a Stage in the Attempt that use its
// budget (Q11): the pending and active ones, and the ended ones with an
// agent-declared outcome.
func (engine *engine) budgetUsed(stage string) int {
	used := 0
	for _, activation := range engine.current().Activations {
		if activation.Stage == stage && (activation.State != repository.ActivationEnded || activation.Outcome != "") {
			used++
		}
	}
	return used
}

// activate appends a pending activation of stage by trigger, with the
// Participant of the Stage's Agent Profile (Q22), and returns its ID.
func (engine *engine) activate(stage definition.Stage, trigger string) string {
	attempt := engine.current()
	participant, found := engine.item.Participant(stage.Profile())
	if !found {
		participant = participantOf(engine.item.ID, stage.Profile())
		engine.item.Participants = append(engine.item.Participants, participant)
	}
	id := activationIdentity(engine.item.ID, attempt.Number, len(attempt.Activations)+1)
	attempt.Activations = append(attempt.Activations, repository.Activation{
		ID: id, Stage: stage.Name(), Trigger: trigger, State: repository.ActivationPending, Participant: participant.ID, TurnRequestID: id,
	})
	return id
}

// end ends an active activation after its Turn, and projects the change.
// Without a recorded declaration the Attempt moves to Human Handoff for
// ending, the classified cause of the Turn's ending (Q12). With one, the
// outcome's actions queue in order, with their events emitted now with the
// declaration's verified head (Q4, Q14). An outcome with ends_attempt ends
// the Attempt's pending activations and queues the Attempt's completion
// after its actions, so the Attempt completes only once they took effect
// (Q28). An outcome of a kind that hands off, blocked, moves the Attempt to
// Human Handoff with cause BLOCKED once its actions queued, naming the
// activation, whose declaration records the reason (Q5, Q12). An event that
// the budget refused hands the Attempt off (Q11); otherwise the next
// pending activation starts.
func (engine *engine) end(index int, declaration *definition.Declaration, ending handoffEnding) {
	attempt := engine.current()
	activation := attempt.Activations[index]
	attempt.Activations[index].State = repository.ActivationEnded
	engine.project()
	if declaration == nil {
		engine.handOff(repository.Handoff{Cause: ending.cause, Activation: activation.ID, Detail: ending.detail}, nil)
		return
	}
	if declaration.EndsAttempt {
		engine.completing = true
		for position := range attempt.Activations {
			if attempt.Activations[position].State == repository.ActivationPending {
				attempt.Activations[position].State = repository.ActivationEnded
			}
		}
	}
	stage, _ := engine.definition.Stage(activation.Stage)
	payload, _ := json.Marshal(eventPayload{Outcome: declaration.Outcome, Summary: activation.OutcomeSummary})
	for position, action := range stage.OutcomeActions(declaration.Outcome) {
		if action.Kind == definition.ActionEvent {
			engine.emit(activation.ID, activation.Stage, listOutcome, position, action.Value, declaration.Head, payload)
			continue
		}
		engine.enqueueAction(activation.ID, listOutcome, position, action)
	}
	if declaration.HandsOff() {
		engine.handOff(repository.Handoff{
			Cause: repository.HandoffBlocked, Activation: activation.ID,
			Detail: fmt.Sprintf("Stage %s declared %s: %s", activation.Stage, declaration.Outcome, activation.OutcomeSummary),
		}, nil)
		return
	}
	if declaration.EndsAttempt {
		engine.enqueue(activation.ID, listEnd, 0, effectCompleteAttempt, "")
		return
	}
	if engine.handOffExhausted() {
		return
	}
	engine.startNext()
}

// wait ends the Turn of an active activation whose declaration waits for a
// human answer (decision 0055) without ending the activation: the
// declaration moves, unchanged, from the activation to a new open Wait with
// the Agent Turn that declared it, and the waiting label is projected. A
// waiting outcome has no actions and is no ending without an outcome.
func (engine *engine) wait(index int, agentTurn string) {
	activation := &engine.current().Activations[index]
	engine.item.Waits = append(engine.item.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: agentTurn,
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	})
	activation.Outcome, activation.OutcomeHead, activation.OutcomeSummary, activation.OutcomeOperation = "", "", "", ""
	engine.project()
}

// resume ends the open wait of an active activation with the accepted
// answers: the activation continues with its next Turn request, the
// activation's ID and the wait's ordinal, in the same Participant and Agent
// Session (Q22). A continuation is no new activation, so it uses no Stage
// budget (Q11). The projection that removes the waiting label is requested
// with the continued Turn's submission, which queues with the operator's
// step budget fallback of now; a drain runs the projection first.
func (engine *engine) resume(index int, answers []repository.Answer) {
	activation := &engine.current().Activations[index]
	ordinal := engine.waits(activation.ID)
	continuation := fmt.Sprintf("%s.%d", activation.ID, ordinal)
	open := slices.IndexFunc(engine.item.Waits, func(wait repository.Wait) bool { return wait.Activation == activation.ID && wait.Open() })
	engine.item.Waits[open].Continuation, engine.item.Waits[open].Answers = continuation, answers
	activation.TurnRequestID = continuation
	engine.project()
	engine.enqueue(activation.ID, fmt.Sprintf(listContinue, ordinal), 0, effectSubmitTurn, engine.stepBudget.String())
}

// waits counts the waits of an activation.
func (engine *engine) waits(activation string) int {
	count := 0
	for _, wait := range engine.item.Waits {
		if wait.Activation == activation {
			count++
		}
	}
	return count
}

// handOffExhausted moves the Attempt to Human Handoff when an event of the
// change was refused because its Stage used up its budget (Q11), naming
// the event and the activation that emitted it, and reports whether it
// did.
func (engine *engine) handOffExhausted() bool {
	event := engine.exhausted
	if event == nil || engine.current().State != repository.AttemptActive {
		return false
	}
	stage, _ := engine.definition.Activated(event.Name)
	detail := fmt.Sprintf("Stage %s used up its budget of %d activations per Attempt: the event %s of Stage %s would activate it again.",
		stage.Name(), stage.MaxActivationsPerAttempt(), event.Name, event.SourceStage)
	engine.handOff(repository.Handoff{Cause: repository.HandoffLimitExhausted, Activation: event.SourceActivation, Event: event.ID, Detail: detail}, stage.OnLimitExhausted())
	return true
}

// handOff moves the active Attempt to Human Handoff with its record (Q12):
// its pending and active activations end, so no Stage runs any more, and
// the open wait of a waiting one is closed, so no answer continues it; the
// effects queued after the FAILED effect it names, if any, end SKIPPED;
// the refused Stage's on_limit_exhausted hook, if any, then the Workflow's
// on_handoff hook queue once, in order, on the activation it names (Q19);
// and the handoff is projected.
func (engine *engine) handOff(handoff repository.Handoff, limitHook []definition.Action) {
	attempt := engine.current()
	handoff.Detail = bounded(handoff.Detail, repository.MaxHandoffDetail)
	attempt.State, attempt.Handoff = repository.AttemptHumanHandoff, &handoff
	for position := range attempt.Activations {
		attempt.Activations[position].State = repository.ActivationEnded
		for index := range engine.item.Waits {
			if wait := &engine.item.Waits[index]; wait.Activation == attempt.Activations[position].ID && wait.Open() {
				wait.Closed = true
			}
		}
	}
	if failed := slices.IndexFunc(engine.item.Effects, func(effect repository.Effect) bool { return effect.ID == handoff.Effect }); handoff.Effect != "" && failed >= 0 {
		for position := failed + 1; position < len(engine.item.Effects); position++ {
			if effect := &engine.item.Effects[position]; effect.State == repository.EffectPending {
				effect.State, effect.ClaimedUntil = repository.EffectSkipped, time.Time{}
			}
		}
	}
	for position, action := range limitHook {
		engine.enqueueAction(handoff.Activation, listOnLimitExhausted, position, action)
	}
	for position, action := range engine.definition.OnHandoff() {
		engine.enqueueAction(handoff.Activation, listOnHandoff, position, action)
	}
	engine.project()
}

// retry retries the current Turn request of an active activation whose Turn
// ended for an infrastructure cause (Q11): the activation continues with
// the request that retries it, in the same Participant and Agent Session,
// and its submission queues with the step budget fallback of the
// submission it retries, so the retry requests the same Turn. A retry is no
// new activation, so it uses no Stage budget, and nothing is projected: the
// Stage is still running.
func (engine *engine) retry(index int, fallback string) {
	activation := &engine.current().Activations[index]
	activation.TurnRequestID = repository.RetryRequest(activation.TurnRequestID)
	list := fmt.Sprintf(listRetry, strings.TrimPrefix(activation.TurnRequestID, activation.ID))
	engine.enqueue(activation.ID, list, 0, effectSubmitTurn, fallback)
}

// cancel cancels the active Attempt because its Issue was closed (Q12): it
// becomes CANCELLED with no Handoff, its pending and active activations end,
// so no Stage runs any more, the open wait of a waiting one is closed, so no
// answer continues it, and every effect of the Attempt that has not taken
// effect ends SKIPPED, so it never runs. The live Turn of its active
// activation, if any, is stopped, the Workflow's on_cancel hook queues once,
// in order, on the Attempt's latest activation (Q19), and the change is
// projected.
func (engine *engine) cancel() {
	attempt := engine.current()
	attempt.State = repository.AttemptCancelled
	running := ""
	for position := range attempt.Activations {
		activation := &attempt.Activations[position]
		if activation.State == repository.ActivationActive {
			running = activation.TurnRequestID
		}
		activation.State = repository.ActivationEnded
		for index := range engine.item.Waits {
			if wait := &engine.item.Waits[index]; wait.Activation == activation.ID && wait.Open() {
				wait.Closed = true
			}
		}
	}
	for position := range engine.item.Effects {
		if effect := &engine.item.Effects[position]; effect.Attempt == attempt.Number && effect.State == repository.EffectPending {
			effect.State, effect.ClaimedUntil = repository.EffectSkipped, time.Time{}
		}
	}
	latest := attempt.Activations[len(attempt.Activations)-1].ID
	if running != "" {
		engine.enqueue(latest, listCancel, 0, effectStopTurn, running)
	}
	for position, action := range engine.definition.OnCancel() {
		engine.enqueueAction(latest, listOnCancel, position, action)
	}
	engine.project()
}

// triggeringEvent returns the event that created an activation, if an
// action emitted it.
func triggeringEvent(item repository.WorkItem, activation string) (repository.Event, bool) {
	index := slices.IndexFunc(item.Events, func(event repository.Event) bool { return event.Activation == activation })
	if index < 0 {
		return repository.Event{}, false
	}
	return item.Events[index], true
}
