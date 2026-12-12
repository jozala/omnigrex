package configurabletarget_test

// Phase-two slice V6 review fix round 2 (decisions D3 to D6, recorded in
// 0076), on the memory and the PostgreSQL target. Written before the fixes.
//
//   - D3 (I1): human input is admitted for a Participant only when the
//     Participant's active activation runs a Stage that defines a
//     needs_human_input outcome, or when it answers the Participant's open
//     round. Otherwise nothing is queued, and the human gets an explicit
//     receipt that says so. No Human Handoff follows: the Stage completes
//     normally.
//   - D4 (I2): submit_review is refused while the Reviewer has unassessed,
//     pending, or uncertain human input, with the same evidence and fence
//     order as complete_stage, and the refusal names it as complete_stage
//     does. An unresolved but assessed round alone fences nothing.
//   - D5 (I3): request_clarification without questions is always rejected
//     with a non-error tool result whose next_action names
//     complete_stage(needs_human_input) as the yield. It never says
//     CLARIFICATION_WAIT, with pending human input or without.
//   - D6 (n1): input that arrives after an activation's outcome is
//     recorded and before settlement never gets a "queued" receipt that no
//     Turn delivers: it is refused with a receipt, or a Turn delivers it.
//
// The scripted agent reports the text of each tool result
// (scenario.Run.AgentResults).

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// queuedReceipt is the receipt of an input that was queued for an agent.
var queuedReceipt = regexp.MustCompile(`(?i)queued as A\d+`)

type githubComment = githubapi.IssueComment

// toolResult is one tool call of the scripted agent with the text of its
// result.
type toolResult struct {
	scriptedagent.Call
	Text string
}

// toolResults are the calls of tool by profile, in order, with the text of
// their results.
func toolResults(run *scenario.Run, profile, tool string) []toolResult {
	results := run.AgentResults()
	var found []toolResult
	for index, call := range run.AgentCalls() {
		if call.Profile == profile && call.Tool == tool {
			found = append(found, toolResult{Call: call, Text: results[index]})
		}
	}
	return found
}

// receiptOf is the body of the first comment of an Omnigrex App on the
// Issue after the comment that body made: the receipt of that input.
func receiptOf(t *testing.T, run *scenario.Run, body string) string {
	t.Helper()
	comments := issueComments(t, run)
	index := slices.IndexFunc(comments, func(comment githubComment) bool { return comment.Body == body })
	if index < 0 {
		t.Fatalf("no Issue comment %q", body)
	}
	for _, comment := range comments[index+1:] {
		if omnigrexApp.MatchString(comment.User.Login) {
			return comment.Body
		}
	}
	t.Fatalf("no receipt of the comment %q: the human never learns what became of it", body)
	return ""
}

// wantNotQueuedReceipt checks that the input body got a receipt, and that
// the receipt says nothing was queued for an agent.
func wantNotQueuedReceipt(t *testing.T, run *scenario.Run, body string) {
	t.Helper()
	receipt := receiptOf(t, run, body)
	if queuedReceipt.MatchString(receipt) || strings.TrimSpace(receipt) == "" {
		t.Errorf("receipt = %q, want an explicit receipt that nothing was queued", receipt)
	}
}

// wantCompletedWithoutHandoff checks that the Attempt completed normally.
func wantCompletedWithoutHandoff(t *testing.T, run *scenario.Run) {
	t.Helper()
	labels := projectedIssue(t, run.Effects()).Labels
	if !slices.Contains(labels, completedLabel) || slices.Contains(labels, humanHandoffLabel) {
		t.Errorf("Issue labels = %q, want %s and not %s: the Stage completes normally", labels, completedLabel, humanHandoffLabel)
	}
}

// deliveredAdmissions are the admissions whose inputs deliver human input,
// an answer-N beside the Issue and the Change Proposal.
func deliveredAdmissions(t *testing.T, run *scenario.Run) []string {
	t.Helper()
	var delivered []string
	for _, line := range admissionLines(t, run) {
		if strings.Contains(line, "answer-") {
			delivered = append(delivered, line)
		}
	}
	return delivered
}

// D3: the maintainer steers while the Developer's Turn runs a Stage that
// cannot pause for human input. Nothing is queued: the receipt says so, the
// published declaration is not fenced, no later Turn delivers the steer,
// and the Attempt completes without a Human Handoff.
func TestSteeringAStageThatCannotPauseQueuesNothing(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(walkingSkeleton))
		scriptProposal(run, commentLive(run, maintainer, issue, steering))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantCalls(t, run, proposalCalls...)
		wantNotQueuedReceipt(t, run, steering)
		wantCompletedWithoutHandoff(t, run)
		if delivered := deliveredAdmissions(t, run); len(delivered) != 0 {
			t.Errorf("admissions delivering human input = %q, want none", delivered)
		}
	})
}

// D3, the reviewer's I1: a steer while the Reviewer's Turn runs a review
// Stage without a waiting outcome. It is not admitted, so neither the
// review nor the declaration is fenced: the Reviewer approves, the Attempt
// completes, and the human has an explicit receipt that nothing was
// queued, instead of a dead end into Human Handoff.
func TestSteeringAReviewStageWithoutAWaitingOutcomeQueuesNothing(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(reviewWorkflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			commentLive(run, maintainer, issue, steering),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		calls := append(slices.Clone(proposalCalls),
			reviewerCall("submit_review", scriptedagent.Succeeded),
			reviewerCall("complete_stage", scriptedagent.Succeeded))
		wantCalls(t, run, calls...)
		wantNotQueuedReceipt(t, run, steering)
		wantCompletedWithoutHandoff(t, run)
	})
}

// D3: the fence is the Stage's, not the Workflow's. In a chain whose
// review Stage may wait, the same steer while the review Stage runs is
// queued for the Reviewer as before.
func TestSteeringAStageThatCanPauseIsStillQueued(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingChain))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			commentLive(run, maintainer, issue, steering),
			scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Reviewer,
			scriptedagent.AssessInput("The maintainer wants English."),
			scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if receipt := receiptOf(t, run, steering); !queuedReceipt.MatchString(receipt) {
			t.Errorf("receipt = %q, want the steer queued for the Reviewer", receipt)
		}
		if delivered := deliveredAdmissions(t, run); len(delivered) == 0 || !strings.Contains(delivered[0], "profile=reviewer") {
			t.Errorf("admissions delivering human input = %q, want the Reviewer's continued Turn", delivered)
		}
	})
}

// reviewRun runs the clarifying chain to its review Stage, whose
// Reviewer's Turns reviewer scripts, and returns the run and the
// maintainer.
func reviewRun(t *testing.T, target newTarget, reviewer func(run *scenario.Run, maintainer fakegithub.User, issue int)) (*scenario.Run, fakegithub.User) {
	t.Helper()
	run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingChain))
	scriptProposal(run)
	reviewer(run, maintainer, issue)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	return run, maintainer
}

// reviewCallsOf are the Reviewer's submit_review and complete_stage calls.
func reviewCallsOf(run *scenario.Run) ([]toolResult, []toolResult) {
	return toolResults(run, baseline.Reviewer, "submit_review"), toolResults(run, baseline.Reviewer, "complete_stage")
}

// wantNoApproval checks that no review approves the Change Proposal.
func wantNoApproval(t *testing.T, run *scenario.Run) {
	t.Helper()
	for _, review := range changeProposal(t, run.Effects()).Reviews {
		if review.State == "APPROVED" {
			t.Errorf("reviews = %+v, want no approval published while human input is not delivered and assessed", changeProposal(t, run.Effects()).Reviews)
		}
	}
}

// wantReviewRefusedAsTheDeclaration checks the Reviewer's last
// submit_review: it is refused with a tool result, and the refusal names
// the human input as the complete_stage refusal right after it does, the
// same evidence in the same words.
func wantReviewRefusedAsTheDeclaration(t *testing.T, what string, reviews, declarations []toolResult) {
	t.Helper()
	if len(reviews) == 0 || len(declarations) == 0 {
		t.Fatalf("%s: submit_review calls %+v and complete_stage calls %+v, want both", what, reviews, declarations)
	}
	review, declaration := reviews[len(reviews)-1], declarations[len(declarations)-1]
	if declaration.Status != scriptedagent.ToolError {
		t.Fatalf("%s: complete_stage = %+v, want it refused", what, declaration)
	}
	if review.Status != scriptedagent.ToolError {
		t.Errorf("%s: submit_review = %s %q, want it refused with a tool result", what, review.Status, review.Text)
	}
	if review.Text != declaration.Text {
		t.Errorf("%s: submit_review refusal = %q,\nwant it named as complete_stage names it: %q", what, review.Text, declaration.Text)
	}
}

// D4: the maintainer steers while the Reviewer's Turn runs a review Stage
// that may wait. The steer is pending for the Reviewer, so submit_review is
// refused as complete_stage is, and no approval reaches GitHub.
func TestSubmitReviewIsRefusedWhileHumanInputIsPending(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, _ := reviewRun(t, target, func(run *scenario.Run, maintainer fakegithub.User, issue int) {
			run.Script(baseline.Reviewer,
				commentLive(run, maintainer, issue, steering),
				scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
		})
		reviews, declarations := reviewCallsOf(run)
		wantReviewRefusedAsTheDeclaration(t, "pending", reviews, declarations)
		wantNoApproval(t, run)
	})
}

// D4: the Reviewer's continued Turn has the maintainer's answer delivered
// and approves without assessing it: submit_review is refused as
// complete_stage is.
func TestSubmitReviewIsRefusedWhileDeliveredInputIsUnassessed(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer := reviewRun(t, target, func(run *scenario.Run, _ fakegithub.User, _ int) {
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
		})
		answerAndStep(run, maintainer)
		reviews, declarations := reviewCallsOf(run)
		wantReviewRefusedAsTheDeclaration(t, "unassessed", reviews, declarations)
		wantNoApproval(t, run)
	})
}

// D4: the Reviewer assesses the delivered answer as uncertain and
// approves: submit_review is refused as complete_stage is.
func TestSubmitReviewIsRefusedWhileAnAssessmentIsUncertain(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer := reviewRun(t, target, func(run *scenario.Run, _ fakegithub.User, _ int) {
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
			run.Script(baseline.Reviewer,
				scriptedagent.AssessInputUncertain("The answer does not say which English variant."),
				scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
		})
		answerAndStep(run, maintainer)
		reviews, declarations := reviewCallsOf(run)
		wantReviewRefusedAsTheDeclaration(t, "uncertain", reviews, declarations)
		wantNoApproval(t, run)
	})
}

// answerAndStep answers the Reviewer's round as the maintainer and steps.
func answerAndStep(run *scenario.Run, maintainer fakegithub.User) {
	run.Comment(maintainer, workItem, baseline.Answer)
	run.Step()
}

// wantApprovalAllowed checks that the Reviewer's last submit_review and
// complete_stage succeeded, the approval is on GitHub, and the Attempt
// completed.
func wantApprovalAllowed(t *testing.T, what string, run *scenario.Run) {
	t.Helper()
	reviews, declarations := reviewCallsOf(run)
	if len(reviews) == 0 || reviews[len(reviews)-1].Status != scriptedagent.Succeeded {
		t.Errorf("%s: submit_review = %+v, want it allowed", what, reviews)
	}
	if len(declarations) == 0 || declarations[len(declarations)-1].Status != scriptedagent.Succeeded {
		t.Errorf("%s: complete_stage = %+v, want approved declared", what, declarations)
	}
	if !slices.ContainsFunc(changeProposal(t, run.Effects()).Reviews, func(review fakegithub.ProjectedReview) bool { return review.State == "APPROVED" }) {
		t.Errorf("%s: reviews = %+v, want the approval", what, changeProposal(t, run.Effects()).Reviews)
	}
	wantCompletedWithoutHandoff(t, run)
}

// D4, the reviewer's I2 scenario A: the Reviewer waited, and its continued
// Turn assessed the delivered answer without resolving the round's
// question. An unresolved but assessed round fences nothing:
// submit_review and approved are allowed on both platforms.
func TestSubmitReviewIsAllowedWithAnAssessedButUnresolvedRound(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer := reviewRun(t, target, func(run *scenario.Run, _ fakegithub.User, _ int) {
			run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
			run.Script(baseline.Reviewer,
				scriptedagent.AssessInputUnresolved("The maintainer chose English; the question stays open for the record."),
				scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
		})
		answerAndStep(run, maintainer)
		wantApprovalAllowed(t, "assessed, unresolved round", run)
	})
}

// D4, the reviewer's I2 scenario B: the Reviewer asks a question and goes
// on without waiting for it. The round is open and unanswered, with no
// human input at all: submit_review and approved are allowed on both
// platforms.
func TestSubmitReviewIsAllowedWithAnOpenUnansweredRound(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingChain))
		scriptProposal(run)
		run.Script(baseline.Reviewer,
			scriptedagent.Ask("question-1", "Should the greeting also mention the contributing guide?"),
			scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantApprovalAllowed(t, "open, unanswered round", run)
	})
}

// clarificationRejection is the result of a rejected request_clarification.
type clarificationRejection struct {
	Outcome    string `json:"outcome"`
	Status     string `json:"status"`
	NextAction string `json:"next_action"`
}

// wantEmptyRequestRejected checks a request_clarification without
// questions: a non-error tool result that rejects it, never a wait, whose
// next_action names complete_stage(needs_human_input) as the yield.
func wantEmptyRequestRejected(t *testing.T, what string, call toolResult) {
	t.Helper()
	if call.Status != scriptedagent.Succeeded {
		t.Errorf("%s: request_clarification = %s %q, want a non-error tool result", what, call.Status, call.Text)
		return
	}
	var result clarificationRejection
	if err := json.Unmarshal([]byte(call.Text), &result); err != nil {
		t.Fatalf("%s: request_clarification result %q: %v", what, call.Text, err)
	}
	if strings.Contains(call.Text, "CLARIFICATION_WAIT") || result.Status != "rejected" {
		t.Errorf("%s: request_clarification = %s, want it rejected, never CLARIFICATION_WAIT", what, call.Text)
	}
	if !strings.Contains(result.NextAction, "complete_stage") || !strings.Contains(result.NextAction, "needs_human_input") {
		t.Errorf("%s: next_action = %q, want it to name complete_stage(needs_human_input) as the yield", what, result.NextAction)
	}
}

// D5: the Developer calls request_clarification without questions, first
// with no human input, then with the maintainer's steer pending. Both are
// rejected the same way; the Developer then yields with
// complete_stage(waiting), and its continued Turn gets the steer.
func TestARequestWithoutQuestionsIsAlwaysRejected(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(yieldingWorkflow))
		run.Script(baseline.Developer,
			scriptedagent.AskNothing(),
			commentLive(run, maintainer, issue, steering),
			scriptedagent.AskNothing(),
			scriptedagent.Finish("waiting", "Reading the maintainer's new direction."))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer wants English."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		requests := toolResults(run, baseline.Developer, "request_clarification")
		if len(requests) != 2 {
			t.Fatalf("request_clarification calls = %+v, want two", requests)
		}
		wantEmptyRequestRejected(t, "without human input", requests[0])
		wantEmptyRequestRejected(t, "with pending human input", requests[1])
		for _, comment := range omnigrexCommentBodies(t, run) {
			if strings.Contains(comment, "/omnigrex answer R") {
				t.Errorf("Omnigrex comment %q, want no question round published for an empty request", comment)
			}
		}
		wantCompletedWithoutHandoff(t, run)
	})
}

// D6: input that arrives after the Developer's outcome is recorded, before
// its Turn ends and the outcome settles. Whether it is refused or fenced at
// settlement, the human is never told it is queued unless a Turn delivers
// it. ends is whether the outcome ends the Attempt; otherwise the review
// Stage of another Participant follows.
func TestInputAfterTheDeclarationBeforeSettlementIsNeverFalselyQueued(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, workflow string
	}{
		{"ending the Attempt", yieldingWorkflow},
		{"starting the next Stage", clarifyingChain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(tc.workflow))
				run.Script(baseline.Developer,
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
					scriptedagent.Declare(baseline.OutcomePublished, "Added the greeting."),
					commentLive(run, maintainer, issue, steering),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
				// A Turn that delivers the steer, if settlement chooses to.
				run.Script(baseline.Developer,
					scriptedagent.AssessInput("The maintainer wants English."),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
				run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()

				declarations := toolResults(run, baseline.Developer, "complete_stage")
				if len(declarations) == 0 || declarations[0].Status != scriptedagent.Succeeded {
					t.Fatalf("complete_stage calls = %+v, want the first declaration recorded", declarations)
				}
				receipt := receiptOf(t, run, steering)
				if queuedReceipt.MatchString(receipt) && len(deliveredAdmissions(t, run)) == 0 {
					t.Errorf("receipt = %q, but no Turn delivers the steer (admissions %q): a false queued receipt", receipt, admissionLines(t, run))
				}
				if !queuedReceipt.MatchString(receipt) && len(deliveredAdmissions(t, run)) != 0 {
					t.Errorf("receipt = %q, but a Turn delivers the steer (admissions %q)", receipt, admissionLines(t, run))
				}
			})
		})
	}
}
