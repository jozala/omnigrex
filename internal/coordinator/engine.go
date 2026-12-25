package coordinator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// The coordinator's own effect kinds, beside the provider's action kinds of
// the Definition, such as the GitHub provider's label and comment actions.
const (
	// effectSubmitTurn provisions the Session and submits the Turn
	// request of an active activation. Its value is the operator's step
	// budget fallback when the activation started, so that every try
	// requests the budget resolved then (decision 0045).
	effectSubmitTurn = repository.EffectKindSubmitTurn
	// effectCompleteAttempt completes the Attempt of an outcome with
	// ends_attempt. It is queued after the outcome's actions, so the
	// Attempt completes only once every one of them took effect (Q28).
	effectCompleteAttempt = repository.EffectKindCompleteAttempt
	// effectStopTurn stops the unfinished Turn of an activation that a
	// Human Handoff or the closure of its Issue ended (V5 r1 D5, Q12); its
	// value is the Turn request.
	effectStopTurn = repository.EffectKindStopTurn
	// effectReleaseRetention cancels the Work Item's scheduled Participant
	// retention, the first effect of an Attempt after the first (V5 r1 D7).
	effectReleaseRetention = "release_retention"
	// effectRetainParticipants schedules the Participant retention of the
	// Work Item whose Issue was closed, with the collection deadline its
	// value records (RFC 3339), under its own ID as the retention token
	// (Q12).
	effectRetainParticipants = "retain_participants"
	// effectRetireRounds retires the clarification rounds of the Work
	// Item's earlier Attempts before the first Turn of its next Attempt
	// (collaboration.State.Retire); human input admission refuses answers
	// to any round while it is pending (repository.HumanInputRoute).
	effectRetireRounds = repository.EffectRetireRounds
	// effectDeliverEvent delivers the event that the Work Item sends to its
	// Source Work Item (M7-Q24, Q78), whose ID is its own ID and its value,
	// to the source's latest Attempt, exactly once (Coordinator.deliverToSource).
	effectDeliverEvent = "deliver_event"
	// effectApplyIssueState applies the Issue's state again after a Human
	// Handoff ended an active activation of a Stage that may close the
	// Issue, such as a github_merge Stage, before its poll: a closure that
	// waits for that poll (Coordinator.close) would otherwise end nothing
	// (M7-Q78, Q12). It records the state through
	// Coordinator.recordIssueState, not applyIssueState, since the effect
	// runs inside a drain, which goes on to run the effects that the state
	// queues, and applyIssueState would drain again from inside it. An
	// Issue that is gone fails it for good at once.
	effectApplyIssueState = "apply_issue_state"
	// effectCloseWorkItem closes the Work Item after an outcome that merged its
	// Change Proposal, in the write that records the effect DONE (UI-Q30). It
	// is queued after the outcome's actions, whose Attempt has ended, so an
	// action that failed for good does not hold the closing back. It closes
	// nothing that was closed or started again since. A Work Item that somebody
	// closed and reopened while the actions ran does not stay open, though: the
	// event of that merge closes it again (accepted, UI-Q42).
	effectCloseWorkItem = "close_work_item"
	// effectReportStarted comments on the subject of a Source Work Item
	// that was closed with the Started Work Items that stay open
	// (reportOpenStarted, M7-Q72).
	effectReportStarted = "report_started"
)

// The effect lists of an activation, which name its effects' idempotency
// keys: the start and end steps, the on_start hook, the outcome actions,
// and the hooks of a Human Handoff that the activation caused.
const (
	listStart            = "start"
	listStop             = "stop"
	listConsume          = "consume"
	listRetention        = "retention"
	listOnStart          = "on_start"
	listEnd              = "end"
	listClose            = "close"
	listOutcome          = "outcome"
	listOnLimitExhausted = "on_limit_exhausted"
	// listRoute names the on_limit_exhausted hook of the Stage it names when
	// the hook routed the Stage's exhausted budget to its handling Stage
	// instead of a Human Handoff (M7-Q39): its actions, and the event it
	// emits, which marks that the Stage routed in the Attempt.
	listRoute     = "on_limit_exhausted.%s"
	listOnHandoff = "on_handoff"
	// listIssueState names the effect that applies the Issue's state again
	// after a Human Handoff ended the activation that a closure waits for.
	listIssueState = "issue_state"
	// listOnCancel names the Workflow's on_cancel hook that the closure of
	// an Issue queues on its cancelled Attempt's latest activation.
	listOnCancel = "on_cancel"
	// listClosed names the built-in work_item.closed that the nth closure
	// of a Started Work Item's Issue sends to its source, with the closure's
	// ordinal among the Work Item's closures that sent one, from 1 (M7-Q78).
	listClosed = "closed.%d"
	// listRetain names the Participant retention of a closure, with the
	// closure's ordinal among the Work Item's closures from 1, and
	// listRetire the retirement of the earlier Attempts' clarification
	// rounds by a binding's next Attempt.
	listRetain = "retain.%d"
	listRetire = "retire"
	// listReportStarted names the report of a closure of a Source Work
	// Item's subject on its open Started Work Items, with the closure's
	// ordinal among the Work Item's reports from 1 (M7-Q72).
	listReportStarted = "started.%d"
	// listUnbind names the removal of the earlier Workflow's binding by the
	// first activation of a Work Item on which another Workflow was started.
	listUnbind = "unbind"
	// listKeepOpen names the request that the merge of the Change Proposal,
	// which an earlier Attempt opened, does not close the subject.
	listKeepOpen = "keep_open"
	// listRetry names the Turn submission of a retry, with the retry
	// request's suffix after the activation's ID.
	listRetry = "retry%s"
	// listContinue names the effects of the continuation of an activation's
	// nth wait, with the wait's ordinal from 1: its Turn submission.
	listContinue = "continue.%d"
	// listWait names the actions of the waiting outcome that began an
	// activation's nth wait, with the wait's ordinal from 1 (Q13).
	listWait = "wait.%d"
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
	// now is the time of the change, which anchors the evaluation of the
	// github_checks activations it starts (Q10).
	now time.Time

	// completing is set while the outcome that ends the Attempt emits its
	// events, which activate nothing (Q28).
	completing bool
	// exhausted are the events of the change whose activations their
	// Stages' budgets refused (Q11), in order, until handOffExhausted
	// handles them.
	exhausted []repository.Event
	// head is the Change Proposal's head when the change began, or "" when
	// the Work Item has none: a queued activation of another revision is
	// stale at dequeue (Q15).
	head string
	// polled is set while the change records the poll of the Attempt's
	// active evaluated activation, which reads the Issue's state itself
	// (integration.Evaluation.SubjectClosed).
	polled bool
}

func (engine *engine) current() *repository.Attempt { return &engine.item.Attempts[engine.attempt] }

// stamp is the time of the change as the store keeps it, to the
// microsecond, or zero for a change that records no time.
func (engine *engine) stamp() time.Time { return engine.now.UTC().Truncate(time.Microsecond) }

// endActivation ends an activation that has not ended yet and records when
// it ended; an ended activation never changes.
func (engine *engine) endActivation(activation *repository.Activation) {
	if activation.State == repository.ActivationEnded {
		return
	}
	activation.State, activation.Ended = repository.ActivationEnded, engine.stamp()
}

// endAttempt completes or cancels the current Attempt and records when.
func (engine *engine) endAttempt(state repository.AttemptState) {
	attempt := engine.current()
	attempt.State, attempt.Ended = state, engine.stamp()
}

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
// whether the action ignores its failure (Q14), its options, which its
// provider receives with the action context (Q14, LL3), and its target.
func (engine *engine) enqueueAction(activation, list string, index int, action definition.Action) {
	engine.enqueue(activation, list, index, action.Kind, action.Value)
	effect := &engine.item.Effects[len(engine.item.Effects)-1]
	effect.IgnoreFailure = action.IgnoreFailure
	effect.IncludeAgentOutput, effect.IncludeHandoffCause, effect.Unredacted = action.IncludeAgentOutput, action.IncludeHandoffCause, action.Unredacted
	effect.Options = action.Options
	engine.target(effect, action.OnChangeProposal)
}

// target fixes the target of an effect queued now (plan section 3.8): on
// the Change Proposal, the Work Item's association, which every try then
// acts on. Without one, the effect worker resolves the Change Proposal that a
// resume would adopt when the effect comes next, and skips the effect when
// there is none (settleTargets).
func (engine *engine) target(effect *repository.Effect, onChangeProposal bool) {
	effect.OnChangeProposal = onChangeProposal
	if onChangeProposal {
		effect.ChangeProposal = bytes.Clone(engine.item.ChangeProposal)
	}
}

// effectList returns the list of an effect's activation that its ID names
// (enqueue), such as outcome or on_handoff.
func effectList(effect repository.Effect) string {
	list := strings.TrimPrefix(effect.ID, effect.Activation+":")
	if index := strings.LastIndex(list, ":"); index >= 0 {
		list = list[:index]
	}
	return list
}

// consumeTrigger queues the consumption of the trigger occurrence that
// requested the activation, once the activation starts or is dropped (plan
// section 3.5, V5 r1 D9), with the action that the trigger's kind names
// (definition.TriggerConsumption), such as the removal of a trigger label:
// an occurrence stays unconsumed while its request is queued. The
// consumption acts where the occurrence was made, on the Issue or on the
// Change Proposal (Q16), and is idempotent, so an occurrence already
// consumed is no failure.
//
// An occurrence on the Change Proposal is consumed from the Work Item's
// Change Proposal at consumption (target), which is the Pull Request the
// label was added to: the occurrence fired only on the current Change
// Proposal (match), which fire records as the association with the
// request, so the consumption always has that target. The association
// changes only when an outcome declares the Pull Request its Turn worked
// on, which is that one, since a Turn cannot open another while it is open.
// Nothing reacts to the Pull Request's closure, merge, or replacement until
// the next Turn submission, which hands the Attempt off with
// CHANGE_PROPOSAL_CHANGED; the queued request may start before that, and is
// still consumed from the same Pull Request, because the association has
// not changed. So the consumption never acts on another Pull Request.
func (engine *engine) consumeTrigger(activation repository.Activation) {
	kind, value, found := strings.Cut(activation.Trigger, ":")
	if action := definition.TriggerConsumption(kind); found && action != "" {
		engine.enqueue(activation.ID, listConsume, 0, action, value)
		engine.target(&engine.item.Effects[len(engine.item.Effects)-1], activation.OnChangeProposal)
	}
}

// consumption reports whether effect consumes the trigger occurrence of its
// activation (consumeTrigger).
func consumption(effect repository.Effect) bool {
	return effect.ID == fmt.Sprintf("%s:%s:%d", effect.Activation, listConsume, 0)
}

// project requests the projection of the changed state on the Issue
// (Q19).
func (engine *engine) project() { requestProjection(engine.item) }

// start starts a pending activation: it becomes active, its status label is
// projected, its on_start hook queues in order, with its events emitted
// now, and its Turn submission follows with the operator's step budget
// fallback of now (Q19). An event of the hook that the budget refuses
// routes through on_limit_exhausted or hands the Attempt off instead of
// submitting the Turn (Q11, M7-Q39). An activation
// of an evaluated Stage, such as github_checks, submits no Turn: its
// evaluation starts now, with its deadline from now and its first poll due
// at once (Q10).
func (engine *engine) start(index int) {
	activation := &engine.current().Activations[index]
	activation.State, activation.Started = repository.ActivationActive, engine.stamp()
	id, stageName := activation.ID, activation.Stage
	if checks := activation.Checks; checks != nil {
		stage, _ := engine.definition.Stage(stageName)
		checks.Started, checks.Deadline = engine.now, engine.now.Add(stage.Deadline())
		checks.NextPoll, checks.ClaimedUntil = engine.now, time.Time{}
	}
	runsTurn := activation.Checks == nil
	stage, _ := engine.definition.Stage(stageName)
	engine.project()
	engine.consumeTrigger(*activation)
	for position, action := range stage.OnStart() {
		if action.Kind == definition.ActionEvent {
			engine.emit(id, stageName, listOnStart, position, action.Value, "", nil)
			continue
		}
		engine.enqueueAction(id, listOnStart, position, action)
	}
	if engine.handOffExhausted() || !runsTurn {
		return
	}
	engine.enqueue(id, listStart, 0, effectSubmitTurn, engine.stepBudget.String())
}

// startNext starts the earliest pending activation of the Attempt when no
// activation is active (Q15). At dequeue, a pending activation whose
// revision is no longer the Change Proposal's head is dropped as stale
// without having run, and the next one is dequeued.
func (engine *engine) startNext() {
	attempt := engine.current()
	if attempt.State != repository.AttemptActive || slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationActive
	}) {
		return
	}
	for index := range attempt.Activations {
		activation := &attempt.Activations[index]
		if activation.State != repository.ActivationPending {
			continue
		}
		if activation.Revision != "" && engine.head != "" && activation.Revision != engine.head {
			engine.endActivation(activation)
			activation.Dropped = repository.DropStaleRevision
			engine.consumeTrigger(*activation)
			continue
		}
		engine.start(index)
		return
	}
}

// eventPayload is the payload of an event that an outcome's action emits:
// the whole declaration, the outcome with its summary and its Stage output,
// if any (M6-Q22), which are reported text and never parsed as a command or
// trigger (Q18): their redacted copies, unless the action sets redact:
// false (LL3). The event that an on_limit_exhausted hook emits to route an
// exhausted budget carries only the reason, the detail that a Human Handoff
// would have recorded (M7-Q39), and so does an event that a hook sends to
// the Source Work Item, or the built-in work_item.closed (M7-Q24, Q78).
// An event that on_handoff sends also carries the Human Handoff's Cause.
// Sender names the Started Work Item of an event that it sent to this Work
// Item, its Source Work Item (M7-Q24).
type eventPayload struct {
	Outcome string       `json:"outcome,omitempty"`
	Summary string       `json:"summary,omitempty"`
	Output  string       `json:"output,omitempty"`
	Reason  string       `json:"reason,omitempty"`
	Cause   string       `json:"cause,omitempty"`
	Sender  *eventSender `json:"sender,omitempty"`
}

// eventSender is the Started Work Item that sent an event to its Source
// Work Item: its name, such as W-12, and its Workflow (M7-Q24).
type eventSender struct {
	Name     string `json:"name"`
	Workflow string `json:"workflow"`
}

// The reasons of the events that a Started Work Item sends to its source when it
// ends without its Workflow's own outcome: on_cancel after its closing (M7-Q37)
// and after a merge (UI-Q30), and the built-in work_item.closed (M7-Q78).
const (
	reasonCancelled = "it was closed, which cancelled its Attempt"
	reasonMerged    = "its Change Proposal was merged, which ended its Attempt"
	reasonClosed    = "it was closed"
)

// encodePayload encodes the payload of an event.
func encodePayload(payload eventPayload) json.RawMessage {
	encoded, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("coordinator: encode an event payload: %v", err))
	}
	return encoded
}

// outcomePayload is the payload of an event of the declaration of outcome
// with summary and output and their redacted copies: the copies, unless
// the action sets redact: false (LL3).
func outcomePayload(action definition.Action, outcome, summary, redactedSummary, output, redactedOutput string) json.RawMessage {
	payload := eventPayload{Outcome: outcome, Summary: repository.Redacted(summary, redactedSummary), Output: repository.Redacted(output, redactedOutput)}
	if action.Unredacted {
		payload.Summary, payload.Output = summary, output
	}
	return encodePayload(payload)
}

// emit records the event that action position of an activation's list
// emits, with its provenance and revision, and activates the Stage that
// subscribes to it as a pending activation. An event that the outcome
// completing the Attempt emits activates nothing, and neither does one
// whose Stage used up its activation budget in the Attempt (Q11): the
// event records why, and the refusals of the budget are handled once the
// change queued its effects (handOffExhausted). An event already recorded
// is not emitted again. It returns the recorded event.
func (engine *engine) emit(source, sourceStage, list string, position int, name, revision string, payload json.RawMessage) repository.Event {
	id := fmt.Sprintf("%s:%s:%d", source, list, position)
	if index := slices.IndexFunc(engine.item.Events, func(event repository.Event) bool { return event.ID == id }); index >= 0 {
		return engine.item.Events[index]
	}
	attempt := engine.current()
	event := repository.Event{
		ID: id, Attempt: attempt.Number, Name: name, SourceActivation: source, SourceStage: sourceStage, Revision: revision, Payload: payload,
	}
	if stage, subscribed := engine.definition.Activated(name); subscribed {
		if attempt.State != repository.AttemptActive || engine.completing {
			event.Refusal = repository.RefusalAttemptCompleted
		} else if id, admitted := engine.request(stage, name, revision, "", nil, false); admitted {
			event.Activation = id
		} else {
			event.Refusal = repository.RefusalBudgetExhausted
			engine.exhausted = append(engine.exhausted, event)
		}
	}
	engine.item.Events = append(engine.item.Events, event)
	return event
}

// send records the event that action position of an activation's list,
// whose Stage is sourceStage, sends to the Work Item's Source Work Item
// (M7-Q24), or the built-in work_item.closed (M7-Q78), with its payload: it
// activates nothing in this Work Item, and its delivery (deliver) takes it
// to the source. An event already recorded is not sent again. It returns
// the recorded event.
func (engine *engine) send(source, sourceStage, list string, position int, name string, payload json.RawMessage) repository.Event {
	id := fmt.Sprintf("%s:%s:%d", source, list, position)
	if index := slices.IndexFunc(engine.item.Events, func(event repository.Event) bool { return event.ID == id }); index >= 0 {
		return engine.item.Events[index]
	}
	event := repository.Event{
		ID: id, Attempt: engine.current().Number, Name: name, SourceActivation: source, SourceStage: sourceStage, Payload: payload, ToSource: true,
	}
	engine.item.Events = append(engine.item.Events, event)
	return event
}

// deliver queues the delivery of an event that send recorded, under the
// event's ID, on the activation that sent it. The closure of the Issue and
// a Human Handoff never skip it (cancelSkips, handOff), so every event that
// is recorded with its outcome reaches the source once (M7 plan section
// 3.5).
func (engine *engine) deliver(event repository.Event) {
	engine.item.Effects = append(engine.item.Effects, repository.Effect{
		ID: event.ID, Attempt: event.Attempt, Activation: event.SourceActivation, Kind: effectDeliverEvent, Value: event.ID, State: repository.EffectPending,
	})
}

// sendAction sends the event of action position of a list that runs on
// activation of sourceStage, when it is an omnigrex_event action with to:
// source, with payload, and queues its delivery; it reports whether the
// action is an omnigrex_event action, which the caller then does not queue
// as an effect of its own. One without to: source, which validation refuses
// in the hooks and waiting outcomes that call it, is skipped, since their
// Attempt activates no Stage of its own (definition validation).
func (engine *engine) sendAction(activation, sourceStage, list string, position int, action definition.Action, payload json.RawMessage) bool {
	if action.Kind != definition.ActionEvent {
		return false
	}
	if action.ToSource {
		engine.deliver(engine.send(activation, sourceStage, list, position, action.Value, payload))
	}
	return true
}

// receive records event, which a Started Work Item sent to this Work Item,
// its Source Work Item, on the latest Attempt (M7-Q24): the Stage whose
// from: started trigger names the event in the Attempt's Definition
// snapshot is requested as any event requests its Stage, superseding its
// queued request, under its budget, and starts when no activation is
// active. While the Attempt is not active, in Human Handoff, completed,
// completing, or cancelled, the event is refused and starts nothing, as
// events never reactivate an Attempt (M7-Q36); an event that no Stage
// subscribes to starts nothing either. A budget refusal routes through
// on_limit_exhausted or hands the Attempt off as for any event (Q11,
// M7-Q39). It returns the recorded event.
func (engine *engine) receive(event repository.Event) repository.Event {
	attempt := engine.current()
	event.Attempt = attempt.Number
	if stage, subscribed := engine.definition.ActivatedFromStarted(event.Name); subscribed {
		if attempt.State != repository.AttemptActive || completing(*engine.item, attempt.Number) {
			event.Refusal = repository.RefusalAttemptInactive
		} else if id, admitted := engine.request(stage, event.Name, "", "", nil, false); admitted {
			event.Activation = id
		} else {
			event.Refusal = repository.RefusalBudgetExhausted
			engine.exhausted = append(engine.exhausted, event)
		}
	}
	engine.item.Events = append(engine.item.Events, event)
	if !engine.handOffExhausted() {
		engine.startNext()
	}
	return event
}

// namedActivation is the activation that a change of the current Attempt
// which no activation of it caused names, such as a Human Handoff for the
// budget refusal of an event that a Started Work Item sent: the active one,
// or else the Attempt's latest.
func (engine *engine) namedActivation() string {
	attempt := engine.current()
	if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationActive
	}); index >= 0 {
		return attempt.Activations[index].ID
	}
	return attempt.Activations[len(attempt.Activations)-1].ID
}

// budgetUsed counts the activations of a Stage in the Attempt that use its
// budget (Q11): the pending and active ones, and the ended ones with an
// agent-declared outcome. A Stage of an unbudgeted kind, such as
// github_checks, has no budget to use: the budgets of the Stages whose
// events activate it bound it.
func (engine *engine) budgetUsed(stage string) int {
	used := 0
	for _, activation := range engine.current().Activations {
		if activation.Stage == stage && (activation.State != repository.ActivationEnded || activation.Outcome != "") {
			used++
		}
	}
	return used
}

// request queues a request of stage by trigger, with the revision the
// trigger carried and the human trigger occurrence that made it, with what
// it supplies to the Stage's inputs, if any, and whether it was made on the
// Change Proposal (Q15, Q16, Q17): it supersedes the queued requests of the same Stage, which end
// dropped without having run and so use no budget, and then, unless the
// Stage used up its activation budget in the Attempt (Q11), appends a
// pending activation at the end of the queue and returns its ID. A refused
// request appends nothing.
func (engine *engine) request(stage definition.Stage, trigger, revision, occurrence string, input json.RawMessage, onChangeProposal bool) (string, bool) {
	if stage.Evaluated() && !stage.OutcomesVerifyHead() {
		// A Stage that evaluates no Change Proposal head, such as a
		// github_checks Stage on the default branch, keeps no revision, so
		// a moved Change Proposal head never drops it as stale (M7-Q66).
		revision = ""
	}
	attempt := engine.current()
	for index := range attempt.Activations {
		if activation := &attempt.Activations[index]; activation.State == repository.ActivationPending && activation.Stage == stage.Name() {
			engine.endActivation(activation)
			activation.Dropped = repository.DropSuperseded
			engine.consumeTrigger(*activation)
		}
	}
	if stage.MaxActivationsPerAttempt() > 0 && engine.budgetUsed(stage.Name()) >= stage.MaxActivationsPerAttempt() {
		return "", false
	}
	id := engine.activate(stage, trigger, revision)
	activation := &attempt.Activations[len(attempt.Activations)-1]
	activation.Revision, activation.Occurrence, activation.TriggerInput = revision, occurrence, bytes.Clone(input)
	activation.OnChangeProposal = onChangeProposal
	return id, true
}

// refuse hands the Attempt off because a human trigger's request of stage
// was refused by the Stage's budget (Q11, decision 5 of the V5 tests): the
// Handoff names the refused Stage and the active activation, or else the
// Attempt's latest one, on which the hooks queue. It records the active
// activation as interrupted, and no other (V5 r2 E4): a resume restarts the
// interrupted activation, and only when none was active the refused Stage.
// The refused trigger is never replayed, but when none was active its
// request is the one that the resume restarts, so the Handoff records what
// the trigger supplied to the Stage's inputs, input, for it (Q11, Q17).
//
// When the refused Stage's on_limit_exhausted routes the exhaustion instead
// (M7-Q39, route), no Human Handoff happens: the routed event records the
// occurrence, so a redelivery changes nothing more, and the next pending
// activation starts. When the handling Stage's own budget
// refuses the routed event, the Attempt hands off for the handling Stage as
// for this refusal, recording the occurrence and the routed event, with no
// trigger input, since the handling Stage's request was no human trigger's.
func (engine *engine) refuse(stage definition.Stage, trigger, occurrence string, input json.RawMessage) {
	attempt := engine.current()
	named, interrupted := attempt.Activations[len(attempt.Activations)-1].ID, ""
	if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationActive
	}); index >= 0 {
		named, interrupted = attempt.Activations[index].ID, attempt.Activations[index].ID
	}
	refusedInput := ""
	if interrupted == "" {
		refusedInput = string(input)
	}
	detail := fmt.Sprintf("Stage %s used up its budget of %d activations per Attempt: the trigger %s would activate it again.",
		stage.Name(), stage.MaxActivationsPerAttempt(), trigger)
	handoff := repository.Handoff{
		Cause: repository.HandoffLimitExhausted, Activation: named, Stage: stage.Name(), Occurrence: occurrence, Interrupted: interrupted,
		TriggerInput: refusedInput, Detail: detail,
	}
	event, routed := engine.route(stage, named, detail)
	if !routed {
		engine.handOff(handoff, stage.OnLimitExhausted())
		return
	}
	recorded := slices.IndexFunc(engine.item.Events, func(emitted repository.Event) bool { return emitted.ID == event.ID })
	engine.item.Events[recorded].Occurrence = occurrence
	if event.Activation != "" {
		engine.startNext()
		return
	}
	engine.exhausted = slices.DeleteFunc(engine.exhausted, func(refused repository.Event) bool { return refused.ID == event.ID })
	handler, _ := engine.definition.Activated(event.Name)
	handoff.Stage, handoff.Event, handoff.TriggerInput = handler.Name(), event.ID, ""
	handoff.Detail = exhaustedDetail(handler, event)
	engine.handOff(handoff, handler.OnLimitExhausted())
}

// route routes the exhaustion of stage, whose budget refused an activation
// for the reason detail, to its handling Stage instead of a Human Handoff
// (M7-Q39), when the Stage's on_limit_exhausted emits an event and the Stage
// has not routed in the Attempt: the hook's actions queue in order on
// activation, the one that a Human Handoff would name, and its event,
// which carries detail as its reason, requests the handling Stage like any
// event, so the handling Stage's budget applies. It returns that event and
// reports whether it routed. A Stage routes at most once per Attempt, so
// its next exhaustion hands off as today; and the handling Stage's own
// exhaustion hands off, since its on_limit_exhausted emits no event
// (definition validation).
func (engine *engine) route(stage definition.Stage, activation, detail string) (repository.Event, bool) {
	hook := stage.OnLimitExhausted()
	if !slices.ContainsFunc(hook, func(action definition.Action) bool { return action.Kind == definition.ActionEvent }) || engine.routed(stage.Name()) {
		return repository.Event{}, false
	}
	list := fmt.Sprintf(listRoute, stage.Name())
	var event repository.Event
	for position, action := range hook {
		if action.Kind == definition.ActionEvent {
			event = engine.emit(activation, stage.Name(), list, position, action.Value, "", encodePayload(eventPayload{Reason: detail}))
			continue
		}
		engine.enqueueAction(activation, list, position, action)
	}
	return event, true
}

// routed reports whether the Stage's on_limit_exhausted already routed its
// exhausted budget in the Attempt: an event of the Attempt came from its
// routing hook (route).
func (engine *engine) routed(stage string) bool {
	list := fmt.Sprintf(listRoute, stage)
	return slices.ContainsFunc(engine.item.Events, func(event repository.Event) bool {
		return event.Attempt == engine.current().Number && event.SourceStage == stage &&
			strings.HasPrefix(strings.TrimPrefix(event.ID, event.SourceActivation+":"), list+":")
	})
}

// activate appends a pending activation of stage by trigger, with the
// Participant of the Stage's Agent Profile (Q22), and returns its ID. An
// activation of an evaluated Stage, such as github_checks, runs no Turn and
// holds no Participant: it evaluates revision, the Change Proposal head that
// the triggering event carries (Q10, Q15), unless the Stage evaluates no
// Change Proposal, such as a github_checks Stage on the default branch,
// whose provider reads the head it evaluates when its activation starts
// (M7-Q66), or the Stage uses the Work Item's approved head instead of its
// trigger's and the trigger carried none, such as a command on the Issue
// that starts a github_merge Stage, whose provider reads the head it
// merges, or finds none and hands off (M7-Q25).
func (engine *engine) activate(stage definition.Stage, trigger, revision string) string {
	attempt := engine.current()
	id := activationIdentity(engine.item.ID, attempt.Number, len(attempt.Activations)+1)
	if stage.Evaluated() {
		checks := &repository.ChecksEvaluation{Head: revision, Started: engine.now, Deadline: engine.now}
		if !stage.OutcomesVerifyHead() || revision == "" && stage.UsesApprovedHead() {
			checks.Head, checks.ProviderHead = "", true
		}
		attempt.Activations = append(attempt.Activations, repository.Activation{
			ID: id, Stage: stage.Name(), Trigger: trigger, State: repository.ActivationPending, Checks: checks,
		})
		return id
	}
	participant := participantFor(engine.item, stage.Profile())
	attempt.Activations = append(attempt.Activations, repository.Activation{
		ID: id, Stage: stage.Name(), Trigger: trigger, State: repository.ActivationPending, Participant: participant.ID, TurnRequestID: id,
	})
	return id
}

// end ends an active activation after its Turn, or after the coordinator
// decided the outcome of a github_checks activation, and projects the
// change.
// Without a recorded declaration the Attempt moves to Human Handoff for
// ending, the classified cause of the Turn's ending (Q12). With one, the
// outcome's actions queue in order, with their events emitted now with the
// declaration's verified head (Q4, Q14). An outcome with ends_attempt ends
// the Attempt's pending activations and queues the Attempt's completion
// after its actions, so the Attempt completes only once they took effect
// (Q28). An event carries the outcome's summary without the deployment's
// credentials, unless its action sets redact: false (LL3). An event with to:
// source is sent to the Source Work Item instead (send, M7-Q24), and
// delivered after the Attempt's completion for an outcome with
// ends_attempt. An outcome that merged the Change Proposal ends the Attempt at
// once, COMPLETED with ends_attempt and CANCELLED without, unless the Workflow
// keeps the Work Item open: the outcome's actions still run, and then the Work
// Item is closed (effectCloseWorkItem, UI-Q30). An outcome of a
// kind that hands off, blocked, moves the Attempt to Human Handoff with
// cause BLOCKED once its actions queued, naming the
// activation, whose declaration records the reason (Q5, Q12), as the one
// the Handoff interrupted, as an ending without an outcome does: a resume
// redoes the blocked Stage, never a request queued behind it (V7 r3 P3).
// An event that the budget refused routes through on_limit_exhausted or
// hands the Attempt off (Q11, M7-Q39); otherwise
// the next pending activation starts.
func (engine *engine) end(index int, declaration *definition.Declaration, ending handoffEnding) {
	attempt := engine.current()
	activation := attempt.Activations[index]
	engine.endActivation(&attempt.Activations[index])
	engine.project()
	if declaration == nil {
		engine.handOff(repository.Handoff{Cause: ending.cause, Activation: activation.ID, Interrupted: activation.ID, Detail: ending.detail}, nil)
		return
	}
	stage, _ := engine.definition.Stage(activation.Stage)
	closes := stage.Closes(declaration.Outcome) && engine.definition.ClosesOnMerge()
	engine.completing = declaration.EndsAttempt || closes
	if declaration.EndsAttempt {
		for position := range attempt.Activations {
			if attempt.Activations[position].State == repository.ActivationPending {
				engine.endActivation(&attempt.Activations[position])
				engine.consumeTrigger(attempt.Activations[position])
			}
		}
	}
	var sent []repository.Event
	for position, action := range stage.OutcomeActions(declaration.Outcome) {
		if action.Kind == definition.ActionEvent {
			payload := outcomePayload(action, declaration.Outcome, activation.OutcomeSummary, activation.RedactedOutcomeSummary,
				activation.OutcomeOutput, activation.RedactedOutcomeOutput)
			if action.ToSource {
				sent = append(sent, engine.send(activation.ID, activation.Stage, listOutcome, position, action.Value, payload))
				continue
			}
			engine.emit(activation.ID, activation.Stage, listOutcome, position, action.Value, declaration.Head, payload)
			continue
		}
		engine.enqueueAction(activation.ID, listOutcome, position, action)
	}
	// The events sent to the source of an outcome that ends the Attempt are
	// delivered after the Attempt's completion, so the source reads the
	// Attempt completed when the event wakes it unless an action failed
	// for good first; any other outcome's are delivered after the outcome's
	// other actions, as its change already shows, and so are those of an
	// outcome that closes the Work Item, before what its end sends.
	if !declaration.EndsAttempt || closes {
		for _, event := range sent {
			engine.deliver(event)
		}
	}
	if declaration.HandsOff() {
		engine.handOff(repository.Handoff{
			Cause: repository.HandoffBlocked, Activation: activation.ID, Interrupted: activation.ID,
			Detail: blockedDetail(activation.Stage, declaration.Outcome, activation.OutcomeSummary),
		}, nil)
		return
	}
	switch {
	case closes && declaration.EndsAttempt:
		engine.endAttempt(repository.AttemptCompleted)
	case closes:
		engine.cancel(reasonMerged)
	case declaration.EndsAttempt:
		engine.enqueue(activation.ID, listEnd, 0, effectCompleteAttempt, "")
		for _, event := range sent {
			engine.deliver(event)
		}
	}
	if closes {
		engine.enqueue(activation.ID, listClose, 0, effectCloseWorkItem, "")
	}
	if engine.completing {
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
// the Agent Turn that declared it, and the waiting label is projected. The
// waiting outcome's label and comment actions queue in order, once for each
// wait, after the question the Turn published (Q13); the wait has no end
// hook; its events with to: source are sent to the Source Work Item then,
// with the declaration (M7-Q63). A waiting declaration is no ending without
// an outcome.
func (engine *engine) wait(index int, agentTurn string) {
	activation := &engine.current().Activations[index]
	outcome := activation.Outcome
	engine.item.Waits = append(engine.item.Waits, repository.Wait{
		Activation: activation.ID, TurnRequestID: activation.TurnRequestID, AgentTurn: agentTurn,
		Outcome: outcome, Summary: activation.OutcomeSummary, RedactedSummary: activation.RedactedOutcomeSummary, Operation: activation.OutcomeOperation,
		Output: activation.OutcomeOutput, RedactedOutput: activation.RedactedOutcomeOutput, Began: engine.stamp(),
	})
	activation.Outcome, activation.OutcomeHead, activation.OutcomeOperation = "", "", ""
	activation.OutcomeSummary, activation.RedactedOutcomeSummary = "", ""
	activation.OutcomeOutput, activation.RedactedOutcomeOutput = "", ""
	engine.project()
	stage, _ := engine.definition.Stage(activation.Stage)
	list := fmt.Sprintf(listWait, engine.waits(activation.ID))
	wait := engine.item.Waits[len(engine.item.Waits)-1]
	for position, action := range stage.OutcomeActions(outcome) {
		payload := outcomePayload(action, outcome, wait.Summary, wait.RedactedSummary, wait.Output, wait.RedactedOutput)
		if engine.sendAction(activation.ID, activation.Stage, list, position, action, payload) {
			continue
		}
		engine.enqueueAction(activation.ID, list, position, action)
	}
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

// handOffExhausted handles the events of the change that were refused
// because their Stages used up their budgets (Q11), in order: a refused
// Stage whose on_limit_exhausted routes the exhaustion activates its
// handling Stage instead (M7-Q39, route), on the activation that emitted the
// refused event; the first that does not route moves the Attempt to Human
// Handoff, naming the event and that activation. An event that a Started
// Work Item sent names the active activation, or else the Attempt's latest
// (namedActivation). It reports whether the Attempt moved to Human Handoff.
func (engine *engine) handOffExhausted() bool {
	for len(engine.exhausted) > 0 && engine.current().State == repository.AttemptActive {
		event := engine.exhausted[0]
		engine.exhausted = engine.exhausted[1:]
		stage, _ := engine.definition.Activated(event.Name)
		activation := event.SourceActivation
		if event.Sender != "" {
			// An event that a Started Work Item sent was emitted by no
			// activation of this Work Item (receive).
			stage, _ = engine.definition.ActivatedFromStarted(event.Name)
			activation = engine.namedActivation()
		}
		detail := exhaustedDetail(stage, event)
		if _, routed := engine.route(stage, activation, detail); routed {
			continue
		}
		engine.handOff(repository.Handoff{Cause: repository.HandoffLimitExhausted, Activation: activation, Event: event.ID, Stage: stage.Name(), Detail: detail}, stage.OnLimitExhausted())
		return true
	}
	return false
}

// exhaustedDetail is why the budget of stage refused the activation that
// event requested.
func exhaustedDetail(stage definition.Stage, event repository.Event) string {
	source := "of Stage " + event.SourceStage
	var payload eventPayload
	if event.Sender != "" && json.Unmarshal(event.Payload, &payload) == nil && payload.Sender != nil {
		source = "from the Started Work Item " + payload.Sender.Name
	}
	return fmt.Sprintf("Stage %s used up its budget of %d activations per Attempt: the event %s %s would activate it again.",
		stage.Name(), stage.MaxActivationsPerAttempt(), event.Name, source)
}

// handOff moves the active Attempt to Human Handoff with its record (Q12):
// its pending and active activations end, so no Stage runs any more, and
// the open wait of a waiting one is closed, so no answer continues it; the
// effects queued after the FAILED effect it names, if any, end SKIPPED,
// but for the deliveries of events sent to the Source Work Item (deliver);
// the refused Stage's on_limit_exhausted hook, if any, without its event,
// then the Workflow's on_handoff hook queue once, in order, on the
// activation it names (Q19), its events with to: source sent to the Source
// Work Item (M7-Q39); and the handoff is projected. A Human Handoff that
// ends an active activation of a Stage that may close the Issue other than
// by its poll then queues the Issue's state to be applied again
// (effectApplyIssueState), since a closure may wait for that poll, which no
// longer runs.
//
// The Handoff records the activation it interrupts, unless its caller
// named it: the ACTIVE one, or else the first PENDING one (V5 r1 D4). A
// human trigger's budget refusal, which records its occurrence, names the
// interrupted activation itself (refuse). An
// ACTIVE activation that does not wait and whose Turn request the platform
// may have accepted (submitted) ends stopping: its Turn is stopped by a
// stop_turn effect, and its mutations are refused from now on (V5 r1 D5).
// The stops are queued after the skipped effects are skipped, so no stop is
// ever skipped, and they run in the stop lane, ahead of the queue (V5 r2
// E1). The trigger labels of the queued requests it ends are consumed, also
// after the skip (V5 r2 nit).
func (engine *engine) handOff(handoff repository.Handoff, limitHook []definition.Action) {
	attempt := engine.current()
	closing := ""
	if activation, found := engine.closingActivation(); found && !engine.polled {
		closing = activation.ID
	}
	handoff.Detail = bounded(handoff.Detail, repository.MaxHandoffDetail)
	if handoff.Interrupted == "" && handoff.Occurrence == "" {
		if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
			return activation.State == repository.ActivationActive
		}); index >= 0 {
			handoff.Interrupted = attempt.Activations[index].ID
		} else if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
			return activation.State == repository.ActivationPending
		}); index >= 0 {
			handoff.Interrupted = attempt.Activations[index].ID
		}
	}
	// What Users write from now on reaches the Turn that omnigrex:run
	// resumes (LL5); the time is stored to the microsecond, as the store
	// keeps it.
	handoff.At = engine.stamp()
	attempt.State, attempt.Handoff = repository.AttemptHumanHandoff, &handoff
	var stopping, queued []repository.Activation
	for position := range attempt.Activations {
		activation := &attempt.Activations[position]
		if activation.State == repository.ActivationPending {
			queued = append(queued, *activation)
		}
		if _, waiting := engine.item.Waiting(activation.ID); activation.State == repository.ActivationActive && activation.Capabilities != nil && !waiting && engine.submitted(*activation) {
			activation.Stopping = true
			stopping = append(stopping, *activation)
		}
		engine.endActivation(&attempt.Activations[position])
		for index := range engine.item.Waits {
			if wait := &engine.item.Waits[index]; wait.Activation == attempt.Activations[position].ID && wait.Open() {
				wait.Closed = true
			}
		}
	}
	if failed := slices.IndexFunc(engine.item.Effects, func(effect repository.Effect) bool { return effect.ID == handoff.Effect }); handoff.Effect != "" && failed >= 0 {
		for position := failed + 1; position < len(engine.item.Effects); position++ {
			if effect := &engine.item.Effects[position]; effect.State == repository.EffectPending && effect.Kind != effectDeliverEvent {
				effect.State, effect.ClaimedUntil = repository.EffectSkipped, time.Time{}
			}
		}
	}
	for _, activation := range stopping {
		engine.enqueue(activation.ID, listStop, 0, effectStopTurn, activation.TurnRequestID)
	}
	for _, activation := range queued {
		engine.consumeTrigger(activation)
	}
	for position, action := range limitHook {
		// The hook's event routes only the Stage's first exhaustion in the
		// Attempt (route); an Attempt in Human Handoff activates no Stage, so
		// it is not emitted.
		if action.Kind == definition.ActionEvent {
			continue
		}
		engine.enqueueAction(handoff.Activation, listOnLimitExhausted, position, action)
	}
	// The events that on_handoff sends to the source carry the Handoff's
	// detail, which their delivery redacts (Coordinator.deliverToSource).
	stage := ""
	if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == handoff.Activation }); index >= 0 {
		stage = attempt.Activations[index].Stage
	}
	for position, action := range engine.definition.OnHandoff() {
		if engine.sendAction(handoff.Activation, stage, listOnHandoff, position, action, nil) {
			continue
		}
		engine.enqueueAction(handoff.Activation, listOnHandoff, position, action)
	}
	if closing != "" && engine.item.Issue.ID != 0 {
		engine.enqueue(closing, listIssueState, 0, effectApplyIssueState, "")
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

// cancel cancels the active Attempt because its Work Item was closed (Q12) or
// its Change Proposal merged (UI-Q30), which reason tells the source: it
// becomes CANCELLED with no Handoff, its pending and active activations end,
// so no Stage runs any more, the open wait of a waiting one is closed, so no
// answer continues it, and every effect of the Attempt that has not taken
// effect ends SKIPPED, so it never runs (cancelSkips). As a Human Handoff
// does (V5 r1 D5, r3 F1), an activation whose Turn the platform may have
// accepted is marked stopping, and its Turn is stopped by a stop_turn
// effect of the stop lane on that activation, which waits for a claimed
// submission. The trigger labels of the queued requests it ends are
// consumed after the skip, as a Human Handoff consumes them (V7 r2 M13).
// The Workflow's on_cancel hook queues once, in order, on the Attempt's
// latest activation (Q19), its events with to: source sent to the Source
// Work Item (M7-Q37), and the change is projected.
func (engine *engine) cancel(reason string) {
	attempt := engine.current()
	engine.endAttempt(repository.AttemptCancelled)
	var stopping, queued []repository.Activation
	for position := range attempt.Activations {
		activation := &attempt.Activations[position]
		if activation.State == repository.ActivationPending {
			queued = append(queued, *activation)
		}
		if _, waiting := engine.item.Waiting(activation.ID); activation.State == repository.ActivationActive && activation.Capabilities != nil && !waiting && engine.submitted(*activation) {
			activation.Stopping = true
			stopping = append(stopping, *activation)
		}
		engine.endActivation(activation)
		for index := range engine.item.Waits {
			if wait := &engine.item.Waits[index]; wait.Activation == activation.ID && wait.Open() {
				wait.Closed = true
			}
		}
	}
	for position := range engine.item.Effects {
		if effect := &engine.item.Effects[position]; effect.Attempt == attempt.Number && engine.cancelSkips(*effect) {
			effect.State, effect.ClaimedUntil = repository.EffectSkipped, time.Time{}
		}
	}
	for _, activation := range stopping {
		engine.enqueue(activation.ID, listStop, 0, effectStopTurn, activation.TurnRequestID)
	}
	for _, activation := range queued {
		engine.consumeTrigger(activation)
	}
	latest := attempt.Activations[len(attempt.Activations)-1]
	for position, action := range engine.definition.OnCancel() {
		if engine.sendAction(latest.ID, latest.Stage, listOnCancel, position, action, encodePayload(eventPayload{Reason: reason})) {
			continue
		}
		engine.enqueueAction(latest.ID, listOnCancel, position, action)
	}
	engine.project()
}

// sendClosed sends the built-in work_item.closed of the closure of a
// Started Work Item's Issue to its source (M7-Q78), on the latest
// activation of the current Attempt, and queues its delivery: once per
// closure, numbered among the Work Item's closures.
func (engine *engine) sendClosed() {
	closures := 0
	for _, event := range engine.item.Events {
		if event.ToSource && event.Name == definition.EventWorkItemClosed {
			closures++
		}
	}
	activations := engine.current().Activations
	latest := activations[len(activations)-1]
	engine.deliver(engine.send(latest.ID, latest.Stage, fmt.Sprintf(listClosed, closures+1), 0, definition.EventWorkItemClosed,
		encodePayload(eventPayload{Reason: reasonClosed})))
}

// closingActivation returns the active activation of the current Attempt
// whose Stage has an outcome that may close the Work Item's subject
// (definition.Stage.Closes), such as a github_merge Stage's.
func (engine *engine) closingActivation() (*repository.Activation, bool) {
	attempt := engine.current()
	for index := range attempt.Activations {
		activation := &attempt.Activations[index]
		if activation.State != repository.ActivationActive || activation.Checks == nil {
			continue
		}
		stage, found := engine.definition.Stage(activation.Stage)
		if found && slices.ContainsFunc(stage.Outcomes(), func(outcome definition.Outcome) bool { return stage.Closes(outcome.Name) }) {
			return activation, true
		}
	}
	return nil, false
}

// closedBy reports whether the activation of the current Attempt ended with
// an outcome that may close the Work Item's subject (definition.Stage.Closes),
// such as the merged outcome of a github_merge Stage.
func (engine *engine) closedBy(id string) bool {
	activation := findActivation(engine.item, id)
	if activation == nil || activation.State != repository.ActivationEnded || activation.Checks == nil || activation.Outcome == "" {
		return false
	}
	stage, found := engine.definition.Stage(activation.Stage)
	return found && stage.Closes(activation.Outcome)
}

// closeAttempt ends the ACTIVE current Attempt of a closed subject (Q12,
// M7-Q25). An Attempt that an outcome that may close the subject is
// completing (closedBy), such as the merged outcome whose merge closed the
// Issue, completes now, in the closure's write; its queued completion stays
// PENDING behind the outcome's other actions, which still run, and changes
// nothing when it ends, since the Attempt is no longer ACTIVE. Any other
// Attempt is cancelled for reason (cancel), which still runs the actions of
// such an outcome (cancelSkips).
func (engine *engine) closeAttempt(reason string) {
	attempt := engine.current()
	if slices.ContainsFunc(engine.item.Effects, func(effect repository.Effect) bool {
		return effect.Attempt == attempt.Number && effect.Kind == effectCompleteAttempt && effect.State == repository.EffectPending && engine.closedBy(effect.Activation)
	}) {
		engine.endAttempt(repository.AttemptCompleted)
		engine.project()
		return
	}
	engine.cancel(reason)
}

// cancelSkips reports whether the closure of its Issue skips a PENDING
// effect of the cancelled Attempt: one that has not taken effect and never
// will. A stop is never skipped, and neither is the consumption of a
// trigger label, such as that of the ACTIVE activation, so a label that
// requested an activation never stays on the Issue (V7 r3 P4). Nor is an
// effect that may already have taken effect, which runs to its end: a Turn
// submission whose claim still holds, which the platform may yet accept, and
// a release of the Participant retention that is claimed or was tried,
// which may have cancelled the retention on the platform (V7 r3 P1). Nor is
// an action of an outcome that may close the subject (closedBy), such as
// merged, whose merge took effect (M7-Q25). Nor is the delivery of an event
// sent to the Source Work Item, which its outcome recorded (deliver).
func (engine *engine) cancelSkips(effect repository.Effect) bool {
	switch {
	case effect.State != repository.EffectPending || effect.Kind == effectStopTurn || effect.Kind == effectDeliverEvent || consumption(effect) || engine.closedBy(effect.Activation):
		return false
	case effect.Kind == effectSubmitTurn:
		return !effect.ClaimedUntil.After(engine.now)
	case effect.Kind == effectReleaseRetention:
		return effect.Tries == 0
	}
	return true
}

// submitted reports whether the platform may have accepted the current Turn
// request of activation (V5 r2 E1): the request's latest submission is
// DONE, or PENDING after a try whose outcome is unknown. A submission that
// FAILED or was never tried leaves no Turn to stop.
func (engine *engine) submitted(activation repository.Activation) bool {
	for index := len(engine.item.Effects) - 1; index >= 0; index-- {
		effect := engine.item.Effects[index]
		if effect.Activation != activation.ID || effect.Kind != effectSubmitTurn {
			continue
		}
		return effect.State == repository.EffectDone || effect.State == repository.EffectPending && effect.Tries > 0
	}
	return false
}

// triggeringEvent returns the event that created an activation, if an
// action emitted it. A resumed activation, the first of an Attempt that a
// resume started, has the triggering event of the activation it restarts:
// the event whose activation the budget refused, or that of the activation
// the Handoff names, when it is of the same Stage.
func triggeringEvent(item repository.WorkItem, activation string) (repository.Event, bool) {
	index := slices.IndexFunc(item.Events, func(event repository.Event) bool { return event.Activation == activation })
	if index >= 0 {
		return item.Events[index], true
	}
	for number, attempt := range item.Attempts {
		if number == 0 || len(attempt.Activations) == 0 || attempt.Activations[0].ID != activation || attempt.Activations[0].Trigger != triggerResume {
			continue
		}
		handoff := item.Attempts[number-1].Handoff
		if handoff == nil {
			return repository.Event{}, false
		}
		if handoff.Event != "" {
			refused := slices.IndexFunc(item.Events, func(event repository.Event) bool { return event.ID == handoff.Event })
			if refused < 0 {
				return repository.Event{}, false
			}
			return item.Events[refused], true
		}
		restarted := handoff.Interrupted
		if restarted == "" {
			restarted = handoff.Activation
		}
		interrupted := slices.IndexFunc(item.Attempts[number-1].Activations, func(candidate repository.Activation) bool { return candidate.ID == restarted })
		if interrupted < 0 || item.Attempts[number-1].Activations[interrupted].Stage != attempt.Activations[0].Stage {
			return repository.Event{}, false
		}
		return triggeringEvent(item, restarted)
	}
	return repository.Event{}, false
}

// resumption is what the first agent Turn after a resume from Human Handoff
// hears of (resumedHandoff): the number of the Attempt whose Handoff was
// resumed last, and since, that of the first Attempt whose Handoff was resumed
// after an agent ran, which is the same one unless the Work Item was handed off
// again before any agent Turn.
type resumption struct {
	attempt, since int
	// newSession reports that the platform accepted no Turn of the Turn's
	// Participant for another activation, so its fresh Agent Session holds none
	// of the interrupted work (decision 8 of the V5 tests). A retry of the Turn
	// hears the same as the Turn did.
	newSession bool
}

// resumedHandoff reports whether the first Turn of activation, of attempt, is
// the first agent Turn since a resume from Human Handoff (LL5, UI-Q40), and
// what it resumes. That is the resumed activation, unless its Stage runs no
// agent or it was handed off again before its Turn: then the next activation
// that runs one, also of a later Attempt.
func resumedHandoff(item repository.WorkItem, attempt repository.Attempt, activation repository.Activation) (resumption, bool) {
	var resumed resumption
	for number := attempt.Number; number > 1; number-- {
		current, previous := item.Attempts[number-1], item.Attempts[number-2]
		if slices.ContainsFunc(current.Activations, func(earlier repository.Activation) bool {
			return earlier.ID != activation.ID && ranTurn(item, earlier.ID)
		}) {
			break
		}
		if previous.Handoff != nil && current.Activations[0].Trigger == triggerResume {
			if resumed.attempt == 0 {
				resumed.attempt = previous.Number
			}
			resumed.since = previous.Number
		}
	}
	if resumed.attempt == 0 {
		return resumption{}, false
	}
	resumed.newSession = !slices.ContainsFunc(item.Attempts, func(earlier repository.Attempt) bool {
		return slices.ContainsFunc(earlier.Activations, func(candidate repository.Activation) bool {
			return candidate.ID != activation.ID && candidate.Participant == activation.Participant && ranTurn(item, candidate.ID)
		})
	})
	return resumed, true
}

// ranTurn reports whether the platform accepted a Turn of activation, whose
// submission is then DONE. One that found the activation ended is SKIPPED
// (errNothingSubmitted).
func ranTurn(item repository.WorkItem, activation string) bool {
	return slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool {
		return effect.Activation == activation && effect.Kind == effectSubmitTurn && effect.State == repository.EffectDone
	})
}
