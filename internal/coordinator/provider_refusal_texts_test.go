package coordinator_test

// Phase-two slice F2e-3a (approved F2e-3 split, decision 5): the provider
// renders the refusal and rejection texts from the core's neutral requests,
// and what it publishes stays byte-identical. Each comment below, its
// Omnigrex marker and operation key included, is the one the coordinator
// published at b06c474, measured there with the same harness and recorded
// here, as is whether it consumed the label. The refusals that name the
// Change Proposal or a stopped Turn are pinned by the scenarios
// (configurabletarget TestTheChangeProposalAndFinishingRefusalTextsAreTodays).

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// published is a comment on Issue 1 of the Work Item 86abf48d-...-e1 as
// b06c474 published it: text, then its Omnigrex marker under operation.
func published(text, operation string) string {
	return text + "\n\n<!-- omnigrex:v1 workflow=86abf48d-a925-5fcd-9619-49d35679b1e1 operation=" + operation + " -->"
}

// markedWorkItem is the Work Item that an Omnigrex marker names.
var markedWorkItem = regexp.MustCompile(`workflow=[0-9a-f-]{36} `)

// sameComments reports whether the comments got are want but for the Work
// Item that their markers name, whose ID is random (M8 slice S1).
func sameComments(got, want []string) bool {
	return slices.EqualFunc(got, want, func(got, want string) bool {
		return markedWorkItem.ReplaceAllString(got, "") == markedWorkItem.ReplaceAllString(want, "")
	})
}

func TestTheRefusalTextsAreTodays(t *testing.T) {
	closeIssue := func(h *harness, issue int) {
		if err := h.github.CloseIssue(h.maintainer, issue); err != nil {
			h.t.Fatal(err)
		}
		closed := h.lastDelivery("issues", "closed")
		if err := h.complete(h.claim(closed), h.normalized(closed), 1); err != nil {
			h.t.Fatalf("Complete() of the closure error = %v", err)
		}
	}
	for name, tc := range map[string]struct {
		workflow string
		bound    bool
		closed   bool
		label    string
		// relabel removes the label first, as a rebind does.
		relabel  bool
		want     []string
		consumed bool
	}{
		"a binding of a closed Issue": {
			closed: true, label: "omnigrex:workflow:x", consumed: true,
			want: []string{published("Omnigrex did not bind this Issue to Workflow `x` and removed the label `omnigrex:workflow:x`: the Issue is closed, and a closed Issue starts no work. Reopen it, then add the label again.",
				"binding-rejected-d0000000-0000-4000-8000-000000000003")},
		},
		"a binding to a Workflow the default branch does not define": {
			label: "omnigrex:workflow:missing", consumed: true,
			want: []string{published("Omnigrex did not bind this Issue to Workflow `missing` and removed the label `omnigrex:workflow:missing`: the default branch at 5dd2ea08cc7cad85ccaf04c449d37672243ce7c9 defines no Workflow `missing` under .omnigrex/workflows.",
				"binding-rejected-d0000000-0000-4000-8000-000000000002")},
		},
		"a binding to another Workflow": {
			bound: true, label: "omnigrex:workflow:y", consumed: true,
			want: []string{published("Omnigrex did not bind this Issue to Workflow `y` and removed the label `omnigrex:workflow:y`: this Issue is already bound to Workflow `x` until the Issue is closed. Close and reopen the Issue to end that Workflow, then add the label again.",
				"binding-rejected-d0000000-0000-4000-8000-000000000003")},
		},
		"a reactivation of a closed Issue": {
			workflow: baseReadsWorkflow, bound: true, closed: true, label: "work:notes", consumed: true,
			want: []string{published("Omnigrex did not start a new Attempt of Workflow `x`: the Issue is closed, and a closed Issue starts no work. Reopen it, then trigger it again.",
				"attempt-refused-d0000000-0000-4000-8000-000000000005")},
		},
		"a rebind of a closed Issue": {
			bound: true, closed: true, relabel: true, label: "omnigrex:workflow:x", consumed: false,
			want: []string{published("Omnigrex did not start a new Attempt of Workflow `x`: the Issue is closed, and a closed Issue starts no work. Reopen the Issue, then remove the label `omnigrex:workflow:x` and add it again.",
				"attempt-refused-d0000000-0000-4000-8000-000000000005")},
		},
		"a resume of a closed Issue": {
			bound: true, closed: true, label: "omnigrex:run", consumed: true,
			want: []string{published("Omnigrex did not start a new Attempt of Workflow `x`: the Issue is closed, and a closed Issue starts no work. Reopen it, then trigger it again.",
				"attempt-refused-d0000000-0000-4000-8000-000000000004")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if tc.workflow != "" {
				h.commitWorkflow(tc.workflow)
			}
			issue := h.openIssue()
			if tc.bound {
				h.bind(issue)
			}
			before := len(h.developerComments(issue))
			if tc.closed {
				closeIssue(h, issue)
			}
			if tc.relabel {
				if err := h.github.RemoveLabel(h.maintainer, issue, tc.label); err != nil {
					t.Fatal(err)
				}
			}
			delivery := h.labelAsUser(h.maintainer, issue, tc.label)
			if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			if got := h.developerComments(issue)[before:]; !sameComments(got, tc.want) {
				t.Errorf("published comments:\n  %s\nwant exactly b06c474's:\n  %s", strings.Join(quoted(got), "\n  "), strings.Join(quoted(tc.want), "\n  "))
			}
			if labels := h.issueLabelsOf(issue); slices.Contains(labels, tc.label) == tc.consumed {
				t.Errorf("Issue labels = %q, want %s consumed %t", labels, tc.label, tc.consumed)
			}
		})
	}
}

func quoted(bodies []string) []string {
	var all []string
	for _, body := range bodies {
		all = append(all, "`"+body+"`")
	}
	return all
}
