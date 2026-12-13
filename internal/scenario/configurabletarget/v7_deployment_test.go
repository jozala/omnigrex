package configurabletarget_test

// Phase-two V7 (plan section 3.9, Q11): the deployment-owned infrastructure
// retry limit, applied before the TURN_FAILED Human Handoff. The scenarios
// configure the deployment through scenario.Config.Deployment, which the
// configurable targets give the coordinator as
// coordinator.Config.InfrastructureRetryLimit, as cmd/omnigrex gives it
// OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT. A target whose deployment is not
// configured retries nothing, so V3's single-crash scenarios keep their
// meaning.
//
// Expected behaviour:
//
//   - A Turn that ends for an infrastructure reason (a crashed or hung
//     Runtime Process, a failed launch, a transient GitHub failure at
//     launch: carry-over 7) is retried up to the limit in the same
//     activation, Participant, and Agent Session, with the same grant. A
//     retry is no new activation: it uses no Stage budget, the Stage status
//     label stays, and the activation's outcome completes the Attempt as a
//     first Turn's would. Only when the retries are exhausted does the Work
//     Item move to Human Handoff with cause TURN_FAILED.
//   - Endings that would fail identically are never retried: NO_OUTCOME,
//     STEP_BUDGET_EXHAUSTED, MUTATIONS_UNRECONCILED, PROMPT_FAILED, a
//     PrerequisiteConflict, and the frozen-grant Launch mismatch.
//   - A Turn stopped because the Issue was closed is not retried.
//
// This file needs scenario.Deployment and scenario.Config.Deployment, and,
// for the composed coordinator, coordinator.Config.InfrastructureRetryLimit.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// deployedRun is readableRun on a deployment with the infrastructure retry
// limit.
func deployedRun(t *testing.T, target readableTarget, files map[string]string, limit int) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	factory, read := target(t, intake)
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: factory, Files: all, Deployment: scenario.Deployment{InfrastructureRetryLimit: limit}})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors."), read
}

// infra-retry-limit with the legacy limit, one retry (DIVERGENCES entry
// 13): V7's specified transcript, with the order of Omnigrex label changes
// and comments within a run of them free, the legacy golden under the
// reviewed V7 scope rules, and, on the Work Item, one activation whose two
// Turns both crashed, handed off TURN_FAILED.
func TestV7InfraRetryLimitBaseline(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		defined := setupScenario(t, v3Setup, "infra-retry-limit")
		intake := &configurabletarget.Intake{}
		factory, read := target(t, intake)
		run := scenario.New(t, scenario.Config{Target: factory, Files: defined.Files, Deployment: scenario.Deployment{InfrastructureRetryLimit: 1}})
		defined.Play(run)
		run.Step()
		settleForADay(run)

		if got, want := v3Scoped(t, "V7 replay", run.Transcript(), nil), v3Scoped(t, "V7 transcript", []byte(v7InfraRetryLimit), nil); string(got) != string(want) {
			t.Errorf("transcript, Omnigrex label changes and comments canonical within each run:\n%s\nwant:\n%s", got, want)
		}
		compareV7WithLegacyGolden(t, "infra-retry-limit", run.Transcript())
		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffTurnFailed)
		if len(attempt.Activations) != 1 || attempt.Handoff.Activation != attempt.Activations[0].ID {
			t.Errorf("activations %+v, Handoff %+v, want the one retried activation, named by the Handoff", attempt.Activations, attempt.Handoff)
		}
	})
}

// developing is the walking skeleton with the development Stage's status
// label, whose budget is the default one activation.
var developing = strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: omnigrex:developing}\n", 1)

// A Turn that ends for an infrastructure reason is retried in the same
// activation: the retry uses no Stage budget (the Stage may activate only
// once), the status label is added once and stays, and the retried Turn's
// outcome completes the Attempt with no Human Handoff.
func TestAnInfrastructureRetryContinuesTheActivation(t *testing.T) {
	t.Parallel()
	for name, ending := range map[string]scriptedagent.Intent{
		"a crashed Runtime Process":    scriptedagent.Crash(),
		"an agent that never answered": scriptedagent.Hang(),
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := deployedRun(t, target, workflowFile(developing), 1)
				run.Script(baseline.Developer, ending)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settleForADay(run)

				item := mustRead(t, read)
				if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
					t.Fatalf("Attempts = %+v, want the one Attempt COMPLETED by the retried Turn", item.Attempts)
				}
				if activations := item.Attempts[0].Activations; len(activations) != 1 || activations[0].Outcome != baseline.OutcomePublished {
					t.Errorf("activations = %+v, want the one development activation, published by its retried Turn", activations)
				}
				if len(item.Participants) != 1 {
					t.Errorf("Participants = %+v, want the developer's one", item.Participants)
				}
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development"}) {
					t.Errorf("admitted Stages = %q, want the failed Turn and its retry", stages)
				}
				if got := countLines(omnigrexMutations(run.Effects()), labelAddition("omnigrex:developing")); got != 1 {
					t.Errorf("status label additions = %d, want one: the retry is no new activation", got)
				}
				wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
			})
		})
	}
}

// The limit is the number of retries: with 0 the first crash hands off, and
// with 2 the third.
func TestTheDeployedLimitBoundsTheRetries(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{0, 2} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := deployedRun(t, target, workflowFile(developing), limit)
				for range limit + 1 {
					run.Script(baseline.Developer, scriptedagent.Crash())
				}
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settleForADay(run)

				wantHandoff(t, mustRead(t, read), repository.HandoffTurnFailed)
				if admissions := run.Effects().Admissions; len(admissions) != limit+1 {
					t.Errorf("admissions = %+v, want %d: the Turn and %d retries", admissions, limit+1, limit)
				}
				if pulls := run.Effects().GitHub.PullRequests; len(pulls) != 0 {
					t.Errorf("Pull Requests = %+v, want none: the scripted proposal is past the limit", pulls)
				}
			})
		})
	}
}

// Endings that would fail identically are never retried, whatever the
// limit (guards, green until the limit exists): one admission and the
// ending's own cause.
func TestEndingsThatWouldFailAgainAreNeverRetried(t *testing.T) {
	t.Parallel()
	for name, ending := range noOutcomeEndings {
		if ending.cause == repository.HandoffTurnFailed {
			continue
		}
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				files := workflowFile(developing)
				if ending.steps {
					files[".omnigrex/team/developer.md"] = strings.Replace(developerProfile, "model: scripted/agent\n", "model: scripted/agent\nmax_steps: 3\n", 1)
				}
				run, maintainer, issue, read := deployedRun(t, target, files, 3)
				run.Script(baseline.Developer, ending.script...)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settleForADay(run)

				wantHandoff(t, mustRead(t, read), ending.cause)
				if admissions := run.Effects().Admissions; len(admissions) != 1 {
					t.Errorf("admissions = %+v, want the one Turn, never retried", admissions)
				}
			})
		})
	}
}

// A Turn stopped because its Issue was closed is not retried: the closure
// cancels the Attempt, whatever the limit.
func TestAClosureIsNotRetried(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := deployedRun(t, target, workflowFile(reviewWorkflow), 3)
		closeDuringTheTurn(run, maintainer, issue)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		wantCancelled(t, mustRead(t, read))
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want the stopped Turn only", stages)
		}
	})
}

// Carry-over 7 (Q11): GitHub fails the read of the Change Proposal at the
// review Turn's launch transiently (HTTP 502), which fails the Turn with no
// binding mismatch (composed_r2_test.go). The deployment's one retry
// launches the Turn again, which reviews and completes the Attempt.
func TestATransientGitHubFailureAtLaunchIsRetried(t *testing.T) {
	t.Parallel()
	var run *scenario.Run
	var hits func() int
	submitted := &submittedTurns{}
	recorded := &launches{}
	composed := &composition{
		configure: func(config *configurabletarget.Composition) { config.Core.InfrastructureRetryLimit = 1 },
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			submitted.TurnRequests = inner
			return submitted
		},
		application: recorded.wrap,
	}
	var once sync.Once
	submitted.committed = func(turn coordinator.Turn) {
		if turn.Stage == "review" {
			once.Do(func() {
				hits = run.GitHub().InjectFault(fakegithub.Fault{
					Method: http.MethodGet, Path: "/repos/acme/widgets/pulls/2", Actor: developerBot, Status: http.StatusBadGateway, Times: 1,
				})
			})
		}
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(reviewWorkflow))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	// The failed launch fails the execution worker's step, which
	// StepOthers returns rather than failing the test.
	_ = run.StepOthers(context.Background())
	for range 12 {
		run.AdvanceClock(5 * time.Minute)
		_ = run.StepOthers(context.Background())
	}

	if hits == nil || hits() != 1 {
		t.Fatal("the injected GitHub failure was not hit by the review Turn's launch: the scenario must exercise it")
	}
	reviews := recorded.of("REVIEWER")
	if len(reviews) != 2 || reviews[0].launchErr == nil || reviews[1].launchErr != nil {
		t.Fatalf("review launches = %+v, want the failed launch and its successful retry", reviews)
	}
	item, err := composed.items.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %+v, want the one Attempt COMPLETED by the retried review", item.Attempts)
	}
	if pull := changeProposal(t, run.Effects()); len(pull.Reviews) != 1 {
		t.Errorf("Change Proposal reviews = %+v, want the retried Turn's approval", pull.Reviews)
	}
}
