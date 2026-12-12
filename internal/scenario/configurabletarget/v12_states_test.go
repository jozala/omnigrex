package configurabletarget_test

// Phase-two slice V12 (plan section 3.11, Q31, Q32): a Definition declares
// the indicators that present its states, and a state without a declared
// indicator shows nothing. The GitHub settings file .omnigrex/github.yaml,
// which named the COMPLETED and Human Handoff labels, and the defaults it
// fell back to are removed. The scenarios written before V12 keep their
// transcripts by declaring the labels they presented: the former default
// labels (formerDefaultStates), or the legacy labels that the settings file
// named for the baseline scenarios (legacyStates).

import (
	"context"
	"fmt"
	"regexp"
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
	// formerDefaultStates declares the labels that Omnigrex presented by
	// default before V12.
	formerDefaultStates = `states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
`
	// legacyStates declares the legacy coordinator's labels, which the
	// baseline scenarios' settings file named before V12, with the
	// waiting label every scenario presented.
	legacyStates = `states:
  completed: {github_label: omnigrex:pr-ready}
  human_handoff: {github_label: omnigrex:needs-human}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
`
	// settingsFile is the removed GitHub settings file, which a repository
	// may still hold: it is ignored.
	settingsFile = ".omnigrex/github.yaml"
)

// declaredStates matches the top-level states member of a Definition.
var declaredStates = regexp.MustCompile(`(?m)^states:\n(?:  .*\n)*`)

// withStates returns definition with states as its only top-level states
// member, after version.
func withStates(definition, states string) string {
	definition = declaredStates.ReplaceAllString(definition, "")
	if !strings.HasPrefix(definition, "version: 1\n") {
		panic("a Definition fixture that does not start with its version")
	}
	return strings.Replace(definition, "version: 1\n", "version: 1\n"+states, 1)
}

// The V12 scenarios present the states with the repository's own labels,
// so no former default label can stand in for a declared one.
const (
	buildingIndicator  = "work:building"
	reviewingIndicator = "work:reviewing"
	askingIndicator    = "work:asking"
	doneIndicator      = "work:done"
	stuckIndicator     = "work:stuck"

	presentedStates = `states:
  completed: {github_label: work:done}
  human_handoff: {github_label: work:stuck}
  waiting_for_input: {github_label: work:asking}
`
)

// presented returns definition with presentedStates and the development and
// review Stages' status indicators work:building and work:reviewing.
func presented(definition string) string {
	return withStates(strings.NewReplacer(
		"status: {github_label: omnigrex:developing}", "status: {github_label: "+buildingIndicator+"}",
		"status: {github_label: omnigrex:reviewing}", "status: {github_label: "+reviewingIndicator+"}",
	).Replace(definition), presentedStates)
}

// wantLabels compares the Issue's labels with want in any order.
func wantLabels(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("Issue labels %s = %q, want %q", what, got, want)
	}
}

// addition is how omnigrexMutations renders the Omnigrex App's addition of
// label to the Work Item Issue.
func addition(label string) string {
	return fmt.Sprintf("POST /repos/acme/widgets/issues/1/labels labels=%q", label)
}

// wantNoFormerDefaults fails when the Omnigrex Apps ever added a label that
// Omnigrex presented by default before V12.
func wantNoFormerDefaults(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, mutation := range omnigrexMutations(run.Effects()) {
		for _, label := range []string{completedLabel, "omnigrex:human-handoff", "omnigrex:waiting-for-input", developingLabel, reviewingLabel} {
			if mutation == addition(label) {
				t.Errorf("Omnigrex App mutation %s adds the former default %s, which no indicator declares", mutation, label)
			}
		}
	}
}

// waitForAnAnswer runs development until it waits for an answer.
func waitForAnAnswer(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader, hooks ...scriptedagent.Intent) {
	t.Helper()
	run.Script(baseline.Developer, append(slices.Clone(hooks), scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))...)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if item := mustRead(t, read); len(item.Waits) != 1 || !item.Waits[0].Open() {
		t.Fatalf("Waits = %+v, want development waiting for an answer", item.Waits)
	}
}

// answer answers development's question; the continued Turn publishes.
func answer(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
	run.Comment(maintainer, issue, baseline.Answer)
	run.Step()
	settle(run)
}

// state-indicators-projected-from-definition (plan section 3.11, Q31): the
// Issue shows each state with the indicator the Definition declares for it,
// level-based: a Stage's status while its activation is active, waiting for
// input while the wait is open, and COMPLETED or Human Handoff while the
// Attempt is in that state. No former default label appears.
func TestTheDefinitionsIndicatorsPresentTheStates(t *testing.T) {
	t.Parallel()
	t.Run("waiting for input, then COMPLETED", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, presented(v5ClarifyingResume))
			var running []string
			waitForAnAnswer(t, run, maintainer, issue, read, scriptedagent.Hook(func(context.Context) error {
				running = issueLabelsOf(run)
				return nil
			}))
			settle(run)
			wantLabels(t, "while development runs", running, bindingLabelX, buildingIndicator)
			wantLabels(t, "while development waits", issueLabelsOf(run), bindingLabelX, buildingIndicator, askingIndicator)

			answer(run, maintainer, issue)
			if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
				t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
			}
			wantLabels(t, "once COMPLETED", issueLabelsOf(run), bindingLabelX, doneIndicator)
			wantNoFormerDefaults(t, run)
		})
	})
	t.Run("Human Handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, presented(v5ResumeWorkflow))
			handOffDevelopment(t, run, maintainer, issue, read)
			settle(run)
			wantLabels(t, "in Human Handoff", issueLabelsOf(run), bindingLabelX, stuckIndicator)
			wantNoFormerDefaults(t, run)
		})
	})
}

// removed-indicator-restored (plan section 3.11, decision 0069): the
// github_label indicator is self-correcting. A human who removes the
// indicator of a state that lasts sees Omnigrex restore it; the state is
// unchanged.
func TestARemovedIndicatorIsRestored(t *testing.T) {
	t.Parallel()
	t.Run("a Stage status", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, presented(v5ResumeWorkflow))
			var restored []string
			run.Script(baseline.Developer,
				meanwhile(run, func() { run.RemoveLabel(maintainer, issue, buildingIndicator) }),
				scriptedagent.Hook(func(context.Context) error {
					restored = issueLabelsOf(run)
					return nil
				}),
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
				scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			wantLabels(t, "after a human removed the status while development ran", restored, bindingLabelX, buildingIndicator)
			if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
				t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
			}
			wantLabels(t, "once COMPLETED", issueLabelsOf(run), bindingLabelX, doneIndicator)
		})
	})
	t.Run("waiting for input", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, presented(v5ClarifyingResume))
			waitForAnAnswer(t, run, maintainer, issue, read)
			settle(run)
			run.RemoveLabel(maintainer, issue, askingIndicator)
			run.Step()
			settle(run)
			wantLabels(t, "after a human removed the waiting indicator", issueLabelsOf(run), bindingLabelX, buildingIndicator, askingIndicator)
			if item := mustRead(t, read); len(item.Waits) != 1 || !item.Waits[0].Open() {
				t.Errorf("Waits = %+v, want the wait still open", item.Waits)
			}
		})
	})
	t.Run("COMPLETED", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, presented(walkingSkeleton))
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			run.RemoveLabel(maintainer, issue, doneIndicator)
			run.Step()
			settle(run)
			wantLabels(t, "after a human removed the COMPLETED indicator", issueLabelsOf(run), bindingLabelX, doneIndicator)
			if additions := countLines(omnigrexMutations(run.Effects()), addition(doneIndicator)); additions != 2 {
				t.Errorf("Omnigrex App additions of %s = %d, want two: the projection and its restoration", doneIndicator, additions)
			}
			if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
				t.Errorf("Attempts = %+v, want the one COMPLETED Attempt", item.Attempts)
			}
		})
	})
	t.Run("Human Handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, presented(v5ResumeWorkflow))
			handOffDevelopment(t, run, maintainer, issue, read)
			settle(run)
			run.RemoveLabel(maintainer, issue, stuckIndicator)
			run.Step()
			settle(run)
			wantLabels(t, "after a human removed the Human Handoff indicator", issueLabelsOf(run), bindingLabelX, stuckIndicator)
			wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		})
	})
}

// undeclared-indicator-shows-nothing (Q32): a Definition that declares no
// state indicator shows none of its states, and no default stands in; a
// declared Stage status still shows.
func TestAStateWithoutAnIndicatorShowsNothing(t *testing.T) {
	t.Parallel()
	undeclared := func(definition string) string { return withStates(presented(definition), "") }
	t.Run("waiting for input, then COMPLETED", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, undeclared(v5ClarifyingResume))
			waitForAnAnswer(t, run, maintainer, issue, read)
			settle(run)
			wantLabels(t, "while development waits", issueLabelsOf(run), bindingLabelX, buildingIndicator)
			answer(run, maintainer, issue)
			if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
				t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
			}
			wantLabels(t, "once COMPLETED", issueLabelsOf(run), bindingLabelX)
			wantNoFormerDefaults(t, run)
		})
	})
	t.Run("Human Handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, undeclared(v5ResumeWorkflow))
			handOffDevelopment(t, run, maintainer, issue, read)
			settle(run)
			wantLabels(t, "in Human Handoff", issueLabelsOf(run), bindingLabelX)
			wantNoFormerDefaults(t, run)
		})
	})
	t.Run("nothing declared", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(withStates(walkingSkeleton, "")))
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			wantIssue(t, run, []string{bindingLabelX}, 0)
			for _, mutation := range omnigrexMutations(run.Effects()) {
				if strings.Contains(mutation, "/issues/1/labels") && mutation != removal(bindingLabelX) {
					t.Errorf("Omnigrex App mutation %s presents a label, want none: nothing is declared", mutation)
				}
			}
		})
	})
}

// stage-status-indicator-exclusive (Q19): while a Stage is active, the Issue
// shows its status indicator and no other Stage's. The indicators are
// level-based, whoever added them: development's status and the Human
// Handoff indicator that a human adds during review do not survive it.
func TestAStageStatusIndicatorIsExclusive(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(presented(reviewWorkflow)))
		var duringDevelopment, duringReview []string
		scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
			duringDevelopment = issueLabelsOf(run)
			return nil
		}))
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error {
				duringReview = issueLabelsOf(run)
				if err := run.GitHub().AddLabel(maintainer, issue, buildingIndicator); err != nil {
					return err
				}
				return run.GitHub().AddLabel(maintainer, issue, stuckIndicator)
			}),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		wantLabels(t, "during development", duringDevelopment, bindingLabelX, buildingIndicator)
		wantLabels(t, "during review", duringReview, bindingLabelX, reviewingIndicator)
		wantLabels(t, "once COMPLETED, after a human added development's status and Human Handoff during review", issueLabelsOf(run), bindingLabelX, doneIndicator)
	})
}

// indicators-follow-rebinding (plan section 3.11, Q8, Q31): an Attempt
// presents the indicators of its own Definition snapshot. A Definition
// change while the Attempt waits changes none of its indicators; the next
// Attempt, which a reactivating trigger starts on the changed Definition,
// shows the new indicators and removes the previous Attempt's, and restores
// its own when a human removes them.
func TestTheIndicatorsFollowTheAttemptsDefinition(t *testing.T) {
	t.Parallel()
	renamed := strings.NewReplacer(
		doneIndicator, "work:finished",
		askingIndicator, "work:question",
		buildingIndicator, "work:coding",
		reviewingIndicator, "work:checking",
	)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		definition := presented(v5Triggers)
		run, maintainer, issue, read := v5Run(t, target, definition)
		waitForAnAnswer(t, run, maintainer, issue, read)
		settle(run)
		run.CommitDefaultBranch(maintainer, workflowFile(renamed.Replace(definition)))
		run.Step()
		settle(run)
		wantLabels(t, "while development waits after the Definition changed", issueLabelsOf(run), bindingLabelX, buildingIndicator, askingIndicator)

		scriptApproval(run)
		answer(run, maintainer, issue)
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the first Attempt COMPLETED", item.Attempts)
		}
		wantLabels(t, "once the first Attempt is COMPLETED", issueLabelsOf(run), bindingLabelX, doneIndicator)
		for _, label := range []string{"work:finished", "work:question", "work:coding", "work:checking"} {
			if slices.Contains(omnigrexMutations(run.Effects()), addition(label)) {
				t.Errorf("the first Attempt presented %s, an indicator of the changed Definition", label)
			}
		}

		scriptPublication(run, "Redid the greeting.")
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want a second COMPLETED Attempt", item.Attempts)
		}
		wantLabels(t, "once the second Attempt is COMPLETED", issueLabelsOf(run), bindingLabelX, "work:finished")

		// V12 fix round 1: the restoration follows the latest Attempt, whose
		// Definition declares work:finished, not the first Attempt's
		// work:done.
		run.RemoveLabel(maintainer, issue, "work:finished")
		run.Step()
		settle(run)
		wantLabels(t, "after a human removed the second Attempt's COMPLETED indicator", issueLabelsOf(run), bindingLabelX, "work:finished")
	})
}

// The removed GitHub settings file .omnigrex/github.yaml is not an error: a
// repository that still holds it binds, valid or not, and the file changes
// no indicator (doctor says so as a notice,
// TestPreflightIgnoresTheRemovedSettingsFileWithANotice).
func TestTheRemovedSettingsFileIsIgnored(t *testing.T) {
	t.Parallel()
	for name, settings := range map[string]string{
		"a valid settings file":                   "version: 1\nlabels:\n  completed: done:shipped\n  human_handoff: work:stuck\n",
		"a settings file that is not YAML":        "version: [1\n",
		"a settings file of an unknown version":   "version: 2\n",
		"a settings file naming a status's label": "version: 1\nlabels:\n  completed: omnigrex:developing\n",
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				files := workflowFile(strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: omnigrex:developing}\n", 1))
				files[settingsFile] = settings
				run, maintainer, issue := v2Run(t, target, files)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
					t.Errorf("admitted Stages = %q, want the binding to start development", stages)
				}
				wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
			})
		})
	}
}

// V12 fix round 1 (Q19, Q31): Stages may share a status indicator. While
// development and then review run, the Issue shows their shared status, which
// the Developer App adds once and removes once, when the Attempt is
// COMPLETED.
func TestASharedStageStatusIsAddedOnce(t *testing.T) {
	t.Parallel()
	shared := strings.Replace(reviewWorkflow, "status: {github_label: omnigrex:reviewing}", "status: {github_label: omnigrex:developing}", 1)
	if shared == reviewWorkflow {
		t.Fatal("the fixture changes nothing")
	}
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(shared))
		var duringReview []string
		scriptProposal(run)
		scriptApproval(run, scriptedagent.Hook(func(context.Context) error {
			duringReview = issueLabelsOf(run)
			return nil
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		wantLabels(t, "during review", duringReview, bindingLabelX, developingLabel)
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
		mutations := omnigrexMutations(run.Effects())
		if added, removed := countLines(mutations, addition(developingLabel)), countLines(mutations, removal(developingLabel)); added != 1 || removed != 1 {
			t.Errorf("Omnigrex App additions and removals of the shared status %s = %d and %d, want one each:\n  %s", developingLabel, added, removed, strings.Join(mutations, "\n  "))
		}
	})
}

// templateRun runs the template, bound by its binding label, to COMPLETED:
// development publishes, its CI check passes, and review approves. scripts
// gives the hooks of the development and review Turns.
func templateRun(t *testing.T, target readableTarget, scripts func(run *scenario.Run, maintainer fakegithub.User, issue int) (development, review []scriptedagent.Intent)) *scenario.Run {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, map[string]string{
		templateWorkflow: repositoryFile(t, templateWorkflow),
	})
	development, review := scripts(run, maintainer, issue)
	run.Script(baseline.Developer, append(slices.Clone(development),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))...)
	run.Script(baseline.Reviewer, append(slices.Clone(review), scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))...)
	run.AddLabel(maintainer, issue, templateBindingLabel)
	run.Step()
	reportCheck(t, run, baseline.CheckName, "completed", "success")
	settle(run)
	if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
	}
	return run
}

// V12 fix round 1: the template shows omnigrex:developing as the status of
// its Developer Stages, so a maintainer who removes it while development
// runs sees it restored (plan section 3.11).
func TestTheTemplateRestoresDevelopingDuringDevelopment(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		var restored []string
		templateRun(t, target, func(run *scenario.Run, maintainer fakegithub.User, issue int) ([]scriptedagent.Intent, []scriptedagent.Intent) {
			return []scriptedagent.Intent{
				meanwhile(run, func() { run.RemoveLabel(maintainer, issue, developingLabel) }),
				scriptedagent.Hook(func(context.Context) error {
					restored = issueLabelsOf(run)
					return nil
				}),
			}, nil
		})
		wantLabels(t, "after the maintainer removed omnigrex:developing during development", restored, templateBindingLabel, developingLabel)
	})
}

// V12 fix round 1: omnigrex:developing that a maintainer adds by hand while
// the template's review runs is not review's status, so the next projection,
// when review's approval completes the Attempt, removes it.
func TestTheTemplateRemovesDevelopingAddedDuringReview(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		var duringReview []string
		run := templateRun(t, target, func(run *scenario.Run, maintainer fakegithub.User, issue int) ([]scriptedagent.Intent, []scriptedagent.Intent) {
			return nil, []scriptedagent.Intent{
				scriptedagent.Hook(func(context.Context) error {
					if err := run.GitHub().AddLabel(maintainer, issue, developingLabel); err != nil {
						return err
					}
					duringReview = issueLabelsOf(run)
					return nil
				}),
			}
		})
		if !slices.Contains(duringReview, developingLabel) || !slices.Contains(duringReview, reviewingLabel) {
			t.Fatalf("Issue labels during review = %q, want review's status and the maintainer's %s", duringReview, developingLabel)
		}
		wantLabels(t, "once COMPLETED", issueLabelsOf(run), templateBindingLabel, "omnigrex:pr-ready")
		if mutations := omnigrexMutations(run.Effects()); countLines(mutations, removal(developingLabel)) != 2 {
			t.Errorf("Omnigrex App mutations:\n  %s\nwant %s removed twice: when development ended and after the maintainer added it during review", strings.Join(mutations, "\n  "), developingLabel)
		}
	})
}
