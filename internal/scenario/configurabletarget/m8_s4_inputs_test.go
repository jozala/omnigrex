package configurabletarget_test

// M8 slice S4, fix round 2: equal inputs that race with the end of the work.

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// inputTarget is a conversationTarget whose coordinator uses the collaboration
// that wrap returns.
type inputTarget func(t *testing.T, observed *configurabletarget.Intake, wrap func(repository.Collaboration) repository.Collaboration) (scenario.TargetFactory, func() repository.Repositories)

// inputTargets are the targets of the scenarios that race human inputs.
var inputTargets = map[string]inputTarget{
	"memory": func(_ *testing.T, observed *configurabletarget.Intake, wrap func(repository.Collaboration) repository.Collaboration) (scenario.TargetFactory, func() repository.Repositories) {
		repositories := repositorymemory.New()
		repositories.Collaboration = wrap(repositories.Collaboration)
		return configurabletarget.MemoryObserved(repositories, observed), func() repository.Repositories { return repositories }
	},
}

// racedInput runs before once, before the next human input is admitted.
type racedInput struct {
	repository.Collaboration
	before func()
}

func (race *racedInput) AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error) {
	if before := race.before; before != nil {
		race.before = nil
		before()
	}
	return race.Collaboration.AdmitHumanInput(ctx, input)
}

// equal-inputs-beside-the-end (UI-Q12): ala and jan submit the same input under
// one key. Ala's is accepted and the Attempt ends after Omnigrex looked for the
// key for jan, and before it admits his input. He gets the first result with
// ala, for each way to give input, and the conversation has one entry.
func TestAnEqualInputBesideTheEndOfTheWorkReturnsTheFirstResult(t *testing.T) {
	t.Parallel()
	const text = "In Polish."
	answer := configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: "In English.", By: ala, Key: "the-answer"}
	for name, tc := range map[string]struct {
		action configurabletarget.HumanAction
		entry  configurabletarget.EntryKind
		state  repository.AttemptState
		play   func(run *actionRun, both func(ends func()))
	}{
		"answer": {configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R1"}, "answer", repository.AttemptCompleted, func(run *actionRun, both func(ends func())) {
			run.begin(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
			run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose Polish."), scriptedagent.Finish("finished", "Finished the greeting."))
			both(func() { settle(run.Run) })
		}},
		"amend": {configurabletarget.HumanAction{Kind: configurabletarget.ActionAmend, Target: "A1"}, "amendment", repository.AttemptCancelled, func(run *actionRun, both func(ends func())) {
			number := run.begin(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
			run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose English."), scriptedagent.Finish("looked", "Looked at the greeting."))
			run.starts("the answer", func() { run.accepted(answer, ala) }, "look")
			both(func() {
				run.CloseIssue(run.bob, number)
				run.Step()
			})
		}},
		"steer": {configurabletarget.HumanAction{Kind: configurabletarget.ActionSteer}, "steering", repository.AttemptCancelled, func(run *actionRun, both func(ends func())) {
			number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
			run.Script(baseline.Developer, scriptedagent.OutlastStop(), scriptedagent.Hook(func(ctx context.Context) error {
				var err error
				both(func() {
					run.CloseIssue(run.bob, number)
					err = run.StepOthers(ctx)
				})
				return err
			}), scriptedagent.Finish("looked", "Looked at the greeting."))
			run.bind(run.GitHub(), number, bindingLabelX)
			settle(run.Run)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if names := slices.Sorted(maps.Keys(inputTargets)); !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
				t.Fatalf("targets = %q, want every target", names)
			}
			for target, build := range inputTargets {
				t.Run(target, func(t *testing.T) {
					race, run, raced := &racedInput{}, &actionRun{}, false
					run.conversationRun = newConversationRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
						run.observed = observed
						return build(t, observed, func(own repository.Collaboration) repository.Collaboration {
							race.Collaboration = own
							return race
						})
					}, actionFiles())
					tc.play(run, func(ends func()) {
						first := tc.action
						first.Text, first.By, first.Key = text, ala, "the-key"
						second := first
						second.By = jan
						race.before = func() {
							run.accepted(first, ala)
							ends()
							run.inState(1, tc.state)
							raced = true
						}
						run.accepted(second, ala)
						if !raced {
							t.Error("the Attempt did not end between the two")
						}
						run.wantEntry(tc.entry, ala, "")
						if entries := run.entriesOf(tc.entry, jan); len(entries) != 0 {
							t.Errorf("entries by jan = %+v, want none", entries)
						}
						// An input of its own is refused now, with a reason and no person.
						second.Key = "another-key"
						if result := run.act(second); result.Accepted || result.Reason == "" || result != (configurabletarget.ActionResult{Reason: result.Reason}) {
							t.Errorf("a new %s after the end = %+v, want it refused with a reason", name, result)
						}
					})
				})
			}
		})
	}
}
