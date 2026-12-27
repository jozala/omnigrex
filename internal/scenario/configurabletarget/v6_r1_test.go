package configurabletarget_test

// Phase-two slice V6 review fix round 1: the clarification fences of
// decisions 0055 and 0062 on every target (memory, and postgres in the
// integration tier).
//
// Round-1 decisions these scenarios pin:
//
//   - C1: only a delivered answer makes a clarification round answered. An
//     answer accepted while the asking Turn still runs, before it declares
//     needs_human_input, leaves the round open: the declaration is
//     accepted, the wait begins, and the activation continues at once with
//     the pending answer delivered.
//   - C2(a): a non-waiting outcome is refused while the declaring
//     Participant has accepted human input not yet delivered to it.
//     needs_human_input doubles as the yield: its evidence is an open
//     published round of the activation, or accepted input not yet
//     delivered to the Participant; the wait then continues at once with
//     the pending input.
//   - C2(c): a non-waiting outcome is refused while an assessment of the
//     declaring Participant is uncertain; needs_human_input is not.
//   - C2(b): human input is admitted only while the Work Item has an active
//     Attempt; otherwise it is ignored silently, without a receipt.
//   - C4: the current clarification round is per Participant: a Reviewer's
//     round never supersedes the Developer's, which stays answerable.
//
// The guards (J1, J2, J3, J6) pin rules that hold today and must keep
// holding: a bot or App with write permission never answers, a continued
// Turn cannot wait again on the round its answer ended, a round asked in an
// earlier activation is no evidence for a later one, and every continuation
// has its own Turn request.
//
// Test support: scriptedagent.Ask binds to request_clarification alone, of
// its one question, and scriptedagent.AssessInputUncertain to
// assess_human_input with the disposition uncertain and no resolution.
// AssessInput also assesses a delivered steering message, which answers no
// round. The fake GitHub grants an App's bot a collaborator permission with
// AddAppCollaborator.

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	// yieldingWorkflow is clarifyingWorkflow whose waiting outcome is named
	// waiting, no portable verdict: the binding declares it with
	// complete_stage alone, so a script decides itself whether it asks.
	yieldingWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      waiting:
        kind: needs_human_input
`

	// followUpWorkflow is a development Stage whose publication starts a
	// second Stage of the same Developer Participant, which may wait.
	followUpWorkflow = "version: 1\n" + formerDefaultStates + `stages:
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
  follow_up:
    profile: developer
    instructions: Check the Change Proposal once more.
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

	steering = "/omnigrex steer\nPlease make the greeting English."
)

// developerCall is one call of the Developer's.
func developerCall(tool string, status scriptedagent.Status) scriptedagent.Call {
	return scriptedagent.Call{Profile: baseline.Developer, Tool: tool, Status: status}
}

// commentLive comments body on the Issue as user while a Turn is live, and
// lets the target handle it as a production coordinator does concurrently
// with the Turn.
func commentLive(run *scenario.Run, user fakegithub.User, issue int, body string) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		if err := run.GitHub().Comment(user, issue, body); err != nil {
			return err
		}
		return run.StepOthers(ctx)
	})
}

// omnigrexCommentBodies are the bodies of the Issue's comments by an Omnigrex
// App, in order.
func omnigrexCommentBodies(t *testing.T, run *scenario.Run) []string {
	t.Helper()
	var bodies []string
	for _, comment := range issueComments(t, run) {
		if omnigrexApp.MatchString(comment.User.Login) {
			bodies = append(bodies, comment.Body)
		}
	}
	return bodies
}

func wantAdmissions(t *testing.T, run *scenario.Run, want ...string) {
	t.Helper()
	if got := admissionLines(t, run); !slices.Equal(got, want) {
		t.Errorf("admissions:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// T1 (C1) answer-before-the-wait: the Developer asks, and the maintainer
// answers while the asking Turn still runs, before it declares
// needs_human_input. The answer is accepted with one receipt but is not
// delivered to the running Turn, so the round stays open: the declaration
// is accepted, the wait begins, and the activation continues at once in a
// new Turn with the answer delivered, which publishes. Nothing stalls.
func TestAnAnswerAcceptedBeforeTheWaitContinuesTheActivationAtOnce(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(yieldingWorkflow))
		run.Script(baseline.Developer,
			scriptedagent.Ask("question-1", baseline.Question),
			commentLive(run, maintainer, issue, baseline.Answer),
			scriptedagent.Finish("waiting", baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantCalls(t, run, roundTripCalls()...)
		wantAdmissions(t, run,
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]")
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
		// The question is mirrored on its own (UI-Q41), here after the answer.
		wantClasses := []string{baseline.Maintainer + " unmarked", developerBot + " omnigrex", developerBot + " omnigrex"}
		if got := commentClasses(t, run); !slices.Equal(got, wantClasses) || len(developerComments(t, run, "## Questions")) != 1 {
			t.Errorf("Issue comments = %q, want the answer, its one receipt, and the one question", got)
		}
	})
}

// T2 (C2(a)) input-during-a-turn-fences-and-yields: the maintainer steers
// while the Developer's Turn runs, after it opened its Change Proposal.
// The steering message is accepted for the Developer but not delivered to
// the running Turn, so its published declaration is refused although its
// evidence holds: the receipt said the input is queued for the agent, and
// publishing now would never deliver it. Declaring needs_human_input yields
// without a question: the pending input is its evidence, the wait begins
// and continues at once with the steering message delivered. The continued
// Turn assesses it and asks a question, and waits.
func TestInputAcceptedDuringATurnFencesPublicationUntilTheTurnYields(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(yieldingWorkflow))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			commentLive(run, maintainer, issue, steering),
			scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."),
			scriptedagent.Finish("waiting", "Reading the maintainer's new direction."))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer wants English."),
			scriptedagent.Ask("question-1", baseline.Question),
			scriptedagent.Finish("waiting", baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantCalls(t, run,
			developerCall("publish_changes", scriptedagent.Succeeded),
			developerCall("open_pr", scriptedagent.Succeeded),
			developerCall("complete_stage", scriptedagent.ToolError),
			developerCall("complete_stage", scriptedagent.Succeeded),
			developerCall("assess_human_input", scriptedagent.Succeeded),
			developerCall("request_clarification", scriptedagent.Succeeded),
			developerCall("complete_stage", scriptedagent.Succeeded))
		wantAdmissions(t, run,
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]")
		labels := projectedIssue(t, run.Effects()).Labels
		if !slices.Contains(labels, waitingLabel) || slices.Contains(labels, completedLabel) {
			t.Errorf("Issue labels = %q, want %s and not %s: the continued Turn asked and waits", labels, waitingLabel, completedLabel)
		}
	})
}

// T3 (C2(c)) uncertain-assessment-fences-publication: the continued Turn
// assesses the maintainer's answer as uncertain (decision 0062: material
// uncertainty) and declares published with a Change Proposal whose
// evidence holds. The declaration is refused while the uncertain
// assessment stands; asking again and declaring needs_human_input is
// accepted, and the activation waits.
func TestAnUncertainAssessmentFencesANonWaitingOutcome(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.AssessInputUncertain("The answer does not say which English variant."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Declare(baseline.OutcomePublished, "Added the English greeting."),
			scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()

		calls := askCalls(baseline.Developer)
		calls = append(calls,
			developerCall("assess_human_input", scriptedagent.Succeeded),
			developerCall("publish_changes", scriptedagent.Succeeded),
			developerCall("open_pr", scriptedagent.Succeeded),
			developerCall("complete_stage", scriptedagent.ToolError))
		calls = append(calls, askCalls(baseline.Developer)...)
		wantCalls(t, run, calls...)
		labels := projectedIssue(t, run.Effects()).Labels
		if !slices.Contains(labels, waitingLabel) || slices.Contains(labels, completedLabel) {
			t.Errorf("Issue labels = %q, want %s and not %s", labels, waitingLabel, completedLabel)
		}
	})
}

// T4 (C2(b)) input-after-completion-ignored: once the Attempt is COMPLETED
// the Work Item has no active Attempt, so a steering message and an answer
// to the round it asked are no human input: no Omnigrex mutation responds
// to either, not even a receipt, and no Turn starts.
func TestHumanInputWithoutAnActiveAttemptIsIgnoredSilently(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v6Run(t, target, clarifyingWorkflow)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Fatalf("Issue labels = %q, want the Attempt COMPLETED", labels)
		}
		completed := omnigrexMutations(run.Effects())

		run.Comment(maintainer, issue, "/omnigrex steer\nAlso add a Polish greeting.")
		run.Comment(maintainer, issue, "/omnigrex answer R1\nActually, use Polish.")
		run.Step()
		if got := omnigrexMutations(run.Effects()); !slices.Equal(got, completed) {
			t.Errorf("Omnigrex mutations after input to a COMPLETED Attempt:\n  %s\nwant those before it:\n  %s", strings.Join(got, "\n  "), strings.Join(completed, "\n  "))
		}
		if admissions := run.Effects().Admissions; len(admissions) != 2 {
			t.Errorf("admissions = %+v, want only the round trip's two Turns", admissions)
		}
	})
}

// T6 (C4) interleaved-rounds: the Developer asks a question and publishes
// without waiting for it; the Reviewer then asks its own question and
// waits. The Reviewer's round does not supersede the Developer's: the
// maintainer's answer to the Developer's R1 is accepted for the Developer
// (receipt A1), and the answer to the Reviewer's R2 is accepted for the
// Reviewer (receipt A2) and is the only answer its continued Turn receives.
func TestDeveloperAndReviewerRoundsStayCurrentAndAnswerableEach(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingChain))
		run.Script(baseline.Developer,
			scriptedagent.Ask("question-1", baseline.Question),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Should the greeting also mention the contributing guide?"))
		run.Script(baseline.Reviewer,
			scriptedagent.AssessInput("The maintainer does not want the guide mentioned."),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		run.Comment(maintainer, issue, "/omnigrex answer R2\nNo, keep it short.")
		run.Step()

		_, reviewerAnswer := commentDelivery(t, run, baseline.Maintainer, 1)
		admissions := run.Effects().Admissions
		if len(admissions) != 3 || admissions[1].Profile != baseline.Reviewer || admissions[2].Profile != baseline.Reviewer ||
			!sameInputs(admissions[2].Inputs, append(slices.Clone(admissions[1].Inputs), scenario.AnswerInput(reviewerAnswer))) {
			t.Errorf("admissions = %+v, want the Developer's Turn, the Reviewer's, and the Reviewer's continuation with only the answer %d to R2", admissions, reviewerAnswer)
		}
		var receipts []string
		for _, body := range omnigrexCommentBodies(t, run) {
			if !strings.HasPrefix(body, "## Questions") {
				receipts = append(receipts, body)
			} else if strings.Contains(body, "R2") && strings.Contains(body, "R1") {
				t.Errorf("the Reviewer's question names the Developer's round R1, want it to replace none of the Developer's:\n%s", body)
			}
		}
		if len(receipts) != 2 || !strings.Contains(receipts[0], "queued as A1") || !strings.Contains(receipts[1], "queued as A2") {
			t.Errorf("receipts = %q, want the Developer's answer queued as A1 and the Reviewer's as A2", receipts)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
	})
}

// T7 (J1 guard) app-with-write-permission-not-an-answer: a third-party
// App's bot that the repository granted write permission posts the answer
// command. It is no User, so it is no answer whatever its permission: no
// Omnigrex mutation responds, no Turn starts, and the activation keeps
// waiting until the maintainer answers.
func TestAnAppWithWritePermissionNeverAnswers(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v6Run(t, target, clarifyingWorkflow)
		if err := run.GitHub().AddAppCollaborator(scenario.ThirdPartyApp, fakegithub.Write); err != nil {
			t.Fatal(err)
		}
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		waiting := omnigrexMutations(run.Effects())

		run.BotComment(scenario.ThirdPartyApp, issue, baseline.Answer)
		run.Step()
		if got := omnigrexMutations(run.Effects()); !slices.Equal(got, waiting) {
			t.Errorf("Omnigrex mutations after the App's answer:\n  %s\nwant those before it:\n  %s", strings.Join(got, "\n  "), strings.Join(waiting, "\n  "))
		}
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions after the App's answer = %+v, want only the asking Turn's", admissions)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Contains(labels, waitingLabel) {
			t.Errorf("Issue labels after the App's answer = %q, want it still %s", labels, waitingLabel)
		}

		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		_, answer := commentDelivery(t, run, baseline.Maintainer, 0)
		admissions := run.Effects().Admissions
		if len(admissions) != 2 || !sameInputs(admissions[1].Inputs, []scenario.Input{scenario.IssueInput(workItem), scenario.AnswerInput(answer)}) {
			t.Errorf("admissions = %+v, want the continued Turn with only the maintainer's answer %d", admissions, answer)
		}
		wantCalls(t, run, roundTripCalls()...)
	})
}

// T8 (J2 guard) no-second-wait-on-an-answered-round: the continued Turn,
// which received the answer to R1, assesses it and declares
// needs_human_input again without asking anything new. R1 was answered by
// the delivered answer and no input is pending, so the declaration has no
// evidence and is refused; the Turn then publishes.
func TestAContinuedTurnCannotWaitAgainOnItsAnsweredRound(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.Declare(baseline.OutcomeNeedsInput, "Still waiting for the maintainer."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()

		calls := append(askCalls(baseline.Developer), assessCalls(baseline.Developer)...)
		calls = append(calls, developerCall("complete_stage", scriptedagent.ToolError))
		calls = append(calls, proposalCalls...)
		wantCalls(t, run, calls...)
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 2 {
			t.Errorf("admissions = %+v, want the asking and the one continued Turn", admissions)
		}
	})
}

// T9 (J3 guard) earlier-activation-round-is-no-evidence: the Developer asks
// R1 in the development Stage and publishes without waiting; the follow-up
// Stage of the same Developer Participant then declares needs_human_input
// without asking. R1 is still published and unanswered, but it belongs to
// an earlier activation, so it is no evidence: the declaration is refused
// and the Issue never shows the waiting projection.
func TestARoundOfAnEarlierActivationIsNoEvidenceForALaterWait(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(followUpWorkflow))
		run.Script(baseline.Developer,
			scriptedagent.Ask("question-1", baseline.Question),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.Script(baseline.Developer,
			scriptedagent.Declare("waiting", baseline.Question),
			scriptedagent.Finish(baseline.OutcomePublished, "Nothing more to publish."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		// The follow-up Turn's submission meets the development Turn still
		// unfinished in the Session and is retried after its backoff.
		run.AdvanceClock(time.Minute)
		run.Step()

		calls := []scriptedagent.Call{developerCall("request_clarification", scriptedagent.Succeeded)}
		calls = append(calls, proposalCalls...)
		calls = append(calls, developerCall("complete_stage", scriptedagent.ToolError), developerCall("complete_stage", scriptedagent.ToolError))
		wantCalls(t, run, calls...)
		wantAdmissions(t, run,
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
			"profile=developer role=DEVELOPER stage=follow_up inputs=[issue #1, pull_request #2 at commit-1]")
		for _, mutation := range omnigrexMutations(run.Effects()) {
			if strings.Contains(mutation, waitingLabel) {
				t.Errorf("Omnigrex mutation %s, want no waiting projection for a wait without evidence", mutation)
			}
		}
	})
}

// T10 (J6 guard) every-continuation-its-own-request: the Developer asks,
// continues with the answer, asks again, and continues with the second
// answer. Each continuation is a new Turn request of the activation: the
// activation's own request, then its first and its second continuation,
// each with its own ordinal, all in the asking Turn's Session.
func TestEveryContinuationIsItsOwnTurnRequest(t *testing.T) {
	t.Parallel()
	requests := &requestedTurns{}
	composed := &composition{turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
		requests.TurnRequests = inner
		return requests
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(yieldingWorkflow))
	run.Script(baseline.Developer,
		scriptedagent.Ask("question-1", baseline.Question),
		scriptedagent.Finish("waiting", baseline.Question))
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.Ask("question-2", "Should the greeting also mention the contributing guide?"),
		scriptedagent.Finish("waiting", "Should the greeting also mention the contributing guide?"))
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

	submitted := requests.list()
	if len(submitted) != 3 {
		t.Fatalf("Turn requests = %+v, want the asking Turn and two continuations", submitted)
	}
	first, err := coordinator.DecodeTurn(submitted[0].Intent)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{first.Activation, first.Activation + ".1", first.Activation + ".2"}
	for index, request := range submitted {
		if request.ID != want[index] || request.SessionID != submitted[0].SessionID {
			t.Errorf("Turn request %d = %s in Session %s, want %s in Session %s", index+1, request.ID, request.SessionID, want[index], submitted[0].SessionID)
		}
	}
	if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
		t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
	}
}
