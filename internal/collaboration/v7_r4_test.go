package collaboration_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// V7 r4 N-B (pin of Q4's boundary): only an amendment of an input whose
// round is retired is admitted retired. A steering message answers no
// round, so an amendment of it that arrives while the Work Item's new
// Attempt has not retired its earlier Attempts' rounds yet (RoundsRetired)
// is admitted live and delivered to the Participant's next Turn, as the
// steering message itself would be.
func TestAnAmendmentOfASteerBeforeTheRetirementIsDeliveredLive(t *testing.T) {
	var s collaboration.State
	if receipt := s.Accept("A1", collaboration.Command{Kind: "steer", Body: "Use English."}, admission("steer")); receipt.ResponseID != "A1" {
		t.Fatalf("steer receipt = %+v, want it admitted", receipt)
	}
	if batch := s.Prepare("developer", "T1"); len(batch) != 1 {
		t.Fatalf("first batch = %+v, want the steering message", batch)
	}
	retiring := admission("amend")
	retiring.RoundsRetired = true
	if receipt := s.Accept("A2", collaboration.Command{Kind: "amend", Target: "A1", Body: "Use Polish instead."}, retiring); receipt.ResponseID != "A2" {
		t.Fatalf("amendment receipt = %+v, want it admitted", receipt)
	}
	if amendment := s.Inputs[1]; amendment.Retired || amendment.RoundID != "" || amendment.Amends != "A1" {
		t.Fatalf("amendment = %+v, want a live amendment of A1 that answers no round", amendment)
	}
	if batch := s.Prepare("developer", "T2"); len(batch) != 1 || batch[0].ID != "A2" {
		t.Errorf("next batch = %+v, want the amendment of the steering message delivered", batch)
	}
}
