package configurabletarget_test

// V7 fix round 1: the integrity gaps G1 and G6 and the closed-Issue binding
// nit of the round-1 review, on every readable target.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// G1 (Q12): closing the Issue stops the live Turn. The Developer's Turn
// goes on after the maintainer closed the Issue and the target handled the
// closure: it would comment, publish once more, and declare. The stopped
// Turn does none of it: no agent call after the closure, no mutation by the
// Developer App after the close but the removal of the status label, and
// the Attempt is CANCELLED.
func TestTheClosureStopsTheLiveTurn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v3Workflow))
		var callsAtTheClosure int
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Hook(func(ctx context.Context) error {
				if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
					return err
				}
				if err := run.StepOthers(ctx); err != nil {
					return err
				}
				callsAtTheClosure = len(run.AgentCalls())
				return nil
			}),
			scriptedagent.Comment("Still working after the closure."),
			scriptedagent.PublishChanges("A late change after the closure."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."),
		)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		wantCancelled(t, mustRead(t, read))
		if calls := run.AgentCalls(); len(calls) != callsAtTheClosure || callsAtTheClosure != 2 {
			t.Errorf("agent calls = %+v, want only the %d calls before the closure, publish_changes and open_pr", calls, callsAtTheClosure)
		}
		closed := false
		for _, mutation := range run.Effects().Mutations {
			if mutation.Method == "PATCH" && mutation.Path == "/repos/acme/widgets/issues/1" {
				closed = true
				continue
			}
			if closed && mutation.Actor == developerBot && mutation.Method+" "+mutation.Path != "DELETE /repos/acme/widgets/issues/1/labels/omnigrex:developing" {
				t.Errorf("Developer App mutation %s %s after the closure, want none but the status label's removal", mutation.Method, mutation.Path)
			}
		}
		if pushes := developerPushes(run.Effects()); len(pushes) != 1 {
			t.Errorf("Developer pushes = %q, want only the one before the closure", pushes)
		}
		if bodies := developerComments(t, run, "Still working after the closure."); len(bodies) != 0 {
			t.Errorf("comments after the closure = %q, want none", bodies)
		}
	})
}

// G6 (Q5, Q14): a blocked outcome's actions run in order before the
// Workflow's on_handoff hook, and the Work Item then moves to Human Handoff
// with cause BLOCKED.
func TestABlockedOutcomeRunsItsActionsBeforeOnHandoff(t *testing.T) {
	t.Parallel()
	const blockedComment = "The Developer is blocked."
	withActions := strings.Replace(v7BlockedWorkflow,
		"      blocked:\n        kind: blocked\n",
		"      blocked:\n        kind: blocked\n        actions:\n          - github_label_add: work:blocked\n          - github_comment: "+blockedComment+"\n", 1)
	if withActions == v7BlockedWorkflow {
		t.Fatal("the fixture has no blocked outcome")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(withActions))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		attempt := wantHandoff(t, mustRead(t, read), handoffBlocked)
		if last := attempt.Activations[len(attempt.Activations)-1]; last.Outcome != baseline.OutcomeBlocked {
			t.Errorf("last activation = %+v, want the blocked declaration", last)
		}
		var order []string
		for _, comment := range issueComments(t, run) {
			switch {
			case strings.Contains(comment.Body, blockedComment):
				order = append(order, "blocked comment")
			case strings.Contains(comment.Body, handoffComment):
				order = append(order, "on_handoff comment")
			}
		}
		if want := []string{"blocked comment", "on_handoff comment"}; !slices.Equal(order, want) {
			t.Errorf("comments in order = %q, want %q: the outcome's actions before on_handoff", order, want)
		}
		mutations := omnigrexMutations(run.Effects())
		label := slices.Index(mutations, labelAddition("work:blocked"))
		comment := slices.IndexFunc(mutations, func(line string) bool { return line == report })
		if label < 0 || comment < 0 || label > comment {
			t.Errorf("Omnigrex mutations:\n  %s\nwant the work:blocked label before the first comment", strings.Join(mutations, "\n  "))
		}
		if got := countLines(mutations, labelAddition("work:blocked")); got != 1 {
			t.Errorf("work:blocked additions = %d, want one", got)
		}
		wantIssue(t, run, []string{needsHumanLabel, bindingLabelX, "work:blocked"}, 2)
	})
}

// Round-1 nit (Q12): a binding label added while the Issue is closed, to an
// Issue without a Work Item, starts nothing, as before, and the Developer
// App removes the label and explains why in one comment, as it does for
// every binding it rejects. Reopening the Issue starts nothing either.
func TestABindingLabelOnAClosedIssueIsRemovedWithAComment(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run)
		run.CloseIssue(maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)
		wantNoAgentWork(t, run)
		wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
		wantIssue(t, run, nil, 1)
	})
}

func wantNoAgentWork(t *testing.T, run *scenario.Run) {
	t.Helper()
	if admissions := run.Effects().Admissions; len(admissions) != 0 {
		t.Errorf("admissions = %+v, want none", admissions)
	}
	if calls := run.AgentCalls(); len(calls) != 0 {
		t.Errorf("agent calls = %+v, want none", calls)
	}
}
