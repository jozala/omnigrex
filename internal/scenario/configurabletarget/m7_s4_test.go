package configurabletarget_test

// M7 slice S4 (plan docs/plans/m7-dispatcher.md, section 3.6 and the end of
// section 3.5; M7-Q39): a Stage's on_limit_exhausted may emit an
// omnigrex_event within its Work Item. When it does, no Human Handoff
// happens and the event activates its subscribing Stage, the handling
// Stage. A Stage's on_limit_exhausted routes at most once per Attempt, so a
// second exhaustion of the same Stage hands off as today, and the handling
// Stage's own exhaustion hands off as today. on_limit_exhausted without such
// an event behaves as today. The scenarios run on every readable target
// (memory, and postgres in the integration tier) and are written from the
// plan before the implementation.
//
// Scenarios:
//
//   - exhausted-budget-routes-to-stage: development's budget of one is used
//     up when its own published outcome asks for it again; its
//     on_limit_exhausted adds a label and emits development.exhausted, which
//     starts the rescue Stage, whose done outcome ends the Attempt. The same
//     routing follows the refusal of a human trigger; a second exhaustion of
//     development in the Attempt hands off; and without an event the hook
//     hands off as today (a guard).
//   - handler-exhaustion-hands-off: the rescue Stage's own budget is used up
//     when its outcome asks for it again: the Work Item moves to Human
//     Handoff for rescue's exhaustion, as today.
//
// Readings of the plan these scenarios take:
//
//   - The routing replaces only the Human Handoff: the hook's other actions
//     still run in order, so the label of on_limit_exhausted is added.
//   - The handling Stage here is an agent Stage of another Agent Profile
//     with a done outcome and only the work_item input. A non-agent handling
//     Stage has no scenario in S4: the only non-agent kind today,
//     github_checks, needs a Change Proposal head on every trigger, which no
//     hook's event carries (repository-configuration.md, CI gate). The
//     case waits for a non-agent kind that a hook's event can activate,
//     such as those of S5 and S7.

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	developmentLimitLabel = "work:development-limit"
	rescueLimitLabel      = "work:rescue-limit"
	rescueSummary         = "The development budget is used up; the published Change Proposal is good enough."
)

// routedDevelopment is the start of a Workflow whose development Stage, of
// the default budget of one activation per Attempt, asks for itself again
// when it publishes, or when a maintainer posts /omnigrex again; its idle
// outcome asks for nothing. Its on_limit_exhausted adds a label and emits
// development.exhausted. The Workflow's on_handoff comments. A rescue Stage
// that subscribes to development.exhausted completes it.
const routedDevelopment = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: development.again
      - omnigrex_action: again
        description: Runs again.
    on_limit_exhausted:
      - github_label_add: work:development-limit
      - omnigrex_event: development.exhausted
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: development.again
      idle:
        kind: change_proposal_published
`

// routedBudgetWorkflow completes routedDevelopment with rescue on the
// Reviewer Profile, the handling Stage of development.exhausted, of the
// default budget of one: its settled outcome ends the Attempt.
const routedBudgetWorkflow = routedDevelopment + `  rescue:
    profile: reviewer
    instructions: The development budget is used up; decide how the Work Item goes on.
    inputs: [work_item]
    triggers:
      - omnigrex_event: development.exhausted
    outcomes:
      settled:
        kind: done
        ends_attempt: true
`

// retryDevelopmentWorkflow's rescue has a budget of two, which would admit
// it again, and its retry outcome asks for development again.
const retryDevelopmentWorkflow = routedDevelopment + `  rescue:
    profile: reviewer
    instructions: The development budget is used up; decide how the Work Item goes on.
    inputs: [work_item]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: development.exhausted
    outcomes:
      settled:
        kind: done
        ends_attempt: true
      retry:
        kind: done
        actions:
          - omnigrex_event: development.again
`

// retryRescueWorkflow's rescue, of the default budget of one, asks for
// itself again with its retry outcome, and its own on_limit_exhausted only
// adds a label.
const retryRescueWorkflow = routedDevelopment + `  rescue:
    profile: reviewer
    instructions: The development budget is used up; decide how the Work Item goes on.
    inputs: [work_item]
    triggers:
      - omnigrex_event: development.exhausted
      - omnigrex_event: rescue.again
    on_limit_exhausted:
      - github_label_add: work:rescue-limit
    outcomes:
      settled:
        kind: done
        ends_attempt: true
      retry:
        kind: done
        actions:
          - omnigrex_event: rescue.again
`

// routedRun starts a Run of definition on target, with the
// Developer scripted to open a Change Proposal and declare outcome, and
// returns the function that binds the Issue.
func routedRun(t *testing.T, target readableTarget, definition, outcome string) (*scenario.Run, workItemReader, func()) {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, workflowFile(definition))
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(outcome, "Added the greeting."))
	return run, read, func() { run.AddLabel(maintainer, issue, bindingLabelX) }
}

// wantStagesAdmitted checks the Stages whose Turns were admitted, in order,
// naming first whether the Definition was accepted at all.
func wantStagesAdmitted(t *testing.T, run *scenario.Run, want ...string) {
	t.Helper()
	stages := admittedStages(run)
	if len(stages) == 0 {
		t.Errorf("no Turn admitted, want the Definition accepted, so that development runs, and then %q", want)
		return
	}
	if !slices.Equal(stages, want) {
		t.Errorf("admitted Stages = %q, want %q", stages, want)
	}
}

// wantNoHumanHandoff checks that the Work Item never showed Human Handoff:
// the Developer App never added its label and on_handoff never commented.
func wantNoHumanHandoff(t *testing.T, run *scenario.Run) {
	t.Helper()
	if got := countLines(omnigrexMutations(run.Effects()), labelAddition(humanHandoffLabel)); got != 0 {
		t.Errorf("Human Handoff label additions = %d, want none: the routed exhaustion hands nothing off", got)
	}
	if bodies := developerComments(t, run, handoffComment); len(bodies) != 0 {
		t.Errorf("on_handoff comments = %q, want none: no Human Handoff happened", bodies)
	}
}

// wantOneHumanHandoff checks that the Work Item showed Human Handoff once:
// one addition of its label and one on_handoff comment.
func wantOneHumanHandoff(t *testing.T, run *scenario.Run) {
	t.Helper()
	if got := countLines(omnigrexMutations(run.Effects()), labelAddition(humanHandoffLabel)); got != 1 {
		t.Errorf("Human Handoff label additions = %d, want one", got)
	}
	if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
		t.Errorf("on_handoff comments = %q, want one", bodies)
	}
}

// exhausted-budget-routes-to-stage: development publishes and asks for
// itself again, which its used budget refuses. Its on_limit_exhausted adds
// its label and emits development.exhausted: no Human Handoff happens, and
// the event starts the rescue Stage, whose settled outcome completes the
// Attempt (M7-Q39, plan section 3.6).
func TestExhaustedBudgetRoutesToStage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read, bind := routedRun(t, target, routedBudgetWorkflow, baseline.OutcomePublished)
		run.Script(baseline.Reviewer, scriptedagent.Finish("settled", rescueSummary))
		bind()
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		wantNoHumanHandoff(t, run)
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
			t.Errorf("Attempts = %s, want one COMPLETED Attempt without a Handoff", described(item.Attempts))
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, completedLabel, developmentLimitLabel}), 0)
	})
}

// exhausted-budget-routes-to-stage, from a human trigger: development
// publishes without asking for itself, so the Attempt goes idle; a
// maintainer's /omnigrex again is refused by development's used budget, and
// its on_limit_exhausted routes to rescue instead of handing off, as it does
// for an event (M7-Q39).
func TestExhaustedBudgetRoutesToStageOnAHumanTriggerRefusal(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(routedBudgetWorkflow))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish("idle", "Added the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Fatalf("admitted Stages before the command = %q, want the Definition accepted and development run once", stages)
		}

		run.Script(baseline.Reviewer, scriptedagent.Finish("settled", rescueSummary))
		run.Comment(maintainer, issue, "/omnigrex again")
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		wantNoHumanHandoff(t, run)
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
			t.Errorf("Attempts = %s, want one COMPLETED Attempt without a Handoff", described(item.Attempts))
		}
		// The maintainer's own command stays on the Issue; Omnigrex adds no report.
		projected := projectedIssue(t, run.Effects())
		if want := sortedLabels([]string{bindingLabelX, completedLabel, developmentLimitLabel}); !slices.Equal(projected.Labels, want) {
			t.Errorf("Issue labels = %q, want %q", projected.Labels, want)
		}
		if want := []fakegithub.ProjectedComment{{Author: baseline.Maintainer, Class: fakegithub.CommentUnmarked}}; !slices.Equal(projected.Comments, want) {
			t.Errorf("Issue comments = %+v, want only the maintainer's command and no Omnigrex report", projected.Comments)
		}
	})
}

// exhausted-budget-routes-to-stage, once per Attempt: rescue, whose budget
// of two would admit it again, asks for development again, which
// development's used budget refuses a second time. development's
// on_limit_exhausted already routed in this Attempt, so this exhaustion
// hands off as today: rescue does not run again, the Work Item moves to
// Human Handoff for development's exhausted limit, and on_handoff comments
// once (M7-Q39, plan section 3.6).
func TestExhaustedBudgetRoutesToStageOncePerAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read, bind := routedRun(t, target, retryDevelopmentWorkflow, baseline.OutcomePublished)
		run.Script(baseline.Reviewer, scriptedagent.Finish("retry", "Try the greeting once more."))
		run.Script(baseline.Reviewer, scriptedagent.Finish("settled", rescueSummary))
		bind()
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		wantOneHumanHandoff(t, run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "development" {
			t.Errorf("Handoff = %+v, want it to name development, whose second exhaustion hands off", attempt.Handoff)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel, developmentLimitLabel}), 2)
	})
}

// on_limit_exhausted without an event behaves as today (guard, plan section
// 3.6): development's hook only adds its label, so its exhaustion moves the
// Work Item to Human Handoff, the hook and on_handoff run once, and no other
// Stage runs.
func TestExhaustedBudgetWithoutAnEventHandsOffAsToday(t *testing.T) {
	t.Parallel()
	withoutEvent := "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: development.again
    on_limit_exhausted:
      - github_label_add: work:development-limit
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: development.again
`
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read, bind := routedRun(t, target, withoutEvent, baseline.OutcomePublished)
		bind()
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development")
		wantOneHumanHandoff(t, run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "development" {
			t.Errorf("Handoff = %+v, want it to name development", attempt.Handoff)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel, developmentLimitLabel}), 2)
	})
}

// handler-exhaustion-hands-off: development's exhaustion routes to rescue,
// whose own budget of one is then used up when its retry asks for rescue
// again. The handling Stage's own exhaustion hands off as today: rescue's
// on_limit_exhausted adds its label, the Work Item moves to Human Handoff
// for rescue's exhausted limit, and on_handoff comments once (M7-Q39, plan
// section 3.6).
func TestHandlerExhaustionHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read, bind := routedRun(t, target, retryRescueWorkflow, baseline.OutcomePublished)
		run.Script(baseline.Reviewer, scriptedagent.Finish("retry", "Look at the greeting once more."))
		run.Script(baseline.Reviewer, scriptedagent.Finish("settled", rescueSummary))
		bind()
		run.Step()
		settle(run)

		wantStagesAdmitted(t, run, "development", "rescue")
		wantOneHumanHandoff(t, run)
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		if attempt.Handoff.Stage != "rescue" {
			t.Errorf("Handoff = %+v, want it to name rescue, the handling Stage whose own budget is used up", attempt.Handoff)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel, developmentLimitLabel, rescueLimitLabel}), 2)
	})
}
