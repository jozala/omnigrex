package collaboration

import "encoding/json"

// The agent-facing results below are shared by live tool execution and
// recovery, so a replayed or reconciled operation returns exactly the result
// the live tool returned.

// ResolutionRejectionResult is the actionable result of a rejected resolution
// batch. Successful MCP transport is not successful resolution: retained Pi
// bridges pass ordinary result content unchanged but mask tool errors.
func ResolutionRejectionResult(rejection *ResolutionValidationError) (json.RawMessage, error) {
	// The transport allowlist stays server-side, including for retained bridges.
	reason := "invalid_resolution"
	switch rejection.Code {
	case "round_not_found", "round_not_published", "round_not_prepared", "duplicate_question", "missing_explanation_or_evidence", "question_not_in_round", "superseded_question_without_interpretation", "historical_change_requires_correction", "current_change_requires_correction", "response_not_valid_for_question", "unresolved_competing_evidence":
		reason = rejection.Code
	}
	resolutionIndex, responseIndex := rejection.ResolutionIndex, rejection.ResponseIndex
	if resolutionIndex < 0 || resolutionIndex > 50 {
		resolutionIndex = 0
	}
	if responseIndex < 0 || responseIndex > 100 {
		responseIndex = 0
	}
	return json.Marshal(map[string]any{"status": "rejected", "recorded": false, "application": "not_applied", "reason": reason, "resolution_index": resolutionIndex, "response_index": responseIndex, "next_action": "correct_arguments_new_operation", "message": "The entire resolution batch was not applied. Cite delivered evidence scoped to each question; an older answer to replaced questions is history, not automatic approval of revised questions. Use the governing current answer, retaining explicit correction relationships for historical changes. Correct the request under a fresh operation identity; no new human answer is needed if the delivered answer suffices."})
}
