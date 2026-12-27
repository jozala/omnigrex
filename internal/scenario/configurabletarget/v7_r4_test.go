package configurabletarget_test

// Phase-two slice V7 fix round 4 on every readable target: the decisions
// Q1, Q3, and Q4 of the round, written before their fixes, and pins of the
// integrity review's gaps IN-1 and IN-2, which hold today.
//
// Expected behaviour, beside the earlier rounds':
//
//   - An infrastructure retry <request>.r<n> is given the whole batch of
//     human input that was delivered to the Turns of the request it
//     retries, followed along its RetryOf chain: the answers of a wait, a
//     routed /omnigrex steer, and input admitted between a continuation and
//     its Turn's first Prepare. The retry's prompt renders that input, and
//     the clarification fence counts it as delivered to the retry, so the
//     retry assesses it and reaches its outcome (Q1).
//   - The Closed refusal of a binding label on a closed Issue whose Work
//     Item is bound says to reopen the Issue, then remove the label and add
//     it again, since the refused label stays on the Issue (Q3).
//   - An /omnigrex amend of an input whose round is retired is admitted as
//     retired: it never reaches a Turn of the new Attempt. An amendment of
//     a live input is delivered as before (Q4).
//   - A rebind reads the Issue state from GitHub: a closure on GitHub that
//     has not applied yet refuses the rebind as closed, and a reopening on
//     GitHub that has not applied yet applies first (IN-1).
//   - The retirement of an earlier Attempt's rounds keeps a steering
//     message, which answers no round: admitted but undelivered before a
//     rebind, it reaches the new Attempt's Turn of its Participant (IN-2).

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// promptedInputID matches a human input line of a Turn's prompt and
// captures the input's ID.
var promptedInputID = regexp.MustCompile(`(?m)^- Human input \S+ \(id (\S+)\)`)

// promptedInputs returns the IDs of the human inputs a Turn's prompt
// delivers, in prompt order.
func promptedInputs(prompt string) []string {
	var ids []string
	for _, match := range promptedInputID.FindAllStringSubmatch(prompt, -1) {
		ids = append(ids, match[1])
	}
	return ids
}

// wantRetryGivenTheRetriedTurnsInput checks that the retry's prompt
// delivers the same human inputs as the prompt of the Turn it retries,
// which delivers want of them.
func wantRetryGivenTheRetriedTurnsInput(t *testing.T, retried, retry scriptedagent.Turn, want int) {
	t.Helper()
	given := promptedInputs(retried.Prompt)
	if len(given) != want {
		t.Fatalf("the retried Turn's prompt delivers human inputs %q, want %d:\n%s", given, want, retried.Prompt)
	}
	if got := promptedInputs(retry.Prompt); !slices.Equal(got, given) {
		t.Errorf("the retry's prompt delivers human inputs %q, want %q, which the Turn it retries was given:\n%s", got, given, retry.Prompt)
	}
}

// wantRetriedContinuationCompleted checks that development's continued
// Turn was retried once, as <request>.1.r1, and that the retry declared
// published and completed Attempt 1 without a Human Handoff.
func wantRetriedContinuationCompleted(t *testing.T, item repository.WorkItem) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
		t.Fatalf("Attempts = %s, want Attempt 1 COMPLETED by the retried continuation, not handed off", described(item.Attempts))
	}
	development := activationsOf(item.Attempts[0], "development")
	if len(development) != 1 || development[0].TurnRequestID != repository.RetryRequest(development[0].ID+".1") || development[0].Outcome != baseline.OutcomePublished {
		t.Errorf("development = %+v, want its continued Turn retried once and the retry to declare published", development)
	}
}

// Q1 (I-1): an infrastructure retry is given the routed steering message
// that the Turn it retries was given. The maintainer steers while the
// Developer's first Turn runs, which queues the message for the Developer's
// next Turn, and the Turn crashes. Its retry is given the steering message
// and crashes too, before it assessed the message. The second retry's
// prompt delivers the steering message, and the retry assesses it, opens
// the Change Proposal, and declares published: the Attempt completes
// without a Human Handoff. (A retry whose prompt delivers no human input
// fails the Step: its scripted AssessInput finds nothing to assess.)
func TestARetryDeliversTheRoutedSteerItsTurnWasGiven(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := deployedRun(t, target, workflowFile(clarifyingWorkflow), 2)
		run.Script(baseline.Developer, commentLive(run, maintainer, issue, steering), scriptedagent.Crash())
		run.Script(baseline.Developer, scriptedagent.Crash())
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer wants English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settleForADay(run)

		turns := run.AgentTurns()
		if len(turns) != 3 {
			t.Fatalf("agent Turns = %d, want the steered Turn and its two retries", len(turns))
		}
		if given := promptedInputs(turns[0].Prompt); len(given) != 0 {
			t.Fatalf("the steered Turn's prompt delivers human inputs %q, want none: the steer is queued for the next Turn", given)
		}
		// The first retry is given the steering message alone.
		wantRetryGivenTheRetriedTurnsInput(t, turns[1], turns[2], 1)
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
			t.Fatalf("Attempts = %s, want Attempt 1 COMPLETED by the second retry, not handed off", described(item.Attempts))
		}
		development := activationsOf(item.Attempts[0], "development")
		if len(development) != 1 || development[0].TurnRequestID != repository.RetryRequest(repository.RetryRequest(development[0].ID)) || development[0].Outcome != baseline.OutcomePublished {
			t.Errorf("development = %+v, want its Turn retried twice and the second retry to declare published", development)
		}
	})
}

// answerInputs counts the human inputs that an admitted Turn's request
// carries.
func answerInputs(admission scenario.Admission) int {
	count := 0
	for _, input := range admission.Inputs {
		if input.Kind == scenario.InputAnswer {
			count++
		}
	}
	return count
}

// Q1 (I-1): an infrastructure retry is given the input admitted between a
// wait's continuation and its Turn's first Prepare, beside the answer that
// continued the wait. Development asks and waits; the maintainer answers
// and steers before the continued Turn starts, so the continued Turn is
// given both, and crashes before it assessed them. Its retry's prompt
// delivers both, and the retry assesses them and declares published. It
// runs on the memory target alone: the PostgreSQL target admits the
// steering message before the wait continues, so the continuation's
// request carries it and the case is not reached there.
func TestARetryDeliversInputAdmittedBeforeItsContinuationPrepared(t *testing.T) {
	t.Parallel()
	t.Run("memory", func(t *testing.T) {
		run, maintainer, issue, read := deployedRun(t, readableTargets["memory"], workflowFile(clarifyingWorkflow), 1)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer, scriptedagent.Crash())
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Comment(maintainer, issue, steering)
		run.Step()
		settleForADay(run)

		turns := run.AgentTurns()
		if len(turns) != 3 {
			t.Fatalf("agent Turns = %d, want the asking Turn, the continued one, and its retry", len(turns))
		}
		if admissions := run.Effects().Admissions; len(admissions) < 2 || answerInputs(admissions[1]) != 1 {
			// The steering message must not continue the wait with the
			// answer: it is admitted between the continuation and its
			// Turn's Prepare.
			t.Fatalf("admissions = %+v, want the continuation's request to carry the answer alone", admissions)
		}
		// The continued Turn is given the answer and the steering message.
		wantRetryGivenTheRetriedTurnsInput(t, turns[1], turns[2], 2)
		wantRetriedContinuationCompleted(t, mustRead(t, read))
	})
}

// completedAndClosed completes Attempt 1 on Pull Request #2 and closes the
// Issue, which ends the Work Item.
func completedAndClosed(run *scenario.Run, maintainer fakegithub.User, issue int) {
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	run.CloseIssue(maintainer, issue)
	run.Step()
	settle(run)
}

// Q3 (N-3): the Closed refusal of a binding label on a closed Issue whose
// Work Item is bound tells the maintainer how to retry once the Issue is
// open: reopen the Issue, then remove the label and add it again, because
// the refused label stays on the Issue.
func TestTheClosedRebindRefusalSaysToReopenThenRemoveAndAddTheLabel(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := readableRun(t, target, workflowFile(walkingSkeleton))
		completedAndClosed(run, maintainer, issue)
		rebind(run, maintainer, issue)

		refusals := closedRefusals(t, run)
		if len(refusals) != 1 {
			t.Fatalf("Closed refusals = %q, want one for the binding label", refusals)
		}
		refusal := strings.ToLower(refusals[0])
		reopen, remove := strings.Index(refusal, "reopen"), strings.Index(refusal, "remove")
		if reopen < 0 || remove < reopen || !strings.Contains(refusals[0], bindingLabelX) || !strings.Contains(refusal, "add it again") {
			t.Errorf("Closed refusal = %q, want it to say to reopen the Issue, then remove the label %s and add it again", refusals[0], bindingLabelX)
		}
		if !slices.Contains(issueLabelsOf(run), bindingLabelX) {
			t.Errorf("Issue labels = %q, want the refused %s kept", issueLabelsOf(run), bindingLabelX)
		}
	})
}

// IN-1 (a, pin): a rebind on a dormant Work Item whose Issue GitHub has
// closed again, before that closure's delivery applied, is refused as on a
// closed Issue: Attempt 1 completes, the Issue is closed and reopened, and
// the maintainer closes it again and removes and adds the binding label,
// whose delivery the target receives before the closure's. No Attempt 2
// starts, no Turn runs, and one Closed refusal is posted; the closure then
// ends the Work Item.
func TestARebindBeforeAClosureAppliedIsRefusedAsClosed(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		closeAndReopen(run, maintainer, issue)
		if item := mustRead(t, read); !item.Dormant {
			t.Fatalf("Work Item = %+v, want it dormant after the reopen", item)
		}
		admitted := len(run.Effects().Admissions)

		scriptPublication(run, "Published the greeting again.")
		if err := run.GitHub().CloseIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		deliverRebindFirst(t, run, maintainer, issue)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || !item.Closed {
			t.Errorf("Work Item closed %t with Attempts %s, want it closed with no Attempt 2", item.Closed, described(item.Attempts))
		}
		if got := len(run.Effects().Admissions); got != admitted {
			t.Errorf("admissions grew from %d to %d, want no Turn on a closed Issue", admitted, got)
		}
		if refusals := closedRefusals(t, run); len(refusals) != 1 {
			t.Errorf("Closed refusals = %q, want one for the binding label", refusals)
		}
	})
}

// IN-1 (b, pin): a rebind on a closed Work Item whose Issue GitHub has
// reopened, before that reopening's delivery applied, applies the
// reopening first and starts Attempt 2: Attempt 1 completes and the Issue
// is closed; the maintainer reopens it and removes and adds the binding
// label, whose delivery the target receives before the reopening's.
// Attempt 2 starts at development and completes.
func TestARebindBeforeAReopeningAppliedStartsTheNextAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		completedAndClosed(run, maintainer, issue)
		if item := mustRead(t, read); !item.Closed {
			t.Fatalf("Work Item = %+v, want it closed", item)
		}

		scriptPublication(run, "Published the greeting again.")
		if err := run.GitHub().ReopenIssue(maintainer, issue); err != nil {
			t.Fatal(err)
		}
		deliverRebindFirst(t, run, maintainer, issue)

		item := mustRead(t, read)
		wantRebound(t, item)
		if refusals := developerComments(t, run, refusedAttempt); len(refusals) != 0 {
			t.Errorf("Developer App refusals = %q, want none", refusals)
		}
	})
}

// deliverRebindFirst removes the binding label and adds it again on GitHub,
// and delivers the label's addition to the target ahead of every delivery
// still queued before it, such as a closure or reopening of the Issue, as
// GitHub may deliver webhooks out of order; the queued deliveries follow,
// and the target settles.
func deliverRebindFirst(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int) {
	t.Helper()
	if err := run.GitHub().RemoveLabel(maintainer, issue, bindingLabelX); err != nil {
		t.Fatal(err)
	}
	if err := run.GitHub().AddLabel(maintainer, issue, bindingLabelX); err != nil {
		t.Fatal(err)
	}
	deliveries := labelDeliveries(t, run, bindingLabelX)
	if status := run.Deliver(deliveries[len(deliveries)-1]); status < 200 || status > 299 {
		t.Fatalf("the binding label's delivery answered %d", status)
	}
	run.Step()
	settle(run)
}

// IN-2 (pin): the retirement of the earlier Attempt's rounds keeps an
// admitted, undelivered steering message, which answers no round. The
// maintainer steers while the Developer's Turn runs, and the Turn ends
// without the outcome the pending steer fences (NO_OUTCOME); the Issue is
// closed, reopened, and rebound. Attempt 2's Turn of the same Participant
// is given the steering message, assesses it, and completes.
func TestARebindKeepsAnUndeliveredSteerForTheNextAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer,
			commentLive(run, maintainer, issue, steering),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		if receipt := receiptOf(t, run, steering); !queuedReceipt.MatchString(receipt) {
			t.Fatalf("receipt = %q, want the steering message queued for the Developer", receipt)
		}
		if given := promptedInputs(run.AgentTurns()[0].Prompt); len(given) != 0 {
			t.Fatalf("Attempt 1's Turn was given human inputs %q, want the steering message undelivered", given)
		}
		closeAndReopen(run, maintainer, issue)

		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer wants English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		rebind(run, maintainer, issue)

		item := mustRead(t, read)
		turns := run.AgentTurns()
		if len(turns) != 2 || len(promptedInputs(turns[1].Prompt)) != 1 {
			t.Fatalf("agent Turns = %d, want Attempt 2's Turn given the one steering message; its prompt:\n%s", len(turns), turns[len(turns)-1].Prompt)
		}
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want the rebound Attempt 2 COMPLETED", described(item.Attempts))
		}
		if first, second := item.Attempts[0].Activations[0], item.Attempts[1].Activations[0]; first.Participant != second.Participant {
			t.Errorf("Attempt 2 runs development in %s, want the Participant %s that the steering message addresses", second.Participant, first.Participant)
		}
	})
}

// amendedEarlier is the maintainer's amendment of the answer to a round
// of Attempt 1.
const amendedEarlier = "Actually, use Polish for the greeting."

// amendingChain is the walking skeleton whose development Stage may wait
// and is followed by a follow_up Stage of the same developer Participant,
// which ends the Attempt: an input queued for the Developer during
// development is delivered to follow_up's Turn.
const amendingChain = "version: 1\n" + formerDefaultStates + `stages:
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
      waiting:
        kind: needs_human_input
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
`

// answerAndAssess scripts Attempt 1 of the amending chain: development
// asks R1 without waiting, the maintainer answers it (A1) while the Turn
// runs, and then whatever meanwhile does; development yields with the
// waiting outcome, which continues at once with the input delivered. The
// continued Turn assesses it, opens the Change Proposal, and declares
// published, and follow_up completes the Attempt.
func answerAndAssess(run *scenario.Run, maintainer fakegithub.User, issue int, meanwhile ...scriptedagent.Intent) {
	intents := []scriptedagent.Intent{
		scriptedagent.Ask("language", baseline.Question),
		commentLive(run, maintainer, issue, "/omnigrex answer R1\nUse English."),
	}
	intents = append(intents, meanwhile...)
	run.Script(baseline.Developer, append(intents, scriptedagent.Finish("waiting", "Reading the maintainer's answer."))...)
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose the greeting's language."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	scriptPublication(run, "Checked the greeting.")
}

// Q4 (N-4): an /omnigrex amend of an input whose round is retired never
// reaches a Turn of the new Attempt, while an amendment of a live input
// does. In Attempt 1, development asks, the maintainer answers (A1), and
// the continued Turn assesses the answer and publishes; follow_up
// completes the Attempt. The Issue is closed, reopened, and rebound, which
// retires Attempt 1's round. While Attempt 2's development Turn runs, the
// maintainer amends A1, which is admitted: no Turn of Attempt 2 is given
// the amendment, so no pending amendment fences development's publication,
// and Attempt 2 completes.
func TestAnAmendmentOfARetiredAnswerNeverReachesTheNewAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(amendingChain))
		answerAndAssess(run, maintainer, issue)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want Attempt 1 COMPLETED", described(item.Attempts))
		}
		closeAndReopen(run, maintainer, issue)

		var receipt string
		run.Script(baseline.Developer,
			commentLive(run, maintainer, issue, "/omnigrex amend A1\n"+amendedEarlier),
			scriptedagent.Hook(func(context.Context) error {
				bodies := omnigrexCommentBodies(t, run)
				receipt = bodies[len(bodies)-1]
				return nil
			}),
			scriptedagent.PublishChanges("Adds the greeting again."),
			scriptedagent.Finish(baseline.OutcomePublished, "Published the greeting again."))
		scriptPublication(run, "Checked the greeting again.")
		admitted := len(run.AgentTurns())
		rebind(run, maintainer, issue)

		if !queuedReceipt.MatchString(receipt) {
			t.Fatalf("receipt of the amendment = %q, want it admitted", receipt)
		}
		for index, turn := range run.AgentTurns()[admitted:] {
			if given := promptedInputs(turn.Prompt); len(given) != 0 {
				t.Errorf("Attempt 2's Turn %d is given human inputs %q, want none: the amendment of Attempt 1's answer never reaches it", index+1, given)
			}
		}
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want the rebound Attempt 2 COMPLETED: the amendment of Attempt 1's answer is no input pending for development", described(item.Attempts))
		}
		if turns := run.AgentTurns()[admitted:]; len(turns) != 2 {
			t.Errorf("Attempt 2's agent Turns = %d, want development's and follow_up's", len(turns))
		}
	})
}

// amendedLive is the maintainer's amendment of an answer of the current
// Attempt.
const amendedLive = "Actually, make it a Polish greeting."

// Q4 (control): an amendment of a live input is delivered as before.
// Development asks without waiting, and while its Turn runs, the maintainer
// answers (A1) and amends the answer (A2); development yields with the
// waiting outcome. Its continued Turn is given the answer and the
// amendment, assesses them, and publishes, and follow_up completes the
// Attempt.
func TestAnAmendmentOfALiveAnswerReachesTheNextTurn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(amendingChain))
		answerAndAssess(run, maintainer, issue, commentLive(run, maintainer, issue, "/omnigrex amend A1\n"+amendedLive))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		turns := run.AgentTurns()
		if len(turns) != 3 {
			t.Fatalf("agent Turns = %d, want development's, its continuation, and follow_up's", len(turns))
		}
		if given := promptedInputs(turns[1].Prompt); len(given) != 2 {
			t.Errorf("the continued Turn is given human inputs %q, want the answer and its amendment:\n%s", given, turns[1].Prompt)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want Attempt 1 COMPLETED", described(item.Attempts))
		}
	})
}
