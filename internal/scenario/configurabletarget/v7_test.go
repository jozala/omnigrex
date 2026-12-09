package configurabletarget_test

// Phase-two slice V7 (plan sections 3.7-3.11; Q5, Q11, Q12, Q14, Q19, Q28):
// lifecycle robustness. The scenarios run on every target (memory, and
// postgres in the integration tier); a scenario that reads the Work Item
// runs on every readable target. They are written from the plan before the
// implementation. The infrastructure retry limit's scenarios, which need
// the deployment's configuration, are in v7_deployment_test.go, and the
// Participant retention of an ended Work Item, which only the PostgreSQL
// platform keeps, in v7_retention_integration_test.go.
//
// The Definition vocabulary is the one of
// internal/coordinator/definition/v7_test.go.
//
// Expected behaviour of the targets, beside V6's:
//
//   - Closing the Issue ends the Work Item from any state (Q12): an ACTIVE
//     Attempt moves to the final state CANCELLED (repository.AttemptCancelled)
//     with no Handoff, every activation of it ENDED, a live Turn stopped
//     before it can hand off (its complete_stage is refused or never
//     reached), an open wait closed (Wait.Closed) so no answer continues it,
//     and every effect of the Attempt that has not taken effect never runs:
//     no effect stays PENDING and Omnigrex makes no further call for one.
//     The Workflow's on_cancel actions then run once (Q19). The projection
//     removes the Stage status label and the waiting label; it never shows
//     COMPLETED or Human Handoff for a cancelled Attempt. The Change Proposal
//     stays open (DIVERGENCES entry 10). A COMPLETED or handed-off Attempt
//     stays as it is, and on_cancel does not run for it.
//   - A cancelled Work Item is dormant: reopening the Issue starts nothing,
//     and neither does human input. A binding label added while the Issue is
//     closed starts nothing. After the reopen, a maintainer's binding label
//     (removed and added again) starts a new Attempt with workflow.started,
//     in the Work Item's one collaboration (carry-over 6: one collaboration
//     owner per Work Item), whose clarification works as in a first Attempt.
//     V5's human triggers start it too.
//   - blocked moves the Work Item to Human Handoff with cause BLOCKED
//     (repository.HandoffBlocked), its Handoff naming the declaring
//     activation, which records the outcome and its summary as the reason;
//     on_handoff runs once, and nothing is retried.
//   - done records its outcome without a head; with ends_attempt it
//     completes the Attempt once its actions took effect, without a Change
//     Proposal; without it, its omnigrex_event actions chain as any outcome's
//     do, into the same Participant and Agent Session for a Stage of the same
//     Agent Profile (Q22).
//   - An action with ignore_failure whose bounded retries are exhausted ends
//     FAILED, recorded with its tries and last error, and blocks nothing: the
//     effects after it run, the Attempt goes on, and no Human Handoff follows
//     (Q14). An ignored on_start failure does not stop the Turn.

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The V7 states the repository records, as the plan names them; written as
// typed literals so the scenarios compile before the constants exist.
const (
	attemptCancelled = repository.AttemptState("CANCELLED")
	handoffBlocked   = repository.HandoffCause("BLOCKED")
)

const (
	// cancelComment is the on_cancel comment of cancelWorkflow.
	cancelComment = "Omnigrex stopped its work because the Issue was closed."
	// blockedReason is the summary a blocked Developer declares.
	blockedReason = "The Issue does not say which greeting to add."
)

var (
	// v7BlockedWorkflow is v3Workflow whose development and review Stages
	// may each declare blocked.
	v7BlockedWorkflow = strings.Replace(strings.Replace(v3Workflow,
		"          - omnigrex_event: proposal.published\n",
		"          - omnigrex_event: proposal.published\n      blocked:\n        kind: blocked\n", 1),
		"          - omnigrex_event: review.changes_requested\n",
		"          - omnigrex_event: review.changes_requested\n      blocked:\n        kind: blocked\n", 1)

	// cancelWorkflow is reviewWorkflow with an on_cancel hook.
	cancelWorkflow = strings.Replace(reviewWorkflow, "version: 1\n",
		"version: 1\non_cancel:\n  - github_label_add: work:cancelled\n  - github_comment: "+cancelComment+"\n", 1)

	// v7BlockedSetup is blocked-outcome-handoff's setup: v3Setup with
	// v7BlockedWorkflow.
	v7BlockedSetup = baseline.Setup{
		StartLabel:  bindingLabelX,
		ResumeLabel: legacyStartLabel,
		Files: map[string]string{
			".omnigrex/team/developer.md": developerProfile,
			".omnigrex/team/reviewer.md":  reviewerProfile,
			".omnigrex/workflows/x.yaml":  v7BlockedWorkflow,
			settingsFile:                  v3Settings,
		},
	}
)

// settleForADay lets every retry, timeout, and effect job run.
func settleForADay(run *scenario.Run) {
	settle(run)
	for range 24 {
		run.AdvanceClock(time.Hour)
		run.Step()
	}
}

func setupScenario(t *testing.T, setup baseline.Setup, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(setup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// TestV7Baseline plays closure-mid-activity and blocked-outcome-handoff on
// every target: V7's specified transcripts, with the order of Omnigrex
// label changes and comments within a run of them free (DIVERGENCES entry
// 6), and the legacy goldens under the reviewed V7 scope rules of
// v7_parity_test.go. infra-retry-limit is in v7_deployment_test.go.
func TestV7Baseline(t *testing.T) {
	for name, setup := range map[string]baseline.Setup{
		"closure-mid-activity":    v3Setup,
		"blocked-outcome-handoff": v7BlockedSetup,
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.Play(t, setupScenario(t, setup, name), observedOn(t, target))
				settle(run)
				specified := v7Baselines[name].specified
				if got, want := v3Scoped(t, "V7 replay", run.Transcript(), nil), v3Scoped(t, "V7 transcript", []byte(specified), nil); string(got) != string(want) {
					t.Errorf("transcript, Omnigrex label changes and comments canonical within each run:\n%s\nwant:\n%s", got, want)
				}
				compareV7WithLegacyGolden(t, name, run.Transcript())
			})
		})
	}
}

// wantCancelled checks that the Work Item's latest Attempt is CANCELLED
// without a Handoff, every activation of it ENDED, and no effect of it
// PENDING, and returns the Attempt.
func wantCancelled(t *testing.T, item repository.WorkItem) repository.Attempt {
	t.Helper()
	if len(item.Attempts) == 0 {
		t.Fatal("the Work Item has no Attempt")
	}
	attempt := item.Attempts[len(item.Attempts)-1]
	if attempt.State != attemptCancelled || attempt.Handoff != nil {
		t.Fatalf("Attempt = %+v with Handoff %+v, want it CANCELLED without a Handoff", attempt, attempt.Handoff)
	}
	for _, activation := range attempt.Activations {
		if activation.State != repository.ActivationEnded {
			t.Errorf("activation %+v of the cancelled Attempt, want it ENDED", activation)
		}
	}
	for _, effect := range item.Effects {
		if effect.Attempt == attempt.Number && effect.State == repository.EffectPending {
			t.Errorf("effect %+v of the cancelled Attempt is PENDING, want it ended", effect)
		}
	}
	return attempt
}

// wantNoSucceededDeclaration checks that no complete_stage call succeeded.
func wantNoSucceededDeclaration(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, call := range run.AgentCalls() {
		if call.Tool == "complete_stage" && call.Status == scriptedagent.Succeeded {
			t.Errorf("agent call %+v succeeded, want the stopped Turn's declaration refused or never made", call)
		}
	}
}

// closeDuringTheTurn scripts the Developer's Turn that opens the Change
// Proposal and, while the Turn is live, has the maintainer close the Issue
// and lets the target handle the closure, as closure-mid-activity does,
// before the Turn tries to hand off.
func closeDuringTheTurn(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Hook(func(ctx context.Context) error {
			if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
				return err
			}
			return run.StepOthers(ctx)
		}),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."),
	)
	// Scripted so that a review the closure fails to prevent shows in the
	// Work Item rather than as an unscripted Turn.
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
}

// closure-mid-activity, read on the Work Item (Q12): the closure cancels the
// Attempt, the live Turn never hands off, no review starts, nothing is
// retried or handed off, not even after a day, and the Issue keeps only the
// binding label.
func TestClosureMidActivityCancelsTheAttempt(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(v3Workflow))
		closeDuringTheTurn(run, maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		closed := omnigrexMutations(run.Effects())
		for range 24 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}

		attempt := wantCancelled(t, mustRead(t, read))
		if len(attempt.Activations) != 1 || attempt.Activations[0].Outcome != "" {
			t.Errorf("activations = %+v, want the one development activation, which declared nothing", attempt.Activations)
		}
		wantNoSucceededDeclaration(t, run)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want development only", stages)
		}
		if got := omnigrexMutations(run.Effects()); !slices.Equal(got, closed) {
			t.Errorf("Omnigrex mutations grew after the closure settled:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(closed, "\n  "))
		}
		if issue := projectedIssue(t, run.Effects()); issue.State != "closed" {
			t.Errorf("Issue = %+v, want it closed", issue)
		}
		wantIssue(t, run, []string{bindingLabelX}, 0)
		if pull := changeProposal(t, run.Effects()); pull.State != "open" || len(pull.Reviews) != 0 {
			t.Errorf("Change Proposal = %+v, want it open and unreviewed", pull)
		}
	})
}

// The Workflow's on_cancel actions run once when the closure cancels an
// ACTIVE Attempt, however often the deliveries are replayed (Q19), and the
// on_handoff hook does not run.
func TestOnCancelRunsOnceWhenTheIssueClosesAnActiveAttempt(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		hooked := strings.Replace(cancelWorkflow, "version: 1\n", "version: 1\non_handoff:\n  - github_label_add: work:handed-off\n", 1)
		run, maintainer, issue, read := readableRun(t, target, workflowFile(hooked))
		closeDuringTheTurn(run, maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		for _, delivery := range run.GitHub().Deliveries() {
			run.Redeliver(delivery.ID)
		}
		run.Step()
		settle(run)

		wantCancelled(t, mustRead(t, read))
		mutations := omnigrexMutations(run.Effects())
		if got := countLines(mutations, labelAddition("work:cancelled")); got != 1 {
			t.Errorf("on_cancel label additions = %d, want one", got)
		}
		if got := countLines(mutations, labelAddition("work:handed-off")); got != 0 {
			t.Errorf("on_handoff label additions = %d, want none: a closure is no Human Handoff", got)
		}
		if bodies := developerComments(t, run, cancelComment); len(bodies) != 1 {
			t.Errorf("on_cancel comments = %q, want one", bodies)
		}
		wantIssue(t, run, []string{bindingLabelX, "work:cancelled"}, 1)
	})
}

// Closing the Issue of a COMPLETED Work Item ends the Work Item but leaves
// its Attempt COMPLETED: no Attempt is active, so on_cancel does not run.
func TestClosingACompletedWorkItemKeepsItsAttempt(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		completing := strings.Replace(walkingSkeleton, "version: 1\n",
			"version: 1\non_cancel:\n  - github_label_add: work:cancelled\n  - github_comment: "+cancelComment+"\n", 1)
		run, maintainer, issue, read := readableRun(t, target, workflowFile(completing))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the one Attempt still COMPLETED", item.Attempts)
		}
		mutations := omnigrexMutations(run.Effects())
		if got := countLines(mutations, labelAddition("work:cancelled")); got != 0 {
			t.Errorf("on_cancel label additions = %d, want none: no Attempt was active", got)
		}
		if bodies := developerComments(t, run, cancelComment); len(bodies) != 0 {
			t.Errorf("on_cancel comments = %q, want none", bodies)
		}
	})
}

// Closing the Issue while the activation waits for a human answer (V6)
// closes the wait and cancels the Attempt: the waiting and status labels
// are removed, and an answer on the closed Issue, or after it is reopened,
// is ignored silently, with no receipt and no Turn (Q12, decision 0076).
func TestCloseDuringAWaitEndsTheWorkItem(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if labels := issueLabelsOf(run); !slices.Contains(labels, waitingLabel) {
			t.Fatalf("Issue labels = %q, want the activation waiting before the closure", labels)
		}
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		wantCancelled(t, item)
		if len(item.Waits) != 1 || !item.Waits[0].Closed || item.Waits[0].Continuation != "" || item.Waits[0].Open() {
			t.Errorf("Waits = %+v, want the one wait closed without a continuation", item.Waits)
		}
		wantIssue(t, run, []string{bindingLabelX}, 1)

		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)
		run.ReopenIssue(maintainer, issue)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions = %+v, want only the asking Turn", admissions)
		}
		item = mustRead(t, read)
		wantCancelled(t, item)
		if len(item.Waits) != 1 || !item.Waits[0].Closed || len(item.Waits[0].Answers) != 0 {
			t.Errorf("Waits = %+v, want the one closed wait, never answered", item.Waits)
		}
		if bodies := omnigrexCommentBodies(t, run); len(bodies) != 1 {
			t.Errorf("Omnigrex comments = %q, want only the question, no receipt", bodies)
		}
	})
}

// Closing the Issue while the outcome that ends the Attempt still waits for
// its actions (V3's deferred completion) cancels the Attempt instead of
// completing it: the failing action is not called again, the actions after
// it never run, and COMPLETED is never projected.
func TestCloseDuringADeferredCompletionCancelsTheAttempt(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(labelActions))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.AdvanceClock(time.Minute)
		run.Step()
		if hits() == 0 {
			t.Fatal("the completing outcome's failing action was never tried before the closure")
		}
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempt = %+v before the closure, want it ACTIVE while its completion waits for the actions", item.Attempts[0])
		}
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)
		calls := hits()
		for range 48 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}

		item := mustRead(t, read)
		attempt := wantCancelled(t, item)
		if attempt.Activations[0].Outcome != baseline.OutcomePublished {
			t.Errorf("activation = %+v, want its published declaration kept", attempt.Activations[0])
		}
		for _, value := range []string{"The Change Proposal is published.", "work:announced"} {
			if _, effect := effectOf(t, item, effectKindOf(value), value); effect.State == repository.EffectDone || effect.Tries != 0 {
				t.Errorf("effect %+v after the failing action, want it never run", effect)
			}
		}
		if hits() != calls {
			t.Errorf("the failing action was called %d and then %d times after the closure, want no further call", calls, hits())
		}
		for _, line := range omnigrexMutations(run.Effects()) {
			if line == completion {
				t.Errorf("Omnigrex mutation %s: the cancelled Attempt was projected COMPLETED", line)
			}
		}
		wantIssue(t, run, []string{bindingLabelX}, 0)
	})
}

func effectKindOf(value string) string {
	if strings.HasPrefix(value, "work:") {
		return "github_label_add"
	}
	return "github_comment"
}

// Closing the Issue while an outcome's failing action blocks the queue,
// with the next Stage's Turn submission queued behind it, cancels the
// Attempt: the review never starts, the failing action is not called again,
// and no Human Handoff follows, so the on_handoff hooks never run.
func TestCloseDuringAQueuedEffectCancelsTheAttempt(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(effectFailureWorkflow))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.AdvanceClock(time.Minute)
		run.Step()
		if hits() == 0 {
			t.Fatal("the failing action was never tried before the closure")
		}
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)
		calls, mutations := hits(), len(run.Effects().Mutations)
		for range 48 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}

		wantCancelled(t, mustRead(t, read))
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Errorf("admitted Stages = %q, want development only", stages)
		}
		if hits() != calls || len(run.Effects().Mutations) != mutations {
			t.Errorf("after the closure settled, the failing action was called %d and then %d times and GitHub mutations grew from %d to %d, want neither",
				calls, hits(), mutations, len(run.Effects().Mutations))
		}
		if bodies := developerComments(t, run, handoffComment); len(bodies) != 0 {
			t.Errorf("on_handoff comments = %q, want none: a closure is no Human Handoff", bodies)
		}
		wantIssue(t, run, []string{bindingLabelX}, 0)
	})
}

// A binding label added while the Issue is closed starts nothing, and
// reopening the Issue does not start it either (Q12).
func TestABindingLabelOnAClosedIssueStartsNothing(t *testing.T) {
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run)
		run.CloseIssue(maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)
		wantNoOmnigrexEffect(t, run)
	})
}

// roundReference matches a clarification round's short reference
// (decision 0062) in an Omnigrex comment.
var roundReference = regexp.MustCompile(`\bR\d+\b`)

// latestRound returns the round reference of the latest Omnigrex comment.
func latestRound(t *testing.T, run *scenario.Run) string {
	t.Helper()
	bodies := omnigrexCommentBodies(t, run)
	if len(bodies) == 0 {
		t.Fatal("no Omnigrex comment names a round")
	}
	reference := roundReference.FindString(bodies[len(bodies)-1])
	if reference == "" {
		t.Fatalf("the latest Omnigrex comment %q names no round", bodies[len(bodies)-1])
	}
	return reference
}

// reopen-dormant (plan section 6.4): the Issue is closed while its
// activation waits, and reopened. The Work Item stays dormant: nothing runs,
// not even after a day, Omnigrex changes nothing on the Issue, and an
// answer to the closed round continues nothing. Then the maintainer binds
// the Issue again, which starts a new Attempt with workflow.started in the
// same Participant; its Developer asks again in the Work Item's one
// collaboration (carry-over 6), the maintainer's answer continues it, and
// the Attempt completes.
func TestReopenDormant(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		first := latestRound(t, run)
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)
		dormant := omnigrexMutations(run.Effects())
		run.Comment(maintainer, issue, "/omnigrex answer "+first+"\nUse English.")
		run.Step()
		for range 24 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}

		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions = %+v, want only the first Attempt's Turn", admissions)
		}
		if got := omnigrexMutations(run.Effects()); !slices.Equal(got, dormant) {
			t.Errorf("Omnigrex mutations after the reopen:\n  %s\nwant none beyond:\n  %s", strings.Join(got, "\n  "), strings.Join(dormant, "\n  "))
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 {
			t.Fatalf("Attempts = %+v, want the one cancelled Attempt", item.Attempts)
		}
		wantCancelled(t, item)
		if issue := projectedIssue(t, run.Effects()); issue.State != "open" || !slices.Equal(issue.Labels, []string{bindingLabelX}) {
			t.Errorf("Issue = %+v, want it open with only the binding label", issue)
		}

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Should the greeting be short?"))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer wants it short."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the short greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the short greeting."))
		run.RemoveLabel(maintainer, issue, bindingLabelX)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		second := latestRound(t, run)
		if second == first {
			t.Fatalf("the new Attempt's question names round %s, the closed round's reference", second)
		}
		run.Comment(maintainer, issue, "/omnigrex answer "+second+"\nYes, keep it short.")
		run.Step()

		item = mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[0].State != attemptCancelled || item.Attempts[1].State != repository.AttemptCompleted || item.Attempts[1].Number != 2 {
			t.Fatalf("Attempts = %+v, want the cancelled Attempt 1 and a COMPLETED Attempt 2", item.Attempts)
		}
		again := item.Attempts[1].Activations
		if len(again) != 1 || again[0].Stage != "development" || again[0].Trigger != "workflow.started" || again[0].Participant != item.Attempts[0].Activations[0].Participant {
			t.Errorf("Attempt 2 activations = %+v, want one development activation by workflow.started in Attempt 1's Participant", again)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development", "development"}) {
			t.Errorf("admitted Stages = %q, want the cancelled Turn, the asking Turn, and its continuation", stages)
		}
		// The Developer App's R1 question, the maintainer's answer to the
		// closed round, which gets no receipt, R2's question, the
		// maintainer's answer to R2, and its receipt.
		developer := fakegithub.ProjectedComment{Author: developerBot, Class: fakegithub.CommentOmnigrex}
		answer := fakegithub.ProjectedComment{Author: baseline.Maintainer, Class: fakegithub.CommentUnmarked}
		projected := projectedIssue(t, run.Effects())
		if want := []fakegithub.ProjectedComment{developer, answer, developer, answer, developer}; !slices.Equal(projected.Comments, want) {
			t.Errorf("Issue comments = %+v, want %+v", projected.Comments, want)
		}
		if want := []string{completedLabel, bindingLabelX}; !slices.Equal(projected.Labels, want) {
			t.Errorf("Issue labels = %q, want %q", projected.Labels, want)
		}
	})
}

// blocked-outcome-handoff, read on the Work Item (Q5, Q12): the Developer's
// and the Reviewer's blocked declaration each move the Work Item to Human
// Handoff with cause BLOCKED, naming the declaring activation, which records
// the outcome and the reason; on_handoff runs once, nothing is retried, not
// even after a day, and the Human Handoff label replaces the status label.
func TestABlockedOutcomeHandsOff(t *testing.T) {
	for name, tc := range map[string]struct {
		script func(run *scenario.Run)
		stages []string
	}{
		"the Developer": {
			script: func(run *scenario.Run) {
				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
			},
			stages: []string{"development"},
		},
		"the Reviewer": {
			script: func(run *scenario.Run) {
				scriptProposal(run)
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
			},
			stages: []string{"development", "review"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, v3Files(v7BlockedWorkflow))
				tc.script(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				for range 24 {
					run.AdvanceClock(time.Hour)
					run.Step()
				}

				attempt := wantHandoff(t, mustRead(t, read), handoffBlocked)
				last := attempt.Activations[len(attempt.Activations)-1]
				if last.Outcome != baseline.OutcomeBlocked || last.OutcomeSummary != blockedReason || last.OutcomeHead != "" || attempt.Handoff.Activation != last.ID {
					t.Errorf("last activation %+v, Handoff %+v, want the blocked declaration with its reason, named by the Handoff", last, attempt.Handoff)
				}
				if !strings.Contains(attempt.Handoff.Detail, blockedReason) {
					t.Errorf("Handoff detail %q, want the declared reason", attempt.Handoff.Detail)
				}
				if stages := admittedStages(run); !slices.Equal(stages, tc.stages) {
					t.Errorf("admitted Stages = %q, want %q, never retried", stages, tc.stages)
				}
				if bodies := developerComments(t, run, handoffComment); len(bodies) != 1 {
					t.Errorf("on_handoff comments = %q, want one", bodies)
				}
				wantIssue(t, run, []string{needsHumanLabel, bindingLabelX}, 1)
			})
		})
	}
}

// doneWorkflow is the walking skeleton whose development Stage may also
// finish without a Change Proposal, which ends the Attempt.
var doneWorkflow = strings.Replace(walkingSkeleton, "        ends_attempt: true\n",
	"        ends_attempt: true\n      nothing_to_change:\n        kind: done\n        ends_attempt: true\n        actions:\n          - github_comment: Nothing needed to change.\n", 1)

// done with ends_attempt (Q28): the Developer finds nothing to change and
// declares done without a Change Proposal, which completes the Attempt once
// its comment action took effect.
func TestADoneOutcomeEndsTheAttempt(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(doneWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish("nothing_to_change", "The greeting already exists."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 1 {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt with its one activation", item.Attempts)
		}
		if activation := item.Attempts[0].Activations[0]; activation.Outcome != "nothing_to_change" || activation.OutcomeHead != "" || activation.OutcomeSummary != "The greeting already exists." {
			t.Errorf("activation = %+v, want the done declaration without a head", activation)
		}
		wantCalls(t, run, scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.Succeeded})
		if pulls := run.Effects().GitHub.PullRequests; len(pulls) != 0 {
			t.Errorf("Pull Requests = %+v, want none", pulls)
		}
		if bodies := developerComments(t, run, "Nothing needed to change."); len(bodies) != 1 {
			t.Errorf("done action comments = %q, want one", bodies)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 1)
	})
}

// refreshWorkflow is the shape of the default-branch-refresh gate: the
// development Stage refreshes its context and declares done, whose event
// activates a follow-up Stage of the same Agent Profile.
const refreshWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Refresh your view of the repository.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      refreshed:
        kind: done
        actions:
          - omnigrex_event: context.refreshed
  follow_up:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue, event]
    triggers:
      - omnigrex_event: context.refreshed
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// done without ends_attempt chains like any outcome (Q4): its event
// activates the follow-up Stage, which runs in the same Participant and
// Agent Session (Q22) in the same Step, and completes the Attempt.
func TestADoneOutcomeChainsIntoTheSameSession(t *testing.T) {
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(refreshWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish("refreshed", "Refreshed the repository context."))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "follow_up"}) {
			t.Fatalf("admitted Stages after one Step = %q, want development and follow_up", stages)
		}
		admission := run.Effects().Admissions[1]
		if want := []scenario.Input{scenario.IssueInput(workItem), scenario.EventInput("context.refreshed", "development", "")}; !slices.Equal(admission.Inputs, want) {
			t.Errorf("follow_up inputs = %+v, want %+v", admission.Inputs, want)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 2 {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt with two activations", item.Attempts)
		}
		development, followUp := item.Attempts[0].Activations[0], item.Attempts[0].Activations[1]
		if development.Outcome != "refreshed" || followUp.Trigger != "context.refreshed" || followUp.Participant != development.Participant {
			t.Errorf("activations %+v and %+v, want refreshed, then follow_up by context.refreshed in the same Participant", development, followUp)
		}
		if len(item.Participants) != 1 {
			t.Errorf("Participants = %+v, want the developer's one", item.Participants)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 0)
	})
}

// ignoredActions is the review chain whose development outcome first adds
// a label it may fail to add, then comments, then emits proposal.published.
var ignoredActions = strings.Replace(strings.Replace(reviewWorkflow,
	"version: 1\n", "version: 1\non_handoff:\n  - github_label_add: work:handed-off\n", 1),
	"        actions:\n          - omnigrex_event: proposal.published\n",
	"        actions:\n          - github_label_add: work:published\n            ignore_failure: true\n          - github_comment: The Change Proposal is published.\n          - omnigrex_event: proposal.published\n", 1)

// An action with ignore_failure whose retries are exhausted is FAILED and
// recorded (Q14), and blocks nothing: the comment after it is posted, the
// review Turn queued after it starts, the Reviewer's approval completes the
// Attempt, and no Human Handoff follows.
func TestAnIgnoredFailureNeitherBlocksNorHandsOff(t *testing.T) {
	const maxTries = 8
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(ignoredActions))
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
			t.Fatalf("Attempts = %+v, want the one Attempt COMPLETED without a Handoff", item.Attempts)
		}
		_, failed := effectOf(t, item, "github_label_add", "work:published")
		if failed.State != repository.EffectFailed || failed.Tries != maxTries || failed.LastError == "" || failed.FinishedAt.IsZero() {
			t.Errorf("the ignored effect = %+v, want it FAILED after %d tries with its last error and finish time recorded", failed, maxTries)
		}
		if hits() != maxTries {
			t.Errorf("the ignored action was called %d times, want %d", hits(), maxTries)
		}
		if _, comment := effectOf(t, item, "github_comment", "The Change Proposal is published."); comment.State != repository.EffectDone {
			t.Errorf("the comment after the ignored failure = %+v, want it DONE", comment)
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want development and review", stages)
		}
		mutations := omnigrexMutations(run.Effects())
		if got := countLines(mutations, labelAddition("work:handed-off")); got != 0 {
			t.Errorf("on_handoff label additions = %d, want none", got)
		}
		wantIssue(t, run, []string{completedLabel, bindingLabelX}, 1)
	})
}

// An on_start action with ignore_failure that fails for good does not stop
// the Turn (V2 stops it for an action without ignore_failure): the Turn runs
// and its outcome completes the Attempt.
func TestAnIgnoredOnStartFailureDoesNotStopTheTurn(t *testing.T) {
	started := strings.Replace(walkingSkeleton, "    profile: developer\n",
		"    profile: developer\n    on_start:\n      - github_label_add: work:started\n        ignore_failure: true\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(started))
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:started", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the one Attempt COMPLETED", item.Attempts)
		}
		if _, failed := effectOf(t, item, "github_label_add", "work:started"); failed.State != repository.EffectFailed {
			t.Errorf("the ignored on_start effect = %+v, want it FAILED", failed)
		}
		wantCompletedWalkingSkeleton(t, run)
	})
}
