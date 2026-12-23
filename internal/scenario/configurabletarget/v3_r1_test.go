package configurabletarget_test

// Phase-two slice V3, review fix round 1 (plan sections 3.8-3.12; Q5, Q11,
// Q12, Q14, Q19). The scenarios run on every readable target (memory, and
// postgres in the integration tier), except T6, which composes the memory
// target with its own Role Policy. They are written before the fixes; T1,
// T5, T6, and T7 are red until then, T3 is a guard.
//
//   - T1 (C1): a Turn that fenced recovery stopped, after its worker died or
//     lost its lease, failed in the runtime: its activation hands off with
//     cause TURN_FAILED, whose detail names the recovery, unless recovery
//     could not reconcile its mutations (MUTATIONS_UNRECONCILED). Recovery
//     is never NO_OUTCOME (decision 8).
//   - T3 (J3): the activation budget counts pending activations, refuses an
//     on_start event that would activate its own Stage again before the
//     Turn is submitted, and hands off while another activation is active
//     (decision 2), with the refused Stage's on_limit_exhausted hook.
//   - T5 (C2): a FAILED effect blocks the queue only while its Attempt is
//     ACTIVE. Once the Attempt is in Human Handoff, its hooks run in order
//     after an earlier effect that failed for good, a failing hook action
//     does not stop the next one, and the failure stays recorded (Q14).
//   - T6 (C3): review evidence comes from the review activation itself,
//     also when an on_start event without a revision triggered it: the
//     watermark is captured from the Work Item's associated Change Proposal
//     whenever there is one, so an approval from before the activation is
//     no evidence; a review activation with no watermark captured declares
//     no review outcome.
//   - T7 (C-N2): the projection manages the COMPLETED and Human Handoff
//     labels in every state of the latest Attempt: an ACTIVE Attempt has
//     neither, with or without Stage status labels, and the two never
//     coexist, whoever added the other one.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/memorytarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// T1 (red): a Turn whose worker lost it is ended by fenced recovery once its
// lease expired; recovery reconciled every mutation, the published Change
// Proposal among them, and found no declaration. The Turn failed in the
// runtime, so the Work Item moves to Human Handoff with cause TURN_FAILED,
// naming the recovery, never NO_OUTCOME, and the Turn is not retried.
func TestARecoveredTurnHandsOffTurnFailed(t *testing.T) {
	t.Parallel()
	withStatusLabel := strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: omnigrex:developing}\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(withStatusLabel))
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."), scriptedagent.WorkerLost())
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %+v while the lost Turn is inside its lease, want one ACTIVE Attempt", item.Attempts)
		}
		// A day is longer than any execution lease of the targets.
		run.AdvanceClock(24 * time.Hour)
		run.Step()
		settle(run)

		attempt := wantHandoff(t, mustRead(t, read), repository.HandoffTurnFailed)
		if len(attempt.Activations) != 1 || attempt.Activations[0].Outcome != "" || attempt.Handoff.Activation != attempt.Activations[0].ID {
			t.Errorf("activations %+v, Handoff %+v, want the one development activation, without an outcome, named by the Handoff", attempt.Activations, attempt.Handoff)
		}
		if !strings.Contains(strings.ToLower(attempt.Handoff.Detail), "recover") {
			t.Errorf("Handoff detail %q, want it to name the recovery that stopped the Turn", attempt.Handoff.Detail)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions = %+v, want the one lost Turn, never retried", admissions)
		}
		wantIssue(t, run, sortedLabels([]string{humanHandoffLabel, bindingLabelX}), 0)
	})
}

// budgetPendingWorkflow's development outcome emits two events, each of
// which triggers the check Stage, whose budget is the default 1.
const budgetPendingWorkflow = "version: 1\n" + formerDefaultStates + `stages:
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
          - omnigrex_event: check.first
          - omnigrex_event: check.second
  check:
    profile: reviewer
    instructions: Check the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: check.first
      - omnigrex_event: check.second
    on_limit_exhausted:
      - github_label_add: work:check-limit
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// T3 (guard), as the V5 queue changed it (Q15, decision 3 of the V5
// tests): of two events that one outcome emits for a Stage with a budget of
// 1, the second supersedes the pending activation of the first, which ends
// dropped without having run and so uses no budget, and the check runs
// once, for the second event.
func TestASecondEventSupersedesThePendingActivationOfItsStage(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(budgetPendingWorkflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "check"}) {
			t.Errorf("admitted Stages = %q, want development and one check", stages)
		}
		activations := item.Attempts[0].Activations
		if len(activations) != 3 || activations[1].Dropped != repository.DropSuperseded || activations[1].Outcome != "" || activations[2].Outcome != baseline.OutcomeApproved {
			t.Fatalf("activations = %+v, want development, the first check superseded, and the second check approved", activations)
		}
		if len(item.Events) != 2 || item.Events[0].Activation != activations[1].ID || item.Events[1].Activation != activations[2].ID || item.Events[1].Refusal != "" {
			t.Errorf("events = %+v, want each event activating its check, none refused", item.Events)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, completedLabel}), 0)
	})
}

// T3 (guard): an on_start event that would activate its own Stage again is
// refused by a budget of 1, which the starting activation uses: the Work
// Item moves to Human Handoff when the activation starts, before its Turn
// is submitted, so no Turn runs.
func TestAnOnStartEventOverTheBudgetHandsOffBeforeTheTurn(t *testing.T) {
	t.Parallel()
	selfStart := strings.Replace(strings.Replace(walkingSkeleton,
		"      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: work.again\n", 1),
		"    profile: developer\n", "    profile: developer\n    on_start:\n      - omnigrex_event: work.again\n    on_limit_exhausted:\n      - github_label_add: work:start-limit\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(selfStart))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		if admissions := run.Effects().Admissions; len(admissions) != 0 {
			t.Errorf("admissions = %+v, want none: the handoff precedes the Turn's submission", admissions)
		}
		if slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool { return effect.Kind == "submit_turn" }) {
			t.Errorf("effects = %+v, want no Turn submission queued", item.Effects)
		}
		if len(attempt.Activations) != 1 || len(item.Events) != 1 || item.Events[0].Name != "work.again" ||
			item.Events[0].Refusal != repository.RefusalBudgetExhausted || attempt.Handoff.Event != item.Events[0].ID ||
			attempt.Handoff.Activation != attempt.Activations[0].ID {
			t.Errorf("activations %+v, events %+v, Handoff %+v, want the one development activation whose on_start work.again was refused and named by the Handoff",
				attempt.Activations, item.Events, attempt.Handoff)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel, "work:start-limit"}), 0)
	})
}

// budgetWhileActiveWorkflow's review Stage, when it starts, emits an event
// that would activate development again, whose budget of 1 is used.
const budgetWhileActiveWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: development.again
    on_limit_exhausted:
      - github_label_add: work:development-limit
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    status: {github_label: omnigrex:reviewing}
    on_start:
      - omnigrex_event: development.again
    on_limit_exhausted:
      - github_label_add: work:review-limit
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// T3 (guard): a refusal hands off even while another activation is active
// (decision 2): the review activation is active when its on_start event is
// refused by development's used budget, and the Work Item moves to Human
// Handoff at once, with development's on_limit_exhausted hook, not the
// active review's. The review Turn never runs and its status label is gone.
func TestARefusalHandsOffWhileAnotherActivationIsActive(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(budgetWhileActiveWorkflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want development only", stages)
		}
		if len(attempt.Activations) != 2 || attempt.Activations[1].Stage != "review" {
			t.Fatalf("activations = %+v, want development and review", attempt.Activations)
		}
		review := attempt.Activations[1]
		refused := slices.IndexFunc(item.Events, func(event repository.Event) bool { return event.ID == attempt.Handoff.Event })
		if refused < 0 {
			t.Fatalf("Handoff %+v names no event of %+v", attempt.Handoff, item.Events)
		}
		if event := item.Events[refused]; event.Name != "development.again" || event.Refusal != repository.RefusalBudgetExhausted || event.SourceActivation != review.ID {
			t.Errorf("refused event = %+v, want review's on_start development.again refused BUDGET_EXHAUSTED", event)
		}
		if attempt.Handoff.Activation != review.ID {
			t.Errorf("Handoff = %+v, want it to name the review activation that emitted the refused event", attempt.Handoff)
		}
		mutations := omnigrexMutations(run.Effects())
		if countLines(mutations, labelAddition("work:development-limit")) != 1 || countLines(mutations, labelAddition("work:review-limit")) != 0 {
			t.Errorf("Omnigrex mutations = %q, want development's on_limit_exhausted label once and none of review's", mutations)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel, "work:development-limit"}), 0)
	})
}

// hookOrderWorkflow's development outcome adds a label before it emits an
// event that its own used budget refuses, so the outcome's action is queued
// before the Human Handoff's hooks: on_limit_exhausted adds a label, and
// on_handoff adds a label and comments.
var hookOrderWorkflow = strings.Replace(strings.Replace(strings.Replace(walkingSkeleton,
	"version: 1\n", "version: 1\non_handoff:\n  - github_label_add: work:handed-off\n  - github_comment: A human needs to take over.\n", 1),
	"      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n      - omnigrex_event: work.again\n", 1),
	"        ends_attempt: true\n",
	"        actions:\n          - github_label_add: work:published\n          - omnigrex_event: work.again\n    on_limit_exhausted:\n      - github_label_add: work:limit\n", 1)

// failingHooksOf drives hookOrderWorkflow with GitHub refusing the label
// additions of labels for good, until every effect ended, and returns the
// Run, the reader of its Work Item, and the GitHub calls each fault hit.
func failingHooksOf(t *testing.T, target readableTarget, labels ...string) (*scenario.Run, workItemReader, []func() int) {
	t.Helper()
	run, maintainer, issue, read := readableRun(t, target, workflowFile(hookOrderWorkflow))
	var hits []func() int
	for _, label := range labels {
		hits = append(hits, run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: label, Status: http.StatusBadGateway, Times: -1,
		}))
	}
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	// Eight tries of each failing effect take a little over two hours.
	for range 2 * 48 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	return run, read, hits
}

// wantEffectsInOrder requires that the effects of item ran, DONE or FAILED,
// in want's order, and that each FAILED one keeps its tries and its cause.
func wantEffectsInOrder(t *testing.T, item repository.WorkItem, want ...string) {
	t.Helper()
	var got []string
	for _, effect := range item.Effects {
		switch effect.State {
		case repository.EffectDone, repository.EffectFailed:
			if effect.Kind != "submit_turn" {
				got = append(got, effect.Value+" "+string(effect.State))
			}
		default:
			t.Errorf("effect %+v, want every effect DONE or FAILED once the queue drained", effect)
		}
		if effect.State == repository.EffectFailed && (effect.Tries != 8 || effect.LastError == "" || effect.FinishedAt.IsZero()) {
			t.Errorf("FAILED effect %+v, want its eight tries, its last error, and its finish time recorded", effect)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("effects that ran = %q, want %q in queue order", got, want)
	}
}

// T5 (red): the outcome's action, queued before the LIMIT_EXHAUSTED Human
// Handoff, fails for good. The handoff already happened, so the failure
// causes no second one and blocks nothing: the on_limit_exhausted and
// on_handoff hooks run after it, in order, and the failure stays recorded.
func TestAFailedActionQueuedBeforeAHandoffDoesNotBlockItsHooks(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, read, hits := failingHooksOf(t, target, "work:published")
		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		if attempt.Handoff.Effect != "" {
			t.Errorf("Handoff = %+v, want the exhausted limit, not the failed action", attempt.Handoff)
		}
		wantEffectsInOrder(t, item, "work:published FAILED", "work:limit DONE", "work:handed-off DONE", handoffComment+" DONE")
		if hits[0]() != 8 {
			t.Errorf("the failing action was called %d times, want 8", hits[0]())
		}
		if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
			t.Errorf("on_handoff comments = %q, want one", bodies)
		}
		wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel, "work:handed-off", "work:limit"}), 1)
	})
}

// T5 (red): a hook action that fails for good does not stop the hook
// actions after it: the on_limit_exhausted label fails, and both on_handoff
// actions run after it; then the first on_handoff action fails, and the
// on_handoff comment still runs. No failure causes another handoff.
func TestAFailingHookActionDoesNotStopTheNextOne(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		failing []string
		ran     []string
		labels  []string
	}{
		"on_limit_exhausted": {
			failing: []string{"work:limit"},
			ran:     []string{"work:published DONE", "work:limit FAILED", "work:handed-off DONE", handoffComment + " DONE"},
			labels:  []string{bindingLabelX, humanHandoffLabel, "work:handed-off", "work:published"},
		},
		"on_handoff": {
			failing: []string{"work:handed-off"},
			ran:     []string{"work:published DONE", "work:limit DONE", "work:handed-off FAILED", handoffComment + " DONE"},
			labels:  []string{bindingLabelX, humanHandoffLabel, "work:limit", "work:published"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, read, hits := failingHooksOf(t, target, tc.failing...)
				item := mustRead(t, read)
				if attempt := wantHandoff(t, item, repository.HandoffLimitExhausted); attempt.Handoff.Effect != "" {
					t.Errorf("Handoff = %+v, want the exhausted limit, not the failed hook action", attempt.Handoff)
				}
				wantEffectsInOrder(t, item, tc.ran...)
				if hits[0]() != 8 {
					t.Errorf("the failing hook action was called %d times, want 8", hits[0]())
				}
				if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
					t.Errorf("on_handoff comments = %q, want one", bodies)
				}
				wantIssue(t, run, sortedLabels(tc.labels), 1)
			})
		})
	}
}

// startReviewWorkflow's review Stage is triggered by the development Stage's
// on_start event, which carries no revision, so the review Turn has no
// change_proposal input; its evidence is still the Work Item's associated
// Change Proposal. lgtm is no portable verdict, so the review Turn submits
// no review of its own.
const startReviewWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    on_start:
      - omnigrex_event: review.requested
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  review:
    profile: reviewer
    instructions: Review the Work Item's Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: review.requested
    outcomes:
      lgtm:
        kind: review_approved
        ends_attempt: true
`

// reviewerWithoutAChangeProposal is the built-in Role Policy whose Reviewer
// may run a Turn without a Change Proposal in its scope.
func reviewerWithoutAChangeProposal(t *testing.T) role.PolicyCatalog {
	t.Helper()
	builtin := role.BuiltinPolicyCatalog()
	var policies []role.Policy
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		if id == role.Reviewer {
			policy.RequiresChangeProposal = false
		}
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// composedRunWithPolicies is composedRun with catalog as the Role Policy of
// both the gateway and the coordinator.
func composedRunWithPolicies(t *testing.T, composed *composition, catalog role.PolicyCatalog, files map[string]string) (*scenario.Run, fakegithub.User, int) {
	t.Helper()
	composed.t = t
	composed.repositories = repositorymemory.New()
	composed.items = &recordedWorkItems{WorkItems: composed.repositories.WorkItems, t: t}
	composed.repositories.WorkItems = composed.items
	factory := memorytarget.New(memorytarget.Config{
		Routes: []turnexecution.ResultRoute{coordinator.ResultRoute}, Policies: catalog, Capabilities: configurabletarget.Capabilities,
		Coordinator: func(ports memorytarget.Ports) (memorytarget.Coordinator, error) {
			return composed.compose(ports, catalog)
		},
	})
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: factory, Files: all})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
}

// T6 (red): a review activation that an on_start event without a revision
// triggered has the Work Item's associated Change Proposal as its evidence,
// so the Reviewer App's approval of the current head from before the
// activation started is no evidence for it (V3 carry-over 5): the
// declaration is refused and the activation ends without an outcome.
//
// This is defense in depth. Production is also protected by the built-in
// Reviewer policy's RequiresChangeProposal: a review Turn without a Change
// Proposal in its scope, as this one has, gets every tool refused by the
// gateway (validToolScope in internal/mcp/github), complete_stage included,
// before any evidence is read. The coordinator's own evidence rule must not
// depend on that gateway rule, so the scenario runs on the memory target
// with a Reviewer policy that does not require a Change Proposal, where only
// the activation's review watermark decides.
func TestReviewEvidenceOfAnActivationWithoutARevisionIsItsOwn(t *testing.T) {
	t.Parallel()
	composed := &composition{}
	run, maintainer, issue := composedRunWithPolicies(t, composed, reviewerWithoutAChangeProposal(t), workflowFile(startReviewWorkflow))
	var hookErr error
	scriptProposal(run, scriptedagent.Hook(func(context.Context) error {
		hookErr = reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewApprove, "Approved early.")
		return hookErr
	}))
	run.Script(baseline.Reviewer, scriptedagent.Finish("lgtm", "Looks good."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	if hookErr != nil {
		t.Fatalf("the scenario's early approval failed: %v", hookErr)
	}

	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
		t.Fatalf("admitted Stages = %q, want development and review", stages)
	}
	if calls := run.AgentCalls(); len(calls) == 0 || calls[len(calls)-1] != (scriptedagent.Call{Profile: baseline.Reviewer, Tool: "complete_stage", Status: scriptedagent.ToolError}) {
		t.Errorf("agent calls = %+v, want the Reviewer's lgtm refused with a tool error", calls)
	}
	attempt := wantHandoff(t, mustRead(t, composed.items.read), repository.HandoffNoOutcome)
	if review := attempt.Activations[1]; review.Stage != "review" || review.Outcome != "" || attempt.Handoff.Activation != review.ID {
		t.Errorf("review activation %+v, Handoff %+v, want the review without an outcome, named by the Handoff", review, attempt.Handoff)
	}
	wantIssue(t, run, sortedLabels([]string{bindingLabelX, humanHandoffLabel}), 0)
}

// T7 (red): while the Attempt is ACTIVE, the projection removes a Human
// Handoff or COMPLETED label that a human added, for a Stage with a status
// label and for one without; once the Attempt ends, its own projected label
// is the only one of the two on the Issue.
func TestTheProjectionManagesTheHandoffAndCompletedLabelsInEveryState(t *testing.T) {
	t.Parallel()
	withStatusLabel := strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: omnigrex:developing}\n", 1)
	for name, tc := range map[string]struct {
		definition string
		active     []string
	}{
		"with a status label":    {definition: withStatusLabel, active: []string{developingLabel, bindingLabelX}},
		"without a status label": {definition: walkingSkeleton, active: []string{bindingLabelX}},
	} {
		t.Run(name, func(t *testing.T) {
			for ending, end := range map[string]struct {
				script []scriptedagent.Intent
				ended  []string
			}{
				"completed": {
					script: []scriptedagent.Intent{scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue.")},
					ended:  []string{bindingLabelX, completedLabel},
				},
				"handed off": {ended: []string{bindingLabelX, humanHandoffLabel}},
			} {
				t.Run(ending, func(t *testing.T) {
					onReadableTargets(t, func(t *testing.T, target readableTarget) {
						run, maintainer, issue, _ := readableRun(t, target, workflowFile(tc.definition))
						for _, stale := range []string{humanHandoffLabel, completedLabel} {
							run.AddLabel(maintainer, issue, stale)
						}
						var active []string
						script := append(slices.Clone(end.script), scriptedagent.Hook(func(context.Context) error {
							active = issueLabelsOf(run)
							return nil
						}))
						if end.script != nil {
							script = append(script, scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
						} else {
							script = append(script, scriptedagent.Finish("shipped", "Shipped it."))
						}
						run.Script(baseline.Developer, script...)
						run.AddLabel(maintainer, issue, bindingLabelX)
						run.Step()
						settle(run)

						if slices.Sort(active); !slices.Equal(active, sortedLabels(tc.active)) {
							t.Errorf("Issue labels while the Attempt is ACTIVE = %q, want %q: no Human Handoff or COMPLETED label", active, sortedLabels(tc.active))
						}
						if labels := sortedLabels(issueLabelsOf(run)); !slices.Equal(labels, sortedLabels(end.ended)) {
							t.Errorf("Issue labels once the Attempt ended = %q, want %q", labels, sortedLabels(end.ended))
						}
					})
				})
			}
		})
	}
}

func sortedLabels(labels []string) []string {
	sorted := slices.Clone(labels)
	slices.Sort(sorted)
	return sorted
}
