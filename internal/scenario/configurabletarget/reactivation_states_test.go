package configurabletarget_test

// Phase-two F2a, decision E4 (Q12, decision 0022): a human trigger's
// reactivates names the finished Attempt states it may start a new Attempt
// from, completed and human_handoff; true means both.
//
// The template's push trigger on its ci Stage reactivates from COMPLETED
// only. A push after COMPLETED still evaluates CI on the new head and then
// reviews it again: the parity suite's stale-review-on-push
// (template_parity_test.go) covers that path. A push during Human Handoff
// only tracks the Change Proposal's head (decision 0022): it starts no
// Attempt and no Turn, the Human Handoff and its label stay, and Omnigrex
// writes nothing. The maintainer's omnigrex:run then resumes the interrupted
// activation in a new Attempt with a Turn scoped to the pushed head.
//
// A Definition whose push trigger says reactivates: [human_handoff] does the
// opposite: a push during Human Handoff starts a new Attempt at its Stage,
// and a push after COMPLETED starts nothing.

import (
	"context"
	"regexp"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// omnigrexMutationsSince returns the Omnigrex Apps' mutations after the
// first count mutations of run.
func omnigrexMutationsSince(run *scenario.Run, count int) []string {
	var written []string
	for _, mutation := range run.Effects().Mutations[count:] {
		if omnigrexApp.MatchString(mutation.Actor) {
			written = append(written, mutation.Actor+" "+mutation.Method+" "+mutation.Path)
		}
	}
	return written
}

// scopedTo reports whether admission takes the Change Proposal at head.
func scopedTo(admission scenario.Admission, head string) bool {
	return slices.Contains(admission.Inputs, scenario.PullRequestInput(pullRequest, head))
}

func wantAttempts(t *testing.T, item repository.WorkItem, states ...repository.AttemptState) {
	t.Helper()
	var got []repository.AttemptState
	for _, attempt := range item.Attempts {
		got = append(got, attempt.State)
	}
	if !slices.Equal(got, states) {
		t.Fatalf("Attempt states = %q, want %q", got, states)
	}
}

// A push to the Change Proposal while the template's Work Item is in Human
// Handoff only tracks the head; omnigrex:run resumes the review on it.
func TestTemplatePushDuringHumanHandoffOnlyTracksTheHead(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, map[string]string{
			templateWorkflow: repositoryFile(t, templateWorkflow),
			settingsFile:     repositoryFile(t, settingsFile),
		})
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The maintainer's English greeting is right."))
		run.AddLabel(maintainer, issue, templateBindingLabel)
		run.Step()
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		wantAttempts(t, mustRead(t, read), repository.AttemptHumanHandoff)
		if admissions := run.Effects().Admissions; len(admissions) != 2 || admissions[1].Stage != "review" {
			t.Fatalf("admissions = %+v, want the development Turn and the blocked review Turn", admissions)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, needsHumanLabel) {
			t.Fatalf("Issue labels = %q, want the Human Handoff label %s", labels, needsHumanLabel)
		}

		before := len(run.Effects().Mutations)
		pushed := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		run.Step()
		settle(run)
		wantAttempts(t, mustRead(t, read), repository.AttemptHumanHandoff)
		if admissions := run.Effects().Admissions; len(admissions) != 2 {
			t.Errorf("admissions after the push = %+v, want no Turn during Human Handoff", admissions)
		}
		if written := omnigrexMutationsSince(run, before); len(written) != 0 {
			t.Errorf("Omnigrex wrote %q after the push, want nothing: the push only tracks the head", written)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, needsHumanLabel) || slices.Contains(labels, waitingForCILabel) {
			t.Errorf("Issue labels after the push = %q, want the Human Handoff label %s kept and no CI wait", labels, needsHumanLabel)
		}

		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		admissions := run.Effects().Admissions
		if len(admissions) != 3 {
			t.Fatalf("admissions after omnigrex:run = %+v, want the resumed review Turn", admissions)
		}
		if resumed := admissions[2]; resumed.Profile != baseline.Reviewer || resumed.Stage != "review" || !scopedTo(resumed, pushed) {
			t.Errorf("resumed admission = %+v, want the review Stage's Reviewer Turn on the pushed head %s", resumed, pushed)
		}
		wantAttempts(t, mustRead(t, read), repository.AttemptHumanHandoff, repository.AttemptCompleted)
	})
}

// reactivatesFromHandoff restarts a rework Stage on a push to the Change
// Proposal during Human Handoff, and never after COMPLETED.
const reactivatesFromHandoff = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
  rework:
    profile: developer
    instructions: Continue from the maintainer's push to the Change Proposal.
    inputs: [issue, change_proposal]
    triggers:
      - github_push: change_proposal
        reactivates: [human_handoff]
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

func TestReactivatesFromHumanHandoffOnly(t *testing.T) {
	files := map[string]string{".omnigrex/workflows/x.yaml": reactivatesFromHandoff}

	t.Run("from Human Handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, files)
			run.Script(baseline.Developer,
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
				scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
			run.Script(baseline.Developer,
				scriptedagent.PublishChanges("Finished the maintainer's greeting."),
				scriptedagent.Finish(baseline.OutcomePublished, "Finished the maintainer's greeting."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			if admissions := run.Effects().Admissions; len(admissions) != 1 {
				t.Fatalf("admissions = %+v, want the development Turn of Workflow x, whose push trigger says reactivates: [human_handoff]", admissions)
			}
			wantAttempts(t, mustRead(t, read), repository.AttemptHumanHandoff)

			pushed := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
			run.Step()
			admissions := run.Effects().Admissions
			if len(admissions) != 2 {
				t.Fatalf("admissions after the push = %+v, want the rework Turn of a new Attempt", admissions)
			}
			if rework := admissions[1]; rework.Profile != baseline.Developer || rework.Stage != "rework" || !scopedTo(rework, pushed) {
				t.Errorf("admission after the push = %+v, want the rework Stage's Developer Turn on the pushed head %s", rework, pushed)
			}
			wantAttempts(t, mustRead(t, read), repository.AttemptHumanHandoff, repository.AttemptCompleted)
		})
	})

	t.Run("not after COMPLETED", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, files)
			run.Script(baseline.Developer,
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
				scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			if admissions := run.Effects().Admissions; len(admissions) != 1 {
				t.Fatalf("admissions = %+v, want the development Turn of Workflow x, whose push trigger says reactivates: [human_handoff]", admissions)
			}
			wantAttempts(t, mustRead(t, read), repository.AttemptCompleted)

			before := len(run.Effects().Mutations)
			run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
			run.Step()
			settle(run)
			wantAttempts(t, mustRead(t, read), repository.AttemptCompleted)
			if admissions := run.Effects().Admissions; len(admissions) != 1 {
				t.Errorf("admissions after the push = %+v, want no Turn after COMPLETED", admissions)
			}
			if written := omnigrexMutationsSince(run, before); len(written) != 0 {
				t.Errorf("Omnigrex wrote %q after the push, want nothing after COMPLETED", written)
			}
		})
	})
}

// Decision E5: a dormant Work Item, whose Issue was closed and reopened so
// that its latest Attempt is CANCELLED, is restarted by any human trigger
// whose reactivates names at least one state, whichever states it names, as
// V7 lets a human trigger clear Dormant; a trigger with reactivates: false
// leaves it dormant. With the template, whose push trigger on its ci Stage
// says [completed], and with the template's push trigger rewritten to
// [human_handoff] and to false: the maintainer closes the Issue while the
// Developer's Turn is live after it opened the Change Proposal, reopens it,
// and pushes to the Change Proposal.
func TestAPushRestartsADormantWorkItemWhenItReactivatesAtAll(t *testing.T) {
	template := repositoryFile(t, templateWorkflow)
	pushReactivates := regexp.MustCompile(`(- github_push: change_proposal\n\s+reactivates: )[^\n]*`)
	if !pushReactivates.MatchString(template) {
		t.Fatal("the template has no block-style github_push: change_proposal trigger with reactivates")
	}
	for name, tc := range map[string]struct {
		definition string
		restarts   bool
	}{
		"the template, [completed]": {template, true},
		"[human_handoff]":           {pushReactivates.ReplaceAllString(template, "${1}[human_handoff]"), true},
		"false":                     {pushReactivates.ReplaceAllString(template, "${1}false"), false},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, map[string]string{
					templateWorkflow: tc.definition,
					settingsFile:     repositoryFile(t, settingsFile),
				})
				run.Script(baseline.Developer,
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
					scriptedagent.Hook(func(ctx context.Context) error {
						if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
							return err
						}
						return run.StepOthers(ctx)
					}),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
				run.AddLabel(maintainer, issue, templateBindingLabel)
				run.Step()
				settle(run)
				run.ReopenIssue(maintainer, issue)
				run.Step()
				settle(run)
				wantAttempts(t, mustRead(t, read), attemptCancelled)
				if admissions := run.Effects().Admissions; len(admissions) != 1 {
					t.Fatalf("admissions = %+v, want only the stopped development Turn", admissions)
				}

				before := len(run.Effects().Mutations)
				pushed := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
				run.Step()
				if !tc.restarts {
					settle(run)
					wantAttempts(t, mustRead(t, read), attemptCancelled)
					if admissions := run.Effects().Admissions; len(admissions) != 1 {
						t.Errorf("admissions after the push = %+v, want none: the Work Item stays dormant", admissions)
					}
					if written := omnigrexMutationsSince(run, before); len(written) != 0 {
						t.Errorf("Omnigrex wrote %q after the push, want nothing: the Work Item stays dormant", written)
					}
					return
				}

				item := mustRead(t, read)
				wantAttempts(t, item, attemptCancelled, repository.AttemptActive)
				if activations := item.Attempts[1].Activations; len(activations) != 1 || activations[0].Stage != "ci" {
					t.Fatalf("Attempt 2 activations = %+v, want the push trigger's ci Stage", activations)
				}
				if labels := issueLabelsOf(run); !slices.Contains(labels, waitingForCILabel) {
					t.Errorf("Issue labels = %q, want the CI wait %s", labels, waitingForCILabel)
				}
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The maintainer's greeting is right."))
				reportCheck(t, run, baseline.CheckName, "completed", "success")
				admissions := run.Effects().Admissions
				if len(admissions) != 2 || admissions[1].Stage != "review" || !scopedTo(admissions[1], pushed) {
					t.Errorf("admissions = %+v, want the review Turn on the pushed head %s after CI passed", admissions, pushed)
				}
				wantAttempts(t, mustRead(t, read), attemptCancelled, repository.AttemptCompleted)
			})
		})
	}
}
