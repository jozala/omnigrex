package configurabletarget_test

// Phase-two slice V6 after merging V3: the interplay of clarification waits
// (decisions 0055, 0062, 0069, 0076) with V3's change loop, activation
// budgets, and Human Handoff (Q11, Q12, Q14, Q19, Q22), on every target
// (memory, and postgres in the integration tier); a scenario that composes
// the coordinator itself runs on memory only.
//
// The rules these scenarios pin (V6 merge of V3, reconciled semantics 1-9):
//
//   - A waiting activation is no ending without an outcome: a Turn that
//     declared needs_human_input waits whatever its technical ending, and
//     no clock time turns the wait into a Human Handoff. A continued Turn
//     that ends without an outcome hands off with its classified cause, like
//     any Turn.
//   - A Human Handoff ends the activation whose continued Turn caused it,
//     with the wait that the answer continued kept as it was; input to a
//     Work Item without an ACTIVE Attempt, during Human Handoff or after
//     COMPLETED, is ignored silently.
//   - A continuation is no activation and uses no Stage budget.
//   - The waiting label is exclusive with Human Handoff and COMPLETED, and
//     the projection removes it before the continued Turn is submitted.
//   - An answered wait's continuation and V3's same-Session chain compose:
//     neither waits for a retry on a busy Session, so no clock advance is
//     needed.
//   - The pending, uncertain, and unassessed fences of decisions 0055 and
//     0062 apply to review_changes_requested as to every non-waiting
//     outcome.
//
// A Human Handoff while a wait is still open is not reachable through the
// Workflow: a waiting activation is the one active activation, it runs no
// Turn, its submission is done, and no event or effect is queued behind it.
// The coordinator's own tests drive that path on a crafted Work Item
// (internal/coordinator/v6_v3_interplay_test.go), and the conformance suite
// pins the closed wait's storage.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	// selfLoopClarifying is a development Stage of budget 2 that
	// re-triggers itself on its publication and may wait for an answer.
	selfLoopClarifying = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: work.again
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: work.again
      waiting:
        kind: needs_human_input
`

	// chainedClarifying chains two Stages of the developer Profile through
	// proposal.published, each of which may wait for an answer.
	chainedClarifying = "version: 1\n" + formerDefaultStates + `stages:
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
      needs_input:
        kind: needs_human_input
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      waiting:
        kind: needs_human_input
`

	// changesRequestedClarifying is the review chain whose review Stage
	// may request changes or wait for an answer.
	changesRequestedClarifying = "version: 1\n" + formerDefaultStates + `stages:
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
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
      waiting:
        kind: needs_human_input
`
)

// labelsNow captures the Work Item Issue's labels while a Turn runs.
func labelsNow(run *scenario.Run, into *[]string) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		*into = issueLabelsOf(run)
		return nil
	})
}

// wantWaiting checks that the Work Item's one Attempt is ACTIVE with its one
// activation ACTIVE and waiting, with the one open wait, and no handoff.
func wantWaiting(t *testing.T, item repository.WorkItem) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive || item.Attempts[0].Handoff != nil {
		t.Fatalf("Attempts = %+v, want one ACTIVE Attempt without a Handoff", item.Attempts)
	}
	activations := item.Attempts[0].Activations
	if len(activations) != 1 || activations[0].State != repository.ActivationActive || activations[0].Outcome != "" {
		t.Errorf("activations = %+v, want the one development activation ACTIVE and waiting", activations)
	}
	if _, waiting := item.Waiting(activations[0].ID); !waiting || len(item.Waits) != 1 {
		t.Errorf("Waits = %+v, want the one open wait of %s", item.Waits, activations[0].ID)
	}
}

// Rule 1: a Turn that declared needs_human_input and then failed in the
// runtime still waits. The declaration is an outcome, never an ending
// without one, so the Turn's technical failure is not classified: no Human
// Handoff, not even after a day, the waiting label beside the Stage status
// label, and the maintainer's answer continues the activation, which
// publishes. Kills: classifying the Turn's technical result before, or
// instead of, the waiting branch of the result's settlement.
func TestAWaitingDeclarationIsNoOutcomeEndingWhateverTheTurnsEnding(t *testing.T) {
	t.Parallel()
	for name, ending := range map[string]scriptedagent.Intent{
		"a crashed Runtime Process":    scriptedagent.Crash(),
		"an agent that never answered": scriptedagent.Hang(),
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, workflowFile(clarifyingWorkflow))
				run.Script(baseline.Developer,
					scriptedagent.Ask("question-1", baseline.Question),
					scriptedagent.Declare(baseline.OutcomeNeedsInput, baseline.Question),
					ending)
				run.Script(baseline.Developer,
					scriptedagent.AssessInput("The maintainer chose English."),
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				for range 24 {
					run.AdvanceClock(time.Hour)
					run.Step()
				}

				wantWaiting(t, mustRead(t, read))
				labels := projectedIssue(t, run.Effects()).Labels
				if !slices.Contains(labels, waitingLabel) || !slices.Contains(labels, developingLabel) || slices.Contains(labels, humanHandoffLabel) {
					t.Errorf("Issue labels while waiting = %q, want %s and %s, and no %s", labels, waitingLabel, developingLabel, humanHandoffLabel)
				}

				run.Comment(maintainer, issue, baseline.Answer)
				run.Step()
				item := mustRead(t, read)
				if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
					t.Fatalf("Attempts = %+v, want the answered activation's Attempt COMPLETED", item.Attempts)
				}
				if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
					t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
				}
			})
		})
	}
}

// continuationEndings are endings of a continued Turn without an
// agent-declared outcome, with the cause each records.
var continuationEndings = map[string]struct {
	script []scriptedagent.Intent
	cause  repository.HandoffCause
}{
	"no declaration": {script: []scriptedagent.Intent{
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
		scriptedagent.Finish("shipped", "Shipped it."),
	}, cause: repository.HandoffNoOutcome},
	"a refused declaration": {script: []scriptedagent.Intent{
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."),
	}, cause: repository.HandoffNoOutcome},
	"a crashed Runtime Process": {script: []scriptedagent.Intent{
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
		scriptedagent.Crash(),
	}, cause: repository.HandoffTurnFailed},
}

// Rules 1, 2, and 7: a continued Turn that ends without an outcome moves
// the Work Item to Human Handoff at once with its classified cause, naming
// the activation it continued, as any Turn does: it neither waits again
// nor leaves the Attempt ACTIVE and idle. The wait its answer continued is
// kept as it was, continued and not closed. The Human Handoff label alone
// replaces the Stage status label, with no waiting label. A later answer
// and a steering message are ignored silently: no receipt, no Omnigrex
// mutation, no Turn. Kills: a settlement that does not recognize the
// continuation's Turn request, or that treats an activation that waited as
// waiting again.
func TestAContinuedTurnWithoutAnOutcomeHandsOff(t *testing.T) {
	t.Parallel()
	for name, ending := range continuationEndings {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := readableRun(t, target, workflowFile(clarifyingWorkflow))
				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
				run.Script(baseline.Developer, ending.script...)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				run.Comment(maintainer, issue, baseline.Answer)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				attempt := wantHandoff(t, item, ending.cause)
				if len(attempt.Activations) != 1 || attempt.Handoff.Activation != attempt.Activations[0].ID || attempt.Activations[0].Outcome != "" {
					t.Fatalf("activations %+v, Handoff %+v, want the one development activation, without an outcome, named by the Handoff", attempt.Activations, attempt.Handoff)
				}
				continued := attempt.Activations[0].ID + ".1"
				if len(item.Waits) != 1 || item.Waits[0].Continuation != continued || item.Waits[0].Closed || attempt.Activations[0].TurnRequestID != continued {
					t.Errorf("Waits = %+v, activation %+v, want the one wait continued by %s, not closed", item.Waits, attempt.Activations[0], continued)
				}
				if admissions := run.Effects().Admissions; len(admissions) != 2 {
					t.Errorf("admissions = %+v, want the asking and the continued Turn, never retried", admissions)
				}
				if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{humanHandoffLabel, bindingLabelX}) {
					t.Errorf("Issue labels = %q, want %s alone beside the binding", labels, humanHandoffLabel)
				}

				handedOff := omnigrexMutations(run.Effects())
				run.Comment(maintainer, issue, "/omnigrex answer R1\nActually, use Polish.")
				run.Comment(maintainer, issue, "/omnigrex steer\nPlease take it from here.")
				run.Step()
				settle(run)
				if got := omnigrexMutations(run.Effects()); !slices.Equal(got, handedOff) {
					t.Errorf("Omnigrex mutations after input during Human Handoff:\n  %s\nwant those before it:\n  %s", strings.Join(got, "\n  "), strings.Join(handedOff, "\n  "))
				}
				if admissions := run.Effects().Admissions; len(admissions) != 2 {
					t.Errorf("admissions after input during Human Handoff = %+v, want no new Turn", admissions)
				}
				if after := mustRead(t, read); len(after.Waits) != 1 || after.Waits[0].Continuation != continued || after.Attempts[0].State != repository.AttemptHumanHandoff {
					t.Errorf("Work Item after input during Human Handoff: Waits %+v, Attempts %+v, want them unchanged", after.Waits, after.Attempts)
				}
			})
		})
	}
}

// Rules 2 and 7: the Developer asks R1 and its Turn then fails before it
// declares anything, so the Work Item moves to Human Handoff with R1
// published and unanswered. Admission needs an ACTIVE Attempt: the
// maintainer's answer to R1 and a steering message are ignored silently,
// with no receipt and no Turn, and the Work Item stays in Human Handoff
// without a wait. Kills: admitting human input to an Attempt that is not
// COMPLETED instead of only to an ACTIVE one.
func TestHumanInputDuringHumanHandoffIsIgnoredSilently(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Ask("question-1", baseline.Question), scriptedagent.Crash())
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffTurnFailed)
		if bodies := omnigrexCommentBodies(t, run); len(bodies) != 2 || !strings.HasPrefix(bodies[0], "## Questions · R1") || !strings.HasPrefix(bodies[1], handoffNotice) {
			t.Fatalf("Omnigrex comments = %q, want the one question R1 and the notice of the Human Handoff", bodies)
		}
		handedOff := omnigrexMutations(run.Effects())

		run.Comment(maintainer, issue, baseline.Answer)
		run.Comment(maintainer, issue, "/omnigrex steer\nPlease make the greeting English.")
		run.Step()
		settle(run)
		if got := omnigrexMutations(run.Effects()); !slices.Equal(got, handedOff) {
			t.Errorf("Omnigrex mutations after input during Human Handoff:\n  %s\nwant those before it:\n  %s", strings.Join(got, "\n  "), strings.Join(handedOff, "\n  "))
		}
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions = %+v, want only the failed Turn", admissions)
		}
		item := wantHandoffAgain(t, mustRead(t, read))
		if len(item.Waits) != 0 {
			t.Errorf("Waits = %+v, want none: the Turn never declared needs_human_input", item.Waits)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{humanHandoffLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s alone beside the binding", labels, humanHandoffLabel)
		}
	})
}

// wantHandoffAgain checks that the Work Item is still in its Human Handoff
// for a failed Turn and returns it.
func wantHandoffAgain(t *testing.T, item repository.WorkItem) repository.WorkItem {
	t.Helper()
	wantHandoff(t, item, repository.HandoffTurnFailed)
	return item
}

// scriptTwoWaits scripts the Developer's asking Turn and its first
// continuation, which assesses the answer to R1 and asks R2: each asks a
// question of its own and declares the outcome waiting.
func scriptTwoWaits(run *scenario.Run) {
	run.Script(baseline.Developer, scriptedagent.Ask("question-1", baseline.Question), scriptedagent.Finish("waiting", baseline.Question))
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.Ask("question-2", "Should the greeting also mention the contributing guide?"),
		scriptedagent.Finish("waiting", "Should the greeting also mention the contributing guide?"))
}

// Rule 3: a continuation uses no Stage budget. The development Stage has
// the default budget of 1; its one activation asks, continues with the
// answer, asks again, continues with the second answer, and publishes: the
// Attempt completes with one activation whose two waits each continued it.
// Kills: refusing or counting a continuation against the Stage's budget.
func TestContinuationsUseNoStageBudget(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(yieldingWorkflow))
		scriptTwoWaits(run)
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer does not want the guide mentioned."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		run.Comment(maintainer, issue, "/omnigrex answer R2\nNo, keep it short.")
		run.Step()

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
		}
		activations := item.Attempts[0].Activations
		if len(activations) != 1 || activations[0].Outcome != baseline.OutcomePublished {
			t.Fatalf("activations = %+v, want the one development activation, ended published", activations)
		}
		id := activations[0].ID
		if len(item.Waits) != 2 || item.Waits[0].Continuation != id+".1" || item.Waits[1].Continuation != id+".2" || item.Waits[1].TurnRequestID != id+".1" {
			t.Errorf("Waits = %+v, want two waits of %s, continued by %s.1 and %s.2", item.Waits, id, id, id)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 3 {
			t.Errorf("admissions = %+v, want the asking Turn and two continuations", admissions)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
	})
}

// Rule 3: a Stage of budget 2 that re-triggers itself waits and continues
// twice in its first activation, which then publishes. Its continuations
// used none of the budget, so its publication activates the Stage a second
// time; the second publication's event is the one the budget refuses, and
// the Work Item moves to Human Handoff for the exhausted limit, naming the
// second activation. Kills: counting a Stage's waits or continuations
// among the activations that use its budget.
func TestContinuationsLeaveTheStageBudgetForLaterActivations(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(selfLoopClarifying))
		scriptTwoWaits(run)
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer does not want the guide mentioned."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Polished the greeting."), scriptedagent.Finish(baseline.OutcomePublished, "Polished the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		run.Comment(maintainer, issue, "/omnigrex answer R2\nNo, keep it short.")
		run.Step()
		settle(run)

		item := mustRead(t, read)
		attempt := wantHandoff(t, item, repository.HandoffLimitExhausted)
		if len(attempt.Activations) != 2 || attempt.Activations[0].Outcome != baseline.OutcomePublished || attempt.Activations[1].Outcome != baseline.OutcomePublished {
			t.Fatalf("activations = %+v, want two development activations, each ended published", attempt.Activations)
		}
		if attempt.Handoff.Activation != attempt.Activations[1].ID {
			t.Errorf("Handoff = %+v, want the second activation's refused event", attempt.Handoff)
		}
		if len(item.Waits) != 2 || item.Waits[0].Activation != attempt.Activations[0].ID || item.Waits[1].Activation != attempt.Activations[0].ID {
			t.Errorf("Waits = %+v, want the first activation's two waits", item.Waits)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 4 {
			t.Errorf("admissions = %+v, want three Turns of the first activation and one of the second", admissions)
		}
	})
}

// Rule 4: the waiting label is projected while the activation waits,
// beside the Stage's status label, and the projection removes it before
// the continued Turn starts, while the status label stays; the COMPLETED
// label then replaces both. Kills: continuing the activation without
// requesting the projection of the ended wait.
func TestTheWaitingLabelLeavesBeforeTheContinuedTurn(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		var during []string
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer,
			labelsNow(run, &during),
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{developingLabel, waitingLabel, bindingLabelX}) {
			t.Errorf("Issue labels while waiting = %q, want %s, %s, and the binding", labels, developingLabel, waitingLabel)
		}
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		if slices.Contains(during, waitingLabel) || !slices.Contains(during, developingLabel) {
			t.Errorf("Issue labels during the continued Turn = %q, want %s without %s", during, developingLabel, waitingLabel)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s alone beside the binding", labels, completedLabel)
		}
	})
}

// labelsAtSubmission records the Issue's labels when each Turn request is
// submitted for the first time.
type labelsAtSubmission struct {
	turnexecution.TurnRequests
	run *scenario.Run

	mutex  sync.Mutex
	labels map[string][]string
}

func (turns *labelsAtSubmission) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	turns.mutex.Lock()
	if _, seen := turns.labels[request.ID]; !seen {
		turns.labels[request.ID] = issueLabelsOf(turns.run)
	}
	turns.mutex.Unlock()
	return turns.TurnRequests.Submit(ctx, request)
}

// Rule 4, at the platform's boundary: when the continued Turn request is
// submitted, the Issue no longer shows the waiting label. Kills: running
// the continued Turn's submission before the projection that removes the
// waiting label.
func TestTheWaitingLabelLeavesBeforeTheContinuedTurnIsSubmitted(t *testing.T) {
	t.Parallel()
	submissions := &labelsAtSubmission{labels: map[string][]string{}}
	composed := &composition{turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
		submissions.TurnRequests = inner
		return submissions
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(clarifyingWorkflow))
	submissions.run = run
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	run.Comment(maintainer, issue, baseline.Answer)
	run.Step()

	item := composed.items.workItem(t)
	if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 {
		t.Fatalf("Attempts = %+v, want one activation", item.Attempts)
	}
	continued := item.Attempts[0].Activations[0].ID + ".1"
	submissions.mutex.Lock()
	labels, submitted := submissions.labels[continued]
	submissions.mutex.Unlock()
	if !submitted {
		t.Fatalf("submitted Turn requests = %v, want %s", submissions.labels, continued)
	}
	if slices.Contains(labels, waitingLabel) || !slices.Contains(labels, developingLabel) {
		t.Errorf("Issue labels at the continued Turn's submission = %q, want %s without %s", labels, developingLabel, waitingLabel)
	}
}

// Rule 5: the answered activation continues, publishes, and its event
// activates the polish Stage of the same developer Participant: the
// continuation and the chained Turn run in the one Step of the answer,
// with no clock advance, so neither waited for a retry on a busy Session.
// Kills: submitting a Turn of the Session before its predecessor's result
// was acknowledged.
func TestAContinuationChainsIntoTheSameSessionWithoutABusySessionWait(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(chainedClarifying))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.Script(baseline.Developer, scriptedagent.PublishChanges("Polished the greeting."), scriptedagent.Finish(baseline.OutcomePublished, "Polished the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development", "polish"}) {
			t.Errorf("admitted Stages after the answer's Step = %q, want the continuation and polish without a clock advance", stages)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
	})
}

// Rule 5: development publishes and chains polish into the developer
// Session; polish asks, the maintainer answers while polish's Turn still
// runs, and polish declares needs_human_input. The wait begins and
// continues at once in the same Session, after the chained Turn's result
// was acknowledged: the whole Attempt runs in one Step with no clock
// advance. Kills: continuing the wait before the asking Turn's result is
// acknowledged, which meets a busy Session.
func TestAChainedTurnsAnsweredWaitContinuesWithoutABusySessionWait(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(chainedClarifying))
		scriptProposal(run)
		run.Script(baseline.Developer,
			scriptedagent.Ask("question-1", baseline.Question),
			commentLive(run, maintainer, issue, baseline.Answer),
			scriptedagent.Finish("waiting", baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.PublishChanges("Polished the greeting."),
			scriptedagent.Finish(baseline.OutcomePublished, "Polished the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "polish", "polish"}) {
			t.Errorf("admitted Stages after one Step = %q, want development, polish, and polish's continuation without a clock advance", stages)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
	})
}

// requestChangesNow submits the Reviewer App's native change request of the
// Change Proposal's head while the review Turn runs, outside any MCP tool,
// so that review_changes_requested has its evidence and a declaration
// refused after it is refused by a fence alone.
func requestChangesNow(run *scenario.Run, failure *error) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		*failure = reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewRequestChanges, "Name the greeting file greeting.txt.")
		return *failure
	})
}

func reviewerCall(tool string, status scriptedagent.Status) scriptedagent.Call {
	return scriptedagent.Call{Profile: baseline.Reviewer, Tool: tool, Status: status}
}

// Rule 6: the fences of decisions 0055 and 0062 refuse
// review_changes_requested as they refuse every non-waiting outcome, while
// its evidence holds (the Reviewer App's change request of the head,
// submitted during the review activation):
//
//   - pending: the maintainer steers while the review Turn runs; the
//     steering message is accepted for the Reviewer and not delivered, so
//     changes_requested is refused; needs_human_input yields without a
//     question, and the continuation, which assesses the delivered
//     message, requests changes.
//   - uncertain: the continuation assesses the maintainer's answer as
//     uncertain, so changes_requested is refused; it asks again and waits.
//   - unassessed: the continuation declares changes_requested before it
//     assesses the delivered answer, which is refused; once assessed, the
//     change request is accepted.
//
// Kills: exempting review_changes_requested from any of the three fences.
func TestTheHumanInputFencesApplyToReviewChangesRequested(t *testing.T) {
	t.Parallel()
	scripts := map[string]struct {
		live         bool
		continuation func(run *scenario.Run, failure *error) []scriptedagent.Intent
		first, rest  []scriptedagent.Call
		waits        bool
	}{
		"pending": {
			live: true,
			continuation: func(*scenario.Run, *error) []scriptedagent.Intent {
				return []scriptedagent.Intent{
					scriptedagent.AssessInput("The maintainer wants the greeting in English."),
					scriptedagent.Finish(baseline.OutcomeChangesRequested, "Make the greeting English."),
				}
			},
			first: []scriptedagent.Call{
				reviewerCall("complete_stage", scriptedagent.ToolError),
				reviewerCall("complete_stage", scriptedagent.Succeeded),
			},
			rest: []scriptedagent.Call{
				reviewerCall("assess_human_input", scriptedagent.Succeeded),
				reviewerCall("submit_review", scriptedagent.Succeeded),
				reviewerCall("complete_stage", scriptedagent.Succeeded),
			},
		},
		"uncertain": {
			continuation: func(run *scenario.Run, failure *error) []scriptedagent.Intent {
				return []scriptedagent.Intent{
					scriptedagent.AssessInputUncertain("The answer does not say which English variant."),
					requestChangesNow(run, failure),
					scriptedagent.Declare(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."),
					scriptedagent.Ask("question-1", baseline.Question),
					scriptedagent.Finish("waiting", baseline.Question),
				}
			},
			first: askCalls(baseline.Reviewer),
			rest: []scriptedagent.Call{
				reviewerCall("assess_human_input", scriptedagent.Succeeded),
				reviewerCall("complete_stage", scriptedagent.ToolError),
				reviewerCall("request_clarification", scriptedagent.Succeeded),
				reviewerCall("complete_stage", scriptedagent.Succeeded),
			},
			waits: true,
		},
		"unassessed": {
			continuation: func(run *scenario.Run, failure *error) []scriptedagent.Intent {
				return []scriptedagent.Intent{
					requestChangesNow(run, failure),
					scriptedagent.Declare(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."),
					scriptedagent.AssessInput("The maintainer chose English."),
					scriptedagent.Finish(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."),
				}
			},
			first: askCalls(baseline.Reviewer),
			rest: []scriptedagent.Call{
				reviewerCall("complete_stage", scriptedagent.ToolError),
				reviewerCall("assess_human_input", scriptedagent.Succeeded),
				reviewerCall("resolve_clarification", scriptedagent.Succeeded),
				reviewerCall("submit_review", scriptedagent.Succeeded),
				reviewerCall("complete_stage", scriptedagent.Succeeded),
			},
		},
	}
	for name, tc := range scripts {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				var reviewFailure error
				run, maintainer, issue, read := readableRun(t, target, workflowFile(changesRequestedClarifying))
				scriptProposal(run)
				if tc.live {
					run.Script(baseline.Reviewer,
						requestChangesNow(run, &reviewFailure),
						commentLive(run, maintainer, issue, "/omnigrex steer\nThe greeting must be in English."),
						scriptedagent.Declare(baseline.OutcomeChangesRequested, "Name the greeting file greeting.txt."),
						scriptedagent.Finish("waiting", "Reading the maintainer's new direction."))
				} else {
					run.Script(baseline.Reviewer, scriptedagent.Ask("question-1", baseline.Question), scriptedagent.Finish("waiting", baseline.Question))
				}
				run.Script(baseline.Reviewer, tc.continuation(run, &reviewFailure)...)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if !tc.live {
					run.Comment(maintainer, issue, baseline.Answer)
					run.Step()
				}
				if reviewFailure != nil {
					t.Fatalf("the scenario's change request failed: %v", reviewFailure)
				}

				calls := slices.Clone(proposalCalls)
				calls = append(calls, tc.first...)
				calls = append(calls, tc.rest...)
				wantCalls(t, run, calls...)
				item := mustRead(t, read)
				if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive || len(item.Attempts[0].Activations) != 2 {
					t.Fatalf("Attempts = %+v, want one ACTIVE Attempt with the development and the review activation", item.Attempts)
				}
				review := item.Attempts[0].Activations[1]
				_, waiting := item.Waiting(review.ID)
				switch {
				case tc.waits && (!waiting || review.State != repository.ActivationActive):
					t.Errorf("review activation = %+v, want it waiting again", review)
				case !tc.waits && (review.State != repository.ActivationEnded || review.Outcome != baseline.OutcomeChangesRequested):
					t.Errorf("review activation = %+v, want it ended changes_requested", review)
				}
			})
		})
	}
}

// The effect failure a Human Handoff may follow is unreachable while an
// activation waits (see the file comment); a continued Turn's submission
// may still fail for good. The review Stage asks and waits; the Change
// Proposal is replaced while it waits, so the continued review Turn's
// submission fails permanently (Q20) and the Work Item moves to Human
// Handoff with cause EFFECT_FAILED, naming the review activation, whose
// wait stays continued and not closed. The waiting label is gone and the
// Human Handoff label alone is projected; a later answer is ignored
// silently.
func TestAContinuationsFailedSubmissionHandsOffWithoutTheWaitingLabel(t *testing.T) {
	t.Parallel()
	replaced := &atomic.Bool{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Provider.GitHub = replacedGitHub{GitHub: config.Provider.GitHub, replaced: replaced}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(clarifyingChain))
	scriptProposal(run)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Should the greeting also mention the contributing guide?"))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if labels := projectedIssue(t, run.Effects()).Labels; !slices.Contains(labels, waitingLabel) {
		t.Fatalf("Issue labels while the Reviewer waits = %q, want %s", labels, waitingLabel)
	}
	replaced.Store(true)
	run.Comment(maintainer, issue, "/omnigrex answer R1\nNo, keep it short.")
	run.Step()
	settle(run)

	item := composed.items.workItem(t)
	attempt := wantHandoff(t, item, repository.HandoffEffectFailed)
	review := attempt.Activations[len(attempt.Activations)-1]
	if review.Stage != "review" || attempt.Handoff.Activation != review.ID {
		t.Errorf("Handoff = %+v, want the review activation %+v", attempt.Handoff, review)
	}
	if len(item.Waits) != 1 || item.Waits[0].Continuation != review.ID+".1" || item.Waits[0].Closed {
		t.Errorf("Waits = %+v, want the review's wait continued by %s.1, not closed", item.Waits, review.ID)
	}
	if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{humanHandoffLabel, bindingLabelX}) {
		t.Errorf("Issue labels = %q, want %s alone beside the binding", labels, humanHandoffLabel)
	}
	handedOff := omnigrexMutations(run.Effects())
	run.Comment(maintainer, issue, "/omnigrex answer R1\nActually, mention the guide.")
	run.Step()
	settle(run)
	if got := omnigrexMutations(run.Effects()); !slices.Equal(got, handedOff) {
		t.Errorf("Omnigrex mutations after an answer during Human Handoff:\n  %s\nwant those before it:\n  %s", strings.Join(got, "\n  "), strings.Join(handedOff, "\n  "))
	}
	if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
		t.Errorf("admitted Stages = %q, want development and the asking review Turn only", stages)
	}
}
