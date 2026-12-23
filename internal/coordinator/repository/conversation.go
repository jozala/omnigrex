package repository

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// EntryKind is the kind of an entry of a Work Item's conversation (UI-Q7).
type EntryKind string

const (
	// EntryMessage is a message; its author tells a human's, an agent's,
	// Omnigrex's, and another App's from each other.
	EntryMessage EntryKind = "MESSAGE"
	// EntryAnswer, EntryAmendment, and EntrySteering are the accepted human
	// inputs of a collaboration, which Entry.Input names.
	EntryAnswer    EntryKind = "ANSWER"
	EntryAmendment EntryKind = "AMENDMENT"
	EntrySteering  EntryKind = "STEERING"
	// EntryHumanAction records what a human did to the Work Item, such as
	// starting its Workflow or closing it.
	EntryHumanAction EntryKind = "HUMAN_ACTION"
	// EntryQuestions is a published question round, which Entry.Round names.
	EntryQuestions EntryKind = "QUESTIONS"
	// EntryOutcome and EntryStageOutput are the outcome summary and the
	// Stage output, such as a plan revision, of the declaration that
	// Entry.Operation names.
	EntryOutcome     EntryKind = "OUTCOME"
	EntryStageOutput EntryKind = "STAGE_OUTPUT"
	// EntryHandoff is the notice of the Human Handoff of Entry.Attempt.
	EntryHandoff EntryKind = "HANDOFF"
	// EntryRefusal is Omnigrex's report of something it refused.
	EntryRefusal EntryKind = "REFUSAL"
)

// inputKinds are the kinds of an accepted human input by the command that
// gives it.
var inputKinds = map[string]EntryKind{"answer": EntryAnswer, "amend": EntryAmendment, "steer": EntrySteering}

// InputEntryKind is the kind of the entry of the human input that command,
// such as answer, gives.
func InputEntryKind(command string) EntryKind { return inputKinds[command] }

// Entry is one entry of a Work Item's conversation (UI-Q6, Q7). An entry
// whose text a record of the Work Item or of its collaboration holds
// references that record and has no Text, so each text exists once.
type Entry struct {
	// Position orders the entries of a Work Item from 1; the repository
	// assigns it.
	Position int64
	Kind     EntryKind
	Author   Person
	At       time.Time
	// Text is what the entry says: the current text of a comment, "" once it
	// was deleted.
	Text string
	// Operation identifies what recorded an entry, which is recorded once
	// per kind and Operation. Omnigrex's own comment for the entry carries
	// it, so ingestion recognizes the comment. For an outcome and a Stage
	// output it is the operation of the declaration.
	Operation string
	// Activation is the activation the entry comes from, Attempt the number
	// of the Attempt whose Human Handoff it reports, Round the question
	// round, and Input the accepted human input that it references.
	Activation string
	Attempt    int
	Round      string
	Input      string
	// CommentID and URL are the comment on the Code Host that the entry was
	// ingested from, and ChangeProposal the number of the Change Proposal it
	// was written on, or 0 for the Linked Issue.
	CommentID      int64
	URL            string
	ChangeProposal int64
	// Updated is when the comment last changed on the Code Host as far as
	// ingested. Backfilled tells a comment that was written before the Work
	// Item existed; a command in it does nothing.
	Updated    time.Time
	Backfilled bool
	Edited     bool
	Deleted    bool
}

// Conversation stores the one conversation of each Work Item. Entries are
// only appended, and kept forever; only the entry of a comment changes, with
// its comment (UI-Q6, Q46).
type Conversation interface {
	// List returns the entries of workItem in their order; a Work Item
	// without entries, or an unknown one, has none.
	List(ctx context.Context, workItem string) ([]Entry, error)
	// WithComment returns the ID of the Work Item whose conversation holds
	// an entry of the comment, or ErrNotFound.
	WithComment(ctx context.Context, comment int64) (string, error)
	// Record appends entry to the conversation of workItem, or applies it to
	// the entry stored for the same comment, or the same kind and operation
	// (MergeEntry), and returns the entry as stored. Unless the Work Item
	// exists, it returns ErrNotFound; an entry that breaks an invariant is
	// ErrInvalid.
	Record(ctx context.Context, workItem string, entry Entry) (Entry, error)
	// ShowTexts records that the prompt of the Turn request shows revision
	// of the Work Item's title and description, counted from 1, and returns
	// the revision that the Turn request before it was shown, or 0 for the
	// first one (UI-Q5). Recording the same request again returns the same.
	ShowTexts(ctx context.Context, workItem, request string, revision int) (int, error)
}

// ShownTexts is what ShowTexts keeps of a Work Item: the last Turn request,
// the revision it was shown, and the one the request before it was shown.
type ShownTexts struct {
	Request          string
	Revision, Before int
}

// Show is shown after the prompt of request showed revision.
func (shown ShownTexts) Show(request string, revision int) ShownTexts {
	if shown.Request != request {
		shown.Request, shown.Before = request, shown.Revision
	}
	shown.Revision = revision
	return shown
}

// MergeEntry is the stored entry after next, which is about the same comment
// or operation, whatever order and however often the deliveries arrive in: an
// entry that no comment gave stays; a kind other than a message tells what
// Omnigrex accepted the comment as; a deleted comment stays deleted; and a
// comment takes the text of an edit, or of a newer read, unless a newer one
// was applied.
func MergeEntry(stored, next Entry) Entry {
	switch {
	case next.CommentID == 0:
	case next.Kind != EntryMessage:
		if stored.Kind == EntryMessage {
			stored.Kind, stored.Operation, stored.Input = next.Kind, next.Operation, next.Input
			if stored.Input != "" && !stored.Edited {
				stored.Text = ""
			}
		}
	case stored.Deleted:
	case next.Deleted:
		stored.Deleted, stored.Text = true, ""
	case next.Updated.Before(stored.Updated), !next.Edited && next.Updated.Equal(stored.Updated):
	default:
		if next.Text != stored.Text {
			stored.Text, stored.Edited = next.Text, true
		}
		stored.Updated = next.Updated
	}
	return stored
}

// ValidateEntry checks an entry to record. Every failure wraps ErrInvalid.
func ValidateEntry(entry Entry) error {
	switch {
	case !slices.Contains(personKinds, entry.Author.Kind) || entry.Author.Name == "" || entry.At.IsZero():
		return invalid("an entry of a conversation has an author with a known kind and a name, and a time")
	case strings.ContainsRune(entry.Text, 0):
		return invalid("the text of an entry of a conversation has no NUL character")
	case entry.CommentID == 0 && entry.Operation == "":
		return invalid("an entry of a conversation names its comment or its operation")
	case entry.CommentID != 0 && (entry.URL == "" || entry.Updated.IsZero()):
		return invalid("an entry of a comment links to it and tells when it last changed")
	case entry.Deleted && entry.Text != "":
		return invalid("an entry of a deleted comment has no text")
	}
	valid := false
	switch entry.Kind {
	case EntryMessage, EntryHumanAction, EntryRefusal:
		valid = entry.Text != "" || entry.CommentID != 0
	case EntryAnswer, EntryAmendment, EntrySteering:
		valid = entry.Input != ""
	case EntryQuestions:
		valid = entry.Round != "" && entry.Text == ""
	case EntryOutcome, EntryStageOutput:
		valid = entry.Activation != "" && entry.Text == ""
	case EntryHandoff:
		valid = entry.Attempt > 0 && entry.Text == ""
	}
	if !valid {
		return invalid(fmt.Sprintf("an entry of the kind %q has its text or names its record", entry.Kind))
	}
	return nil
}

// EntriesOf are the entries that storing next adds to the conversation of
// its Work Item: the ones that next.Entries carries, and, by the change from
// stored, nil for a new Work Item, each outcome summary and Stage output
// declared and each Human Handoff entered since. now is the time of an entry
// whose record tells none, such as a declaration.
func EntriesOf(stored *WorkItem, next WorkItem, now time.Time) []Entry {
	entries := slices.Clone(next.Entries)
	known := map[string]bool{}
	handoffs := map[int]bool{}
	if stored != nil {
		for _, declared := range stored.declarations() {
			known[declared.Operation] = true
		}
		for _, attempt := range stored.Attempts {
			handoffs[attempt.Number] = attempt.Handoff != nil
		}
	}
	for _, declared := range next.declarations() {
		if known[declared.Operation] {
			continue
		}
		known[declared.Operation] = true
		entry := Entry{Author: next.declarer(declared.Activation), At: now, Operation: declared.Operation, Activation: declared.Activation}
		if declared.Summary != "" {
			entry.Kind = EntryOutcome
			entries = append(entries, entry)
		}
		if declared.Output != "" {
			entry.Kind = EntryStageOutput
			entries = append(entries, entry)
		}
	}
	for _, attempt := range next.Attempts {
		if attempt.Handoff != nil && !handoffs[attempt.Number] {
			entry := Entry{Kind: EntryHandoff, Author: OmnigrexPerson, At: attempt.Handoff.At, Attempt: attempt.Number, Activation: attempt.Handoff.Activation}
			if entry.At.IsZero() {
				entry.At = now
			}
			// A database that was restored from a backup counts its Attempts on
			// from there, so the number alone names two Human Handoffs.
			entry.Operation = fmt.Sprintf("handoff-%d-%d", attempt.Number, entry.At.UnixMicro())
			entries = append(entries, entry)
		}
	}
	return entries
}

// Declaration is an outcome that a Stage declared, with its summary, its
// Stage output, and the revision the output has as a plan, or 0.
type Declaration struct {
	Operation, Activation, Outcome string
	Summary, RedactedSummary       string
	Output, RedactedOutput         string
	PlanRevision                   int
}

// Declaration returns the declaration of operation.
func (item WorkItem) Declaration(operation string) (Declaration, bool) {
	for _, declared := range item.declarations() {
		if declared.Operation == operation {
			return declared, true
		}
	}
	return Declaration{}, false
}

// declarations are the declarations of the Work Item's activations, and of
// its waits, which take over the declaration of the activation they pause.
func (item WorkItem) declarations() []Declaration {
	var declared []Declaration
	for _, wait := range item.Waits {
		declared = append(declared, Declaration{
			Operation: wait.Operation, Activation: wait.Activation, Outcome: wait.Outcome,
			Summary: wait.Summary, RedactedSummary: wait.RedactedSummary, Output: wait.Output, RedactedOutput: wait.RedactedOutput,
		})
	}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			declared = append(declared, Declaration{
				Operation: activation.OutcomeOperation, Activation: activation.ID, Outcome: activation.Outcome,
				Summary: activation.OutcomeSummary, RedactedSummary: activation.RedactedOutcomeSummary,
				Output: activation.OutcomeOutput, RedactedOutput: activation.RedactedOutcomeOutput, PlanRevision: activation.PlanRevision,
			})
		}
	}
	return slices.DeleteFunc(declared, func(declaration Declaration) bool { return declaration.Operation == "" })
}

// declarer is who declares the outcome of the activation: the agent of its
// Participant, by its Agent Profile, or Omnigrex for a Stage without one.
func (item WorkItem) declarer(activation string) Person {
	for _, attempt := range item.Attempts {
		for _, candidate := range attempt.Activations {
			if candidate.ID == activation {
				return item.AgentPerson(candidate.Participant)
			}
		}
	}
	return OmnigrexPerson
}

// AgentPerson is the agent of participant as the author of an entry, or
// Omnigrex when the Work Item has no such Participant.
func (item WorkItem) AgentPerson(participant string) Person {
	for _, candidate := range item.Participants {
		if candidate.ID == participant {
			return Person{Kind: PersonAgent, Name: candidate.Profile}
		}
	}
	return OmnigrexPerson
}
