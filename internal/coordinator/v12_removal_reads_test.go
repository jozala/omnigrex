package coordinator_test

// Phase-two slice V12 (plan section 3.11, decision 0069): Omnigrex restores
// an indicator that a GitHub user removes while its state lasts, and the
// read parity of TestEveryOccurrenceCostsTheBaseReads holds for every other
// removal. At the base a removed label cost nothing: the webhook ignored
// it. So a removal by an Omnigrex App or another bot, a removal on an Issue
// without a Work Item, a user's removal of a label that presents none of the
// Work Item's states, and a user's removal of a declared indicator that the
// latest Attempt does not show still cost no GitHub request and no lookup;
// only the restoration of a shown indicator costs the projection's reads
// and its one addition.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
)

// removalWorkflow is baseReadsWorkflow whose development Stage shows the
// status indicator work:building while its activation is active.
var removalWorkflow = strings.Replace(baseReadsWorkflow, "    inputs: [work_item]\n", "    inputs: [work_item]\n    status: {github_label: work:building}\n", 1)

func TestARemovedLabelCostsNothingUnlessItRestoresAnIndicator(t *testing.T) {
	const credential = "credential acme/widgets"
	if removalWorkflow == baseReadsWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	removeAsUser := func(name string) func(h *harness, issue int) {
		return func(h *harness, issue int) {
			if err := h.github.RemoveLabel(h.maintainer, issue, name); err != nil {
				h.t.Fatal(err)
			}
		}
	}
	addAsUser := func(h *harness, issue int, name string) {
		delivery := h.labelAsUser(h.maintainer, issue, name)
		if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
			h.t.Fatalf("Complete() of the label %s error = %v", name, err)
		}
	}
	for name, tc := range map[string]struct {
		setup   func(h *harness) int
		occur   func(h *harness, issue int)
		want    []string
		lookups []string
	}{
		"an Omnigrex App's removal of a consumed trigger label": {
			setup: func(h *harness) int {
				issue := h.openIssue()
				h.bind(issue)
				return issue
			},
			// The Developer App consumes work:notes with a DELETE, which GitHub
			// delivers as the bot's removal.
			occur: func(h *harness, issue int) { addAsUser(h, issue, "work:notes") },
		},
		"a user's removal on an Issue without a Work Item": {
			setup: func(h *harness) int {
				issue := h.openIssue()
				addAsUser(h, issue, "bug")
				return issue
			},
			occur: removeAsUser("bug"),
		},
		"a user's removal of a label that presents nothing": {
			setup: func(h *harness) int {
				issue := h.openIssue()
				h.bind(issue)
				addAsUser(h, issue, "bug")
				return issue
			},
			occur: removeAsUser("bug"),
		},
		// V12 fix round 1: only an indicator that the latest Attempt shows is
		// restored, so the removal of a declared indicator it does not show,
		// such as COMPLETED while the Attempt is ACTIVE, costs nothing.
		"a user's removal of a declared indicator that is not shown": {
			setup: func(h *harness) int {
				issue := h.openIssue()
				h.bind(issue)
				if err := h.github.AddLabel(h.maintainer, issue, "omnigrex:completed"); err != nil {
					h.t.Fatal(err)
				}
				return issue
			},
			occur: removeAsUser("omnigrex:completed"),
		},
		"a user's removal of the status indicator of an active Stage": {
			setup: func(h *harness) int {
				issue := h.openIssue()
				h.bind(issue)
				return issue
			},
			occur:   removeAsUser("work:building"),
			want:    reads([]string{credential, "GET /repos/acme/widgets/issues/1/labels", "POST /repos/acme/widgets/issues/1/labels"}),
			lookups: []string{"apps"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.config.Provider.ReviewerCredential = func(ctx context.Context, _, _ string, _ int64) (string, error) {
				return appCredentials{harness: h}.token(ctx, scenario.ReviewerApp)
			}
			h.commitWorkflow(removalWorkflow)
			counted := h.counting()
			issue := tc.setup(h)
			tc.occur(h, issue)
			delivery := h.lastDelivery("issues", "unlabeled")
			counted.reset()
			if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
				t.Fatalf("Complete() of the removal error = %v", err)
			}
			got := counted.all()
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("GitHub requests and credential resolutions:\n  %s\nwant exactly:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
			lookups := counted.allLookups()
			slices.Sort(lookups)
			if !slices.Equal(lookups, tc.lookups) {
				t.Errorf("App login and Reviewer credential lookups:\n  %s\nwant exactly:\n  %s", strings.Join(lookups, "\n  "), strings.Join(tc.lookups, "\n  "))
			}
			if tc.want != nil && !slices.Contains(h.issueLabelsOf(issue), "work:building") {
				t.Errorf("Issue labels = %q, want the status indicator work:building restored", h.issueLabelsOf(issue))
			}
		})
	}
}
