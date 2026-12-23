package configurabletarget_test

// M6 slice P3 (M6 plan section 3.5, M6-Q17, decision 0095): a generic idle
// state. An Attempt is idle while it is ACTIVE and no activation is active
// or queued, such as after an outcome that neither emits an event nor ends
// the Attempt. idle is a presentation of ACTIVE, not a new Attempt state.
// The Definition declares its indicator in the top-level states member, as
// it does completed, human_handoff, and waiting_for_input (decision 0089);
// the provider projects it level-based like every indicator, and it is
// distinct from every other state's indicator and every Stage status.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	idleIndicator         = "work:idle"
	implementingIndicator = "work:implementing"
	// outcomeDone is investigation's outcome that neither emits an event
	// nor ends the Attempt.
	outcomeDone = "done"
	// implementCommand starts the implement Stage of idleWorkflow.
	implementCommand = "/omnigrex implement"

	// idleWorkflow declares every state's indicator, idle included. Its
	// investigation Stage starts the Attempt and may declare done, which
	// neither emits an event nor ends the Attempt, so the Attempt stays
	// ACTIVE with nothing running or queued: idle. A maintainer's
	// /omnigrex implement starts implement, whose publication ends the
	// Attempt.
	idleWorkflow = `version: 1
states:
  completed: {github_label: work:done}
  human_handoff: {github_label: work:stuck}
  waiting_for_input: {github_label: work:asking}
  idle: {github_label: work:idle}
stages:
  investigation:
    profile: developer
    instructions: Investigate the Issue and report what you found.
    inputs: [work_item]
    status: {github_label: work:building}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      done:
        kind: done
      needs_input:
        kind: needs_human_input
  implement:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: work:implementing}
    triggers:
      - omnigrex_action: implement
        description: Runs implement.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`
)

// idleRun starts a readable Run of idleWorkflow.
func idleRun(t *testing.T, target readableTarget) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	return v5Run(t, target, idleWorkflow)
}

// becomeIdle binds the Issue and lets investigation declare done, and
// returns the Issue's labels while investigation ran. The Attempt is then
// ACTIVE with no activation active or queued.
func becomeIdle(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) []string {
	t.Helper()
	var running []string
	run.Script(baseline.Developer,
		scriptedagent.Hook(func(context.Context) error {
			running = issueLabelsOf(run)
			return nil
		}),
		scriptedagent.Finish(outcomeDone, "The greeting belongs in CONTRIBUTING.md."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	wantInvestigationStarted(t, run)
	wantIdleAttempt(t, mustRead(t, read))
	return running
}

// wantInvestigationStarted fails the test at once unless the binding started
// investigation: idleWorkflow, which declares states.idle, loads.
func wantInvestigationStarted(t *testing.T, run *scenario.Run) {
	t.Helper()
	if stages := admittedStages(run); len(stages) == 0 || stages[0] != "investigation" {
		t.Fatalf("admitted Stages = %q, want the binding to start investigation; Developer App comments: %q", stages, developerComments(t, run, ""))
	}
}

// wantIdleAttempt checks that the Work Item's one Attempt is ACTIVE with no
// activation active or queued: idle is a presentation of ACTIVE, not an
// Attempt state of its own.
func wantIdleAttempt(t *testing.T, item repository.WorkItem) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
		t.Fatalf("Attempts = %+v, want one ACTIVE Attempt", item.Attempts)
	}
	for _, activation := range item.Attempts[0].Activations {
		if activation.State != repository.ActivationEnded {
			t.Fatalf("activations = %+v, want every one ENDED, nothing active or queued", item.Attempts[0].Activations)
		}
	}
}

// wantNeverIdle fails when an Omnigrex App ever added the idle indicator.
func wantNeverIdle(t *testing.T, run *scenario.Run, what string) {
	t.Helper()
	if additions := countLines(omnigrexMutations(run.Effects()), addition(idleIndicator)); additions != 0 {
		t.Errorf("%s: Omnigrex App additions of %s = %d, want none:\n  %s", what, idleIndicator, additions, strings.Join(omnigrexMutations(run.Effects()), "\n  "))
	}
}

// idle-indicator-after-outcome-without-successor (M6-Q17): an outcome that
// neither emits an event nor ends the Attempt leaves it ACTIVE with nothing
// running or queued, and the Issue shows the idle indicator the Definition
// declares, in place of the ended Stage's status. No other state's
// indicator shows.
func TestIdleIndicatorAfterOutcomeWithoutSuccessor(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := idleRun(t, target)
		running := becomeIdle(t, run, maintainer, issue, read)
		wantLabels(t, "while investigation runs", running, bindingLabelX, buildingIndicator)
		wantLabels(t, "once investigation declared done without a successor", issueLabelsOf(run), bindingLabelX, idleIndicator)
		if additions := countLines(omnigrexMutations(run.Effects()), addition(idleIndicator)); additions != 1 {
			t.Errorf("Omnigrex App additions of %s = %d, want one", idleIndicator, additions)
		}
		wantNoFormerDefaults(t, run)
	})
}

// idle-indicator-restored-after-removal (M6-Q17, decision 0089): the idle
// indicator is level-based like every shown indicator, so a maintainer who
// removes it while the Attempt is idle sees Omnigrex restore it. The
// removal starts nothing and the Attempt stays idle.
func TestIdleIndicatorRestoredAfterRemoval(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := idleRun(t, target)
		becomeIdle(t, run, maintainer, issue, read)
		admissions := len(run.Effects().Admissions)

		run.RemoveLabel(maintainer, issue, idleIndicator)
		run.Step()
		settle(run)

		wantLabels(t, "after a maintainer removed the idle indicator", issueLabelsOf(run), bindingLabelX, idleIndicator)
		if additions := countLines(omnigrexMutations(run.Effects()), addition(idleIndicator)); additions != 2 {
			t.Errorf("Omnigrex App additions of %s = %d, want two: the projection and its restoration", idleIndicator, additions)
		}
		if got := len(run.Effects().Admissions); got != admissions {
			t.Errorf("admissions grew from %d to %d, want no Turn for the removal", admissions, got)
		}
		wantIdleAttempt(t, mustRead(t, read))
	})
}

// idle-indicator-cleared-when-stage-starts (M6-Q17): a human trigger that
// starts a Stage of the idle Attempt ends idle, so the Issue shows the
// Stage's status and no longer the idle indicator while it runs; once the
// Stage completes the Attempt, the Issue shows the completed indicator
// only.
func TestIdleIndicatorClearedWhenStageStarts(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := idleRun(t, target)
		becomeIdle(t, run, maintainer, issue, read)
		wantLabels(t, "while idle", issueLabelsOf(run), bindingLabelX, idleIndicator)

		var implementing []string
		run.Script(baseline.Developer,
			scriptedagent.Hook(func(context.Context) error {
				implementing = issueLabelsOf(run)
				return nil
			}),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.Comment(maintainer, issue, implementCommand)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"investigation", "implement"}) {
			t.Fatalf("admitted Stages = %q, want investigation and then implement on the command", stages)
		}
		wantLabels(t, "while implement runs", implementing, bindingLabelX, implementingIndicator)
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the one Attempt COMPLETED", item.Attempts)
		}
		wantLabels(t, "once COMPLETED", issueLabelsOf(run), bindingLabelX, doneIndicator)
		if removals := countLines(omnigrexMutations(run.Effects()), removal(idleIndicator)); removals != 1 {
			t.Errorf("Omnigrex App removals of %s = %d, want one, when implement started", idleIndicator, removals)
		}
	})
}

// idle-not-shown-while-waiting-for-input (M6-Q17, added by the P3 ATDD
// step): a Work Item that waits for a human answer is not idle, since its
// activation stays active; the Issue shows the waiting indicator and the
// Stage's status. Once the answered activation declares done without a
// successor, the Attempt is idle.
func TestIdleNotShownWhileWaitingForInput(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := idleRun(t, target)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantInvestigationStarted(t, run)
		if item := mustRead(t, read); len(item.Waits) != 1 || !item.Waits[0].Open() {
			t.Fatalf("Waits = %+v, want investigation waiting for an answer", item.Waits)
		}
		wantLabels(t, "while investigation waits", issueLabelsOf(run), bindingLabelX, buildingIndicator, askingIndicator)
		wantNeverIdle(t, run, "while investigation waits")

		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.Finish(outcomeDone, "The greeting is English and belongs in CONTRIBUTING.md."))
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)
		wantIdleAttempt(t, mustRead(t, read))
		wantLabels(t, "once the answered investigation declared done", issueLabelsOf(run), bindingLabelX, idleIndicator)
	})
}

// idle-not-shown-with-a-queued-activation (M6-Q17, added by the P3 ATDD
// step): an Attempt with a queued activation is not idle. A maintainer's
// command while investigation runs queues implement behind it; when
// investigation declares done, implement starts, and the idle indicator is
// never shown, before, between, or after.
func TestIdleNotShownWithAQueuedActivation(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := idleRun(t, target)
		var queued repository.WorkItem
		var queuedLabels, implementing []string
		run.Script(baseline.Developer,
			meanwhile(run, func() { run.Comment(maintainer, issue, implementCommand) }),
			scriptedagent.Hook(func(ctx context.Context) error {
				item, err := read(ctx)
				queued, queuedLabels = item, issueLabelsOf(run)
				return err
			}),
			scriptedagent.Finish(outcomeDone, "The greeting belongs in CONTRIBUTING.md."))
		run.Script(baseline.Developer,
			scriptedagent.Hook(func(context.Context) error {
				implementing = issueLabelsOf(run)
				return nil
			}),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantInvestigationStarted(t, run)

		if len(queued.Attempts) != 1 {
			t.Fatalf("Attempts while investigation ran = %+v, want one", queued.Attempts)
		}
		if activations := queued.Attempts[0].Activations; len(activations) != 2 || activations[1].Stage != "implement" || activations[1].State != repository.ActivationPending {
			t.Fatalf("activations while investigation ran = %+v, want implement queued behind investigation", activations)
		}
		wantLabels(t, "while implement is queued behind investigation", queuedLabels, bindingLabelX, buildingIndicator)
		wantLabels(t, "while implement runs", implementing, bindingLabelX, implementingIndicator)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"investigation", "implement"}) {
			t.Errorf("admitted Stages = %q, want investigation and then the queued implement", stages)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the one Attempt COMPLETED", item.Attempts)
		}
		wantLabels(t, "once COMPLETED", issueLabelsOf(run), bindingLabelX, doneIndicator)
		wantNeverIdle(t, run, "with implement queued when investigation ended")
	})
}

// idle-indicator-shared-with-status-rejected (M6-Q17, decisions 0083 and
// 0089): the idle indicator belongs to the idle state only. A Definition
// whose idle indicator is a Stage status or another state's indicator, in
// any case, or names a label that Omnigrex owns, is invalid; so is one
// whose label action or github_label trigger names the idle indicator,
// since state indicators are level-based and never edge-based. Its binding
// starts nothing, and the report names the label.
func TestIdleIndicatorSharedWithStatusRejected(t *testing.T) {
	t.Parallel()
	withIdle := func(states, definition string) string {
		return withStates(definition, "states:\n"+states)
	}
	withStatus := func(label string) string {
		return strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: "+label+"}\n", 1)
	}
	for name, tc := range map[string]struct{ definition, label string }{
		"idle sharing a Stage status": {
			withIdle("  idle: {github_label: Work:Busy}\n", withStatus("work:busy")),
			"Work:Busy",
		},
		"a Stage status sharing the idle indicator": {
			withIdle("  idle: {github_label: work:idle}\n", withStatus("WORK:IDLE")),
			"WORK:IDLE",
		},
		"idle sharing the completed indicator": {
			withIdle("  completed: {github_label: work:done}\n  idle: {github_label: Work:Done}\n", walkingSkeleton),
			"Work:Done",
		},
		"idle sharing the human_handoff indicator": {
			withIdle("  human_handoff: {github_label: work:stuck}\n  idle: {github_label: WORK:STUCK}\n", walkingSkeleton),
			"WORK:STUCK",
		},
		"idle sharing the waiting_for_input indicator": {
			withIdle("  waiting_for_input: {github_label: work:asking}\n  idle: {github_label: Work:Asking}\n", walkingSkeleton),
			"Work:Asking",
		},
		"a binding label as the idle indicator": {
			withIdle("  idle: {github_label: omnigrex:workflow:idle}\n", walkingSkeleton),
			"omnigrex:workflow:idle",
		},
		"a label action naming the idle indicator": {
			withIdle("  idle: {github_label: work:idle}\n", walkingSkeleton+"        actions:\n          - github_label_add: Work:Idle\n"),
			"Work:Idle",
		},
		"a trigger label naming the idle indicator": {
			withIdle("  idle: {github_label: work:idle}\n", strings.Replace(walkingSkeleton, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - github_label: WORK:IDLE\n", 1)),
			"WORK:IDLE",
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(tc.definition))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 0 {
					t.Errorf("admissions = %+v, want none", admissions)
				}
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
				body := developerComment(t, run, ".omnigrex/workflows/x.yaml")
				if !strings.Contains(body, tc.label) {
					t.Errorf("rejection report %q does not name the label %s", body, tc.label)
				}
			})
		})
	}
}
