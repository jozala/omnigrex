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

const maxPlanningRejectionResultBytes = 16 * 1024

// CheckpointNotAppliedResult is the actionable result of a checkpoint that was
// proven not to publish.
func CheckpointNotAppliedResult(r *CheckpointNotApplied) (json.RawMessage, error) {
	if r == nil || (r.Reason != "late_input" && r.Reason != "unread_input" && r.Reason != "interrupted_before_reservation" && r.Reason != "payload_too_large" && r.Reason != "interrupted_before_publication" && r.Reason != "historical_decisions_unresolved") {
		return nil, ErrInvalid
	}
	action, instruction := "request_clarification_empty_questions", "Call request_clarification with empty questions and a fresh operation ID, then end this Turn without report_blocked. The orchestrator will deliver pending input in the retained Session's next Turn; interpret it and reconsider affected decisions before publishing revised content with a new operation ID."
	status := "input_pending"
	if r.Reason == "unread_input" {
		action, instruction = "retrieve_human_input", "Complete every scoped human_input record and chunk required by the frozen projection before dependent action. This operation remains not applied; a new publication attempt needs a new operation ID."
	}
	if r.Reason == "interrupted_before_reservation" || r.Reason == "interrupted_before_publication" {
		status, action, instruction = "not_applied", "publish_checkpoint_new_operation", "Recovery proved publication never reached the external effect after fencing and stopping the old Runtime Process. Reconsider current input and use a new operation ID for a fresh attempt."
	}
	if r.Reason == "payload_too_large" {
		status, action, instruction = "not_applied", "rewrite_complete_pair", "The complete rendered pair, including signature and marker, exceeds the single-comment limit. Rewrite both complete documents more concisely without dropping requirements or material commitments, then publish with a new operation ID. No comment was posted; this rejected operation will not publish on replay."
	}
	result := map[string]any{"status": status, "publication": "not_applied", "reason": r.Reason, "next_action": action, "instructions": instruction}
	if r.Reason == "historical_decisions_unresolved" {
		result["status"] = "not_applied"
		result["next_action"] = "reconcile_historical_decisions"
		result["rejection_id"] = r.OperationID
		result["decision_count"] = len(r.Decisions)
		result["decisions"] = []StaleDecision{}
		result["instructions"] = "No pair was created or published. Read the scoped historical rounds and input evidence. Explicitly reconcile every affected interpretation using resolve_clarification, including reaffirming unchanged decisions against original/correction evidence. Current-round resolutions and input assessments alone do not clear historical decisions. Preserve correction links and history; do not ask humans to repeat settled answers. If evidence conflicts, keep uncertainty and ask for reconciliation. Replay returns this rejection unchanged; after reconciliation publish the complete pair with a new operation ID. Unknown outcomes still require exact-operation recovery. If retrieval is present, read every remaining decision with get_collaboration_record using that exact rejection_id and collection; concatenate next_offset chunks, then follow next_index. This immutable receipt is available immediately and is not a guessed frozen planning_history index."
		var previous json.RawMessage
		// Budget the complete encoded result, not decision count or source text.
		// 16 KiB compact JSON leaves ample room for JSONB replay whitespace
		// (less than twofold for this schema) and outer MCP/Session escaping
		// (at most sixfold), below the pinned 1 MiB entry ceiling.
		for count := 0; ; count++ {
			if count < len(r.Decisions) {
				result["retrieval"] = map[string]any{"collection": "planning_rejection", "rejection_id": r.OperationID, "index": count, "offset": 0}
			} else {
				delete(result, "retrieval")
			}
			raw, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			if len(raw) > maxPlanningRejectionResultBytes {
				return previous, nil
			}
			previous = raw
			if count == len(r.Decisions) {
				return raw, nil
			}
			result["decisions"] = r.Decisions[:count+1]
		}
	}
	return json.Marshal(result)
}

// PlanningRevisionResult is the result of a published planning checkpoint.
func PlanningRevisionResult(r PlanningRevision) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"revision_id": r.ID, "reference": r.Reference, "source": r.Source, "status": r.Content.Status})
}
