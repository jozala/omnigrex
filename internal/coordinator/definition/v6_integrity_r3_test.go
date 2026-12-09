package definition_test

// Phase-two slice V6 integrity review round 3: FenceVerdict, which fences
// a verdict such as submit_review, refuses in the order of Declare's
// human input fences (C2): an unassessed delivered input first, whatever
// else holds; then pending input; then an uncertain assessment. Each
// refusal names only its own references, and Declare refuses the same
// evidence with the same reason.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestFenceVerdictFencesInTheOrderOfDeclare(t *testing.T) {
	everyFence := []error{definition.ErrHumanInputUnassessed, definition.ErrHumanInputPending, definition.ErrHumanInputUncertain}
	for name, tc := range map[string]struct {
		clarification definition.ClarificationEvidence
		want          error
		names, omits  string
	}{
		"unassessed":             {definition.ClarificationEvidence{Unassessed: []string{"A3"}}, definition.ErrHumanInputUnassessed, "A3", ""},
		"pending":                {definition.ClarificationEvidence{Pending: []string{"A2"}}, definition.ErrHumanInputPending, "A2", ""},
		"uncertain":              {definition.ClarificationEvidence{Uncertain: []string{"A1"}}, definition.ErrHumanInputUncertain, "A1", ""},
		"unassessed and pending": {definition.ClarificationEvidence{Unassessed: []string{"A3"}, Pending: []string{"A2"}}, definition.ErrHumanInputUnassessed, "A3", "A2"},
		"unassessed and uncertain": {
			definition.ClarificationEvidence{Unassessed: []string{"A3"}, Uncertain: []string{"A1"}}, definition.ErrHumanInputUnassessed, "A3", "A1",
		},
		"pending and uncertain": {
			definition.ClarificationEvidence{Pending: []string{"A2"}, Uncertain: []string{"A1"}}, definition.ErrHumanInputPending, "A2", "A1",
		},
		"all three": {
			definition.ClarificationEvidence{Unassessed: []string{"A3"}, Pending: []string{"A2"}, Uncertain: []string{"A1"}}, definition.ErrHumanInputUnassessed, "A3", "A2",
		},
	} {
		err := tc.clarification.FenceVerdict("submitting a review")
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: FenceVerdict() error = %v, want %v", name, err, tc.want)
			continue
		}
		for _, other := range everyFence {
			if other != tc.want && errors.Is(err, other) {
				t.Errorf("%s: FenceVerdict() error = %v, want %v alone, not also %v", name, err, tc.want, other)
			}
		}
		if !strings.Contains(err.Error(), tc.names) || (tc.omits != "" && strings.Contains(err.Error(), tc.omits)) || !strings.Contains(err.Error(), "submitting a review") {
			t.Errorf("%s: FenceVerdict() error = %v, want it to name %s and the verdict, and not %q", name, err, tc.names, tc.omits)
		}
		for outcome, nonWaiting := range nonWaiting() {
			source := nonWaiting.source
			source.clarification.Unassessed = tc.clarification.Unassessed
			source.clarification.Pending = tc.clarification.Pending
			source.clarification.Uncertain = tc.clarification.Uncertain
			_, declared := clarifyingStage(t, clarifyingChain, nonWaiting.stage).Declare(t.Context(), nonWaiting.actor, nonWaiting.outcome, &source)
			if !errors.Is(declared, tc.want) {
				t.Errorf("%s, %s: Declare() error = %v, want the reason FenceVerdict gives, %v", name, outcome, declared, tc.want)
			}
		}
	}
	if err := (definition.ClarificationEvidence{}).FenceVerdict("submitting a review"); err != nil {
		t.Errorf("FenceVerdict() without human input evidence = %v, want nil", err)
	}
}
