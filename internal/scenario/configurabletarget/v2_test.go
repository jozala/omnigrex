package configurabletarget_test

// Phase-two slice V2 (plan sections 3.4, 3.6-3.8, 3.11, 4, and 8; Q4, Q5,
// Q14, Q15, Q17, Q18, Q19, Q22): Stages chained by omnigrex_event actions,
// outcome actions and the on_start hook run as ordered, idempotent effect
// jobs, Stage status labels, and the review_approved outcome kind with its
// Reviewer authority and native-review evidence. The scenarios run on every
// target (memory, and postgres in the integration tier); a scenario that
// reads the repositories directly runs on memory only. They are written from
// the plan before the implementation.
//
// The Definition vocabulary is the one of
// internal/coordinator/definition/v2_test.go.
//
// Expected behaviour of the targets, beside V1's (baseline_test.go):
//
//   - The intent binding maps Finish(outcome, summary) to
//     complete_stage(outcome, summary). For the portable review verdicts,
//     Finish(baseline.OutcomeApproved, summary) and
//     Finish(baseline.OutcomeChangesRequested, summary), it first submits
//     the native review with submit_review (event APPROVE or
//     REQUEST_CHANGES, body summary, on the reviewed head), so the
//     declaration has its evidence (Q5). Every other outcome name maps to
//     complete_stage alone.
//   - An admission reports the Stage's inputs in the input order of the
//     transcript: issue as scenario.IssueInput, change_proposal as
//     scenario.PullRequestInput of the Work Item's Change Proposal at its
//     current head, and event as scenario.EventInput of the triggering
//     event, the Stage whose outcome action emitted it, and the Change
//     Proposal head that outcome verified, if any.
//   - A status_label is added to the Issue by the Developer App when the
//     Stage's activation starts and removed when it ends. Stage status
//     labels are level-based projections (Q19, decision 0069) and mutually
//     exclusive: while a Stage is active, the Issue has its status label and
//     no other Stage's status label of the Workflow, whoever added it.
//   - github_label_add, github_label_remove, and github_comment act on the
//     Work Item Issue through the Developer App; a comment carries the
//     Omnigrex marker. Actions run in order as durable effect jobs after the
//     declaration that their outcome belongs to is consumed (Q14), and
//     on_start actions when the activation starts (Q19). A failed action is
//     retried with backoff, a lost response is reconciled, so no action
//     takes effect twice, and no later action runs before an earlier one
//     took effect. Retries are bounded: when they are exhausted the Work
//     Item fails closed, so no later action of the list runs and no further
//     call is made. Human Handoff of that failure is V3's.
//   - .omnigrex/github.yaml, the repository's GitHub settings file (version
//     1), may rename the COMPLETED label with labels.completed. The file is
//     loaded strictly with the Definitions of the default branch: an
//     invalid one rejects the binding like an invalid Definition (Q7).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	reviewerBot     = scenario.ReviewerApp + "[bot]"
	developingLabel = "omnigrex:developing"
	reviewingLabel  = "omnigrex:reviewing"

	// reviewWorkflow is the V2 Definition of review-approve: the
	// development Stage's published outcome emits proposal.published,
	// which activates the review Stage with the Issue and the Change
	// Proposal, whose approved outcome ends the Attempt. Each Stage shows
	// its status label.
	reviewWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    status_label: omnigrex:developing
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it when it is right.
    inputs: [issue, change_proposal]
    status_label: omnigrex:reviewing
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

	// customChain is a two-Stage chain whose Stage, outcome, and event
	// names are the repository's own, with no status labels. The inspect
	// Stage takes the triggering event as an input.
	customChain = `version: 1
stages:
  build:
    profile: developer
    instructions: Build the change the Issue asks for.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      built:
        kind: change_proposal_published
        actions:
          - omnigrex_event: build.done
  inspect:
    profile: reviewer
    instructions: Inspect the build.
    inputs: [issue, change_proposal, event]
    triggers:
      - omnigrex_event: build.done
    outcomes:
      accepted:
        kind: review_approved
        ends_attempt: true
`

	// labelActions is the walking skeleton with an on_start hook and
	// ordered outcome actions.
	labelActions = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    on_start:
      - github_label_add: work:started
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
        actions:
          - github_label_remove: work:started
          - github_label_add: work:published
          - github_comment: The Change Proposal is published.
          - github_label_add: work:announced
`
)

// v2Setup is review-approve's setup for the configurable coordinator. Its
// GitHub settings file names the COMPLETED label omnigrex:pr-ready, the
// legacy one, so the transcript compares with the legacy golden exactly.
var v2Setup = baseline.Setup{
	StartLabel:  bindingLabelX,
	ResumeLabel: legacyStartLabel,
	Files: map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
		".omnigrex/workflows/x.yaml":  reviewWorkflow,
		".omnigrex/github.yaml":       "version: 1\nlabels:\n  completed: omnigrex:pr-ready\n",
	},
}

func v2BaselineScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(v2Setup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// reviewCalls are the Reviewer's calls of a Turn that approves.
var reviewCalls = []scriptedagent.Call{
	{Profile: baseline.Reviewer, Tool: "submit_review", Status: scriptedagent.Succeeded},
	{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
}

// TestV2Baseline plays review-approve with V2's Workflow on every target:
// V2's specified transcript, with the order of label changes within a run
// of label changes free (DIVERGENCES entry 6). Its comparison with the
// legacy golden is V4's (TestV4Baseline), whose CI gate reproduces the
// legacy CI ordering.
func TestV2Baseline(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		run := scenario.Play(t, v2BaselineScenario(t, "review-approve"), observedOn(t, target))
		if got, want := v2Scoped(t, "V2 replay", run.Transcript(), nil), v2Scoped(t, "V2 transcript", []byte(v2ReviewApprove), nil); string(got) != string(want) {
			t.Errorf("transcript, label changes canonical:\n%s\nwant:\n%s", got, want)
		}
		wantCalls(t, run, append(slices.Clone(proposalCalls), reviewCalls...)...)
	})
}

func v2Run(t *testing.T, target newTarget, files map[string]string) (*scenario.Run, fakegithub.User, int) {
	t.Helper()
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: observedOn(t, target), Files: all})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
}

func workflowFile(content string) map[string]string {
	return map[string]string{".omnigrex/workflows/x.yaml": content}
}

// reviewAsApp submits a native review of the open Change Proposal's head as
// the bot of the installed App slug, through the fake's REST API, outside
// any MCP tool.
func reviewAsApp(run *scenario.Run, slug string, event githubapi.ReviewEvent, body string) error {
	client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
	if err != nil {
		return err
	}
	app, found := run.GitHub().App(slug)
	if !found {
		return fmt.Errorf("no App %s", slug)
	}
	token, err := client.CreateInstallationToken(context.Background(), run.GitHub().AppJWT(slug), app.InstallationID)
	if err != nil {
		return err
	}
	head := ""
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Number == pullRequest {
			head = pull.HeadSHA
		}
	}
	_, err = client.SubmitReview(context.Background(), token.Token, scenario.Owner, scenario.Repository, pullRequest, githubapi.ReviewRequest{Body: body, CommitID: head, Event: event})
	return err
}

// custom-two-stage-chain-via-event: Stages, outcomes, and the event carry
// the repository's own names. The build Stage's built outcome emits
// build.done, which activates inspect with the Issue, the Change Proposal at
// its head, and the triggering event from build (Q4, Q17). The inspect
// Stage's accepted outcome needs the Reviewer App's native approval of the
// head, which this Turn submits through the REST API, not a tool, since its
// outcome name is no portable verdict.
func TestCustomTwoStageChainViaEvent(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(customChain))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish("built", "Added the greeting."))
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error {
				return reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewApprove, "")
			}),
			scriptedagent.Finish("accepted", "The build matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		admissions := run.Effects().Admissions
		head := changeProposal(t, run.Effects()).HeadSHA
		want := []scenario.Admission{
			{Profile: baseline.Developer, Role: "DEVELOPER", Stage: "build", Inputs: []scenario.Input{scenario.IssueInput(workItem)}},
			{Profile: baseline.Reviewer, Role: "REVIEWER", Stage: "inspect", Inputs: []scenario.Input{
				scenario.IssueInput(workItem), scenario.PullRequestInput(pullRequest, head), scenario.EventInput("build.done", "build", head),
			}},
		}
		// The Profile provenance (V11, LL7) is asserted by
		// TestTurnRecordsProfileHash.
		for index := range admissions {
			admissions[index].ProfileSHA256 = ""
		}
		if fmt.Sprint(admissions) != fmt.Sprint(want) {
			t.Errorf("admissions = %+v, want %+v", admissions, want)
		}
		wantCalls(t, run,
			scriptedagent.Call{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "open_pr", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.Succeeded},
		)
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), `POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"`, completion)...)
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	})
}

// The inspect activation records the event that triggered it (plan section
// 3.4), and each Stage's Turns run in the Session of its own Participant
// (Q22): the developer and reviewer Participants, one Session each.
func TestChainedActivationRecordsItsTriggerAndParticipant(t *testing.T) {
	run, maintainer, issue, items := newRecordedRun(t, map[string]string{"x": customChain})
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish("built", "Added the greeting."))
	run.Script(baseline.Reviewer,
		scriptedagent.Hook(func(context.Context) error {
			return reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewApprove, "")
		}),
		scriptedagent.Finish("accepted", "The build matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()

	item := items.workItem(t)
	if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 2 {
		t.Fatalf("Work Item = %+v, want one Attempt with two activations", item)
	}
	build, inspect := item.Attempts[0].Activations[0], item.Attempts[0].Activations[1]
	if build.Stage != "build" || build.Trigger != "workflow.started" || build.Outcome != "built" {
		t.Errorf("first activation = %+v, want build, triggered by workflow.started, ended built", build)
	}
	if inspect.Stage != "inspect" || inspect.Trigger != "build.done" || inspect.Outcome != "accepted" || inspect.OutcomeHead != build.OutcomeHead {
		t.Errorf("second activation = %+v, want inspect, triggered by build.done, ended accepted at the built head %s", inspect, build.OutcomeHead)
	}
	if item.Attempts[0].State != repository.AttemptCompleted {
		t.Errorf("Attempt = %s, want COMPLETED", item.Attempts[0].State)
	}
	participants := map[string]repository.Participant{}
	for _, participant := range item.Participants {
		participants[participant.ID] = participant
	}
	developer, reviewer := participants[build.Participant], participants[inspect.Participant]
	if len(item.Participants) != 2 || developer.Profile != baseline.Developer || reviewer.Profile != baseline.Reviewer || developer.SessionID == reviewer.SessionID || developer.SessionID == "" {
		t.Errorf("Participants = %+v, want the developer's and the reviewer's, each with its own Session", item.Participants)
	}
}

// outcome-label-actions-ordered-idempotent: the on_start hook runs when the
// activation starts, before the Turn's work, and the outcome actions run in
// order after the declaration is consumed (Q14, Q19). A failed call is
// retried; a call whose response was lost after GitHub applied it is not
// applied again. With any of these faults the effects are exactly those
// without faults.
func TestOutcomeLabelActionsOrderedIdempotent(t *testing.T) {
	const labels = "/repos/acme/widgets/issues/1/labels"
	for name, fault := range map[string]*fakegithub.Fault{
		"without faults": nil,
		"a label addition that fails": {
			Method: http.MethodPost, Path: labels, Body: "work:published", Status: http.StatusBadGateway, Times: 1,
		},
		"a comment whose response is lost": {
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Body: "The Change Proposal is published", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		},
		"a label removal whose response is lost": {
			Method: http.MethodDelete, Path: labels + "/work:started", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(labelActions))
				var hits func() int
				if fault != nil {
					hits = run.GitHub().InjectFault(*fault)
				}
				var labelsDuringTurn []string
				scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
					labelsDuringTurn = issueLabelsOf(run)
					return nil
				}))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)

				if !slices.Contains(labelsDuringTurn, "work:started") {
					t.Errorf("Issue labels during the Turn = %q, want work:started of the on_start hook", labelsDuringTurn)
				}
				wantEffectSequence(t, run, []string{
					`POST /repos/acme/widgets/issues/1/labels labels="work:started"`,
					publication[0], publication[1],
					`DELETE /repos/acme/widgets/issues/1/labels/work:started labels="work:started"`,
					`POST /repos/acme/widgets/issues/1/labels labels="work:published"`,
					report,
					`POST /repos/acme/widgets/issues/1/labels labels="work:announced"`,
				})
				wantIssue(t, run, []string{completedLabel, bindingLabelX, "work:announced", "work:published"}, 1)
				if hits != nil && hits() != 1 {
					t.Errorf("the fault was hit %d times, want once: the scenario must exercise it", hits())
				}
			})
		})
	}
}

// When an action's retries are exhausted, the Work Item fails closed (Q14):
// no later action of the list runs, and Omnigrex stops calling GitHub for
// it, so the failure cannot loop.
func TestOutcomeActionRetryExhaustionFailsClosed(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(labelActions))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Fatalf("admissions = %+v, want the development Stage's: the Definition must bind", admissions)
		}
		for range 48 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		exhausted := hits()
		for range 24 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		if hits() != exhausted || exhausted < 2 {
			t.Errorf("the failing action was called %d times in two days and %d times a day later, want a few bounded retries and then none", exhausted, hits())
		}
		for _, line := range omnigrexMutations(run.Effects()) {
			if strings.Contains(line, "work:announced") || line == report {
				t.Errorf("Omnigrex mutation %s ran after an earlier action failed for good", line)
			}
		}
		if labels := issueLabelsOf(run); slices.Contains(labels, "work:published") || slices.Contains(labels, "work:started") {
			t.Errorf("Issue labels = %q, want the removal applied and the failing addition not", labels)
		}
	})
}

// role-cannot-declare-review-outcome (Q18), at both layers. A Definition
// that offers a Developer Profile's Stage a review outcome is rejected and
// reported when it is bound, so no Attempt starts; once fixed, binding
// again works. A Developer Turn that tries to approve nevertheless gets no
// review tool and no review outcome.
func TestRoleCannotDeclareReviewOutcome(t *testing.T) {
	t.Run("Definition", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			invalid := strings.Replace(reviewWorkflow, "        actions:\n          - omnigrex_event: proposal.published\n",
				"        actions:\n          - omnigrex_event: proposal.published\n      approved:\n        kind: review_approved\n        ends_attempt: true\n", 1)
			run, maintainer, issue := v2Run(t, target, workflowFile(invalid))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			if admissions := run.Effects().Admissions; len(admissions) != 0 {
				t.Errorf("admissions = %+v, want none", admissions)
			}
			wantOmnigrexMutations(t, run, removal(bindingLabelX), report)

			run.CommitDefaultBranch(maintainer, workflowFile(reviewWorkflow))
			scriptProposal(run)
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantIssue(t, run, []string{completedLabel, bindingLabelX}, 1)
		})
	})
	t.Run("Turn", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(reviewWorkflow))
			run.Script(baseline.Developer,
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
				scriptedagent.Finish(baseline.OutcomeApproved, "It is right."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantCalls(t, run,
				scriptedagent.Call{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
				scriptedagent.Call{Profile: baseline.Developer, Tool: "open_pr", Status: scriptedagent.Succeeded},
				scriptedagent.Call{Profile: baseline.Developer, Tool: "submit_review", Status: scriptedagent.Rejected},
				scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.ToolError},
			)
			wantNoReviewNorCompletion(t, run)
		})
	})
}

// review_approved needs the Reviewer App's native approval of the current
// head (Q5). The outcome name lgtm is no portable verdict, so the Turn's
// Finish submits no review of its own.
func TestReviewApprovedRefusedWithoutTheReviewersApprovalOfTheCurrentHead(t *testing.T) {
	lgtm := strings.ReplaceAll(reviewWorkflow, "      approved:\n", "      lgtm:\n")
	for name, review := range map[string]func(run *scenario.Run, maintainer fakegithub.User) error{
		"no review": func(*scenario.Run, fakegithub.User) error { return nil },
		"a human's approval": func(run *scenario.Run, maintainer fakegithub.User) error {
			return run.GitHub().SubmitReview(maintainer, pullRequest, githubapi.ReviewApprove, "")
		},
		"the Developer App's approval": func(run *scenario.Run, _ fakegithub.User) error {
			return reviewAsApp(run, scenario.DeveloperApp, githubapi.ReviewApprove, "")
		},
		"an approval of a stale head": func(run *scenario.Run, maintainer fakegithub.User) error {
			if err := reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewApprove, ""); err != nil {
				return err
			}
			_, err := run.GitHub().PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
			return err
		},
		"changes requested": func(run *scenario.Run, _ fakegithub.User) error {
			return reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewRequestChanges, "Name the file greeting.txt.")
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(lgtm))
				scriptProposal(run)
				var hookErr error
				run.Script(baseline.Reviewer,
					scriptedagent.Hook(func(context.Context) error { hookErr = review(run, maintainer); return hookErr }),
					scriptedagent.Finish("lgtm", "Looks good."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if hookErr != nil {
					t.Fatalf("the scenario's review setup failed: %v", hookErr)
				}
				if calls := run.AgentCalls(); len(calls) == 0 || calls[len(calls)-1] != (scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.ToolError}) {
					t.Errorf("agent calls = %+v, want the Reviewer's lgtm refused with a tool error", calls)
				}
				if slices.Contains(issueLabelsOf(run), completedLabel) {
					t.Error("the Work Item is COMPLETED without the Reviewer's approval of the current head")
				}
			})
		})
	}
}

// Stage status labels are mutually exclusive (Q19): while review is active,
// the Issue shows reviewing and not developing, and a developing label that
// a human adds during review does not survive it.
func TestStageStatusLabelsAreMutuallyExclusive(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(reviewWorkflow))
		var duringDevelopment, duringReview []string
		scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
			duringDevelopment = issueLabelsOf(run)
			return nil
		}))
		run.Script(baseline.Reviewer,
			scriptedagent.Hook(func(context.Context) error {
				duringReview = issueLabelsOf(run)
				return run.GitHub().AddLabel(maintainer, issue, developingLabel)
			}),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if !slices.Contains(duringDevelopment, developingLabel) || slices.Contains(duringDevelopment, reviewingLabel) {
			t.Errorf("Issue labels during development = %q, want developing and not reviewing", duringDevelopment)
		}
		if !slices.Contains(duringReview, reviewingLabel) || slices.Contains(duringReview, developingLabel) {
			t.Errorf("Issue labels during review = %q, want reviewing and not developing", duringReview)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	})
}

// The repository's GitHub settings file renames the COMPLETED label (Q19);
// an invalid settings file rejects the binding (Q7).
func TestSettingsFileOverridesTheCompletedLabel(t *testing.T) {
	const settings = ".omnigrex/github.yaml"
	onTargets(t, func(t *testing.T, target newTarget) {
		files := workflowFile(walkingSkeleton)
		files[settings] = "version: 1\nlabels:\n  completed: done:shipped\n"
		run, maintainer, issue := v2Run(t, target, files)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantOmnigrexMutations(t, run, append(slices.Clone(publication), `POST /repos/acme/widgets/issues/1/labels labels="done:shipped"`)...)
		wantIssue(t, run, []string{"done:shipped", bindingLabelX}, 0)
	})
	onTargets(t, func(t *testing.T, target newTarget) {
		files := workflowFile(walkingSkeleton)
		files[settings] = "version: 1\nlabels:\n  complete: done:shipped\n"
		run, maintainer, issue := v2Run(t, target, files)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if admissions := run.Effects().Admissions; len(admissions) != 0 {
			t.Errorf("admissions with an invalid settings file = %+v, want none", admissions)
		}
		wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
	})
}

// The proposal.published event is emitted atomically with the consumption
// of the development Stage's result (Q4, Q14): no stored state ever has the
// development activation's result consumed without the review activation,
// or the review activation without the consumed result. A consumption whose
// write fails is retried and activates review once, and replayed deliveries
// activate nothing more.
func TestChainingEventIsAtomicWithResultConsumption(t *testing.T) {
	repositories := repositorymemory.New()
	items := &chainingWorkItems{WorkItems: repositories.WorkItems, t: t, failNext: 1}
	repositories.WorkItems = items
	run := scenario.New(t, scenario.Config{Target: observed(t, repositories), Files: map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
		".omnigrex/workflows/x.yaml":  reviewWorkflow,
	}})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	issue := run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	for _, delivery := range run.GitHub().Deliveries() {
		run.Redeliver(delivery.ID)
	}
	run.Step()
	settle(run)

	if items.failed() != 1 {
		t.Fatalf("the injected consumption failure was hit %d times, want once: the scenario must exercise it", items.failed())
	}
	var reviews []scenario.Admission
	for _, admission := range run.Effects().Admissions {
		if admission.Stage == "review" {
			reviews = append(reviews, admission)
		}
	}
	if len(reviews) != 1 {
		t.Errorf("review admissions = %+v, want exactly one", reviews)
	}
	wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
}

// chainingWorkItems checks the chaining invariant on every stored Work Item
// and fails, before writing, the first failNext writes that activate review.
type chainingWorkItems struct {
	repository.WorkItems
	t *testing.T

	mutex    sync.Mutex
	failNext int
	failures int
}

var errInjectedWrite = errors.New("injected write failure")

func (items *chainingWorkItems) failed() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.failures
}

func (items *chainingWorkItems) intercept(ctx context.Context, item repository.WorkItem) error {
	stored, err := items.WorkItems.Get(ctx, item.ID)
	if err != nil || activations(stored, "review") != 0 || activations(item, "review") == 0 {
		return nil
	}
	items.mutex.Lock()
	defer items.mutex.Unlock()
	if items.failNext > 0 {
		items.failNext--
		items.failures++
		return errInjectedWrite
	}
	return nil
}

func (items *chainingWorkItems) check(saved repository.WorkItem) {
	for _, attempt := range saved.Attempts {
		consumed, reviews := false, 0
		for _, activation := range attempt.Activations {
			if activation.Stage == "development" && activation.State == repository.ActivationEnded && activation.Outcome == baseline.OutcomePublished {
				consumed = true
			}
			if activation.Stage == "review" {
				reviews++
			}
		}
		if consumed != (reviews == 1) || reviews > 1 {
			items.t.Errorf("stored Attempt %+v has the development result consumed %t with %d review activations, want both or neither, once", attempt, consumed, reviews)
		}
	}
}

func (items *chainingWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if err := items.intercept(ctx, item); err != nil {
		return repository.WorkItem{}, err
	}
	saved, err := items.WorkItems.Save(ctx, item)
	if err == nil {
		items.check(saved)
	}
	return saved, err
}

func (items *chainingWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if err := items.intercept(ctx, item); err != nil {
		return repository.WorkItem{}, err
	}
	saved, err := items.WorkItems.SaveFenced(ctx, item, fence)
	if err == nil {
		items.check(saved)
	}
	return saved, err
}

func activations(item repository.WorkItem, stage string) int {
	count := 0
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.Stage == stage {
				count++
			}
		}
	}
	return count
}

// settle lets retries and effect jobs run: past the result retry delay and
// any action backoff of an hour.
func settle(run *scenario.Run) {
	for range 12 {
		run.AdvanceClock(5 * time.Minute)
		run.Step()
	}
}

func issueLabelsOf(run *scenario.Run) []string {
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == workItem {
			return slices.Clone(issue.Labels)
		}
	}
	return nil
}

// wantEffectSequence compares the Omnigrex mutations, without the COMPLETED
// projection, whose position is free, with want, and wants COMPLETED once.
func wantEffectSequence(t *testing.T, run *scenario.Run, want []string) {
	t.Helper()
	var got []string
	completions := 0
	for _, line := range omnigrexMutations(run.Effects()) {
		if line == completion {
			completions++
			continue
		}
		got = append(got, line)
	}
	if !slices.Equal(got, want) || completions != 1 {
		t.Errorf("Omnigrex mutations without COMPLETED =\n  %s\nwant\n  %s\nand COMPLETED %d times, want once", strings.Join(got, "\n  "), strings.Join(want, "\n  "), completions)
	}
}

func wantNoReviewNorCompletion(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, admission := range run.Effects().Admissions {
		if admission.Role == "REVIEWER" {
			t.Errorf("admission %+v, want no Reviewer Turn", admission)
		}
	}
	for _, pull := range run.Effects().GitHub.PullRequests {
		if len(pull.Reviews) != 0 {
			t.Errorf("Pull Request #%d has reviews %+v, want none", pull.Number, pull.Reviews)
		}
	}
	if slices.Contains(issueLabelsOf(run), completedLabel) {
		t.Error("the Work Item is COMPLETED")
	}
}

// A Stage without max_activations_per_attempt activates at most once per
// Attempt, V3's default budget of 1 (Q11), which replaced V2's temporary
// once-per-Attempt bound: an omnigrex_event that would activate a Stage a
// second time in the same Attempt is not admitted and is recorded, and the
// Work Item moves to Human Handoff. A Definition whose Stage re-triggers
// itself, or whose two Stages trigger each other, cannot loop: the run
// reaches quiescence with each Stage activated once.
func TestTheDefaultBudgetBoundsEveryLoop(t *testing.T) {
	selfLoop := strings.Replace(strings.Replace(walkingSkeleton,
		"      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: work.again\n", 1),
		"        ends_attempt: true\n", "        actions:\n          - omnigrex_event: work.again\n", 1)
	cycle := strings.Replace(strings.Replace(reviewWorkflow,
		"      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: review.done\n", 1),
		"        kind: review_approved\n        ends_attempt: true\n", "        kind: review_approved\n        actions:\n          - omnigrex_event: review.done\n", 1)
	for name, tc := range map[string]struct {
		definition string
		stages     []string
		review     bool
	}{
		"a Stage that re-triggers itself":    {definition: selfLoop, stages: []string{"development"}},
		"two Stages that trigger each other": {definition: cycle, stages: []string{"development", "review"}, review: true},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(tc.definition, "work.again")+strings.Count(tc.definition, "review.done") != 2 {
				t.Fatalf("the fixture Definition does not both emit and subscribe to its loop event:\n%s", tc.definition)
			}
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(tc.definition))
				// One script per Stage: a second activation would prompt a
				// Turn without a script and fail the Run.
				scriptProposal(run)
				if tc.review {
					run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
				}
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				before := len(run.Effects().Mutations)
				settle(run)

				var stages []string
				for _, admission := range run.Effects().Admissions {
					stages = append(stages, admission.Stage)
				}
				if !slices.Equal(stages, tc.stages) {
					t.Errorf("admitted Stages = %q, want %q: each Stage at most once per Attempt", stages, tc.stages)
				}
				if after := len(run.Effects().Mutations); after != before {
					t.Errorf("GitHub mutations grew from %d to %d after quiescence", before, after)
				}
				if labels := issueLabelsOf(run); slices.Contains(labels, completedLabel) || !slices.Contains(labels, humanHandoffLabel) {
					t.Errorf("Issue labels = %q, want the Work Item in Human Handoff, not COMPLETED", labels)
				}
			})
		})
	}
}
