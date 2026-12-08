package coordinator

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// The coordinator's own effect kinds, beside the GitHub action kinds of the
// Definition (definition.ActionLabelAdd, ActionLabelRemove, and
// ActionComment).
const (
	// effectProject projects the Work Item on its Issue, level-based
	// (Q19): the status label of the active Stage, no other Stage status
	// label of the Definition, and COMPLETED when the Attempt is.
	effectProject = "project"
	// effectSubmitTurn provisions the Session and submits the Turn
	// request of an active activation. Its value is the operator's step
	// budget fallback when the activation started, so that every try
	// requests the budget resolved then (decision 0045).
	effectSubmitTurn = "submit_turn"
)

// The effect lists of an activation, which name its effects' idempotency
// keys: the start and end steps, the on_start hook, and the outcome
// actions.
const (
	listStart   = "start"
	listOnStart = "on_start"
	listEnd     = "end"
	listOutcome = "outcome"
	// listWait and listContinue name the effects of an activation's nth
	// wait, with the wait's ordinal from 1: its projection when it begins,
	// and the projection and Turn submission of its continuation.
	listWait     = "wait.%d"
	listContinue = "continue.%d"
)

// engine changes one Attempt of a Work Item aggregate by the Attempt's
// Definition. Every change it makes is committed in one write of the
// aggregate, so an emitted event, the activation it creates, and the
// effects they queue commit atomically with the change that caused them
// (Q4, Q14).
type engine struct {
	item       *repository.WorkItem
	attempt    int // the Attempt's index
	definition definition.Definition
	// stepBudget is the operator's step budget fallback of the Turns that
	// the change requests.
	stepBudget stepbudget.Limit
}

func (engine engine) current() *repository.Attempt { return &engine.item.Attempts[engine.attempt] }

// enqueue appends an effect of an activation's list to the queue. Its ID,
// the activation's ID, the list, and the index, is its deterministic
// idempotency key, which a comment's Omnigrex marker carries. A projection directly after an unclaimed projection
// would only repeat it, since a projection reads the state it projects when
// it runs, so it is not queued.
func (engine engine) enqueue(activation, list string, index int, kind, value string) {
	effects := engine.item.Effects
	if kind == effectProject && len(effects) != 0 {
		last := effects[len(effects)-1]
		if last.Kind == effectProject && last.State == repository.EffectPending && last.Tries == 0 {
			return
		}
	}
	engine.item.Effects = append(effects, repository.Effect{
		ID: fmt.Sprintf("%s:%s:%d", activation, list, index), Attempt: engine.current().Number, Activation: activation,
		Kind: kind, Value: value, State: repository.EffectPending,
	})
}

// start starts a pending activation: it becomes active, and its start
// effects queue in order: the projection of its status label, its on_start
// hook, whose events are emitted now, and its Turn submission with the
// operator's step budget fallback of now (Q19).
func (engine engine) start(index int) {
	activation := &engine.current().Activations[index]
	activation.State = repository.ActivationActive
	id, stageName := activation.ID, activation.Stage
	stage, _ := engine.definition.Stage(stageName)
	engine.enqueue(id, listStart, 0, effectProject, "")
	for position, action := range stage.OnStart() {
		if action.Kind == definition.ActionEvent {
			engine.emit(id, stageName, listOnStart, position, action.Value, "", nil)
			continue
		}
		engine.enqueue(id, listOnStart, position, action.Kind, action.Value)
	}
	engine.enqueue(id, listStart, 1, effectSubmitTurn, engine.stepBudget.String())
}

// startNext starts the earliest pending activation of the Attempt when no
// activation is active (Q15).
func (engine engine) startNext() {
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
// subscribes to it as a pending activation. Until the Stage activation
// budgets of V3, a Stage activates at most once per Attempt: an event that
// would activate a Stage again, or that the outcome completing the Attempt
// emits, activates nothing and records why. An event already recorded is
// not emitted again.
func (engine engine) emit(source, sourceStage, list string, position int, name, revision string, payload json.RawMessage) {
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
		case attempt.State != repository.AttemptActive:
			event.Refusal = repository.RefusalAttemptCompleted
		case slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.Stage == stage.Name() }):
			event.Refusal = repository.RefusalStageActivated
		default:
			event.Activation = engine.activate(stage, name)
		}
	}
	engine.item.Events = append(engine.item.Events, event)
}

// activate appends a pending activation of stage by trigger, with the
// Participant of the Stage's Agent Profile (Q22), and returns its ID.
func (engine engine) activate(stage definition.Stage, trigger string) string {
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

// end ends an active activation after its Turn, with the declaration it
// recorded, if any (Q5): an outcome with ends_attempt completes the Attempt,
// which ends its pending activations (Q28). The end queues the projection,
// then the outcome's actions in order, whose events are emitted now with
// the declaration's verified head (Q4, Q14), and finally starts the next
// pending activation.
func (engine engine) end(index int, declaration *definition.Declaration) {
	attempt := engine.current()
	activation := attempt.Activations[index]
	attempt.Activations[index].State = repository.ActivationEnded
	if declaration != nil && declaration.EndsAttempt {
		attempt.State = repository.AttemptCompleted
		for position := range attempt.Activations {
			if attempt.Activations[position].State == repository.ActivationPending {
				attempt.Activations[position].State = repository.ActivationEnded
			}
		}
	}
	engine.enqueue(activation.ID, listEnd, 0, effectProject, "")
	if declaration != nil {
		stage, _ := engine.definition.Stage(activation.Stage)
		payload, _ := json.Marshal(eventPayload{Outcome: declaration.Outcome, Summary: activation.OutcomeSummary})
		for position, action := range stage.OutcomeActions(declaration.Outcome) {
			if action.Kind == definition.ActionEvent {
				engine.emit(activation.ID, activation.Stage, listOutcome, position, action.Value, declaration.Head, payload)
				continue
			}
			engine.enqueue(activation.ID, listOutcome, position, action.Kind, action.Value)
		}
	}
	engine.startNext()
}

// wait ends the Turn of an active activation whose declaration waits for a
// human answer (decision 0055) without ending the activation: the
// declaration moves, unchanged, from the activation to a new open Wait with
// the Agent Turn that declared it, and the projection of the waiting label
// queues. A waiting outcome has no actions.
func (engine engine) wait(index int, agentTurn string) {
	activation := &engine.current().Activations[index]
	engine.item.Waits = append(engine.item.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: agentTurn,
		Outcome: activation.Outcome, Summary: activation.OutcomeSummary, Operation: activation.OutcomeOperation,
	})
	activation.Outcome, activation.OutcomeHead, activation.OutcomeSummary, activation.OutcomeOperation = "", "", "", ""
	engine.enqueue(activation.ID, fmt.Sprintf(listWait, engine.waits(activation.ID)), 0, effectProject, "")
}

// resume ends the open wait of an active activation with the accepted
// answers: the activation continues with its next Turn request, the
// activation's ID and the wait's ordinal, in the same Participant and Agent
// Session (Q22). The projection that removes the waiting label queues before
// the continued Turn's submission, with the operator's step budget fallback
// of now.
func (engine engine) resume(index int, answers []repository.Answer) {
	activation := &engine.current().Activations[index]
	ordinal := engine.waits(activation.ID)
	continuation := fmt.Sprintf("%s.%d", activation.ID, ordinal)
	open := slices.IndexFunc(engine.item.Waits, func(wait repository.Wait) bool { return wait.Activation == activation.ID && wait.Open() })
	engine.item.Waits[open].Continuation, engine.item.Waits[open].Answers = continuation, answers
	activation.TurnRequestID = continuation
	list := fmt.Sprintf(listContinue, ordinal)
	engine.enqueue(activation.ID, list, 0, effectProject, "")
	engine.enqueue(activation.ID, list, 1, effectSubmitTurn, engine.stepBudget.String())
}

// waits counts the waits of an activation.
func (engine engine) waits(activation string) int {
	count := 0
	for _, wait := range engine.item.Waits {
		if wait.Activation == activation {
			count++
		}
	}
	return count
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
