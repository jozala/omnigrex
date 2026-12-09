// Package repository holds the persistence ports of the configurable
// coordinator (phase-two plan sections 3.2 and 8, Q23): content-addressed
// Definition snapshots, the Work Item aggregate with its binding, Attempts,
// activations, Participants, Change Proposal association, emitted events,
// waits for human answers, and ordered effect queue, and the Work Item's
// collaboration with its humans (collaboration.go). Every binding enforces the
// aggregate's invariants itself through Validate, so the memory and
// PostgreSQL bindings agree on them; the conformance suite in repositorytest
// pins both.
package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var (
	// ErrNotFound reports an unknown snapshot or Work Item.
	ErrNotFound = errors.New("not found")
	// ErrExists reports a Work Item that already exists.
	ErrExists = errors.New("already exists")
	// ErrStale reports a Save from a revision that is no longer stored.
	ErrStale = errors.New("stale revision")
	// ErrInvalid reports a value or a change that breaks an invariant.
	ErrInvalid = errors.New("invalid")
	// ErrOutcomeUnknown reports a write whose commit outcome is unknown: it
	// may or may not have been stored. A durable binding wraps it when, for
	// example, the connection is lost during COMMIT; the caller must read the
	// stored state again before it treats the write as failed.
	ErrOutcomeUnknown = errors.New("write outcome unknown")
)

// Repositories are the coordinator's persistence ports. They share one
// store: an Attempt may only name a Definition snapshot that Snapshots holds,
// and WorkItems finds the waits that an answer in Collaboration ended.
type Repositories struct {
	Snapshots     DefinitionSnapshots
	WorkItems     WorkItems
	Collaboration Collaboration
}

// DefinitionSnapshot is the content-addressed Definition snapshot of an
// Attempt (Q8): Hash is the lowercase hex SHA-256 of Canonical, a compact
// JSON object.
type DefinitionSnapshot struct {
	Hash      string
	Canonical []byte
}

// DefinitionSnapshots stores Definition snapshots by content.
type DefinitionSnapshots interface {
	// Put stores snapshot under its hash; storing the same content again
	// changes nothing. A hash that is not the content's, or content that is
	// no JSON object, is ErrInvalid. Stored content is immutable.
	Put(ctx context.Context, snapshot DefinitionSnapshot) error
	// Get returns the exact stored bytes, or ErrNotFound.
	Get(ctx context.Context, hash string) (DefinitionSnapshot, error)
}

// ValidateSnapshot checks that snapshot's hash addresses its content and
// that the content is a JSON object.
func ValidateSnapshot(snapshot DefinitionSnapshot) error {
	digest := sha256.Sum256(snapshot.Canonical)
	if snapshot.Hash != hex.EncodeToString(digest[:]) {
		return invalid("the snapshot hash is not the SHA-256 of its content")
	}
	if !jsonObject(snapshot.Canonical) {
		return invalid("the snapshot content is not a JSON object")
	}
	return nil
}

// WorkItem is the coordinator's aggregate of one Work Item and its Workflow:
// the Workflow it is bound to (Q9), its Attempts with their Definition
// snapshots (Q8) and activations (Q15), and its Participants (Q22). ID is a
// provider-neutral identity the coordinator derives; Subject is the
// integration's reference to the Work Item, a JSON object the repository
// stores without interpreting (Q21). Revision is assigned by the repository.
//
// ChangeProposal is the integration's reference to the Work Item's one
// active Change Proposal (Q20), a JSON object the repository stores without
// interpreting, like Subject; nil before the Work Item has one. Events are
// the events its Stages emitted, in emission order (plan section 3.4),
// Waits the waits of its activations for human answers, in the order they
// began (decision 0055), and Effects its ordered effect queue (Q14).
type WorkItem struct {
	ID             string
	Subject        json.RawMessage
	Workflow       string
	Revision       int64
	Attempts       []Attempt
	Participants   []Participant
	ChangeProposal json.RawMessage
	Events         []Event
	Waits          []Wait
	Effects        []Effect
}

// AttemptState is the lifecycle state of an Attempt.
type AttemptState string

const (
	AttemptActive    AttemptState = "ACTIVE"
	AttemptCompleted AttemptState = "COMPLETED"
)

// Attempt is one run of the Workflow on the Work Item, pinned to the
// Definition snapshot it started with.
type Attempt struct {
	Number       int
	Definition   string // the snapshot hash
	SourceCommit string
	State        AttemptState
	Activations  []Activation
}

// ActivationState is the lifecycle state of an activation.
type ActivationState string

const (
	// ActivationPending is an activation that waits for the Work Item's
	// active activation to end before it starts.
	ActivationPending ActivationState = "PENDING"
	ActivationActive  ActivationState = "ACTIVE"
	ActivationEnded   ActivationState = "ENDED"
)

// Activation is one activation of a Stage by a trigger. An agent Stage's
// activation runs Turns of its Participant, one at a time: TurnRequestID is
// its current Turn request, at first its own ID. A Turn that declares an
// outcome which waits for a human answer ends without ending the activation
// (decision 0055): its declaration moves to a Wait, and the answer that ends
// the wait continues the activation with its next Turn request. An
// activation is PENDING, ACTIVE, and ENDED in that order; it may end
// without having been active when its Attempt completes first.
//
// Outcome is the outcome the Turn declared, recorded with its declaration:
// OutcomeHead, the Change Proposal head the outcome's evidence verified, if
// its kind names one; OutcomeSummary, the declared bounded summary; and
// OutcomeOperation, the complete_stage operation that declared it. The
// declaration details are empty without an Outcome, the summary and the
// operation are required with one, and a recorded declaration never changes
// but by moving, unchanged, to the Wait it began. The activation ends after
// a Turn that does not wait, with the declaration or without one.
type Activation struct {
	ID, Stage, Trigger string
	State              ActivationState
	Participant        string
	TurnRequestID      string
	Outcome            string
	OutcomeHead        string
	OutcomeSummary     string
	OutcomeOperation   string
}

// Wait is one wait of an activation for a human answer (decision 0055): the
// Turn request whose declaration began it, the Agent Turn that executed that
// request, and the declaration, as the activation recorded it. Continuation
// is the activation's next Turn request, which an accepted answer started
// with Answers, the human inputs delivered to it; "" while the activation
// still waits. A Wait is append-only: it changes only once, when its
// continuation starts.
type Wait struct {
	Activation                  string
	TurnRequestID, AgentTurn    string
	Outcome, Summary, Operation string
	Continuation                string
	Answers                     []Answer
}

// Answer is one accepted human input that ended a wait: its short reference
// (decision 0062, such as A1) and the integration's identity of its source,
// such as the Issue comment's ID.
type Answer struct{ Reference, Source string }

// Open reports whether the activation still waits for the answer.
func (wait Wait) Open() bool { return wait.Continuation == "" }

// Waiting returns the open wait of an activation, if it waits.
func (item WorkItem) Waiting(activation string) (Wait, bool) {
	index := slices.IndexFunc(item.Waits, func(wait Wait) bool { return wait.Activation == activation && wait.Open() })
	if index < 0 {
		return Wait{}, false
	}
	return item.Waits[index], true
}

// latestWait returns the latest wait of an activation, if it ever waited.
func (item WorkItem) latestWait(activation string) (Wait, bool) {
	for index := len(item.Waits) - 1; index >= 0; index-- {
		if item.Waits[index].Activation == activation {
			return item.Waits[index], true
		}
	}
	return Wait{}, false
}

// Participant is the one Participant of the Work Item's Workflow for an
// Agent Profile, with its Agent Session (Q22).
type Participant struct{ ID, Profile, SessionID string }

// Refusal is why an emitted event activated no Stage although a Stage
// subscribes to it.
type Refusal string

const (
	// RefusalStageActivated refuses a second activation of a Stage in one
	// Attempt: until the Stage activation budgets of V3, a Stage activates
	// at most once per Attempt, so an event loop cannot run unbounded.
	RefusalStageActivated Refusal = "STAGE_ALREADY_ACTIVATED"
	// RefusalAttemptCompleted refuses the activation by an event that the
	// outcome which completed its Attempt emitted.
	RefusalAttemptCompleted Refusal = "ATTEMPT_COMPLETED"
)

// Event is one event emitted by an omnigrex_event action (plan section
// 3.4), committed with the change that emitted it. ID is its deduplication
// identity, derived from the action that emitted it; SourceActivation and
// SourceStage are its provenance; Revision is the Change Proposal head that
// the emitting outcome verified, if any; and Payload, a JSON object, is its
// payload. Activation is the activation it created, or "" when no Stage
// subscribes to it or its activation was refused, for the recorded Refusal.
type Event struct {
	ID               string
	Attempt          int
	Name             string
	SourceActivation string
	SourceStage      string
	Revision         string
	Payload          json.RawMessage
	Activation       string
	Refusal          Refusal
}

// EffectState is the state of one effect.
type EffectState string

const (
	// EffectPending is an effect that has not taken effect yet.
	EffectPending EffectState = "PENDING"
	// EffectDone is an effect that took effect.
	EffectDone EffectState = "DONE"
	// EffectFailed is an effect whose bounded retries were exhausted: the
	// Work Item fails closed, so no later effect ever runs.
	EffectFailed EffectState = "FAILED"
)

// Effect is one durable effect job of the Work Item's ordered queue (Q14):
// an action of an outcome or hook, or a step of the coordinator such as a
// Turn submission. ID is its deterministic idempotency key. Kind and Value
// say what it does; Attempt and Activation, which part of the Workflow it
// belongs to. Effects run strictly in queue order, so an effect never takes
// effect before every earlier one did. Tries counts the claims of the
// effect; a claim holds until ClaimedUntil, and a retry is due at NotBefore.
// LastError is the cause of the latest failed try, and FinishedAt the time
// the effect ended DONE or FAILED.
type Effect struct {
	ID           string
	Attempt      int
	Activation   string
	Kind         string
	Value        string
	State        EffectState
	Tries        int
	NotBefore    time.Time
	ClaimedUntil time.Time
	LastError    string
	FinishedAt   time.Time
}

// WorkItems stores Work Item aggregates under optimistic revisions.
type WorkItems interface {
	// Create stores a new Work Item at revision 1 and returns it. A Work
	// Item with the same ID is ErrExists, returned unchanged, so a second
	// binding never replaces the first (Q9).
	Create(ctx context.Context, item WorkItem) (WorkItem, error)
	// Get returns the Work Item, or ErrNotFound.
	Get(ctx context.Context, id string) (WorkItem, error)
	// Save stores item when its Revision is the stored revision and returns
	// it at the next revision; a stale revision is ErrStale and a change
	// that breaks an invariant of the aggregate is ErrInvalid.
	Save(ctx context.Context, item WorkItem) (WorkItem, error)
	// SaveFenced is Save while fence, a live Turn execution's authority,
	// still holds, so an execution that lost its authority records nothing.
	// A binding re-checks the authority of fence.Authority() inside the
	// write's own transaction, against the execution platform's durable
	// authority state; as execution.AuthorityFence requires, a Validate
	// call before the write never stands in for that check. An authority
	// that no longer holds stores nothing, and its error, which wraps
	// execution.ErrAuthorityLost, is returned. A commit whose outcome is
	// unknown is ErrOutcomeUnknown, as for every write.
	SaveFenced(ctx context.Context, item WorkItem, fence execution.AuthorityFence) (WorkItem, error)
	// DueEffects returns, oldest first and at most limit, the IDs of the
	// Work Items whose next effect is due at now (EffectDue). A Work Item
	// whose next effect FAILED is never due.
	DueEffects(ctx context.Context, now time.Time, limit int) ([]string, error)
	// Answered returns, in ID order and at most limit, the IDs of the Work
	// Items one of whose activations is Resumable while Collaboration holds
	// pending human input for the activation's Participant, which ends
	// the wait.
	Answered(ctx context.Context, limit int) ([]string, error)
}

// NextEffect returns the index of the first effect of the queue that is not
// DONE, if any.
func (item WorkItem) NextEffect() (int, bool) {
	index := slices.IndexFunc(item.Effects, func(effect Effect) bool { return effect.State != EffectDone })
	return index, index >= 0
}

// EffectDue reports whether the Work Item's next effect is due at now: it
// is PENDING, its retry is due, and no claim holds it.
func (item WorkItem) EffectDue(now time.Time) bool {
	index, found := item.NextEffect()
	if !found {
		return false
	}
	effect := item.Effects[index]
	return effect.State == EffectPending && !effect.NotBefore.After(now) && !effect.ClaimedUntil.After(now)
}

// ActiveAttempt returns the Work Item's active Attempt, the latest, if any.
func (item WorkItem) ActiveAttempt() (*Attempt, bool) {
	if len(item.Attempts) == 0 || item.Attempts[len(item.Attempts)-1].State != AttemptActive {
		return nil, false
	}
	return &item.Attempts[len(item.Attempts)-1], true
}

// HumanInputRoute is how the Work Item admits human input into its
// collaboration (plan section 3.10, decisions 0055 and 0062). It admits input
// only while it has an ACTIVE Attempt; without one, human input is ignored
// silently, without a receipt, as a command by an actor without authority is
// (Q12). A steering message addresses steering, the Participant of the
// Attempt's ACTIVE activation, "" while no activation is active. An answer
// addresses the Participant that asked its round and an amendment the
// Participant of the input it amends (collaboration.State.Accept), so every
// Participant's round stays answerable.
func (item WorkItem) HumanInputRoute() (steering string, admits bool) {
	attempt, active := item.ActiveAttempt()
	if !active {
		return "", false
	}
	for _, activation := range attempt.Activations {
		if activation.State == ActivationActive {
			return activation.Participant, true
		}
	}
	return "", true
}

// Resumable reports whether the activation waits for a human answer in a
// way that human input can end: its wait is open, and it is an ACTIVE
// activation of the Work Item's ACTIVE Attempt.
func (item WorkItem) Resumable(activation Activation) bool {
	attempt, active := item.ActiveAttempt()
	if _, waiting := item.Waiting(activation.ID); !active || !waiting || activation.State != ActivationActive {
		return false
	}
	return slices.ContainsFunc(attempt.Activations, func(candidate Activation) bool { return candidate.ID == activation.ID })
}

// Participant returns the Participant of an Agent Profile, if any.
func (item WorkItem) Participant(profile string) (Participant, bool) {
	index := slices.IndexFunc(item.Participants, func(participant Participant) bool { return participant.Profile == profile })
	if index < 0 {
		return Participant{}, false
	}
	return item.Participants[index], true
}

// Clone returns a deep copy of item.
func (item WorkItem) Clone() WorkItem {
	item.Subject = bytes.Clone(item.Subject)
	item.ChangeProposal = bytes.Clone(item.ChangeProposal)
	item.Events = slices.Clone(item.Events)
	for index := range item.Events {
		item.Events[index].Payload = bytes.Clone(item.Events[index].Payload)
	}
	item.Waits = slices.Clone(item.Waits)
	for index := range item.Waits {
		item.Waits[index].Answers = slices.Clone(item.Waits[index].Answers)
	}
	item.Effects = slices.Clone(item.Effects)
	item.Attempts = slices.Clone(item.Attempts)
	for index := range item.Attempts {
		item.Attempts[index].Activations = slices.Clone(item.Attempts[index].Activations)
	}
	item.Participants = slices.Clone(item.Participants)
	return item
}

// Validate checks that next is a valid aggregate and, when stored is not
// nil, a valid change of the stored aggregate. snapshotStored reports
// whether a Definition snapshot hash is stored. Every failure wraps
// ErrInvalid.
func Validate(stored *WorkItem, next WorkItem, snapshotStored func(hash string) bool) error {
	if next.ID == "" || next.Workflow == "" {
		return invalid("a Work Item needs an ID and a Workflow")
	}
	if !jsonObject(next.Subject) {
		return invalid("the Work Item Subject is not a JSON object")
	}
	if stored != nil && (next.Workflow != stored.Workflow || !sameJSON(next.Subject, stored.Subject)) {
		return invalid("the Workflow binding and the Subject of a Work Item never change")
	}
	if len(next.ChangeProposal) != 0 && !jsonObject(next.ChangeProposal) {
		return invalid("the Change Proposal association is not a JSON object")
	}
	if err := validateParticipants(stored, next); err != nil {
		return err
	}
	if err := validateAttempts(stored, next, snapshotStored); err != nil {
		return err
	}
	if err := validateEvents(stored, next); err != nil {
		return err
	}
	if err := validateWaits(stored, next); err != nil {
		return err
	}
	return validateEffects(stored, next)
}

func validateParticipants(stored *WorkItem, next WorkItem) error {
	ids, profiles := map[string]bool{}, map[string]bool{}
	for _, participant := range next.Participants {
		if participant.ID == "" || participant.Profile == "" || participant.SessionID == "" {
			return invalid("a Participant needs an ID, an Agent Profile, and an Agent Session")
		}
		if ids[participant.ID] || profiles[participant.Profile] {
			return invalid("Participant IDs are unique and each Agent Profile has one Participant")
		}
		ids[participant.ID], profiles[participant.Profile] = true, true
	}
	if stored == nil {
		return nil
	}
	if len(next.Participants) < len(stored.Participants) || !slices.Equal(next.Participants[:len(stored.Participants)], stored.Participants) {
		return invalid("Participants and their Agent Sessions are never removed or changed")
	}
	return nil
}

func validateAttempts(stored *WorkItem, next WorkItem, snapshotStored func(hash string) bool) error {
	participants := map[string]bool{}
	for _, participant := range next.Participants {
		participants[participant.ID] = true
	}
	activationIDs, turnRequests := map[string]bool{}, map[string]bool{}
	activeActivations := 0
	for index, attempt := range next.Attempts {
		if attempt.Number != index+1 {
			return invalid("Attempts are numbered 1, 2, ... in order")
		}
		switch attempt.State {
		case AttemptActive:
			if index != len(next.Attempts)-1 {
				return invalid("only the latest Attempt may be active")
			}
		case AttemptCompleted:
		default:
			return invalid("unknown Attempt state")
		}
		if attempt.Definition == "" || attempt.SourceCommit == "" || !snapshotStored(attempt.Definition) {
			return invalid("an Attempt names a stored Definition snapshot and its source commit")
		}
		for _, activation := range attempt.Activations {
			if activation.ID == "" || activation.Stage == "" || activation.Trigger == "" {
				return invalid("an activation needs an ID, a Stage, and a trigger")
			}
			if activationIDs[activation.ID] || activation.TurnRequestID != "" && turnRequests[activation.TurnRequestID] {
				return invalid("activation IDs and Turn request IDs are unique")
			}
			if wait, waiting := next.Waiting(activation.ID); waiting && (activation.State != ActivationActive || activation.Outcome != "" || activation.TurnRequestID != wait.TurnRequestID) {
				return invalid("a waiting activation is active with the Turn request that began the wait and no declaration")
			}
			if latest, waited := next.latestWait(activation.ID); waited && !latest.Open() && activation.TurnRequestID != latest.Continuation {
				return invalid("an activation whose wait ended runs the Turn request that continued it")
			}
			activationIDs[activation.ID] = true
			if activation.TurnRequestID != "" {
				turnRequests[activation.TurnRequestID] = true
			}
			if activation.Participant != "" && !participants[activation.Participant] {
				return invalid("an activation names a Participant of the Work Item")
			}
			if err := validateDeclaration(activation); err != nil {
				return err
			}
			switch activation.State {
			case ActivationActive, ActivationPending:
				if activation.State == ActivationActive {
					activeActivations++
				} else if activation.Outcome != "" {
					return invalid("a pending activation has no declaration")
				}
				if attempt.State != AttemptActive {
					return invalid("a completed Attempt has no active or pending activation")
				}
			case ActivationEnded:
			default:
				return invalid("unknown activation state")
			}
		}
	}
	if activeActivations > 1 {
		return invalid("a Work Item has at most one active activation")
	}
	if stored == nil {
		return nil
	}
	if len(next.Attempts) < len(stored.Attempts) {
		return invalid("Attempts are never removed")
	}
	for index, before := range stored.Attempts {
		if err := validateAttemptChange(before, next.Attempts[index], next.Waits); err != nil {
			return err
		}
	}
	return nil
}

func validateAttemptChange(before, after Attempt, waits []Wait) error {
	if after.Definition != before.Definition || after.SourceCommit != before.SourceCommit {
		return invalid("an Attempt never changes its Definition snapshot")
	}
	if before.State == AttemptCompleted && after.State != AttemptCompleted {
		return invalid("a completed Attempt stays completed")
	}
	if len(after.Activations) < len(before.Activations) {
		return invalid("activations are never removed")
	}
	if before.State == AttemptCompleted && len(after.Activations) != len(before.Activations) {
		return invalid("a completed Attempt gets no new activation")
	}
	for index, previous := range before.Activations {
		current := after.Activations[index]
		if current.ID != previous.ID || current.Stage != previous.Stage || current.Trigger != previous.Trigger || current.Participant != previous.Participant {
			return invalid("an activation's identity never changes")
		}
		// Of the Turn that began it, a wait records the request and the
		// declaration, and its continuation the next request: only these
		// moves change them.
		began := slices.ContainsFunc(waits, func(wait Wait) bool {
			return wait.Activation == previous.ID && wait.TurnRequestID == previous.TurnRequestID &&
				[4]string{wait.Outcome, "", wait.Summary, wait.Operation} == declaration(previous)
		})
		continued := slices.ContainsFunc(waits, func(wait Wait) bool {
			return wait.Activation == previous.ID && wait.TurnRequestID == previous.TurnRequestID && wait.Continuation == current.TurnRequestID
		})
		if current.TurnRequestID != previous.TurnRequestID && !continued {
			return invalid("an activation's Turn request changes only to the continuation of its wait")
		}
		if previous.State == ActivationEnded && current != previous {
			return invalid("an ended activation never changes")
		}
		if previous.State == ActivationActive && current.State == ActivationPending {
			return invalid("an active activation never becomes pending again")
		}
		if previous.Outcome != "" && declaration(current) != declaration(previous) && (current.Outcome != "" || !began) {
			return invalid("a recorded declaration never changes but by moving to the wait it began")
		}
	}
	return nil
}

// validateEvents checks that every event names an Attempt, has a unique ID,
// a name, and its provenance, and activated an activation of its Attempt or
// recorded why not, and that events are append-only.
func validateEvents(stored *WorkItem, next WorkItem) error {
	ids := map[string]bool{}
	for _, event := range next.Events {
		if event.ID == "" || event.Name == "" || event.SourceActivation == "" || event.SourceStage == "" || ids[event.ID] {
			return invalid("an event needs a unique ID, a name, and its source activation and Stage")
		}
		ids[event.ID] = true
		if event.Attempt < 1 || event.Attempt > len(next.Attempts) {
			return invalid("an event names an Attempt of the Work Item")
		}
		if len(event.Payload) != 0 && !jsonObject(event.Payload) {
			return invalid("an event payload is a JSON object")
		}
		switch event.Refusal {
		case "":
		case RefusalStageActivated, RefusalAttemptCompleted:
			if event.Activation != "" {
				return invalid("a refused event activated nothing")
			}
		default:
			return invalid("unknown event refusal")
		}
		if event.Activation != "" && !slices.ContainsFunc(next.Attempts[event.Attempt-1].Activations, func(activation Activation) bool { return activation.ID == event.Activation }) {
			return invalid("an event activates an activation of its Attempt")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Events) < len(stored.Events) {
		return invalid("events are never removed")
	}
	for index, before := range stored.Events {
		after := next.Events[index]
		if after.ID != before.ID || after.Attempt != before.Attempt || after.Name != before.Name || after.SourceActivation != before.SourceActivation ||
			after.SourceStage != before.SourceStage || after.Revision != before.Revision || !sameOptionalJSON(after.Payload, before.Payload) ||
			after.Activation != before.Activation || after.Refusal != before.Refusal {
			return invalid("an emitted event never changes")
		}
	}
	return nil
}

// validateWaits checks the waits of the Work Item's activations: each names
// an activation of the Work Item and the Turn request and Agent Turn that
// began it with the declaration, whole; no two waits began in one Turn
// request, no two continued with one, and no wait continues with the
// request that began it, while a continuation may begin the activation's
// next wait; an activation waits once at a time; and
// waits are append-only, each changing only when its continuation starts
// with the answers delivered to it.
func validateWaits(stored *WorkItem, next WorkItem) error {
	activations := map[string]bool{}
	for _, attempt := range next.Attempts {
		for _, activation := range attempt.Activations {
			activations[activation.ID] = true
		}
	}
	began, continued, open := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, wait := range next.Waits {
		if !activations[wait.Activation] || wait.TurnRequestID == "" || wait.AgentTurn == "" || wait.Outcome == "" || wait.Summary == "" || wait.Operation == "" {
			return invalid("a wait names an activation of the Work Item and the Turn request, the Agent Turn, and the declaration that began it")
		}
		if began[wait.TurnRequestID] || wait.Continuation != "" && (continued[wait.Continuation] || wait.Continuation == wait.TurnRequestID) {
			return invalid("no two waits begin or continue in one Turn request, and no wait continues in the request that began it")
		}
		began[wait.TurnRequestID] = true
		if wait.Open() {
			if len(wait.Answers) != 0 || open[wait.Activation] {
				return invalid("an activation waits once at a time, and an open wait has no answers")
			}
			open[wait.Activation] = true
			continue
		}
		continued[wait.Continuation] = true
		if len(wait.Answers) == 0 || slices.ContainsFunc(wait.Answers, func(answer Answer) bool { return answer.Reference == "" || answer.Source == "" }) {
			return invalid("a continued wait records the answers delivered to its continuation")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Waits) < len(stored.Waits) {
		return invalid("waits are never removed")
	}
	for index, before := range stored.Waits {
		after := next.Waits[index]
		if after.Activation != before.Activation || after.TurnRequestID != before.TurnRequestID || after.AgentTurn != before.AgentTurn ||
			after.Outcome != before.Outcome || after.Summary != before.Summary || after.Operation != before.Operation {
			return invalid("a wait's Turn request and declaration never change")
		}
		if !before.Open() && (after.Continuation != before.Continuation || !slices.Equal(after.Answers, before.Answers)) {
			return invalid("a continued wait never changes")
		}
	}
	return nil
}

// validateEffects checks the effect queue: unique IDs, known states, strict
// order, so no effect ends after one that has not taken effect, and
// append-only effects of which an ended one never changes.
func validateEffects(stored *WorkItem, next WorkItem) error {
	ids := map[string]bool{}
	open := false
	for _, effect := range next.Effects {
		if effect.ID == "" || effect.Kind == "" || ids[effect.ID] {
			return invalid("an effect needs a unique ID and a kind")
		}
		ids[effect.ID] = true
		if effect.Attempt < 1 || effect.Attempt > len(next.Attempts) || effect.Tries < 0 ||
			!slices.ContainsFunc(next.Attempts[effect.Attempt-1].Activations, func(activation Activation) bool { return activation.ID == effect.Activation }) {
			return invalid("an effect names an activation of an Attempt of the Work Item")
		}
		switch effect.State {
		case EffectDone, EffectFailed:
			if open {
				return invalid("an effect never ends before an earlier effect took effect")
			}
			open = effect.State == EffectFailed
		case EffectPending:
			open = true
		default:
			return invalid("unknown effect state")
		}
	}
	if stored == nil {
		return nil
	}
	if len(next.Effects) < len(stored.Effects) {
		return invalid("effects are never removed")
	}
	for index, before := range stored.Effects {
		after := next.Effects[index]
		if after.ID != before.ID || after.Attempt != before.Attempt || after.Activation != before.Activation || after.Kind != before.Kind || after.Value != before.Value {
			return invalid("an effect's identity and order never change")
		}
		if before.State != EffectPending && !sameEffect(after, before) {
			return invalid("an ended effect never changes")
		}
		if after.Tries < before.Tries {
			return invalid("an effect's tries never decrease")
		}
	}
	return nil
}

func sameEffect(left, right Effect) bool {
	return left.ID == right.ID && left.Attempt == right.Attempt && left.Activation == right.Activation && left.Kind == right.Kind &&
		left.Value == right.Value && left.State == right.State && left.Tries == right.Tries && left.NotBefore.Equal(right.NotBefore) &&
		left.ClaimedUntil.Equal(right.ClaimedUntil) && left.LastError == right.LastError && left.FinishedAt.Equal(right.FinishedAt)
}

// validateDeclaration checks that an activation records a declaration
// whole or not at all.
func validateDeclaration(activation Activation) error {
	if activation.Outcome == "" {
		if activation.OutcomeHead != "" || activation.OutcomeSummary != "" || activation.OutcomeOperation != "" {
			return invalid("declaration details are recorded only with an outcome")
		}
		return nil
	}
	if activation.OutcomeSummary == "" || activation.OutcomeOperation == "" {
		return invalid("an outcome is recorded with its summary and its operation")
	}
	return nil
}

// declaration returns the recorded declaration of an activation.
func declaration(activation Activation) [4]string {
	return [4]string{activation.Outcome, activation.OutcomeHead, activation.OutcomeSummary, activation.OutcomeOperation}
}

func jsonObject(content []byte) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(content, &object) == nil && object != nil
}

// sameOptionalJSON is sameJSON, with two absent values equal.
func sameOptionalJSON(left, right []byte) bool {
	if len(left) == 0 || len(right) == 0 {
		return len(left) == len(right)
	}
	return sameJSON(left, right)
}

func sameJSON(left, right []byte) bool {
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	leftCanonical, _ := json.Marshal(leftValue)
	rightCanonical, _ := json.Marshal(rightValue)
	return bytes.Equal(leftCanonical, rightCanonical)
}

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }
