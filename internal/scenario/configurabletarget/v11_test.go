package configurabletarget_test

// Phase-two slice V11 (plan sections 3.1, 3.10, 3.12, and 3.15; Q9, Q12,
// Q22, Q28, decisions 0012, 0074, and 0082, LL1, LL7): lifecycle
// completeness. The scenarios run on every readable target (memory, and
// postgres in the integration tier). They are written from the plan before
// the implementation. The runtime-binding scenarios are in
// v11_runtime_test.go, and the decision 0074 safety reports in
// v11_safety_test.go.
//
// Projected labels are asserted only relative to what the same target
// projected earlier in the scenario, never by name, so that the state
// indicators of slice V12 do not change these scenarios.
//
// Expected behaviour of the targets, beside V7's:
//
//   - omnigrex:run from an actor with write permission or above on a Work
//     Item whose latest Attempt is COMPLETED starts a new Attempt with fresh
//     budgets at the Stage of the built-in workflow.started event, from the
//     snapshot of the default branch's Definition at that time (Q8, Q12,
//     Q28), in the Work Item's Participant of the Stage's Agent Profile
//     (Q22). The Developer App removes omnigrex:run (consumed). The new
//     Attempt replaces the COMPLETED projection with its own, as a resumed
//     Attempt does. A read-only actor's omnigrex:run is ignored and stays;
//     on an ACTIVE Attempt, waiting or not, omnigrex:run is only consumed
//     (v5_test.go).
//   - The Workflow ends when the Issue is closed (Q9, Q12). On the reopened
//     Issue, a binding label from a write-or-above actor binds the Work
//     Item again and starts its next Attempt at the Stage of
//     workflow.started: to the same Workflow in the same Participants, and
//     to a different Workflow with Participants of its own, one per
//     Workflow and Agent Profile (decision 0082). Omnigrex removes the
//     previous Workflow's binding label and the labels it projected. While
//     the Issue is open and bound, a different binding label is still
//     rejected and reported (conflicting-binding-labels-rejected,
//     scenarios_test.go).

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// v11Review is Workflow y of rebind-after-reopen: one development Stage of
// the developer Agent Profile that checks the work and completes the
// Attempt without a Change Proposal.
const v11Review = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Check that the greeting reads well.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      nothing_to_change:
        kind: done
        ends_attempt: true
`

// labelsDuring is a Hook that records the Issue's labels while the Turn is
// live into labels.
func labelsDuring(run *scenario.Run, labels *[]string) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		*labels = issueLabelsOf(run)
		return nil
	})
}

// completeWalkingSkeleton binds the Issue to Workflow x, whose development
// Turn opens the Change Proposal and completes Attempt 1, and returns the
// Issue's labels while the Turn ran and after the Attempt completed.
func completeWalkingSkeleton(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) (during, completed []string) {
	t.Helper()
	scriptProposal(run, labelsDuring(run, &during))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
	}
	return during, issueLabelsOf(run)
}

// rebound returns labels with the binding label of Workflow x replaced by
// to's, sorted.
func rebound(labels []string, to string) []string {
	replaced := slices.Clone(labels)
	for index, label := range replaced {
		if label == bindingLabelX {
			replaced[index] = to
		}
	}
	slices.Sort(replaced)
	return replaced
}

// run-on-completed-starts-new-attempt (Q12, Q28, Mariusz 2026-12-10): the
// maintainer changes Workflow x on the default branch after Attempt 1
// completed and adds omnigrex:run. Attempt 2 starts at development, the
// Stage of workflow.started, in the developer Participant, with a fresh
// budget (development's budget of one activation per Attempt is spent in
// Attempt 1) and the snapshot of the changed Definition. omnigrex:run is
// consumed by the Developer App; while Attempt 2 runs, the Issue shows the
// projection of a running Attempt as Attempt 1 did, and after it completes,
// the projection of a COMPLETED Attempt again.
func TestRunOnCompletedStartsNewAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		duringFirst, completed := completeWalkingSkeleton(t, run, maintainer, issue, read)
		changed := strings.Replace(walkingSkeleton, "Implement the Issue and open one Change Proposal.", "Improve the greeting on the open Change Proposal.", 1)
		commit := run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": changed})

		var duringSecond []string
		scriptPublication(run, "Improved the greeting.", labelsDuring(run, &duringSecond))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 {
			t.Fatalf("Attempts = %+v, want Attempt 2 started by omnigrex:run on the COMPLETED Attempt 1", item.Attempts)
		}
		first, second := item.Attempts[0], item.Attempts[1]
		if first.State != repository.AttemptCompleted || second.State != repository.AttemptCompleted {
			t.Errorf("Attempt states = (%s, %s), want both COMPLETED", first.State, second.State)
		}
		if second.SourceCommit != commit || second.Definition == first.Definition {
			t.Errorf("Attempt 2 snapshot = (%s, %s), want the changed Definition of %s, not Attempt 1's %s", second.Definition, second.SourceCommit, commit, first.Definition)
		}
		if len(second.Activations) != 1 {
			t.Fatalf("Attempt 2 activations = %+v, want one", second.Activations)
		}
		if activation := second.Activations[0]; activation.Stage != "development" || activation.Trigger != "workflow.started" || activation.Participant != first.Activations[0].Participant {
			t.Errorf("Attempt 2 activation = %+v, want development by workflow.started in Attempt 1's Participant %s", activation, first.Activations[0].Participant)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development"}) {
			t.Errorf("admitted Stages = %q, want development once per Attempt", stages)
		}
		if removals := resumeRemovals(run); removals != 1 {
			t.Errorf("Developer App removals of omnigrex:run = %d, want it consumed once", removals)
		}
		if !slices.Equal(duringSecond, duringFirst) {
			t.Errorf("Issue labels while Attempt 2 ran = %q, want the running projection %q of Attempt 1, without omnigrex:run or the COMPLETED projection", duringSecond, duringFirst)
		}
		if labels := issueLabelsOf(run); !slices.Equal(labels, completed) {
			t.Errorf("Issue labels = %q, want the COMPLETED projection %q again", labels, completed)
		}
	})
}

// run-on-completed-by-read-only-actor-ignored (Q16): a read-only
// collaborator's omnigrex:run on a COMPLETED Work Item has no effect at all
// and stays on the Issue.
func TestRunOnCompletedByReadOnlyActorIgnored(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		completeWalkingSkeleton(t, run, maintainer, issue, read)
		reader := run.User("bob", fakegithub.Read)

		wantNothingMoreFrom(t, run, read, "a read-only omnigrex:run on a COMPLETED Work Item", func() { run.AddLabel(reader, issue, legacyStartLabel) })
		if labels := issueLabelsOf(run); !slices.Contains(labels, legacyStartLabel) {
			t.Errorf("Issue labels = %q, want the unauthorized omnigrex:run left alone", labels)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want the one COMPLETED Attempt", item.Attempts)
		}
	})
}

// endWorkflow closes the Issue, which ends the Workflow (Q9, Q12), and
// reopens it; the Work Item is then dormant.
func endWorkflow(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) {
	t.Helper()
	closeAndReopen(run, maintainer, issue)
	if item := mustRead(t, read); !item.Dormant {
		t.Fatalf("Work Item = %+v, want it dormant after the reopening", item)
	}
}

// rebind-after-reopen (Q9, Q12, Q22, Mariusz 2026-12-10): Workflow x
// completed Attempt 1, and the maintainer closed and reopened the Issue,
// which ended Workflow x.
//
// To the same Workflow: the maintainer adds the binding label of x again,
// which starts Attempt 2 at development, by workflow.started, in Attempt
// 1's Participant; it completes with the COMPLETED projection of Attempt 1.
//
// To a different Workflow: the maintainer adds the binding label of y while
// x's is still on the Issue. The Work Item is bound to y; Attempt 2 runs y's
// snapshot at development, by workflow.started, in a new developer
// Participant of Workflow y (decision 0082), and completes. The Developer
// App removes x's binding label; while y runs, and after it completes, the
// Issue shows what it showed for x then, with y's binding label instead of
// x's, so none of the labels x projected stays. Nothing is rejected.
func TestRebindAfterReopen(t *testing.T) {
	t.Parallel()
	t.Run("same Workflow", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
			_, completed := completeWalkingSkeleton(t, run, maintainer, issue, read)
			endWorkflow(t, run, maintainer, issue, read)

			scriptPublication(run, "Reworked the greeting.")
			run.RemoveLabel(maintainer, issue, bindingLabelX)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)

			item := mustRead(t, read)
			if item.Workflow != "x" || item.Dormant || item.Closed {
				t.Errorf("Work Item (Workflow, Dormant, Closed) = (%s, %t, %t), want it bound to x and open", item.Workflow, item.Dormant, item.Closed)
			}
			if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
				t.Fatalf("Attempts = %+v, want Attempt 2 COMPLETED after the rebinding", item.Attempts)
			}
			again := item.Attempts[1].Activations
			if len(again) != 1 || again[0].Stage != "development" || again[0].Trigger != "workflow.started" || again[0].Participant != item.Attempts[0].Activations[0].Participant {
				t.Errorf("Attempt 2 activations = %+v, want one development activation by workflow.started in Attempt 1's Participant", again)
			}
			if labels := issueLabelsOf(run); !slices.Equal(labels, completed) {
				t.Errorf("Issue labels = %q, want the COMPLETED projection %q", labels, completed)
			}
		})
	})
	t.Run("different Workflow", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, map[string]string{
				".omnigrex/workflows/x.yaml": walkingSkeleton,
				".omnigrex/workflows/y.yaml": v11Review,
			})
			duringX, completedX := completeWalkingSkeleton(t, run, maintainer, issue, read)
			endWorkflow(t, run, maintainer, issue, read)
			reports := len(developerComments(t, run, ""))

			var duringY []string
			run.Script(baseline.Developer, labelsDuring(run, &duringY), scriptedagent.Finish("nothing_to_change", "The greeting reads well."))
			run.AddLabel(maintainer, issue, bindingLabelY)
			run.Step()
			settle(run)

			item := mustRead(t, read)
			if item.Workflow != "y" || item.Dormant || item.Closed {
				t.Fatalf("Work Item (Workflow, Dormant, Closed) = (%s, %t, %t), want it bound to y and open", item.Workflow, item.Dormant, item.Closed)
			}
			if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted || item.Attempts[1].Definition == item.Attempts[0].Definition {
				t.Fatalf("Attempts = %+v, want Attempt 2 of Workflow y's snapshot COMPLETED", item.Attempts)
			}
			xDeveloper := item.Attempts[0].Activations[0].Participant
			again := item.Attempts[1].Activations
			if len(again) != 1 || again[0].Stage != "development" || again[0].Trigger != "workflow.started" || again[0].Outcome != "nothing_to_change" {
				t.Fatalf("Attempt 2 activations = %+v, want y's development by workflow.started, done", again)
			}
			if again[0].Participant == xDeveloper {
				t.Errorf("y's development runs Participant %s, Workflow x's; want a Participant of Workflow y (decision 0082)", xDeveloper)
			}
			if index := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == again[0].Participant }); index < 0 || item.Participants[index].Profile != baseline.Developer {
				t.Errorf("Participants = %+v, want y's development Participant %s of the developer Agent Profile", item.Participants, again[0].Participant)
			}
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development"}) {
				t.Errorf("admitted Stages = %q, want x's and y's development", stages)
			}
			removed := slices.ContainsFunc(run.Effects().Mutations, func(mutation fakegithub.Mutation) bool {
				return mutation.Actor == developerBot && mutation.Method == http.MethodDelete && strings.HasSuffix(mutation.Path, "/labels/"+bindingLabelX)
			})
			if !removed {
				t.Errorf("Omnigrex mutations = %q, want the Developer App to remove %s", omnigrexMutations(run.Effects()), bindingLabelX)
			}
			if want := rebound(duringX, bindingLabelY); !slices.Equal(duringY, want) {
				t.Errorf("Issue labels while y ran = %q, want %q: x's running projection with y's binding label", duringY, want)
			}
			if want := rebound(completedX, bindingLabelY); !slices.Equal(issueLabelsOf(run), want) {
				t.Errorf("Issue labels = %q, want %q: x's COMPLETED projection with y's binding label", issueLabelsOf(run), want)
			}
			if got := len(developerComments(t, run, "")); got != reports {
				t.Errorf("Developer App comments grew from %d to %d, want the binding accepted without a report", reports, got)
			}
		})
	})
}
