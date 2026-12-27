package configurabletarget_test

// Regression tests of M7 slice S4 beside its acceptance scenarios
// (m7_s4_test.go; plan docs/plans/m7-dispatcher.md, section 3.6; M7-Q39):
// what the handling Stage's event input carries, and the idempotency of a
// routed human trigger refusal.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The handling Stage's event input names the event, the Stage whose
// budget was used up, and why, as the Human Handoff's detail would have.
func TestExhaustedBudgetRouteGivesTheHandlingStageTheReason(t *testing.T) {
	t.Parallel()
	withEvent := strings.Replace(routedBudgetWorkflow, "decide how the Work Item goes on.\n    inputs: [work_item]\n",
		"decide how the Work Item goes on.\n    inputs: [work_item, event]\n", 1)
	if withEvent == routedBudgetWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, _, bind := routedRun(t, target, withEvent, baseline.OutcomePublished)
		run.Script(baseline.Reviewer, scriptedagent.Finish("settled", rescueSummary))
		bind()
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		want := "- Event development.exhausted from Stage development, because Stage development used up its budget of 1 activations per Attempt: " +
			"the event development.again of Stage development would activate it again.\n"
		if prompts := profilePrompts(run, baseline.Reviewer); len(prompts) != 1 || !strings.Contains(prompts[0], want) {
			t.Errorf("Reviewer prompts = %q, want one with the line %q", prompts, want)
		}
	})
}

// A human trigger whose refusal routed to the handling Stage records its
// occurrence, so a delivery of it that is processed again changes nothing
// more. development's work:again label is refused by its used budget and
// routes to rescue; the removal of that label fails once, so the delivery is
// retried, and GitHub then redelivers it too. rescue runs once, nothing hands
// off, and the label is consumed.
func TestExhaustedBudgetRouteOfAHumanTriggerChangesNothingMoreWhenRetried(t *testing.T) {
	t.Parallel()
	const againLabel = "work:again"
	labeled := strings.Replace(routedBudgetWorkflow, "      - omnigrex_action: again\n        description: Runs again.\n", "      - github_label: "+againLabel+"\n", 1)
	if labeled == routedBudgetWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(labeled))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish("idle", "Added the greeting."))
		run.Script(baseline.Reviewer, scriptedagent.Finish("settled", rescueSummary))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodDelete, Path: "/repos/acme/widgets/issues/1/labels/" + againLabel, Status: http.StatusBadGateway, Times: 1,
		})
		run.AddLabel(maintainer, issue, againLabel)
		for range 4 {
			err := run.StepOthers(t.Context())
			if err == nil {
				break
			}
			if !strings.Contains(err.Error(), "GitHub operation failed") {
				t.Fatal(err)
			}
			run.AdvanceClock(2 * time.Second)
		}
		settle(run)
		deliveries := labelDeliveries(t, run, againLabel)
		if len(deliveries) != 1 {
			t.Fatalf("%s deliveries = %d, want one", againLabel, len(deliveries))
		}
		run.Redeliver(deliveries[0].ID)
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		wantNoHumanHandoff(t, run)
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want one COMPLETED Attempt", described(item.Attempts))
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, againLabel) {
			t.Errorf("Issue labels = %q, want the refused %s consumed by the retry", labels, againLabel)
		}
		if got := countLines(omnigrexMutations(run.Effects()), labelAddition(developmentLimitLabel)); got != 1 {
			t.Errorf("additions of %s = %d, want one", developmentLimitLabel, got)
		}
	})
}

// A human trigger refused by a used budget whose routed event the handling
// Stage's own used budget refuses hands off for the handling Stage, as
// today, and records the trigger occurrence and the routed event. rescue
// already ran once, started by development's idle outcome, before a
// maintainer's /omnigrex again is refused by development's budget.
func TestExhaustedBudgetRouteOfAHumanTriggerHandsOffForAUsedHandlingStage(t *testing.T) {
	t.Parallel()
	early := strings.Replace(strings.Replace(routedBudgetWorkflow,
		"      idle:\n        kind: change_proposal_published\n",
		"      idle:\n        kind: change_proposal_published\n        actions:\n          - omnigrex_event: rescue.early\n", 1),
		"      - omnigrex_event: development.exhausted\n    outcomes:\n      settled:\n        kind: done\n        ends_attempt: true\n",
		"      - omnigrex_event: development.exhausted\n      - omnigrex_event: rescue.early\n    outcomes:\n      settled:\n        kind: done\n        ends_attempt: true\n      looked:\n        kind: done\n", 1)
	if !strings.Contains(early, "rescue.early\n    outcomes") || !strings.Contains(early, "actions:\n          - omnigrex_event: rescue.early") {
		t.Fatal("the fixture does not start rescue early")
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(early))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish("idle", "Added the greeting."))
		run.Script(baseline.Reviewer, scriptedagent.Finish("looked", "The greeting looks fine so far."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.Comment(maintainer, issue, "/omnigrex again")
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		wantOneHumanHandoff(t, run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "rescue" || attempt.Handoff.Event == "" || attempt.Handoff.Occurrence == "" {
			t.Errorf("Handoff = %+v, want it to name rescue, the routed event, and the refused occurrence", attempt.Handoff)
		}
		labels := sortedLabels([]string{bindingLabelX, humanHandoffLabel, developmentLimitLabel})
		if got := issueLabelsOf(run); !slices.Equal(sortedLabels(got), labels) {
			t.Errorf("Issue labels = %q, want %q", got, labels)
		}
	})
}
