package definition_test

// M7 slice S4 (plan docs/plans/m7-dispatcher.md, section 3.6; M7-Q39): a
// Stage's on_limit_exhausted may emit one omnigrex_event within its Work
// Item, which routes the exhausted budget to the Stage that subscribes to
// it, the handling Stage, instead of a Human Handoff. The handling Stage's
// own exhaustion hands off as today, so its on_limit_exhausted emits no
// event; the event must start a Stage, since it replaces the Human Handoff;
// and the handling Stage keeps its kind's trigger rules.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// routedReviewLoop routes the exhausted budget of review_fix to rescue.
var routedReviewLoop = strings.Replace(reviewLoop, "      - github_comment: The review loop reached its limit.\n",
	"      - github_comment: The review loop reached its limit.\n      - omnigrex_event: review.limited\n", 1) + `  rescue:
    profile: reviewer
    instructions: The review loop reached its limit; decide how the Work Item goes on.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: review.limited
    outcomes:
      settled:
        kind: done
        ends_attempt: true
`

func TestParseAcceptsAnExhaustionRoute(t *testing.T) {
	parsed := mustParse(t, definitionX, routedReviewLoop)
	fix, _ := parsed.Stage("review_fix")
	hook := fix.OnLimitExhausted()
	if len(hook) != 3 || hook[2].Kind != definition.ActionEvent || hook[2].Value != "review.limited" {
		t.Errorf("review_fix OnLimitExhausted() = %+v, want its label, comment, and review.limited event in order", hook)
	}
	if handler, found := parsed.Activated("review.limited"); !found || handler.Name() != "rescue" {
		t.Errorf("Activated(review.limited) = %q, %v, want rescue", handler.Name(), found)
	}
}

func TestParseRejectsInvalidExhaustionRoutes(t *testing.T) {
	for name, test := range map[string]struct {
		content, want string
	}{
		"an event no Stage subscribes to": {
			content: v3Replace(t, reviewLoop, "      - github_comment: The review loop reached its limit.\n",
				"      - omnigrex_event: review.limited\n"),
			want: "which no Stage subscribes to",
		},
		"two events": {
			content: v3Replace(t, routedReviewLoop, "      - omnigrex_event: review.limited\n",
				"      - omnigrex_event: review.limited\n      - omnigrex_event: review.stuck\n"),
			want: "at most one",
		},
		"a handling Stage that routes its own exhaustion": {
			content: v3Replace(t, routedReviewLoop, "    inputs: [work_item, event]\n",
				"    inputs: [work_item, event]\n    on_limit_exhausted:\n      - omnigrex_event: rescue.limited\n") + `  last_resort:
    profile: reviewer
    instructions: Decide.
    inputs: [work_item]
    triggers:
      - omnigrex_event: rescue.limited
    outcomes:
      settled:
        kind: done
        ends_attempt: true
`,
			want: "Stage rescue itself routes its exhausted budget",
		},
		"a Stage that handles its own exhaustion": {
			content: v3Replace(t, v3Replace(t, reviewLoop, "      - github_comment: The review loop reached its limit.\n",
				"      - omnigrex_event: review.limited\n"),
				"      - omnigrex_event: review.changes_requested\n    outcomes:\n",
				"      - omnigrex_event: review.changes_requested\n      - omnigrex_event: review.limited\n    outcomes:\n"),
			want: "Stage review_fix itself routes its exhausted budget",
		},
		"a handling Stage that needs a Change Proposal head": {
			content: v3Replace(t, routedReviewLoop, "    inputs: [work_item, event]\n", "    inputs: [work_item, change_proposal, event]\n"),
			want:    "cannot provide the change_proposal input",
		},
	} {
		_, err := definition.Parse(definitionX, []byte(test.content))
		wantInvalid(t, name, err)
		if err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want it to say %q", name, err, test.want)
		}
	}
}
