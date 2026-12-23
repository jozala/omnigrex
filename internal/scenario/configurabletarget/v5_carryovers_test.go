package configurabletarget_test

// Phase-two slice V5: the carry-overs V3 and V1p left to V5 (the V5 brief,
// items 1-7 and 9). Item 7 runs on PostgreSQL only
// (v5_retention_integration_test.go); items 4 and 6 run on the composed
// memory target, which can wrap the repositories and restart the
// coordinator.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Carry-over 1: a Human Handoff while an activation is ACTIVE stops its Turn
// or refuses its complete_stage. notes has the default budget of 1; a second
// /omnigrex notes while review runs is refused and hands off
// (LIMIT_EXHAUSTED). The running review Turn's approval then completes
// nothing: the Attempt stays in Human Handoff, no activation is left active,
// and the COMPLETED label is never projected.
func TestAHandoffWhileATurnRunsRefusesItsDeclaration(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Triggers)
		scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		scriptPublication(run, "Added the release notes.")
		scriptApproval(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		for _, activation := range attempt.Activations {
			if activation.Stage == "review" && activation.Outcome != "" {
				t.Errorf("review activation = %+v, want it ended without the approval it declared after the handoff", activation)
			}
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "notes", "review"}) {
			t.Errorf("admitted Stages = %q, want no Turn after the handoff", stages)
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, completedLabel) || !slices.Contains(labels, humanHandoffLabel) || slices.Contains(labels, reviewingLabel) {
			t.Errorf("Issue labels = %q, want the Human Handoff label only, never COMPLETED", labels)
		}
	})
}

// Carry-over 2: between an ending outcome and its Attempt's completion, the
// Attempt is ACTIVE while the outcome actions run. A trigger then must not
// start an activation that keeps the Attempt from completing: once the
// delayed action takes effect, the Attempt is COMPLETED, every effect is
// DONE, and the trigger ran nothing.
func TestATriggerInTheCompletingWindowLeavesTheAttemptCompleting(t *testing.T) {
	t.Parallel()
	commenting := strings.Replace(v5Triggers,
		"        kind: review_approved\n        ends_attempt: true\n",
		"        kind: review_approved\n        ends_attempt: true\n        actions:\n          - github_comment: The review is approved.\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, commenting)
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Body: "The review is approved.", Status: http.StatusBadGateway, Times: 2,
		})
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if hits() == 0 {
			t.Fatal("the approval comment was never tried: the scenario must exercise the completing window")
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempt = %+v, want it ACTIVE while its ending outcome's action is retried", item.Attempts[0])
		}

		run.Comment(maintainer, issue, "/omnigrex notes")
		run.AddLabel(maintainer, issue, notesLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the one Attempt COMPLETED", item.Attempts)
		}
		for _, effect := range item.Effects {
			if effect.State != repository.EffectDone {
				t.Errorf("effect %+v, want every effect DONE", effect)
			}
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want no notes Turn in the completing window", stages)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, completedLabel) {
			t.Errorf("Issue labels = %q, want COMPLETED", labels)
		}
	})
}

// Carry-over 3: a new Attempt removes the labels the previous Attempt
// projected under the previous Attempt's indicators, though the Definition
// named them otherwise when the new one started: the Human Handoff label
// renamed before a resume, and the COMPLETED label renamed before a
// reactivation. Since V12 the Definition declares them (Q31); before, the
// GitHub settings file named them.
func TestANewAttemptRemovesTheLabelsOfTheLastOneUnderTheirOldNames(t *testing.T) {
	t.Parallel()
	presenting := func(definition, completed, handoff string) map[string]string {
		states := "states:\n  completed: {github_label: " + completed + "}\n  human_handoff: {github_label: " + handoff + "}\n"
		return map[string]string{".omnigrex/workflows/x.yaml": withStates(definition, states)}
	}
	t.Run("renamed Human Handoff label", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, presenting(v5ResumeWorkflow, "work:done", "work:stuck"))
			handOffDevelopment(t, run, maintainer, issue, read)
			if labels := issueLabelsOf(run); !slices.Contains(labels, "work:stuck") {
				t.Fatalf("Issue labels = %q, want the Human Handoff label work:stuck", labels)
			}
			run.CommitDefaultBranch(maintainer, presenting(v5ResumeWorkflow, "work:done", "work:blocked"))
			scriptPublication(run, "Wrote the greeting in English.")
			run.AddLabel(maintainer, issue, legacyStartLabel)
			run.Step()
			settle(run)
			if labels := issueLabelsOf(run); !slices.Equal(labels, []string{bindingLabelX, "work:done"}) {
				t.Errorf("Issue labels = %q, want the binding label and COMPLETED only: the old Human Handoff label work:stuck removed", labels)
			}
		})
	})
	t.Run("renamed COMPLETED label", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, presenting(v5Triggers, "work:done", "work:stuck"))
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
				t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
			}
			run.CommitDefaultBranch(maintainer, presenting(v5Triggers, "work:finished", "work:stuck"))
			scriptPublication(run, "Redid the greeting.")
			run.AddLabel(maintainer, issue, redoLabel)
			run.Step()
			settle(run)
			if labels := issueLabelsOf(run); !slices.Equal(labels, []string{bindingLabelX, "work:finished"}) {
				t.Errorf("Issue labels = %q, want the binding label and the new COMPLETED label only: the old work:done removed", labels)
			}
		})
	})
}

// racingWorkItems runs the target's other workers while the result of the
// first development Turn is saved and not yet acknowledged, as a production
// effect worker can claim the chained Turn's submit_turn in that window
// (carry-over 4).
type racingWorkItems struct {
	repository.WorkItems
	run   *scenario.Run
	mutex sync.Mutex
	raced int
}

func (items *racingWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	saved, err := items.WorkItems.Save(ctx, item)
	if err != nil || len(saved.Attempts) == 0 || len(saved.Attempts[0].Activations) == 0 {
		return saved, err
	}
	development := saved.Attempts[0].Activations[0]
	items.mutex.Lock()
	race := items.raced == 0 && development.State == repository.ActivationEnded && development.Outcome != "" && items.run != nil
	if race {
		items.raced++
	}
	items.mutex.Unlock()
	if race {
		if err := items.run.StepOthers(ctx); err != nil {
			return saved, err
		}
	}
	return saved, nil
}

// Carry-over 4: a chained Turn of the same Profile whose submission an
// effect worker claims between the previous result's save and its
// acknowledgement still starts in the same Step, without a one-minute retry
// on a busy Agent Session.
func TestAChainedTurnStartsDespiteASubmissionRaceOnTheBusySession(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	racing := &racingWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = racing
	composed := &composition{repositories: repositories}
	run, maintainer, issue := composedRun(t, composed, workflowFile(chainedDevelopment))
	racing.run = run
	scriptProposal(run)
	run.Script(baseline.Developer, scriptedagent.PublishChanges("Polished the greeting."), scriptedagent.Finish(baseline.OutcomePublished, "Polished the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if racing.raced != 1 {
		t.Fatalf("the race ran %d times, want once after development's result was saved", racing.raced)
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "polish"}) {
		t.Errorf("admitted Stages after one Step = %q, want development and polish without a clock advance", stages)
	}
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
}

// v5ReviewResume is development and review, whose approval ends the
// Attempt, with the Human Handoff comment.
const v5ReviewResume = "version: 1\n" + formerDefaultStates + `on_handoff:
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
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// Carry-over 5: a resumed review activation freezes its own review
// watermark, so the Reviewer App's approval from Attempt 1, on the same head,
// is no evidence of its declaration (Q5): declaring approved without a new
// review is refused, and Attempt 2 hands off. A resumed review that submits
// its own approval completes Attempt 2 (the positive variant).
func TestAResumedReviewCountsOnlyItsOwnApproval(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		resumed []scriptedagent.Intent
		want    repository.AttemptState
	}{
		"the approval of Attempt 1": {[]scriptedagent.Intent{
			scriptedagent.Declare(baseline.OutcomeApproved, "The greeting matches the Issue."), scriptedagent.Finish("shipped", "Declared the earlier approval."),
		}, repository.AttemptHumanHandoff},
		"its own approval": {[]scriptedagent.Intent{scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue.")}, repository.AttemptCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v5ReviewResume)
				scriptProposal(run)
				run.Script(baseline.Reviewer, scriptedagent.Review(baseline.OutcomeApproved, "Looks right."), scriptedagent.Finish("shipped", "Shipped it."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)

				run.Script(baseline.Reviewer, tc.resumed...)
				run.AddLabel(maintainer, issue, legacyStartLabel)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "review" {
					t.Fatalf("Attempts = %+v, want Attempt 2 resuming review", item.Attempts)
				}
				if second := item.Attempts[1]; second.State != tc.want {
					t.Errorf("Attempt 2 = %+v, want %s", second, tc.want)
				}
				if first, second := item.Attempts[0].Activations[1], item.Attempts[1].Activations[0]; reviewWatermark(t, second).Review <= reviewWatermark(t, first).Review {
					t.Errorf("resumed review watermark %d, Attempt 1's %d, want the resumed one past Attempt 1's approval", reviewWatermark(t, second).Review, reviewWatermark(t, first).Review)
				}
			})
		})
	}
}

// Carry-over 6: the review Turn's submission committed on the execution
// platform, but the process stopped before it recorded its effect. The
// coordinator restarts with another operator step budget and another Role
// Policy, and the maintainer adds the binding label again (a rebind), which
// drains the Work Item while the submission is unrecorded. The re-submission
// requests the intent and grant frozen when review was activated, so no
// ErrTurnRequestConflict is retried to exhaustion: every effect is DONE and
// the Attempt completes. V3's frozen intent may already satisfy this; it
// stays as a guard of the rebind path.
func TestARebindAfterABudgetAndPolicyChangeDuringATurnCompletes(t *testing.T) {
	t.Parallel()
	before, err := stepbudget.Parse("40")
	if err != nil {
		t.Fatal(err)
	}
	after, err := stepbudget.Parse("80")
	if err != nil {
		t.Fatal(err)
	}
	repositories := repositorymemory.New()
	crashing := &crashingWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = crashing
	var once sync.Once
	composed := &composition{
		repositories: repositories,
		configure:    func(config *configurabletarget.Composition) { config.Core.StepBudget = before },
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			return committedTurns{TurnRequests: inner, committed: func(request turnexecution.TurnRequest) {
				if turn, err := coordinator.DecodeTurn(request.Intent); err == nil && turn.Stage == "review" {
					once.Do(crashing.arm)
				}
			}}
		},
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	var hookErr error
	run.Script(baseline.Reviewer,
		scriptedagent.Hook(func(ctx context.Context) error {
			if hookErr = composed.restart(func(config *configurabletarget.Composition) {
				config.Core.StepBudget = after
				config.Core.Policies = policiesWithout(t, role.Reviewer, "list_ci_runs")
			}); hookErr != nil {
				return hookErr
			}
			run.RemoveLabel(maintainer, issue, bindingLabelX)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.AdvanceClock(2 * time.Minute)
			hookErr = run.StepOthers(ctx)
			return hookErr
		}),
		scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	if hookErr != nil {
		t.Fatalf("restart and rebind during the review Turn: %v", hookErr)
	}
	if crashing.crashed() != 1 {
		t.Fatalf("the injected stop was hit %d times, want once after the review Turn's submission", crashing.crashed())
	}
	item := mustRead(t, composed.items.read)
	for _, effect := range item.Effects {
		if effect.State != repository.EffectDone || effect.LastError != "" {
			t.Errorf("effect %+v, want DONE without a recorded failure", effect)
		}
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
		t.Errorf("admitted Stages = %q, want development and review once each", stages)
	}
}

// Carry-over 9: the projection of a final Attempt whose retries were
// exhausted is never retried, so a resume projects the new Attempt in full:
// the Human Handoff label that never reached the Issue stays off it, and the
// resumed Attempt's status and COMPLETED labels reach it.
func TestAResumeProjectsAfterAnExhaustedHandoffProjection(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: humanHandoffLabel, Status: http.StatusBadGateway, Times: -1,
		})
		handOffDevelopment(t, run, maintainer, issue, read)
		previous := -1
		for range 48 {
			if hits() == previous {
				break
			}
			previous = hits()
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		if hits() == 0 || hits() != previous {
			t.Fatalf("the Human Handoff label was tried %d times, want its projection exhausted", hits())
		}

		var during []string
		scriptPublication(run, "Wrote the greeting in English.", scriptedagent.Hook(func(context.Context) error {
			during = issueLabelsOf(run)
			return nil
		}))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)
		if !slices.Contains(during, developingLabel) {
			t.Errorf("Issue labels during the resumed Turn = %q, want the resumed Attempt's status label", during)
		}
		if labels := issueLabelsOf(run); !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want the resumed Attempt's COMPLETED label and the binding label", labels)
		}
	})
}
