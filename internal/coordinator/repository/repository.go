// Package repository holds the persistence ports of the configurable
// coordinator (phase-two plan sections 3.2 and 8, Q23): content-addressed
// Definition snapshots and the Work Item aggregate with its binding,
// Attempts, activations, and Participants. Every binding enforces the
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

// Repositories are the coordinator's persistence ports. Both share one
// store: an Attempt may only name a Definition snapshot that Snapshots holds.
type Repositories struct {
	Snapshots DefinitionSnapshots
	WorkItems WorkItems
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
type WorkItem struct {
	ID           string
	Subject      json.RawMessage
	Workflow     string
	Revision     int64
	Attempts     []Attempt
	Participants []Participant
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
	ActivationActive ActivationState = "ACTIVE"
	ActivationEnded  ActivationState = "ENDED"
)

// Activation is one activation of a Stage by a trigger. An agent Stage's
// activation runs one Turn of its Participant through TurnRequestID.
//
// Outcome is the outcome the Turn declared, recorded with its declaration:
// OutcomeHead, the Change Proposal head the outcome's evidence verified, if
// its kind names one; OutcomeSummary, the declared bounded summary; and
// OutcomeOperation, the complete_stage operation that declared it. The
// declaration details are empty without an Outcome, the summary and the
// operation are required with one, and a recorded declaration never changes.
// The activation ends after its Turn, with the declaration or without one.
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

// Participant is the one Participant of the Work Item's Workflow for an
// Agent Profile, with its Agent Session (Q22).
type Participant struct{ ID, Profile, SessionID string }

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
}

// ActiveAttempt returns the Work Item's active Attempt, the latest, if any.
func (item WorkItem) ActiveAttempt() (*Attempt, bool) {
	if len(item.Attempts) == 0 || item.Attempts[len(item.Attempts)-1].State != AttemptActive {
		return nil, false
	}
	return &item.Attempts[len(item.Attempts)-1], true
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
	if err := validateParticipants(stored, next); err != nil {
		return err
	}
	return validateAttempts(stored, next, snapshotStored)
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
			case ActivationActive:
				activeActivations++
				if attempt.State != AttemptActive {
					return invalid("a completed Attempt has no active activation")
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
		if err := validateAttemptChange(before, next.Attempts[index]); err != nil {
			return err
		}
	}
	return nil
}

func validateAttemptChange(before, after Attempt) error {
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
		if current.ID != previous.ID || current.Stage != previous.Stage || current.Trigger != previous.Trigger ||
			current.Participant != previous.Participant || current.TurnRequestID != previous.TurnRequestID {
			return invalid("an activation's identity never changes")
		}
		if previous.State == ActivationEnded && current != previous {
			return invalid("an ended activation never changes")
		}
		if previous.Outcome != "" && declaration(current) != declaration(previous) {
			return invalid("a recorded declaration never changes")
		}
	}
	return nil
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
