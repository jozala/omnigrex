package definition_test

// Phase-two slice V6 review fix round 2, integrity gap C2: the order of the
// human input fences of Declare. An unassessed delivered input refuses
// first, whatever else holds; then pending input; then an uncertain
// assessment. The agent learns the first thing it must do, and the refusal
// names only that.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestDeclareFencesUnassessedThenPendingThenUncertain(t *testing.T) {
	for name, tc := range map[string]struct {
		clarification definition.ClarificationEvidence
		want          error
		others        []error
		names, omits  string
	}{
		"unassessed and pending": {
			definition.ClarificationEvidence{Unassessed: []string{"A3"}, Pending: []string{"A2"}},
			definition.ErrHumanInputUnassessed, []error{definition.ErrHumanInputPending, definition.ErrHumanInputUncertain}, "A3", "A2",
		},
		"unassessed and uncertain": {
			definition.ClarificationEvidence{Unassessed: []string{"A3"}, Uncertain: []string{"A1"}},
			definition.ErrHumanInputUnassessed, []error{definition.ErrHumanInputPending, definition.ErrHumanInputUncertain}, "A3", "A1",
		},
		"pending and uncertain": {
			definition.ClarificationEvidence{Pending: []string{"A2"}, Uncertain: []string{"A1"}},
			definition.ErrHumanInputPending, []error{definition.ErrHumanInputUnassessed, definition.ErrHumanInputUncertain}, "A2", "A1",
		},
		"all three": {
			definition.ClarificationEvidence{Unassessed: []string{"A3"}, Pending: []string{"A2"}, Uncertain: []string{"A1"}},
			definition.ErrHumanInputUnassessed, []error{definition.ErrHumanInputPending, definition.ErrHumanInputUncertain}, "A3", "A2",
		},
	} {
		for outcome, nonWaiting := range nonWaiting() {
			source := nonWaiting.source
			source.clarification.Unassessed = tc.clarification.Unassessed
			source.clarification.Pending = tc.clarification.Pending
			source.clarification.Uncertain = tc.clarification.Uncertain
			_, err := clarifyingStage(t, clarifyingChain, nonWaiting.stage).Declare(t.Context(), nonWaiting.actor, nonWaiting.outcome, &source)
			if !errors.Is(err, tc.want) {
				t.Errorf("%s, %s: Declare() error = %v, want %v", name, outcome, err, tc.want)
				continue
			}
			for _, other := range tc.others {
				if errors.Is(err, other) {
					t.Errorf("%s, %s: Declare() error = %v, want %v alone, not also %v", name, outcome, err, tc.want, other)
				}
			}
			if !strings.Contains(err.Error(), tc.names) || strings.Contains(err.Error(), tc.omits) {
				t.Errorf("%s, %s: Declare() error = %v, want it to name %s and not %s", name, outcome, err, tc.names, tc.omits)
			}
		}
	}
}
