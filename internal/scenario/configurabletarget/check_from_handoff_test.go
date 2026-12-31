package configurabletarget_test

import (
	"context"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// Exercise the shipped CI gate, not a copy with a test-only action. A human
// repair must not need a Developer publication or bypass CI and review.
func TestTemplateCheckFromHumanHandoffEvaluatesTheHumanHead(t *testing.T) {
	t.Parallel()
	workflow := repositoryFile(t, templateWorkflow)
	for _, via := range []string{"UI", "command"} {
		for _, conclusion := range []string{"success", "failure"} {
			actionScenario(t, via+"/"+conclusion, workflowFile(workflow), func(t *testing.T, run *actionRun) {
				number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
				run.Script(baseline.Developer,
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the requested greeting."),
					scriptedagent.Hook(func(context.Context) error {
						run.SetCheckRun(run.GitHub().Projection().PullRequests[0].HeadSHA, baseline.CheckName, "completed", "failure")
						return nil
					}),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The CI environment needs a maintainer."))
				run.bind(run.GitHub(), number, bindingLabelX)
				settle(run.Run)
				run.inState(1, repository.AttemptHumanHandoff)

				pushed := run.PushBranch(run.bob, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
				run.Step()
				settle(run.Run)
				run.inState(1, repository.AttemptHumanHandoff)
				if seen := run.seen("check"); !seen.Admissible || seen.Input != "none" {
					t.Fatalf("check = %+v, want admissible with no input", seen)
				}

				stage, profile := "review", baseline.Reviewer
				if conclusion == "failure" {
					stage, profile = "ci_fix", baseline.Developer
				}
				run.Script(profile, scriptedagent.Finish(baseline.OutcomeBlocked, "Inspected the human commit."))
				before := len(run.Effects().Admissions)
				// Prove both a gate that still waits and checks that finished before
				// the action. Neither needs another publication or a CI rerun.
				if via == "UI" {
					run.SetCheckRun(pushed, baseline.CheckName, "in_progress", "")
					run.starts("check from Human Handoff", func() {
						run.accepted(clicked("check", ala, run.seen("check").Key, ""), ala)
					})
					run.inState(2, repository.AttemptActive)
					run.SetCheckRun(pushed, baseline.CheckName, "completed", conclusion)
					run.AdvanceClock(baseline.CIPollInterval)
					run.Step()
				} else {
					run.SetCheckRun(pushed, baseline.CheckName, "completed", conclusion)
					run.starts("check from Human Handoff", func() {
						run.Comment(run.bob, number, "/omnigrex check")
					}, stage)
				}
				second := run.attempts()[1]
				if len(second.Activations) != 2 || second.Activations[0].Stage != "ci" || second.Activations[0].Checks == nil || second.Activations[0].Checks.Head != pushed {
					t.Fatalf("Attempt 2 = %+v, want CI then %s on the human head %s", second, stage, pushed)
				}
				admissions := run.Effects().Admissions[before:]
				if len(admissions) != 1 || admissions[0].Stage != stage || !slices.Contains(admissions[0].Inputs, scenario.PullRequestInput(run.proposal(), pushed)) {
					t.Errorf("admissions = %+v, want %s on the human head %s", admissions, stage, pushed)
				}
			})
		}
	}
}
