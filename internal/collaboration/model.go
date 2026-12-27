// Package collaboration defines Work Item human interaction independently of its transport.
// It records human input and clarification but never grants Session control or admits Agent Turns.
package collaboration

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

type Purpose string

const Clarification Purpose = "CLARIFICATION"

type Source struct {
	Channel string `json:"channel"`
	ID      string `json:"id"`
	URL     string `json:"url,omitempty"`
}
type Actor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Question struct {
	Replaces string `json:"replaces,omitempty"`
	ID       string `json:"id"`
	Body     string `json:"body"`
	// Options are the answers that the question offers, if any, and
	// Recommended is the ID of the one that the agent recommends, or "".
	Options     []Option `json:"options,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
}
type Resolution struct {
	Sequence uint64 `json:"sequence,omitempty"`
	// OriginOperationID is the orchestrator reservation identity that applied this
	// interpretation, never a caller-supplied operation label or inferred content.
	OriginOperationID string `json:"origin_operation_id,omitempty"`
	// ConsideredResponseIDs records competing amendments available to this explicit
	// interpretation. It is orchestrator-owned, not an agent-provided last-answer rule.
	ConsideredResponseIDs []string `json:"considered_response_ids,omitempty"`
	Obsolete              bool     `json:"obsolete,omitempty"`
	QuestionID            string   `json:"question_id"`
	ResponseIDs           []string `json:"response_ids"`
	Explanation           string   `json:"explanation"`
}
type Round struct {
	SupersedesReference string       `json:"supersedes_reference,omitempty"`
	Reference           string       `json:"reference"`
	Introduction        string       `json:"introduction,omitempty"`
	PublicationFailed   bool         `json:"publication_failed,omitempty"`
	Supersedes          string       `json:"supersedes,omitempty"`
	ID                  string       `json:"id"`
	Purpose             Purpose      `json:"purpose"`
	ParticipantID       string       `json:"participant_id"`
	TurnID              string       `json:"turn_id"`
	HeadSHA             string       `json:"head_sha"`
	Questions           []Question   `json:"questions"`
	Resolutions         []Resolution `json:"resolutions,omitempty"`
	SupersededBy        string       `json:"superseded_by,omitempty"`
	// Retired records that the round was asked in an earlier Attempt of
	// the Work Item: it is never current or answerable again, and its
	// question identities bind no later round (Retire).
	Retired   bool    `json:"retired,omitempty"`
	Published bool    `json:"published"`
	Source    *Source `json:"source,omitempty"`
}

// Clone returns a deep copy of r, so a holder of the copy cannot change the
// stored round.
func (r Round) Clone() Round {
	r.Questions = cloneQuestions(r.Questions)
	r.Resolutions = slices.Clone(r.Resolutions)
	for index := range r.Resolutions {
		resolution := &r.Resolutions[index]
		resolution.ResponseIDs = slices.Clone(resolution.ResponseIDs)
		resolution.ConsideredResponseIDs = slices.Clone(resolution.ConsideredResponseIDs)
	}
	if r.Source != nil {
		source := *r.Source
		r.Source = &source
	}
	return r
}

// HasResolutionEffect proves this operation's complete requested interpretation,
// not merely equal content from an earlier operation. Coverage and origin are
// orchestrator metadata; only the origin binds the effect to its reservation.
func (r Round) HasResolutionEffect(operation string, resolutions []Resolution) bool {
	if operation == "" || len(resolutions) == 0 {
		return false
	}
	for _, wanted := range resolutions {
		found := false
		for _, actual := range r.Resolutions {
			if actual.OriginOperationID != operation {
				continue
			}
			actual.Sequence = 0
			wanted.Sequence = 0
			actual.OriginOperationID = ""
			wanted.OriginOperationID = ""
			actual.ConsideredResponseIDs = nil
			wanted.ConsideredResponseIDs = nil
			if reflect.DeepEqual(actual, wanted) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

type Input struct {
	Reference string `json:"reference"`
	Target    string `json:"target,omitempty"`
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	RoundID   string `json:"round_id,omitempty"`
	Amends    string `json:"amends,omitempty"`
	Body      string `json:"body"`
	// Answers are the answers to single questions of the round, in place of
	// Body. InputText is the text that agents see for either.
	Answers []QuestionAnswer `json:"answers,omitempty"`
	// OpenQuestions are the IDs of the round's questions that Answers leave
	// open. Only the record that agents see has them, in place of Answers.
	OpenQuestions []string  `json:"open_questions,omitempty"`
	Actor         Actor     `json:"actor"`
	Source        Source    `json:"source"`
	AcceptedAt    time.Time `json:"accepted_at"`
	ParticipantID string    `json:"participant_id"`
	// DeliveredTo identifies the frozen Turn assignment. DeliveryPending distinguishes
	// assignment from successful delivery when contents are omitted from the envelope.
	DeliveredTo     string `json:"delivered_to,omitempty"`
	DeliveryPending bool   `json:"delivery_pending,omitempty"`
	// Retired records that the input was admitted for a round that retired
	// before any Turn received it (Retire), or amends an input of a retired
	// round (Accept): it is never delivered, so an answer to an earlier
	// Attempt's question never reaches a Turn of a later Attempt.
	Retired bool `json:"retired,omitempty"`
}

// Undelivered reports whether the input waits for delivery to the next Turn
// of its Participant: no Turn received it, or its frozen Turn has not read
// it yet, and it did not retire.
func (in Input) Undelivered() bool {
	return !in.Retired && (in.DeliveredTo == "" || in.DeliveryPending)
}

type Receipt struct {
	// Attempt ownership is separate from the immutable artifact. Only a proven
	// rejection releases that attempt; uncertainty never permits another POST.
	PublicationAttempt  uint64               `json:"publication_attempt,omitempty"`
	PublicationRejected bool                 `json:"publication_rejected,omitempty"`
	Artifact            *RenderedPublication `json:"artifact,omitempty"`
	ID                  string               `json:"id"`
	Source              Source               `json:"source"`
	ResponseID          string               `json:"response_id,omitempty"`
	Feedback            string               `json:"feedback"`
	// Later tells that the accepted input addresses a Participant that does not
	// run now, so it is delivered when that one next runs.
	Later bool `json:"later,omitempty"`
}
type Preparation struct {
	ParticipantID string `json:"participant_id"`
	TurnID        string `json:"turn_id"`
	// RequestID is the Turn request that the prepared Turn runs, when its
	// preparation named one, so that an infrastructure retry of the request
	// finds the batch delivered to the Turn (Prepare).
	RequestID string `json:"request_id,omitempty"`
	// Counts are the record counts of the Turn's projection, frozen when it
	// was prepared; bounded retrieval never exceeds them.
	Counts map[string]int `json:"counts,omitempty"`
}

type State struct {
	RequestAdmissionRejections []RequestAdmissionRejection `json:"request_admission_rejections,omitempty"`
	RequestRejections          []RequestRejection          `json:"request_rejections,omitempty"`
	ResolutionRejections       []ResolutionRejection       `json:"resolution_rejections,omitempty"`
	InterpretationSequence     uint64                      `json:"interpretation_sequence,omitempty"`
	Assessments                []Assessment                `json:"assessments,omitempty"`
	References                 []Reference                 `json:"references,omitempty"`
	Preparations               []Preparation               `json:"preparations,omitempty"`
	Rounds                     []Round                     `json:"rounds"`
	Inputs                     []Input                     `json:"inputs"`
	Receipts                   []Receipt                   `json:"receipts"`
}

// Command is a human input as it was given. An answer has either Body, one
// free text for the whole round, or Answers, those to single questions.
type Command struct {
	Kind    string
	Target  string
	Body    string
	Answers []QuestionAnswer
}

// TriggerCommand is an action of a Work Item's Workflow with its Description,
// which the command "/omnigrex <name>" runs: it starts Stage.
type TriggerCommand struct {
	Name        string
	Stage       string
	Description string
}

// HumanInput is one human command submitted on a Work Item through any
// channel: SourceSequence orders the inputs of one source, and Source
// identifies the channel's record of the command, such as an Issue comment.
// TriggerCommands are the trigger commands of the Work Item's Workflow,
// which the feedback for an invalid command lists (M7-Q61). Repeatable is
// input whose Source may submit it again after a refusal, so a refusal records
// nothing.
type HumanInput struct {
	SourceSequence  uint64
	WorkItemID      string
	Command         Command
	Actor           Actor
	Source          Source
	At              time.Time
	TriggerCommands []TriggerCommand
	Repeatable      bool
}

// Admission is how the Work Item admits one human input. Active reports
// whether it accepts input at all. ParticipantID is the Participant that a
// steering message addresses. An answer always addresses the Participant
// that asked its round, and an amendment the Participant of the input it
// amends.
//
// Refusal is the owner's reason that input for ParticipantID, or a steering
// message without a Participant, is not queued; such a steering message
// without one is rejected with a general reason. Routed reports
// that the owner names in ParticipantID the only Participant running now
// (decision 0076): input for any other Participant is queued until that
// agent next runs, and its receipt says so, and a refusal offers to answer
// another agent's open question only when such an answer would be queued.
//
// TriggerCommands are the trigger commands of the Work Item's Workflow,
// which the feedback for an invalid command lists after the collaboration
// commands (M7-Q61). Repeatable input leaves no receipt of its refusal
// (HumanInput).
type Admission struct {
	// SourceSequence is a transport-provided immutable creation order within its Work Item channel.
	SourceSequence uint64
	Active         bool
	ParticipantID  string
	Refusal        string
	Routed         bool
	// RoundsRetired treats every existing round as retired (Round.Retired)
	// while the Work Item's new Attempt has not retired its earlier
	// Attempts' rounds yet: an answer to any of them is refused.
	RoundsRetired bool
	// Ended is why no agent reads any input any more, so that all of it is refused,
	// or "".
	Ended string
	// Gone are the Participants that never run again. Input for one of them is
	// refused in Omnigrex, which tells whether an agent reads it.
	Gone            []string
	Actor           Actor
	Source          Source
	At              time.Time
	TriggerCommands []TriggerCommand
	Repeatable      bool
}

var ErrInvalid = errors.New("invalid collaboration operation")

// Request reserves an immutable question round before publication. An unconfirmed
// publication is never represented as delivered. The caller supplies domain IDs.
func (s *State) Request(id, participant, turn, head string, questions []Question) (Round, error) {
	if id == "" || participant == "" || turn == "" {
		return Round{}, ErrInvalid
	}
	for _, r := range s.Rounds {
		if !r.Published && !r.PublicationFailed {
			return Round{}, &RequestValidationError{Code: "earlier_publication_unsettled"}
		}
		if r.ID == id {
			return Round{}, ErrInvalid
		}
	}
	if len(questions) == 0 {
		return Round{}, &RequestValidationError{Code: "empty_questions_without_wait"}
	}
	if len(questions) > 50 {
		return Round{}, &RequestValidationError{Code: "question_limit_exceeded"}
	}
	seen := map[string]bool{}
	for i, q := range questions {
		if seen[q.ID] {
			return Round{}, &RequestValidationError{Code: "duplicate_question", QuestionIndex: i + 1}
		}
		if q.ID == "" || strings.TrimSpace(q.Body) == "" {
			return Round{}, ErrInvalid
		}
		seen[q.ID] = true
		if code := invalidOptions(q); code != "" {
			return Round{}, &RequestValidationError{Code: code, QuestionIndex: i + 1}
		}
		// A stable question identity of the Participant must never acquire
		// materially different content. Each Participant names its own
		// questions, so another Participant's identity is no constraint,
		// and neither is a retired round's.
		for _, r := range s.Rounds {
			if r.ParticipantID != participant || r.Retired {
				continue
			}
			for _, old := range r.Questions {
				if old.ID == q.ID && !old.asksTheSame(q) {
					return Round{}, &RequestValidationError{Code: "question_identity_content_changed", QuestionIndex: i + 1}
				}
			}
		}
	}
	current := s.current(participant)
	for _, previous := range s.Rounds {
		if previous.ID == current {
			for _, old := range previous.Questions {
				resolution := latestResolution(previous, old.ID)
				resolved := resolution != nil && s.resolutionCurrent(*resolution)
				carried := slices.ContainsFunc(questions, func(q Question) bool { return q.ID == old.ID || q.Replaces == old.ID })
				if !resolved && !carried {
					return Round{}, &RequestValidationError{Code: "unresolved_question_dropped"}
				}
			}
		}
	}
	supersedesReference := ""
	for _, prior := range s.Rounds {
		if prior.ID == current {
			supersedesReference = prior.Reference
		}
	}
	r := Round{SupersedesReference: supersedesReference, Reference: s.reference("R", id), ID: id, Supersedes: current, Purpose: Clarification, ParticipantID: participant, TurnID: turn, HeadSHA: head, Questions: cloneQuestions(questions)}
	// Carry only unchanged decisions owned by this Participant; changed question
	// identities require new evidence. The source round retains its full history.
	for _, previous := range s.Rounds {
		if previous.ID != current {
			continue
		}
		for _, q := range questions {
			if old := latestResolution(previous, q.ID); old != nil && s.resolutionCurrent(*old) {
				inherited := *old
				inherited.ResponseIDs = slices.Clone(old.ResponseIDs)
				inherited.ConsideredResponseIDs = slices.Clone(old.ConsideredResponseIDs)
				r.Resolutions = append(r.Resolutions, inherited)
			}
		}
	}
	s.Rounds = append(s.Rounds, r)
	return r, nil
}

// Current reports whether r is the current round of its Participant: it was
// published, no later round superseded it, and its work has not ended.
func (r Round) Current() bool { return r.Published && r.SupersededBy == "" && !r.Retired }

// OpenRound returns the round id if it is current and has no answer that its
// agent has yet to read.
func (s *State) OpenRound(id string) (Round, bool) {
	index := slices.IndexFunc(s.Rounds, func(round Round) bool { return round.ID == id && round.Current() })
	if index < 0 || slices.ContainsFunc(s.Inputs, func(input Input) bool {
		return input.Kind == "answer" && input.RoundID == id && input.Undelivered()
	}) {
		return Round{}, false
	}
	return s.Rounds[index], true
}

// current returns the ID of the Participant's current round: its latest
// published round, which no later round of the Participant superseded. Each
// Participant has its own current round, so one Participant's round never
// supersedes another's.
func (s *State) current(participant string) string {
	for i := len(s.Rounds) - 1; i >= 0; i-- {
		if r := s.Rounds[i]; r.ParticipantID == participant && r.Current() {
			return r.ID
		}
	}
	return ""
}

// Publish also supersedes the Participant's previous round, but preserves every
// old question, response and resolution. Replies to an unconfirmed round can
// already be queued.
func (s *State) Publish(id string, source Source) error {
	for i := range s.Rounds {
		r := &s.Rounds[i]
		if r.ID != id {
			continue
		}
		if r.PublicationFailed {
			return ErrInvalid
		}
		if r.Published {
			if r.Source != nil && *r.Source == source {
				return nil
			}
			return ErrInvalid
		}
		if current := s.current(r.ParticipantID); current != "" {
			for j := range s.Rounds {
				if s.Rounds[j].ID == current {
					s.Rounds[j].SupersededBy = id
				}
			}
		}
		r.Published = true
		r.Source = &source
		return nil
	}
	return ErrInvalid
}

// ChannelOmnigrex is the channel of the input that a person gives in Omnigrex
// itself, where a button does what a command does elsewhere, so its feedback
// names no command (UI-Q9).
const ChannelOmnigrex = "omnigrex"

// Accept validates lifecycle and explicit target only: the intake admits
// only input from an actor allowed to decide the Work Item (Q16). Free-form
// content is not interpreted as agreement or as an answer to every question.
func (s *State) Accept(id string, c Command, a Admission) Receipt {
	for _, receipt := range s.Receipts {
		if receipt.Source.Channel == a.Source.Channel && receipt.Source.ID == a.Source.ID {
			return receipt
		}
	}
	receipt := Receipt{ID: id, Source: a.Source}
	reject := func(message string) Receipt {
		receipt.Feedback = message
		if !a.Repeatable {
			s.Receipts = append(s.Receipts, receipt)
		}
		return receipt
	}
	// inWords is what the feedback says to who wrote a command, or to who used a
	// button.
	inWords := func(command, button string) string {
		if a.Source.Channel == ChannelOmnigrex {
			return button
		}
		return command
	}
	if !a.Active {
		return reject("Rejected: this Work Item is not accepting input; resolve Human Handoff or lifecycle state explicitly before retrying.")
	}
	if id == "" || a.Actor.ID == "" || a.Source.ID == "" || a.Source.Channel == "" || a.At.IsZero() {
		return reject("Rejected: provide nonempty content after the command.")
	}
	for _, input := range s.Inputs {
		if input.ID == id {
			return reject("Rejected: response identity already exists.")
		}
	}
	var answered Round
	roundID := ""
	target := ""
	retired := false
	participant := a.ParticipantID
	switch c.Kind {
	case "answer":
		target = s.target("R", c.Target)
	case "amend":
		target = s.target("A", c.Target)
	}
	switch c.Kind {
	case "answer":
		var found *Round
		for i := range s.Rounds {
			if s.Rounds[i].ID == target {
				found = &s.Rounds[i]
				break
			}
		}
		if found == nil {
			return reject(inWords("Which question round? Reply with `/omnigrex answer` and the short reference that its questions show, such as R3.",
				"There are no such questions on this Work Item. Answer the ones that its agent asked last."))
		}
		if found.PublicationFailed {
			return reject("Rejected: this question publication failed; use the current published round after the agent retries.")
		}
		if found.SupersededBy != "" {
			return reject(inWords("That round has been replaced. Please use the short reference in the latest questions.",
				"Newer questions replaced these. Answer those instead."))
		}
		if found.Retired || a.RoundsRetired {
			// The round's Attempt ended with its Issue's closure, and an
			// answer to a closed Attempt is ignored silently (Q12): it is
			// not admitted and gets no receipt.
			return Receipt{}
		}
		answered = *found
		roundID, participant = found.ID, found.ParticipantID
	case "amend":
		var found *Input
		for i := range s.Inputs {
			if s.Inputs[i].ID == target {
				found = &s.Inputs[i]
				break
			}
		}
		if found == nil {
			return reject(inWords("Which earlier input? Use its short reference, for example `/omnigrex amend A7`, or `/omnigrex steer` to explain the change.",
				"There is no such earlier input on this Work Item. Amend another one, or steer the agent to explain the change."))
		}
		roundID, participant = found.RoundID, found.ParticipantID
		// An amendment of an input whose round retired with an earlier
		// Attempt is admitted retired with it, so it never reaches a Turn
		// of a later Attempt (V7 r4 Q4). In Omnigrex it is refused, as an
		// answer to that round is, so nobody takes it for one that an agent reads.
		retired = roundID != "" && (a.RoundsRetired || slices.ContainsFunc(s.Rounds, func(round Round) bool { return round.ID == roundID && round.Retired }))
		if retired && a.Source.Channel == ChannelOmnigrex {
			return Receipt{}
		}
	case "steer":
		if c.Target != "" {
			return reject(inWords("Rejected: /omnigrex steer does not take a target.", "Rejected: steering goes to the agent that works now, and names no questions and no earlier input."))
		}
		if participant == "" && a.Refusal == "" {
			return reject("Not queued: no agent is working on this Work Item right now, so no agent would read this. Please send it again once work resumes.")
		}
	default:
		return reject("Please include a short target: `/omnigrex answer R3` or `/omnigrex amend A7`. To change direction, use `/omnigrex steer`." + triggerCommandList(a.TriggerCommands))
	}
	if a.Ended != "" {
		return reject(a.Ended)
	}
	if a.Source.Channel == ChannelOmnigrex && slices.Contains(a.Gone, participant) {
		return reject("the agent that this is for does not work on this Work Item any more, so no agent would read it.")
	}
	if a.Refusal != "" && participant == a.ParticipantID {
		// Omnigrex shows no form for a question whose agent does not wait now.
		if a.Routed && !a.RoundsRetired && a.Source.Channel != ChannelOmnigrex && s.answerableElsewhere(a.ParticipantID) {
			return reject(a.Refusal + " You can still answer another agent's open question with the short reference that its questions show.")
		}
		return reject(a.Refusal)
	}
	if strings.TrimSpace(c.Body) == "" && len(c.Answers) == 0 {
		return reject(inWords("Please add nonempty content after the command.", "Please write a text, which the agent reads."))
	}
	if reason := answered.refuses(c); reason != "" {
		return reject("Rejected: " + reason)
	}
	input := Input{Reference: s.reference("A", id), Target: target, ID: id, Kind: c.Kind, RoundID: roundID, Body: c.Body, Answers: slices.Clone(c.Answers), Actor: a.Actor, Source: a.Source, AcceptedAt: a.At, ParticipantID: participant, Retired: retired}
	if c.Kind == "amend" {
		input.Amends = target
	}
	s.Inputs = append(s.Inputs, input)
	receipt.ResponseID = id
	receipt.Feedback = fmt.Sprintf("Thanks, queued as %s for the agent to consider.", input.Reference)
	if a.Routed && participant != a.ParticipantID {
		receipt.Later = true
		receipt.Feedback = fmt.Sprintf("Thanks, queued as %s for the agent it addresses, which is not running now; it is delivered when that agent next runs on this Work Item.", input.Reference)
	}
	s.Receipts = append(s.Receipts, receipt)
	return receipt
}

// triggerCommandList lists the trigger commands of the Work Item's Workflow,
// each on its own line with the Stage it runs and its description (M7-Q61,
// UI-Q11); nothing when the
// Workflow has none.
func triggerCommandList(commands []TriggerCommand) string {
	if len(commands) == 0 {
		return ""
	}
	var list strings.Builder
	list.WriteString("\n\nThis Work Item's Workflow also runs these commands:")
	for _, command := range commands {
		fmt.Fprintf(&list, "\n- `/omnigrex %s` runs the %s Stage. %s", command.Name, command.Stage, command.Description)
	}
	return list.String()
}

// answerableElsewhere reports whether a published round of a Participant
// other than running is current, so an answer to it would be queued.
func (s *State) answerableElsewhere(running string) bool {
	return slices.ContainsFunc(s.Rounds, func(round Round) bool {
		return round.ParticipantID != running && round.Published && !round.PublicationFailed && round.SupersededBy == "" && !round.Retired
	})
}

// Retire retires every round of the collaboration when the Work Item starts
// a new Attempt after an earlier one ended: the earlier Attempt's questions
// end with it, so no round of it is current or answerable any more, and a
// Participant of the new Attempt asks afresh, with question identities of
// its own. The input admitted for a round, an answer or an amendment of
// one, that no Turn received yet retires with it, so it never reaches a
// Turn of the new Attempt (V7 r3 P6). The rounds and inputs keep their
// history. It reports whether it retired any round or input.
func (s *State) Retire() bool {
	retired := false
	for index := range s.Rounds {
		if !s.Rounds[index].Retired {
			s.Rounds[index].Retired, retired = true, true
		}
	}
	for index := range s.Inputs {
		if input := &s.Inputs[index]; input.RoundID != "" && input.Undelivered() {
			input.Retired, retired = true, true
		}
	}
	return retired
}

func (s *State) Pending(participant string) bool {
	for _, input := range s.Inputs {
		if input.ParticipantID == participant && input.Undelivered() {
			return true
		}
	}
	return false
}

// Prepare freezes all pending input at the next Turn boundary. Replays for the
// same Turn return the same batch; input arriving later is left for another Turn.
//
// lineage names the Turn request that the Turn runs, followed by the requests
// it retries along its RetryOf chain, nearest first. The batch of an
// infrastructure retry also holds the whole batch delivered to the Turns of
// the requests it retries, which ended before they could act on it: the
// answers that continued a wait, a routed steering message, and input
// admitted between a continuation and its Turn's first preparation (V7 r4
// Q1). A retired input is never delivered.
func (s *State) Prepare(participant, turn string, lineage ...string) []Input {
	var batch []Input
	for _, input := range s.Inputs {
		if input.DeliveredTo == turn {
			batch = append(batch, input)
		}
	}
	for _, prepared := range s.Preparations {
		if prepared.TurnID == turn {
			return batch
		}
	}
	preparation := Preparation{ParticipantID: participant, TurnID: turn}
	var retried []string
	if len(lineage) != 0 {
		preparation.RequestID = lineage[0]
		retried = s.preparedTurns(participant, lineage[1:])
	}
	s.Preparations = append(s.Preparations, preparation)
	for i := range s.Inputs {
		input := &s.Inputs[i]
		if input.ParticipantID == participant && (input.Undelivered() || !input.Retired && slices.Contains(retried, input.DeliveredTo)) {
			input.DeliveredTo = turn
			input.DeliveryPending = false
			batch = append(batch, *input)
		}
	}
	return batch
}

// preparedTurns returns the Turns of the Participant prepared for any of the
// requests.
func (s *State) preparedTurns(participant string, requests []string) []string {
	var turns []string
	for _, prepared := range s.Preparations {
		if prepared.ParticipantID == participant && prepared.RequestID != "" && slices.Contains(requests, prepared.RequestID) {
			turns = append(turns, prepared.TurnID)
		}
	}
	return turns
}

// Resolve is an explicit agent interpretation backed by delivered response
// identities. Admission itself never settles questions, even for “yes to all”.
func (s *State) Resolve(roundID, turn string, resolutions []Resolution) error {
	for i := range s.Rounds {
		r := &s.Rounds[i]
		if r.ID != roundID {
			continue
		}
		if !r.Published {
			return &ResolutionValidationError{Code: "round_not_published"}
		}
		if !slices.ContainsFunc(s.Preparations, func(p Preparation) bool { return p.TurnID == turn && p.ParticipantID == r.ParticipantID }) {
			return &ResolutionValidationError{Code: "round_not_prepared"}
		}
		seen := map[string]bool{}
		for resolutionIndex, resolution := range resolutions {
			if seen[resolution.QuestionID] {
				return &ResolutionValidationError{Code: "duplicate_question", ResolutionIndex: resolutionIndex + 1}
			}
			seen[resolution.QuestionID] = true
			if strings.TrimSpace(resolution.Explanation) == "" || len(resolution.ResponseIDs) == 0 && !resolution.Obsolete {
				return &ResolutionValidationError{Code: "missing_explanation_or_evidence", ResolutionIndex: resolutionIndex + 1}
			}
			if !slices.ContainsFunc(r.Questions, func(q Question) bool { return q.ID == resolution.QuestionID }) {
				return &ResolutionValidationError{Code: "question_not_in_round", ResolutionIndex: resolutionIndex + 1}
			}
			if r.SupersededBy != "" && latestResolution(*r, resolution.QuestionID) == nil {
				return &ResolutionValidationError{Code: "superseded_question_without_interpretation", ResolutionIndex: resolutionIndex + 1}
			}
			if !s.canRevise(latestResolution(*r, resolution.QuestionID), resolution) {
				return &ResolutionValidationError{Code: "historical_change_requires_correction", ResolutionIndex: resolutionIndex + 1}
			}
			// A historical interpretation may propagate to the current unchanged
			// question. Validate its governing decision too, so archived obsolescence
			// cannot bypass a renewed current decision's amendment requirement.
			if r.SupersededBy != "" {
				for _, current := range s.Rounds {
					if current.ID == s.current(r.ParticipantID) && slices.ContainsFunc(current.Questions, func(q Question) bool { return q.ID == resolution.QuestionID }) && !s.canRevise(latestResolution(current, resolution.QuestionID), resolution) {
						return &ResolutionValidationError{Code: "current_change_requires_correction", ResolutionIndex: resolutionIndex + 1}
					}
				}
			}
			// A later-round answer can govern a historical question through a
			// recorded correction. Its amendments retain that evidence scope;
			// unrelated answers do not acquire it merely by sharing a round.
			for responseIndex, id := range resolution.ResponseIDs {
				if !slices.ContainsFunc(s.Inputs, func(in Input) bool {
					return in.ID == id && in.DeliveredTo != "" && !in.DeliveryPending && in.ParticipantID == r.ParticipantID && (in.RoundID == "" || s.questionInRound(in.RoundID, resolution.QuestionID, r.ParticipantID) || slices.ContainsFunc(r.Resolutions, func(old Resolution) bool {
						return old.QuestionID == resolution.QuestionID && slices.ContainsFunc(old.ResponseIDs, func(prior string) bool {
							return s.isAmendmentOfEvidence(in.ID, prior) || s.explicitlyCorrects(in.ID, prior)
						})
					}))
				}) {
					return &ResolutionValidationError{Code: "response_not_valid_for_question", ResolutionIndex: resolutionIndex + 1, ResponseIndex: responseIndex + 1}
				}
			}
		}
		for index := range resolutions {
			resolution := &resolutions[index]
			// Freeze only actually delivered competing evidence. Later or unread input
			// cannot be silently included in an interpretation's coverage.
			resolution.ConsideredResponseIDs = nil
			for _, in := range s.Inputs {
				if in.DeliveredTo != "" && !in.DeliveryPending && slices.ContainsFunc(resolution.ResponseIDs, func(id string) bool { return s.isAmendmentOfEvidence(in.ID, id) || s.explicitlyCorrects(in.ID, id) }) {
					resolution.ConsideredResponseIDs = append(resolution.ConsideredResponseIDs, in.ID)
				}
			}
			if !s.resolutionCurrent(*resolution) {
				return &ResolutionValidationError{Code: "unresolved_competing_evidence", ResolutionIndex: index + 1}
			}
		}
		for _, resolution := range resolutions {
			s.InterpretationSequence++
			resolution.Sequence = s.InterpretationSequence
			resolution.ResponseIDs = slices.Clone(resolution.ResponseIDs)
			resolution.ConsideredResponseIDs = slices.Clone(resolution.ConsideredResponseIDs)
			r.Resolutions = append(r.Resolutions, resolution)
			// A correction to historical evidence also updates the current
			// unchanged question, if it is still carried by the same owner.
			if r.SupersededBy != "" {
				for j := range s.Rounds {
					current := &s.Rounds[j]
					if current.ID == s.current(r.ParticipantID) && slices.ContainsFunc(current.Questions, func(q Question) bool { return q.ID == resolution.QuestionID }) {
						current.Resolutions = append(current.Resolutions, resolution)
					}
				}
			}
		}
		return nil
	}
	return &ResolutionValidationError{Code: "round_not_found"}
}

// A live decision requires an explicit amendment or assessed correction link,
// not silent last-answer-wins.
// Obsolescence has no governing human evidence to amend; renewal still requires
// delivered, scoped evidence and an explicit explanation in Resolve.
func (s *State) canRevise(old *Resolution, next Resolution) bool {
	if old == nil || old.Obsolete || next.Obsolete {
		return true
	}
	return slices.ContainsFunc(next.ResponseIDs, func(id string) bool {
		return slices.ContainsFunc(old.ResponseIDs, func(prior string) bool { return s.isAmendmentOfEvidence(id, prior) || s.explicitlyCorrects(id, prior) })
	})
}

// FailPublication records a proven absent effect, never an uncertain delivery.
func (s *State) FailPublication(id string) error {
	for i := range s.Rounds {
		if s.Rounds[i].ID == id {
			if s.Rounds[i].Published {
				return ErrInvalid
			}
			s.Rounds[i].PublicationFailed = true
			return nil
		}
	}
	return ErrInvalid
}

// Resolutions are append-only interpretations; the last entry for a question is
// effective unless a subsequently accepted explicit amendment awaits interpretation.
func latestResolution(round Round, question string) *Resolution {
	for i := len(round.Resolutions) - 1; i >= 0; i-- {
		if round.Resolutions[i].QuestionID == question {
			return &round.Resolutions[i]
		}
	}
	return nil
}
func (s *State) questionInRound(round, question, participant string) bool {
	return slices.ContainsFunc(s.Rounds, func(r Round) bool {
		return r.ID == round && r.ParticipantID == participant && slices.ContainsFunc(r.Questions, func(q Question) bool { return q.ID == question })
	})
}
func (s *State) amends(id, prior string) bool {
	// Accepted amendments refer only to existing records, hence this chain is acyclic.
	for id != "" {
		var parent string
		for _, in := range s.Inputs {
			if in.ID == id {
				parent = in.Amends
				break
			}
		}
		if parent == "" {
			return false
		}
		if parent == prior {
			return true
		}
		id = parent
	}
	return false
}

// evidenceLineage follows only recorded amendment and natural-correction edges.
// A visited set also bounds traversal when assessments refer back to each other.
func (s *State) evidenceLineage(id string) map[string]bool {
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		for _, in := range s.Inputs {
			if in.ID == id {
				visit(in.Amends)
				break
			}
		}
		for _, a := range s.Assessments {
			if a.InputID == id && a.Disposition == "changed" {
				for _, prior := range a.Corrects {
					visit(prior)
				}
			}
		}
	}
	visit(id)
	return seen
}
func (s *State) isAmendmentOfEvidence(id, prior string) bool {
	if !slices.ContainsFunc(s.Inputs, func(in Input) bool { return in.ID == id && in.Amends != "" }) {
		return false
	}
	lineage := s.evidenceLineage(id)
	for ancestor := range s.evidenceLineage(prior) {
		if lineage[ancestor] {
			return true
		}
	}
	return false
}
func (s *State) resolutionCurrent(r Resolution) bool {
	if r.Obsolete {
		return true
	}
	for _, in := range s.Inputs {
		if slices.Contains(r.ResponseIDs, in.ID) || slices.Contains(r.ConsideredResponseIDs, in.ID) || slices.ContainsFunc(r.ResponseIDs, func(cited string) bool { return s.amends(cited, in.ID) }) {
			continue
		}
		if slices.ContainsFunc(r.ResponseIDs, func(id string) bool { return s.isAmendmentOfEvidence(in.ID, id) || s.explicitlyCorrects(in.ID, id) }) {
			return false
		}
	}

	return true
}

// MarkDelivered records full, durable read-ledger coverage for a frozen input.
// Replaying the same delivery is harmless; a different Turn cannot acknowledge it.
func (s *State) MarkDelivered(participant, turn, id string) error {
	for i := range s.Inputs {
		in := &s.Inputs[i]
		if in.ID == id && in.ParticipantID == participant && in.DeliveredTo == turn {
			in.DeliveryPending = false
			return nil
		}
	}
	return ErrInvalid
}
