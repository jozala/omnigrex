package collaboration

import (
	"bytes"
	"encoding/json"
	"io"
)

// RequestValidationError exposes only canonical codes and bounded one-based
// submitted positions, never question bodies or dependency diagnostics.
type RequestValidationError struct {
	Code          string `json:"code"`
	QuestionIndex int    `json:"question_index"`
}

func (e *RequestValidationError) Error() string { return "clarification request rejected: " + e.Code }
func (e *RequestValidationError) Unwrap() error { return ErrInvalid }

type RequestRejection struct {
	OperationID    string                 `json:"operation_id"`
	ParticipantID  string                 `json:"participant_id"`
	TurnID         string                 `json:"turn_id"`
	ExecutionEpoch int64                  `json:"execution_epoch"`
	Validation     RequestValidationError `json:"validation"`
}

// RequestAdmissionRejection binds a proven pre-reservation count rejection to
// the caller identity without allocating a tool invocation or domain round.
// The fingerprint excludes only the server-owned signature, like reservations.
type RequestAdmissionRejection struct {
	OperationID   string                 `json:"operation_id"`
	TurnID        string                 `json:"turn_id"`
	ParticipantID string                 `json:"participant_id"`
	RequestSHA256 string                 `json:"request_sha256"`
	Validation    RequestValidationError `json:"validation"`
}

// RequestRejectedResult is definite non-publication, not terminal intent.
// Its exact shape is shared by settlement and recovery ledger consumers.
type RequestRejectedResult struct {
	Status        string `json:"status"`
	Publication   string `json:"publication"`
	Reason        string `json:"reason"`
	QuestionIndex int    `json:"question_index"`
	NextAction    string `json:"next_action"`
}

// StageCannotPause rejects a clarification request in a Stage that defines
// no outcome that waits for human input (decision 0076, D8): no round is
// recorded, and the agent goes on without asking.
const StageCannotPause = "stage_cannot_pause"

// QuestionShowsCredential rejects a round in which a question, or at the index
// 0 the introduction, shows a credential of the Turn: the round is mirrored when
// nobody holds that credential any more (UI-Q43). No round is recorded.
const QuestionShowsCredential = "question_shows_credential"

func requestRejectionAction(code string) string {
	switch code {
	case StageCannotPause:
		return "continue_without_asking"
	case "question_identity_content_changed", "duplicate_question", "unresolved_question_dropped", "question_limit_exceeded", QuestionShowsCredential,
		"option_limit_exceeded", "invalid_option_id", "invalid_option_label", "duplicate_option", "unknown_recommended_option":
		return "correct_arguments_new_operation"
	case "empty_questions_without_wait":
		// A request without questions asks nothing and never waits: the
		// only yield to human input is the Stage's waiting outcome.
		return "yield_with_complete_stage_needs_human_input"
	case "earlier_publication_unsettled":
		return "reconcile_prior_operation"
	}
	return ""
}
func (r RequestRejectedResult) valid() bool {
	action := requestRejectionAction(r.Reason)
	positioned := action == "correct_arguments_new_operation" && r.Reason != "unresolved_question_dropped" && r.Reason != "question_limit_exceeded"
	validIndex := positioned && r.QuestionIndex >= 1 && r.QuestionIndex <= 50 ||
		r.QuestionIndex == 0 && (!positioned || r.Reason == QuestionShowsCredential)
	return action != "" && validIndex && r.Status == "rejected" && r.Publication == "not_applied" && r.NextAction == action
}
func RequestRejectionResult(e *RequestValidationError) (json.RawMessage, error) {
	r := RequestRejectedResult{Status: "rejected", Publication: "not_applied", Reason: e.Code, QuestionIndex: e.QuestionIndex, NextAction: requestRejectionAction(e.Code)}
	if !r.valid() {
		return nil, ErrInvalid
	}
	return json.Marshal(r)
}
func IsRequestRejection(raw json.RawMessage) bool {
	var r RequestRejectedResult
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&r) != nil || decoder.Decode(new(any)) != io.EOF || !r.valid() {
		return false
	}
	// Zero is meaningful: an omitted or null index is malformed evidence.
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && len(fields) == 5 && fields["question_index"] != nil && string(fields["question_index"]) != "null"
}
