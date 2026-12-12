package definition_test

// Phase-two slice V6 after merging V3: the human input fences of decisions
// 0055 and 0062 apply to V3's review_changes_requested as to every
// non-waiting outcome.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// review_changes_requested with the Reviewer's change request of the
// current head is refused while human input of the Reviewer is pending,
// uncertain, or unassessed, each with its own error naming the input and
// none for the kind's evidence; without them the same declaration is
// accepted. Kills: exempting review_changes_requested from any fence.
func TestDeclareFencesChangesRequestedOnHumanInput(t *testing.T) {
	for name, tc := range map[string]struct {
		clarification definition.ClarificationEvidence
		want          error
		reference     string
	}{
		"pending":    {definition.ClarificationEvidence{Pending: []string{"A2"}}, definition.ErrHumanInputPending, "A2"},
		"uncertain":  {definition.ClarificationEvidence{Uncertain: []string{"A1"}}, definition.ErrHumanInputUncertain, "A1"},
		"unassessed": {definition.ClarificationEvidence{Unassessed: []string{"A3"}}, definition.ErrHumanInputUnassessed, "A3"},
	} {
		source := &evidence{review: changesRequested(publishedHead), clarification: tc.clarification}
		_, err := loopReviewStage(t).Declare(t.Context(), role.Reviewer, "changes_requested", source)
		if !errors.Is(err, tc.want) || errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare(changes_requested) error = %v, want %v alone", name, err, tc.want)
		}
		if err != nil && !strings.Contains(err.Error(), tc.reference) {
			t.Errorf("%s: Declare(changes_requested) error = %v, want it to name %s", name, err, tc.reference)
		}
	}
	if _, err := loopReviewStage(t).Declare(t.Context(), role.Reviewer, "changes_requested", &evidence{review: changesRequested(publishedHead), clarification: answeredRound()}); err != nil {
		t.Errorf("Declare(changes_requested) with every input assessed error = %v, want it accepted", err)
	}
}
