package configurabletarget_test

// V9 fix round 2 (orchestrator decisions of 2026-12-12, from the round 2
// correctness review): a resume never restarts a Stage without a required
// input it can be given, and never launches a Turn without one.
//
//   - A Human Handoff caused by a human trigger that its budget refused
//     interrupts the refused request: omnigrex:run restarts the refused
//     Stage with that request's own trigger input (Q11, "its original
//     inputs").
//   - A required input that a resume still cannot supply, such as after the
//     Definition changed the Stage to require the command's text, fails the
//     submission before any Runtime Process launches: the Work Item stays in
//     Human Handoff, whose detail names the input, and a reactivating
//     trigger that supplies it restarts the Stage.
//
// The tests pin what a maintainer and the agent observe: the prompt, the
// Turns admitted, the Runtime Process launches, and the Work Item's
// Attempts; never how the refused request's input is stored.

import (
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// v9Idle is a development Stage whose publication leaves its Attempt active
// with nothing to run, with stages appended: Stages that human triggers
// activate, each with the default budget of one activation per Attempt.
func v9Idle(stages string) string {
	return "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
` + stages
}

// v9RefusedNotes takes the command's text in notes, and not the issue
// input, whose inlined comments would hold every command's text.
var v9RefusedNotes = v9Idle(`  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [comment]
    triggers:
      - omnigrex_action: notes
        description: Runs notes.
    outcomes:
      published:
        kind: change_proposal_published
`)

// v9RefusedFix takes the triggering review in human_fix.
var v9RefusedFix = v9Idle(`  human_fix:
    profile: developer
    instructions: Address the changes a maintainer requested.
    inputs: [change_proposal, review]
    triggers:
      - github_pull_request_review: changes_requested
    outcomes:
      published:
        kind: change_proposal_published
`)

// A human trigger that its budget refuses while no activation runs hands
// the Work Item off; omnigrex:run restarts the refused Stage, and its Turn
// receives the refused trigger's own input, attributed to its author, not
// the input of the activation that spent the budget.
func TestAResumeAfterARefusedTriggerReceivesTheRefusedTriggersInput(t *testing.T) {
	t.Parallel()
	const (
		firstNote    = "Mention the greeting in the changelog."
		refusedNote  = "Also mention the README in the notes."
		firstReview  = "Please use English."
		refusedFixes = "Please end the file with a newline."
	)
	for name, tc := range map[string]struct {
		definition, stage string
		// trigger activates the Stage with text.
		trigger func(run *scenario.Run, maintainer fakegithub.User, issue int, text string)
		first   string
		refused string
	}{
		"a command": {
			definition: v9RefusedNotes, stage: "notes", first: firstNote, refused: refusedNote,
			trigger: func(run *scenario.Run, maintainer fakegithub.User, issue int, text string) {
				run.Comment(maintainer, issue, "/omnigrex notes\n"+text)
			},
		},
		"a review": {
			definition: v9RefusedFix, stage: "human_fix", first: firstReview, refused: refusedFixes,
			trigger: func(run *scenario.Run, maintainer fakegithub.User, _ int, text string) {
				run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, text)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, tc.definition)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)

				scriptPublication(run, "Addressed the first request.")
				tc.trigger(run, maintainer, issue, tc.first)
				run.Step()
				settle(run)
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", tc.stage}) {
					t.Fatalf("admitted Stages = %q, want development and %s, which spends its budget", stages, tc.stage)
				}
				tc.trigger(run, maintainer, issue, tc.refused)
				run.Step()
				settle(run)
				attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
				if attempt.Handoff.Stage != tc.stage || len(activationsOf(attempt, tc.stage)) != 1 {
					t.Fatalf("Attempt %+v, want its Handoff to name the refused %s", attempt, tc.stage)
				}

				scriptPublication(run, "Addressed the refused request.")
				run.AddLabel(maintainer, issue, legacyStartLabel)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				if len(item.Attempts) != 2 || len(item.Attempts[1].Activations) == 0 || item.Attempts[1].Activations[0].Stage != tc.stage {
					t.Fatalf("Attempts = %s, want Attempt 2 restarting the refused %s", described(item.Attempts), tc.stage)
				}
				prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 2, "Developer")
				wantAttributed(t, "the refused trigger's input", prompt, tc.refused, baseline.Maintainer)
				wantAbsent(t, "the input of the activation that spent the budget", prompt, tc.first)
			})
		})
	}
}

// v9LabelFix is a fix Stage that a label activates, which may declare
// itself blocked.
var v9LabelFix = v9Idle(`  fix:
    profile: developer
    instructions: Fix what the maintainer asks for.
    inputs: [work_item]
    triggers:
      - github_label: work:fix
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
`)

// v9CommandFix is v9LabelFix after the maintainer changed fix to take the
// text of a reactivating fix command.
var v9CommandFix = v9Idle(`  fix:
    profile: developer
    instructions: Fix what the maintainer asks for.
    inputs: [work_item, comment]
    triggers:
      - omnigrex_action: fix
        description: Runs fix.
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
`)

// After the Human Handoff, the default branch's Definition changes the
// interrupted Stage to require the text of a command, which the resume
// cannot supply: omnigrex:run admits no Turn and launches no Runtime
// Process, the Work Item ends in Human Handoff with a detail that names the
// comment input, and a reactivating fix command then restarts the Stage
// with its text.
func TestAResumeWithoutARequiredInputLaunchesNothing(t *testing.T) {
	t.Parallel()
	const fixText = "Use a shorter greeting."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v9LabelFix)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		run.AddLabel(maintainer, issue, "work:fix")
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), handoffBlocked)

		run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": v9CommandFix})
		run.Step()
		admitted, launches, turns := len(run.Effects().Admissions), run.RuntimeLaunches(), len(run.AgentTurns())
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		if got := len(run.Effects().Admissions); got != admitted {
			t.Errorf("admissions grew from %d to %d on omnigrex:run, want no Turn without its required comment input", admitted, got)
		}
		if got := run.RuntimeLaunches(); got != launches {
			t.Errorf("Runtime Process launches grew from %d to %d on omnigrex:run, want none", launches, got)
		}
		if got := len(run.AgentTurns()); got != turns {
			t.Errorf("agent Turns grew from %d to %d on omnigrex:run, want none", turns, got)
		}
		item := mustRead(t, read)
		last := item.Attempts[len(item.Attempts)-1]
		if last.State != repository.AttemptHumanHandoff || last.Handoff == nil || !strings.Contains(last.Handoff.Detail, "comment") {
			t.Fatalf("Attempts = %s, want the Work Item in Human Handoff with a detail that names the comment input", described(item.Attempts))
		}

		scriptPublication(run, "Shortened the greeting.")
		run.Comment(maintainer, issue, "/omnigrex fix\n"+fixText)
		run.Step()
		settle(run)
		item = mustRead(t, read)
		last = item.Attempts[len(item.Attempts)-1]
		if last.State != repository.AttemptCompleted || len(last.Activations) == 0 || last.Activations[0].Stage != "fix" {
			t.Fatalf("Attempts = %s, want a new Attempt restarting fix by the command and COMPLETED", described(item.Attempts))
		}
		prompts := profilePrompts(run, baseline.Developer)
		wantAttributed(t, "the fix command's text", onlyPrompt(t, prompts, len(prompts)-1, "Developer"), fixText, baseline.Maintainer)
	})
}
