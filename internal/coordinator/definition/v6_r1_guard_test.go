package definition_test

// Phase-two slice V6 review fix round 1 (J4 guard): the assessment fence of
// decision 0062 comes before the outcome kind's own evidence, so a
// declaration whose kind evidence also fails is refused for its unassessed
// human input, which tells the agent what to do first.

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

func TestDeclareRefusesUnassessedHumanInputBeforeTheKindsEvidence(t *testing.T) {
	for name, tc := range map[string]struct {
		stage, outcome string
		actor          role.ID
	}{
		"change_proposal_published without a Change Proposal": {"development", "published", role.Developer},
		"review_approved without a review":                    {"review", "approved", role.Reviewer},
		"needs_human_input without a request":                 {"review", "needs_input", role.Reviewer},
	} {
		source := &evidence{clarification: withUnassessed(definition.ClarificationEvidence{}, "A1")}
		_, err := clarifyingStage(t, clarifyingChain, tc.stage).Declare(t.Context(), tc.actor, tc.outcome, source)
		if !errors.Is(err, definition.ErrHumanInputUnassessed) || errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare() error = %v, want ErrHumanInputUnassessed before the kind's evidence", name, err)
		}
	}
}
