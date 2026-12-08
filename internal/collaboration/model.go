// Package collaboration defines Work Item human interaction independently of its transport.
// It records human implementation intent but never grants Session control or admits Agent Turns.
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
	SupersedesReference string               `json:"supersedes_reference,omitempty"`
	Artifact            *RenderedPublication `json:"artifact,omitempty"`
	Reference           string               `json:"reference"`
	Introduction        string               `json:"introduction,omitempty"`
	PublicationFailed   bool                 `json:"publication_failed,omitempty"`
	Supersedes          string               `json:"supersedes,omitempty"`
	ID                  string               `json:"id"`
	Purpose             Purpose              `json:"purpose"`
	ParticipantID       string               `json:"participant_id"`
	TurnID              string               `json:"turn_id"`
	HeadSHA             string               `json:"head_sha"`
	Questions           []Question           `json:"questions"`
	Resolutions         []Resolution         `json:"resolutions,omitempty"`
	SupersededBy        string               `json:"superseded_by,omitempty"`
	Published           bool                 `json:"published"`
	Source              *Source              `json:"source,omitempty"`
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
	Reference     string    `json:"reference"`
	Target        string    `json:"target,omitempty"`
	Route         string    `json:"route,omitempty"`
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	RoundID       string    `json:"round_id,omitempty"`
	Amends        string    `json:"amends,omitempty"`
	Body          string    `json:"body"`
	Actor         Actor     `json:"actor"`
	Source        Source    `json:"source"`
	AcceptedAt    time.Time `json:"accepted_at"`
	ParticipantID string    `json:"participant_id"`
	// DeliveredTo identifies the frozen Turn assignment. DeliveryPending distinguishes
	// assignment from successful delivery when contents are omitted from the envelope.
	DeliveredTo     string `json:"delivered_to,omitempty"`
	DeliveryPending bool   `json:"delivery_pending,omitempty"`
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
}
type Preparation struct {
	ParticipantID string `json:"participant_id"`
	TurnID        string `json:"turn_id"`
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
	Planning                   *PlanningState              `json:"planning,omitempty"`
	Preparations               []Preparation               `json:"preparations,omitempty"`
	Rounds                     []Round                     `json:"rounds"`
	Inputs                     []Input                     `json:"inputs"`
	Receipts                   []Receipt                   `json:"receipts"`
	CurrentRound               string                      `json:"current_round,omitempty"`
	Waiting                    bool                        `json:"waiting"`
}
type Command struct {
	Kind   string
	Target string
	Body   string
}
type Admission struct {
	// AllowUnusedWithdrawal permits only revocation during an eligible pre-start
	// Human Handoff. It never admits requirements input or resumes automation.
	AllowUnusedWithdrawal bool
	// SourceSequence is a transport-provided immutable creation order within its Work Item channel.
	SourceSequence uint64
	Route          string
	Active         bool
	Authorized     bool
	ParticipantID  string
	Actor          Actor
	Source         Source
	At             time.Time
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
		// A stable question identity must never acquire materially different content.
		for _, r := range s.Rounds {
			for _, old := range r.Questions {
				if old.ID == q.ID && old.Body != q.Body {
					return Round{}, &RequestValidationError{Code: "question_identity_content_changed", QuestionIndex: i + 1}
				}
			}
		}
	}
	for _, previous := range s.Rounds {
		if previous.ID == s.CurrentRound && previous.ParticipantID == participant {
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
		if prior.ID == s.CurrentRound {
			supersedesReference = prior.Reference
		}
	}
	r := Round{SupersedesReference: supersedesReference, Reference: s.reference("R", id), ID: id, Supersedes: s.CurrentRound, Purpose: Clarification, ParticipantID: participant, TurnID: turn, HeadSHA: head, Questions: slices.Clone(questions)}
	// Carry only unchanged decisions owned by this Participant; changed question
	// identities require new evidence. The source round retains its full history.
	for _, previous := range s.Rounds {
		if previous.ID != s.CurrentRound || previous.ParticipantID != participant {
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

// Publish also supersedes the previous round, but preserves every old question,
// response and resolution. Replies to an unconfirmed round can already be queued.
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
		if s.CurrentRound != "" {
			for j := range s.Rounds {
				if s.Rounds[j].ID == s.CurrentRound {
					s.Rounds[j].SupersededBy = id
				}
			}
		}
		r.Published = true
		r.Source = &source
		s.CurrentRound = id
		return nil
	}
	return ErrInvalid
}

// Accept validates authority, lifecycle and explicit target only. Free-form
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
		s.Receipts = append(s.Receipts, receipt)
		return receipt
	}
	if !a.Authorized {
		return reject("Rejected: repository write, maintain or admin permission is required.")
	}
	if c.Kind == "withdraw-implementation" && s.Planning != nil && s.Planning.Implementation.FirstDeveloperTurnID != "" {
		return reject("Implementation has already started. Withdrawal cannot stop it; close the original Work Item Issue to use the existing stopping mechanism.")
	}
	limitedWithdrawal := a.AllowUnusedWithdrawal && c.Kind == "withdraw-implementation" && s.Planning != nil && s.Planning.Implementation.FirstDeveloperTurnID == ""
	if (!a.Active && !limitedWithdrawal) || a.ParticipantID == "" && a.Route == "" {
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
	roundID := ""
	target := ""
	switch c.Kind {
	case "answer":
		target = s.target("R", c.Target)
	case "amend":
		target = s.target("A", c.Target)
	case "confirm-plan", "implement", "withdraw-implementation":
		target = s.target("P", c.Target)
	}
	switch c.Kind {
	case "implement", "withdraw-implementation":
		if strings.TrimSpace(c.Body) != "" {
			return reject("Authorization commands must stand alone with no additional prose. Submit changes using `/omnigrex steer` or `/omnigrex amend A7`, then authorize the resulting exact pair with `/omnigrex implement P2`.")
		}
		if feedback := s.implementationTarget(target, a.ParticipantID); feedback != "" {
			return reject(feedback)
		}
		if s.implementationBeforeLatestAction(a) {
			if c.Kind == "withdraw-implementation" {
				return reject("This withdrawal predates a newer implementation decision and cannot revoke newer consent. Submit a fresh exact withdrawal if you intend to revoke the current unused authority.")
			}
			return reject("This implementation request predates withdrawal or a newer implementation decision and cannot restore authority. Submit a fresh stand-alone `/omnigrex implement " + c.Target + "` for the still-current valid pair.")
		}
		s.Planning.Implementation.Actions = append(s.Planning.Implementation.Actions, ImplementationAction{ID: id, RevisionID: target, Kind: c.Kind, Actor: a.Actor, Source: a.Source, AcceptedAt: a.At, SourceSequence: a.SourceSequence})
		if c.Kind == "withdraw-implementation" {
			receipt.ResponseID = id
			receipt.Feedback = fmt.Sprintf("Unused implementation authorization for %s withdrawn. Pair confirmation and the open Work Item are unchanged. A fresh `/omnigrex implement %s` can authorize this still-valid pair again.", c.Target, c.Target)
			s.Receipts = append(s.Receipts, receipt)
			return receipt
		}
	case "confirm-plan":
		if feedback := s.planningConfirmationTarget(target, a.ParticipantID); feedback != "" {
			return reject(feedback)
		}
	case "answer":
		var found *Round
		for i := range s.Rounds {
			if s.Rounds[i].ID == target {
				found = &s.Rounds[i]
				break
			}
		}
		if found == nil {
			return reject("Which question round? Use its short reference, for example `/omnigrex answer R3`.")
		}
		if found.PublicationFailed {
			return reject("Rejected: this question publication failed; use the current published round after the agent retries.")
		}
		if found.SupersededBy != "" || found.Published && s.CurrentRound != found.ID {
			return reject("That round has been replaced. Please use the short reference in the latest questions.")
		}
		if found.ParticipantID != a.ParticipantID {
			return reject("Rejected: the addressed round belongs to an obsolete Stage; use /omnigrex steer for current work.")
		}
		roundID = found.ID
	case "amend":
		var found *Input
		for i := range s.Inputs {
			if s.Inputs[i].ID == target {
				found = &s.Inputs[i]
				break
			}
		}
		if found == nil {
			return reject("Which earlier input? Use its short reference, for example `/omnigrex amend A7`, or `/omnigrex steer` to explain the change.")
		}
		if found.ParticipantID != a.ParticipantID {
			return reject("Rejected: response belongs to an obsolete Stage; use /omnigrex steer for current work.")
		}
		roundID = found.RoundID
	case "steer":
		if c.Target != "" {
			return reject("Rejected: /omnigrex steer does not take a target.")
		}
	default:
		return reject("Please include a short target: `/omnigrex answer R3`, `/omnigrex amend A7`, or `/omnigrex confirm-plan P2`. To change direction, use `/omnigrex steer`.")
	}
	if strings.TrimSpace(c.Body) == "" && !exactConfirmation(c.Kind) {
		return reject("Please add nonempty content after the command.")
	}
	input := Input{Reference: s.reference("A", id), Target: target, ID: id, Kind: c.Kind, RoundID: roundID, Body: c.Body, Actor: a.Actor, Source: a.Source, AcceptedAt: a.At, ParticipantID: a.ParticipantID, Route: a.Route}
	if c.Kind == "amend" {
		input.Amends = target
	}
	s.Inputs = append(s.Inputs, input)
	receipt.ResponseID = id
	receipt.Feedback = fmt.Sprintf("Thanks, queued as %s for the agent to consider.", input.Reference)
	if c.Kind == "implement" {
		receipt.Feedback = fmt.Sprintf("Implementation request received for %s (%s). Queued for Planner validity and repository-relevance checks; receipt does not mean development started. No second approval is required if validation succeeds.", c.Target, input.Reference)
	}
	s.Receipts = append(s.Receipts, receipt)
	return receipt
}

func (s *State) Pending(participant string) bool {
	for _, input := range s.Inputs {
		if input.ParticipantID == participant && (input.DeliveredTo == "" || input.DeliveryPending) {
			return true
		}
	}
	return false
}

// Prepare freezes all pending input at the next Turn boundary. Replays for the
// same Turn return the same batch; input arriving later is left for another Turn.
func (s *State) Prepare(participant, turn string) []Input {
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
	s.Preparations = append(s.Preparations, Preparation{ParticipantID: participant, TurnID: turn})
	for i := range s.Inputs {
		input := &s.Inputs[i]
		if input.ParticipantID == participant && (input.DeliveredTo == "" || input.DeliveryPending) {
			input.DeliveredTo = turn
			input.DeliveryPending = false
			batch = append(batch, *input)
		}
	}
	return batch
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
					if current.ID == s.CurrentRound && current.ParticipantID == r.ParticipantID && slices.ContainsFunc(current.Questions, func(q Question) bool { return q.ID == resolution.QuestionID }) && !s.canRevise(latestResolution(current, resolution.QuestionID), resolution) {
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
					if current.ID == s.CurrentRound && current.ParticipantID == r.ParticipantID && slices.ContainsFunc(current.Questions, func(q Question) bool { return q.ID == resolution.QuestionID }) {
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

// Unresolved fences completion without interpreting natural-language answers.
func (s *State) Unresolved(participant string) bool {
	// Follow explicit interpretation order, not round recency: an agent may
	// reconcile a historical decision after it has left the current frontier.
	effective := s.effectiveResolutions(participant)
	for _, r := range effective {
		if !s.resolutionCurrent(r) {
			return true
		}
	}

	for _, round := range s.Rounds {
		if round.ID == s.CurrentRound && round.ParticipantID == participant {
			for _, question := range round.Questions {
				if resolution := latestResolution(round, question.ID); resolution == nil || !s.resolutionCurrent(*resolution) {
					return true
				}
			}
		}
	}
	return false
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
