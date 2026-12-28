package store

import (
	"context"
	"errors"
	"testing"
)

func TestPromptEvidenceRejectsHistoricalAndAmbiguousClassifications(t *testing.T) {
	t.Parallel()
	for _, classification := range []string{"end_turn", "max_tokens", "max_turn_requests", "refusal", "cancelled", "unknown"} {
		t.Run(classification, func(t *testing.T) {
			var database Store
			if err := database.CloseMutationAdmissionWithPromptEvidence(context.Background(), AgentTurnLease{}, classification, ""); !errors.Is(err, ErrAgentTurnPromptEvidenceConflict) {
				t.Fatalf("historical or unknown classification = %v", err)
			}
		})
	}
	if validAgentTurnPromptEvidence("completed", "FAILURE") || validAgentTurnPromptEvidence("", "") {
		t.Fatal("ambiguous or absent prompt evidence was admitted")
	}
}
