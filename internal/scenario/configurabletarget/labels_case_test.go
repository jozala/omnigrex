package configurabletarget_test

// Phase-two V2 review fix round 2 (R1), written before the fix, on every
// target: GitHub names a label case-insensitively, as the Definition
// validator does. A label the Workflow names in
// one case is the repository's label of the same name in another case:
// adding it gives the Issue the repository's label, spelt as the repository
// spells it (fakegithub models that), so the coordinator matches the
// labels GitHub reports in any case, and removes a label by GitHub's
// spelling of it. Stage status labels, label actions, and the completed
// label are matched the same way.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// R1 (red): the review Stage's status label is Reviewing, and the
// repository already has the label reviewing. While review is active the
// Issue has the repository's label; when review ends, that label is removed,
// so the Issue shows no Stage status label once the Attempt is COMPLETED
// (Q19, decision 0069).
func TestAStatusLabelIsTheRepositorysLabelInAnyCase(t *testing.T) {
	t.Parallel()
	content := strings.Replace(reviewWorkflow, "    status: {github_label: omnigrex:reviewing}\n", "    status: {github_label: Reviewing}\n", 1)
	if content == reviewWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(content))
		if err := run.GitHub().CreateLabel(maintainer, "reviewing"); err != nil {
			t.Fatal(err)
		}
		var duringReview []string
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error {
				duringReview = issueLabelsOf(run)
				return nil
			}),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if !slices.Contains(duringReview, "reviewing") || slices.Contains(duringReview, "Reviewing") {
			t.Errorf("Issue labels during review = %q, want the repository's label reviewing", duringReview)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
		if mutations := omnigrexMutations(run.Effects()); !slices.Contains(mutations, removal("reviewing")) {
			t.Errorf("Omnigrex App mutations:\n  %s\nwant the removal of the Issue's label reviewing", strings.Join(mutations, "\n  "))
		}
	})
}

// R1 (red): label actions match the Issue's labels in any case. With the
// Issue labelled reviewing by a human, github_label_remove: Reviewing
// removes that label, and github_label_add: Reviewing, which the Issue
// already has, adds nothing.
func TestLabelActionsMatchTheIssuesLabelsInAnyCase(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		action string
		labels []string
		want   []string
	}{
		"github_label_remove": {
			action: "github_label_remove: Reviewing",
			labels: []string{completedLabel, bindingLabelX},
			want:   []string{removal("reviewing")},
		},
		"github_label_add": {
			action: "github_label_add: Reviewing",
			labels: []string{completedLabel, bindingLabelX, "reviewing"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			content := strings.Replace(walkingSkeleton, "        ends_attempt: true\n", "        ends_attempt: true\n        actions:\n          - "+tc.action+"\n", 1)
			if content == walkingSkeleton {
				t.Fatal("the fixture changes nothing")
			}
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(content))
				if err := run.GitHub().AddLabel(maintainer, issue, "reviewing"); err != nil {
					t.Fatal(err)
				}
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				wantIssue(t, run, tc.labels, 0)
				want := append(slices.Clone(publication), completion)
				wantOmnigrexMutations(t, run, append(want, tc.want...)...)
			})
		})
	}
}

// R1 (red): the completed label that the Definition declares is matched in
// any case. The Definition declares it Done:Shipped (V12) and the
// repository's label is done:shipped, so the COMPLETED projection gives the
// Issue the repository's label. The response to that addition is lost, so
// the projection is tried again: it finds done:shipped on the Issue, the
// label it projects in another case, and adds nothing more.
//
// V3 review fix round 1 (N2) changed the fixture: the Issue used to carry a
// human's done:shipped before the binding, but the projected labels are
// Omnigrex's (decision 0069), so the ACTIVE Attempt's projection now
// removes a COMPLETED label a human added. The lost response keeps a
// projection that finds the label on the Issue.
func TestTheCompletedLabelMatchesTheIssuesLabelInAnyCase(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		files := workflowFile(withStates(walkingSkeleton, "states:\n  completed: {github_label: Done:Shipped}\n"))
		run, maintainer, issue := v2Run(t, target, files)
		if err := run.GitHub().CreateLabel(maintainer, "done:shipped"); err != nil {
			t.Fatal(err)
		}
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "Done:Shipped", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if hits() != 1 {
			t.Fatalf("lost COMPLETED label responses = %d, want one", hits())
		}
		wantIssue(t, run, []string{"done:shipped", bindingLabelX}, 0)
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), `POST /repos/acme/widgets/issues/1/labels labels="Done:Shipped"`)...)
	})
}
