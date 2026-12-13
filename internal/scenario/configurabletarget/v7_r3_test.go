package configurabletarget_test

// Phase-two slice V7 fix round 3 on every readable target: the nits of
// the second correctness review (decisions P2-P4, P6 and P7 of the round)
// and the test gaps of the second integrity review (T1, T2, T4-T6). The P
// tests are written before their fixes; a T test pins behaviour the code
// already has and fails under the mutation its report names.
//
// Expected behaviour, beside the earlier rounds':
//
//   - A binding label on a closed Issue whose Work Item is bound gets the
//     Closed refusal comment, as on an unbound Issue and as every other
//     human trigger does (P2).
//   - A blocked outcome names its own activation as the one its Human
//     Handoff interrupted, so omnigrex:run redoes the blocked Stage, even
//     when another request was queued behind it (P3).
//   - A closure never skips the trigger-label consumption of the ACTIVE
//     activation: the label that started it is consumed (P4).
//   - The retirement of a round drops its admitted but undelivered input:
//     an answer to an earlier Attempt's question never reaches a Turn of a
//     later Attempt (P6).
//   - The refusal of a rebind while the Turn that the closure stopped is
//     still finishing says to remove the binding label and add it again
//     (P7).

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// finishingRebind is what a rebind while the Turn that the closure stopped
// was still finishing left: the Work Item, the Developer App's comments
// that a Turn is still finishing, and the admissions, all read while that
// Turn was live.
type finishingRebind struct {
	item      repository.WorkItem
	finishing []string
	admitted  int
}

// rebindWhileFinishing scripts a Developer Turn that outlasts its stop: it
// opens Pull Request #2, and while it is live, the maintainer closes the
// Issue, reopens it, and removes and adds the binding label again. The
// Turn then tries to declare its outcome and ends.
func rebindWhileFinishing(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int, read workItemReader) finishingRebind {
	t.Helper()
	var live finishingRebind
	run.Script(baseline.Developer,
		scriptedagent.OutlastStop(),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		meanwhile(run, func() { run.CloseIssue(maintainer, issue) }),
		meanwhile(run, func() { run.ReopenIssue(maintainer, issue) }),
		meanwhile(run, func() {
			run.RemoveLabel(maintainer, issue, bindingLabelX)
			run.AddLabel(maintainer, issue, bindingLabelX)
		}),
		scriptedagent.Hook(func(ctx context.Context) error {
			item, err := read(ctx)
			live = finishingRebind{item: item, finishing: developerComments(t, run, "still finishing"), admitted: len(run.Effects().Admissions)}
			return err
		}),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	return live
}

// T1 (I-1, pin): a rebind is refused while the Turn that the closure
// stopped is still finishing. While the Turn is live, the Work Item has
// only its cancelled Attempt 1, one Developer App comment says that the
// stopped Turn is still finishing, and no second Turn was admitted; the
// refused rebind leaves the binding label on the Issue. Once the Turn has
// ended, a rebind starts Attempt 2, which adopts #2 and completes.
func TestARebindIsRefusedWhileTheStoppedTurnIsFinishing(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		live := rebindWhileFinishing(t, run, maintainer, issue, read)

		if len(live.item.Attempts) != 1 || live.item.Attempts[0].State != attemptCancelled {
			t.Fatalf("Attempts while the stopped Turn was live = %s, want only the cancelled Attempt 1", described(live.item.Attempts))
		}
		if len(live.finishing) != 1 || !strings.Contains(live.finishing[0], refusedAttempt) {
			t.Errorf("Developer App comments while the stopped Turn was live = %q, want one refusing the rebind", live.finishing)
		}
		if live.admitted != 1 {
			t.Errorf("admissions while the stopped Turn was live = %d, want the stopped Turn's only", live.admitted)
		}
		if !slices.Contains(issueLabelsOf(run), bindingLabelX) {
			t.Errorf("Issue labels = %q, want the refused rebind's %s kept", issueLabelsOf(run), bindingLabelX)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Fatalf("Attempts once the stopped Turn ended = %s, want no Attempt 2 before the next rebind", described(item.Attempts))
		}

		scriptPublication(run, "Published the greeting to the open Change Proposal.")
		rebind(run, maintainer, issue)
		item := mustRead(t, read)
		wantRebound(t, item)
		wantAssociationRefs(t, item)
		if finishing := developerComments(t, run, "still finishing"); len(finishing) != 1 {
			t.Errorf("Developer App comments = %q, want the one refusal only", finishing)
		}
	})
}

// P7 (N-6): the refusal of a rebind while the Turn that the closure
// stopped is still finishing tells the maintainer to remove the binding
// label and add it again, which is how a rebind is retried, since the
// refusal leaves the label on the Issue.
func TestTheFinishingRebindRefusalSaysToRemoveAndAddTheLabelAgain(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		live := rebindWhileFinishing(t, run, maintainer, issue, read)
		if len(live.finishing) != 1 {
			t.Fatalf("Developer App comments while the stopped Turn was live = %q, want one refusing the rebind", live.finishing)
		}
		if refusal := live.finishing[0]; !strings.Contains(strings.ToLower(refusal), "remove") || !strings.Contains(refusal, bindingLabelX) {
			t.Errorf("rebind refusal = %q, want it to say to remove the label %s and add it again", refusal, bindingLabelX)
		}
	})
}

// P2 (N-1): a binding label on a closed Issue whose Work Item is bound is
// refused with the Closed refusal comment, as on an unbound Issue and as
// every other human trigger on a closed Issue is. Attempt 1 completes and
// the maintainer closes the Issue, then removes and adds the binding label
// again: no Attempt 2, no Turn, and one Developer App comment that says the
// Issue is closed; a redelivery posts no second one.
func TestABindingLabelOnAClosedBoundIssueIsRefusedWithAComment(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)

		scriptPublication(run, "Published the greeting again.")
		admitted := len(run.Effects().Admissions)
		rebind(run, maintainer, issue)

		if item := mustRead(t, read); len(item.Attempts) != 1 || !item.Closed {
			t.Errorf("Work Item closed %t with Attempts %s, want it closed with no Attempt 2", item.Closed, described(item.Attempts))
		}
		if got := len(run.Effects().Admissions); got != admitted {
			t.Errorf("admissions grew from %d to %d, want no Turn on a closed Issue", admitted, got)
		}
		refusals := developerComments(t, run, refusedAttempt)
		if len(refusals) != 1 || !strings.Contains(refusals[0], "closed") {
			t.Fatalf("Developer App refusals = %q, want one that says the Issue is closed", refusals)
		}
		deliveries := labelDeliveries(t, run, bindingLabelX)
		run.Redeliver(deliveries[len(deliveries)-1].ID)
		run.Step()
		settle(run)
		if again := developerComments(t, run, refusedAttempt); len(again) != 1 {
			t.Errorf("Developer App refusals after the redelivery = %q, want the one refusal only", again)
		}
	})
}

// v7BlockedTriggers is v5Triggers whose development Stage may declare
// blocked.
var v7BlockedTriggers = strings.Replace(v5Triggers,
	"      needs_input:\n        kind: needs_human_input\n",
	"      needs_input:\n        kind: needs_human_input\n      blocked:\n        kind: blocked\n", 1)

// P3 (N-2): a blocked outcome interrupts its own activation, so
// omnigrex:run redoes the blocked Stage, as after an ending without an
// outcome. While development runs, work:notes queues notes; development
// declares blocked, which hands the Attempt off (BLOCKED) and ends the
// queued notes. omnigrex:run resumes development in Attempt 2, not notes.
func TestOmnigrexRunResumesTheBlockedStageNotTheQueuedOne(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v7BlockedTriggers)
		run.Script(baseline.Developer,
			meanwhile(run, func() { run.AddLabel(maintainer, issue, notesLabel) }),
			scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		attempt := wantHandoff(t, mustRead(t, read), handoffBlocked)
		development, notes := activationsOf(attempt, "development"), activationsOf(attempt, "notes")
		if len(development) != 1 || len(notes) != 1 {
			t.Fatalf("Attempt 1 = %s, want the blocked development and the queued notes", described([]repository.Attempt{attempt}))
		}
		if attempt.Handoff.Interrupted != development[0].ID {
			t.Errorf("Handoff = %+v, want it to name the blocked development %s as interrupted", attempt.Handoff, development[0].ID)
		}

		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "development" {
			t.Fatalf("Attempts = %s, want omnigrex:run to resume development in Attempt 2", described(item.Attempts))
		}
		if item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want the resumed Attempt 2 COMPLETED", described(item.Attempts))
		}
	})
}

// P4 (N-3): a closure never skips the consumption of the trigger label of
// the ACTIVE activation. Attempt 1 completes; work:redo reactivates the
// Work Item at redo, whose removal of work:redo fails, so it backs off
// ahead of redo's Turn. The maintainer closes the Issue: Attempt 2 is
// CANCELLED, and once GitHub answers again, work:redo is removed.
func TestAClosureConsumesTheLabelOfTheActiveActivation(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Redo(true))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodDelete, Path: "/repos/acme/widgets/issues/1/labels/" + redoLabel, Status: http.StatusBadGateway, Times: 2,
		})

		scriptPublication(run, "Redid the greeting.")
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptActive || hits() != 1 {
			t.Fatalf("Attempts = %s after %d failed removals of %s, want Attempt 2 ACTIVE at redo after the first", described(item.Attempts), hits(), redoLabel)
		}
		if removal, found := labelRemovalOf(item, redoLabel); !found || removal.State != repository.EffectPending {
			t.Fatalf("removal of %s = %+v (%t), want it PENDING", redoLabel, removal, found)
		}
		run.CloseIssue(maintainer, issue)
		run.Step()
		settleForADay(run)

		wantCancelled(t, mustRead(t, read))
		if slices.Contains(issueLabelsOf(run), redoLabel) {
			t.Errorf("Issue labels = %q, want %s consumed: the closure never skips the active activation's label consumption", issueLabelsOf(run), redoLabel)
		}
	})
}

// promptedInput matches a human input line of a Turn's prompt.
var promptedInput = regexp.MustCompile(`(?m)^- Human input `)

// earlierAnswer is the maintainer's answer to a round of Attempt 1 that no
// Turn of Attempt 1 received.
const earlierAnswer = "Use English for the greeting of Attempt 1."

// P6 (N-5): the retirement of a round drops the input admitted for it and
// not yet delivered: an answer to an earlier Attempt's question never
// reaches a Turn of the new Attempt. Development asks a question of a
// clarification round, and while its Turn is live, the maintainer answers
// it, which is admitted for the next Turn of development's Participant;
// the Turn then ends without an outcome (NO_OUTCOME). omnigrex:run resumes
// development in Attempt 2 in the same Participant: its Turn gets neither
// the answer nor a pointer to it.
//
// V9 fix round 1 (orchestrator decision of 2026-12-12) scopes P6 to the
// delivery of clarification input: Attempt 2's Turn takes no answer and its
// prompt delivers no human input. The answer is also a User comment on the
// Issue, which the issue input of development inlines like every User
// comment (Q17, L5): the answer's text may appear in the prompt only as
// that comment, reported and attributed to its author.
func TestARetiredRoundsUndeliveredAnswerNeverReachesTheNextAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, clarifyingWorkflow)
		var before, after int
		run.Script(baseline.Developer,
			scriptedagent.Ask("language", baseline.Question),
			scriptedagent.Hook(func(context.Context) error {
				before = len(omnigrexCommentBodies(t, run))
				return nil
			}),
			meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex answer R1\n"+earlierAnswer) }),
			scriptedagent.Hook(func(context.Context) error {
				after = len(omnigrexCommentBodies(t, run))
				return nil
			}),
			scriptedagent.Finish(baseline.OutcomeBlocked, "The Issue does not say which language the greeting uses."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		wantHandoff(t, mustRead(t, read), repository.HandoffNoOutcome)
		if after != before+1 {
			t.Fatalf("Omnigrex comments grew from %d to %d on the answer, want its one receipt: the answer must be admitted", before, after)
		}

		scriptProposal(run)
		admitted := len(run.Effects().Admissions)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		for _, admission := range run.Effects().Admissions[admitted:] {
			for _, input := range admission.Inputs {
				if input.Kind == scenario.InputAnswer {
					t.Errorf("Attempt 2's Turn input %+v, want no answer to Attempt 1's round", input)
				}
			}
		}
		turns := run.AgentTurns()
		if len(turns) < 2 {
			t.Fatalf("agent Turns = %d, want Attempt 1's and Attempt 2's", len(turns))
		}
		prompt := turns[1].Prompt
		if promptedInput.MatchString(prompt) {
			t.Errorf("Attempt 2's prompt delivers Attempt 1's answer as human input:\n%s", prompt)
		}
		answerComment := "/omnigrex answer R1\n" + earlierAnswer
		if strings.Contains(strings.ReplaceAll(prompt, strconv.Quote(answerComment), ""), earlierAnswer) {
			t.Errorf("Attempt 2's prompt holds Attempt 1's answer other than as the reported Issue comment %s:\n%s", strconv.Quote(answerComment), prompt)
		}
		if strings.Contains(prompt, strconv.Quote(answerComment)) {
			wantAttributed(t, "the answer as an Issue comment", prompt, answerComment, baseline.Maintainer)
		}
		// A delivered answer would wait for its assessment before the
		// outcome, so Attempt 2 completes only without it.
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want the resumed Attempt 2 COMPLETED", described(item.Attempts))
		}
	})
}

// v7ClosedTriggers is v5Workflow with a human_fix Stage that a review
// requesting changes reactivates, so both a push and a review on the
// Change Proposal would start a new Attempt once the Attempt ended.
var v7ClosedTriggers = v5Workflow + `  human_fix:
    profile: developer
    instructions: Address the changes a maintainer requested.
    inputs: [issue, change_proposal]
    triggers:
      - github_pull_request_review: changes_requested
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

// closedRefusals returns the Developer App's refusals that say the Issue
// is closed.
func closedRefusals(t *testing.T, run *scenario.Run) []string {
	t.Helper()
	return slices.DeleteFunc(developerComments(t, run, refusedAttempt), func(body string) bool { return !strings.Contains(body, "Issue is closed") })
}

// T2 (N-1, pin): the refusal of pushes and reviews on a closed Issue is
// reported once per kind of trigger and Attempt. Attempt 1 completes on
// #2 and the maintainer closes the Issue; two pushes to #2 post one
// refusal, and a review requesting changes one more. After a reopen, a
// rebind that completes Attempt 2, and a second closure, a push posts a
// new refusal.
func TestClosedIssueRefusalsAreReportedOncePerKindAndAttempt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v7ClosedTriggers)
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)

		for _, file := range []string{"human.txt", "human-again.txt"} {
			humanPush(run, maintainer, file)
			run.Step()
			settle(run)
		}
		if refusals := closedRefusals(t, run); len(refusals) != 1 {
			t.Fatalf("refusals on the closed Issue after two pushes = %q, want one", refusals)
		}
		run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
		run.Step()
		settle(run)
		if refusals := closedRefusals(t, run); len(refusals) != 2 {
			t.Fatalf("refusals on the closed Issue after the review = %q, want one more for the review", refusals)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Fatalf("Attempts = %s, want no Attempt 2 on the closed Issue", described(item.Attempts))
		}

		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)
		scriptPublication(run, "Published the greeting again.")
		scriptApproval(run)
		rebind(run, maintainer, issue)
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %s, want the rebound Attempt 2 COMPLETED", described(item.Attempts))
		}
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)
		humanPush(run, maintainer, "human-once-more.txt")
		run.Step()
		settle(run)
		if refusals := closedRefusals(t, run); len(refusals) != 3 {
			t.Errorf("refusals on the closed Issue = %q, want a new one for the push after Attempt 2", refusals)
		}
	})
}

// T4 (N-3, pin): a closure during a later Stage cancels the Attempt
// without a Human Handoff, so omnigrex:run after the reopen restarts the
// Work Item at the Stage of workflow.started, not at the cancelled one.
// Development publishes #2, and the maintainer closes the Issue while
// review runs; after the reopen, omnigrex:run starts Attempt 2 at
// development, which completes.
func TestOmnigrexRunAfterAClosureDuringReviewRestartsAtWorkflowStarted(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(reviewWorkflow))
		scriptProposal(run)
		scriptApproval(run, meanwhile(run, func() { run.CloseIssue(maintainer, issue) }))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		cancelled := wantCancelled(t, mustRead(t, read))
		if last := cancelled.Activations[len(cancelled.Activations)-1]; last.Stage != "review" {
			t.Fatalf("Attempt 1 = %s, want the closure during review", described([]repository.Attempt{cancelled}))
		}
		run.ReopenIssue(maintainer, issue)
		run.Step()
		settle(run)

		scriptPublication(run, "Published the greeting again.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 2 || item.Attempts[1].Activations[0].Stage != "development" {
			t.Fatalf("Attempts = %s, want omnigrex:run to restart at development in Attempt 2", described(item.Attempts))
		}
		if item.Attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want Attempt 2 COMPLETED", described(item.Attempts))
		}
	})
}

// T5 (N-5, pin): every refused delivery of a label or command gets its own
// refusal comment. The Work Item is in Human Handoff and its Issue is
// closed; the maintainer adds omnigrex:run, which is refused and consumed,
// and adds it again: two refusals.
func TestEveryRefusedDeliveryGetsItsOwnComment(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5ResumeWorkflow)
		handOffDevelopment(t, run, maintainer, issue, read)
		run.CloseIssue(maintainer, issue)
		run.Step()
		settle(run)

		for range 2 {
			run.AddLabel(maintainer, issue, legacyStartLabel)
			run.Step()
			settle(run)
		}
		if refusals := closedRefusals(t, run); len(refusals) != 2 {
			t.Errorf("refusals on the closed Issue = %q, want one for each omnigrex:run", refusals)
		}
		if item := mustRead(t, read); len(item.Attempts) != 1 {
			t.Errorf("Attempts = %s, want no Attempt 2 on the closed Issue", described(item.Attempts))
		}
	})
}

// T6 (N-6, pin): an infrastructure retry of a continued Turn keeps the
// answers that continued it. Development waits for an answer; the
// maintainer's answer continues it, and the continued Turn crashes, so it
// is retried as <request>.r1: the retry's request carries the answer, as
// the request it retries did. (What the retry's Turn can then declare is
// not this test's concern.)
func TestARetriedContinuationKeepsItsAnswers(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := deployedRun(t, target, workflowFile(clarifyingWorkflow), 1)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer, scriptedagent.Crash())
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settleForADay(run)

		item := mustRead(t, read)
		development := activationsOf(item.Attempts[0], "development")
		if len(development) != 1 || development[0].TurnRequestID != repository.RetryRequest(development[0].ID+".1") {
			t.Fatalf("development = %+v, want its continued Turn retried once", development)
		}
		admissions := run.Effects().Admissions
		if len(admissions) != 3 {
			t.Fatalf("admissions = %+v, want the asking Turn, the continued one, and its retry", admissions)
		}
		for index, admission := range admissions[1:] {
			if !slices.ContainsFunc(admission.Inputs, func(input scenario.Input) bool { return input.Kind == scenario.InputAnswer }) {
				t.Errorf("admission %d = %+v, want the answer that continued development", index+1, admission)
			}
		}
	})
}

// P9: an infrastructure retry of a continued Turn carries the human input
// that the Turn it retries was given, so the retry assesses the answer and
// declares its outcome, and the Attempt completes as it would without the
// crash. Development waits for an answer; the maintainer's answer
// continues it, and the continued Turn crashes before it assessed the
// answer. Its retry's prompt delivers the answer, which it assesses before
// it opens the Change Proposal and declares published.
func TestARetriedContinuationDeliversTheAnswerAndReachesItsOutcome(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := deployedRun(t, target, workflowFile(clarifyingWorkflow), 1)
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer, scriptedagent.Crash())
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settleForADay(run)

		turns := run.AgentTurns()
		if len(turns) != 3 {
			t.Fatalf("agent Turns = %d, want the asking Turn, the continued one, and its retry", len(turns))
		}
		if prompt := turns[2].Prompt; !promptedInput.MatchString(prompt) {
			t.Errorf("the retry's prompt delivers no human input, want the answer its continued Turn was given:\n%s", prompt)
		}
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Attempts[0].Handoff != nil {
			t.Fatalf("Attempts = %s, want Attempt 1 COMPLETED by the retried continuation", described(item.Attempts))
		}
		development := activationsOf(item.Attempts[0], "development")
		if len(development) != 1 || development[0].TurnRequestID != repository.RetryRequest(development[0].ID+".1") || development[0].Outcome != baseline.OutcomePublished {
			t.Errorf("development = %+v, want its retried continuation to declare published", development)
		}
	})
}
