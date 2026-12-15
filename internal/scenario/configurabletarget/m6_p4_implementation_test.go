package configurabletarget_test

// M6 slice P4, scenarios added by the implementation step.
//
// The issue input (M6-Q13, plan section 3.6) never attributes a description that Omnigrex wrote to the
// Issue's opener. When the current Issue body carries an Omnigrex marker,
// as the description that github_issue_description_update wrote does, the
// input still names the Issue's opener and says that Omnigrex last wrote
// the description and that a human may have edited it since, since GitHub
// does not report who edited a body last. The Role guidance on
// Omnigrex-authored text then applies, and the template's development
// instructions name the plan in the description as the requirement. A human
// who rewrites the description without Omnigrex's marker makes it a human
// description again.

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

// omnigrexDescription is the line of the issue input that says Omnigrex
// last wrote the Issue description.
const omnigrexDescription = "Omnigrex, not necessarily the Issue's opener, last wrote this description through a Workflow action"

func TestIssueInputSaysOmnigrexWroteTheDescription(t *testing.T) {
	t.Parallel()
	t.Run("the plan in the description", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := plannedRun(t, target)
			planFirst(t, run, maintainer, issue)
			scriptDevelopment(run)
			scriptApproval(run)
			command(run, maintainer, issue, implementCommand)

			if first := onlyPrompt(t, profilePrompts(run, planner), 0, "Planner"); strings.Contains(first, omnigrexDescription) {
				t.Errorf("the first planning prompt says that Omnigrex wrote the human's request:\n%s", first)
			}
			prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
			for _, want := range []string{"opened by " + maintainer.Login, omnigrexDescription, "a human may have edited it since"} {
				if !strings.Contains(prompt, want) {
					t.Errorf("the Developer's prompt lacks %q about the description that Omnigrex wrote:\n%s", want, prompt)
				}
			}
		})
	})
	t.Run("a human edit that keeps the marker", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := plannedRun(t, target)
			planFirst(t, run, maintainer, issue)
			edited := strings.Replace(issueBody(t, run), "Link it from the README.", "Link it from CONTRIBUTING.md.", 1)
			run.EditIssueBody(maintainer, issue, edited)
			run.Step()
			run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
			command(run, maintainer, issue, replanCommand)

			prompt := onlyPrompt(t, profilePrompts(run, planner), 1, "Planner")
			if !strings.Contains(prompt, "CONTRIBUTING.md") || !strings.Contains(prompt, omnigrexDescription) {
				t.Errorf("the replan's prompt does not report the edited description as last written by Omnigrex and maybe edited since:\n%s", prompt)
			}
		})
	})
	t.Run("a human description without the marker", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := plannedRun(t, target)
			planFirst(t, run, maintainer, issue)
			run.EditIssueBody(maintainer, issue, "Add a greeting in British English.")
			run.Step()
			run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
			command(run, maintainer, issue, replanCommand)

			prompt := onlyPrompt(t, profilePrompts(run, planner), 1, "Planner")
			if !strings.Contains(prompt, "British English") || strings.Contains(prompt, omnigrexDescription) {
				t.Errorf("the replan's prompt does not report the human's description as the opener's:\n%s", prompt)
			}
		})
	})
}

// A github_issue_description_update in on_handoff that appends only the
// agent output writes nothing after a Human Handoff that no declaration
// caused, such as a Turn that ended without an outcome: the description
// stays as it is, and the action neither fails nor hands off again (plan
// section 3.4).
func TestDescriptionUpdateWithNothingToWriteLeavesTheDescription(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, summaryDescription)
		// The Stage has no outcome of that name, so the Turn ends without
		// one.
		run.Script(baseline.Developer, scriptedagent.Finish("not_an_outcome", "Looked into it."))
		bind(run, maintainer, issue)
		wantBound(t, run)

		item := mustRead(t, read)
		wantHandoff(t, item, repository.HandoffNoOutcome)
		updates := 0
		for _, effect := range item.Effects {
			if effect.Kind != "github_issue_description_update" {
				continue
			}
			updates++
			if effect.State != repository.EffectDone || effect.Tries != 1 {
				t.Errorf("the on_handoff description update is %s after %d tries (%s), want done at once", effect.State, effect.Tries, effect.LastError)
			}
		}
		if updates != 1 {
			t.Errorf("description update effects = %d, want the one of on_handoff", updates)
		}
		if raw := issueBody(t, run); raw != originalRequest {
			t.Errorf("the Issue description = %q, want the original request", raw)
		}
		if updates := descriptionUpdates(run); updates != 0 {
			t.Errorf("Omnigrex updates of the Issue body = %d, want none", updates)
		}
	})
}

// A late replan (M6-Q15): its continue comment invites /omnigrex implement
// only while the implementation has not started, as
// docs/users/planning.md says. Without another command, ci and review read
// the new plan and the Attempt completes, which
// TestReplanAfterDevelopmentRunsBetweenStages pins; a second
// /omnigrex implement finds development's budget of one activation used
// up and hands the Work Item to a human, interrupting the review.
func TestSecondImplementAfterLateReplanHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		planFirst(t, run, maintainer, issue)
		scriptDevelopment(run, meanwhile(run, func() { run.Comment(maintainer, issue, replanCommand+"\n"+feedback) }))
		run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
		scriptApproval(run, meanwhile(run, func() { run.Comment(maintainer, issue, implementCommand) }))
		command(run, maintainer, issue, implementCommand)
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		settle(run)

		comments := developerComments(t, run, continueText)
		if len(comments) != 2 {
			t.Fatalf("continue comments = %d, want one per revision", len(comments))
		}
		for _, comment := range comments {
			if body := published(comment); !strings.Contains(body, "has not started") || !strings.Contains(body, "hand the Work Item to a human") {
				t.Errorf("the continue comment invites /omnigrex implement without saying it applies only before the implementation started:\n%s", body)
			}
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"planning", "development", "planning", "review"}) {
			t.Errorf("admitted Stages = %q, want no second development", stages)
		}
		wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
	})
}

// A description update that fails for good while /omnigrex implement waits
// in the queue: omnigrex:run resumes the queued development, which reads
// the description as it stands, without the plan, as
// docs/repository-owners/planning-workflow.md says; planning does not run
// again.
func TestFailedDescriptionUpdateWithQueuedImplementResumesDevelopment(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPatch, Path: "/repos/acme/widgets/issues/1", Body: `"body"`, Status: http.StatusBadGateway, Times: -1,
		})
		run.Script(planner,
			meanwhile(run, func() { run.Comment(maintainer, issue, implementCommand) }),
			scriptedagent.FinishWithOutput(planOutcome, planSummary, plan))
		bindPlanned(t, run, maintainer, issue)
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffEffectFailed)

		scriptDevelopment(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, "omnigrex:run")
		run.Step()
		settle(run)
		if stages := admittedStages(run); len(stages) < 2 || !slices.Equal(stages[:2], []string{"planning", "development"}) {
			t.Fatalf("admitted Stages = %q, want the resume to start the queued development", stages)
		}
		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		if !strings.Contains(prompt, reported(originalRequest)) || strings.Contains(prompt, omnigrexDescription) {
			t.Errorf("the Developer's prompt does not report the original request as the opener's description:\n%s", prompt)
		}
	})
}
