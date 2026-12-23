package configurabletarget_test

// M8 slice S5 "Reviews" (M8 plan sections 2.4, 2.5, and 4.1; design record
// UI-Q7, Q12, Q18, Q25, Q26, Q33, Q42, Q53; decision 0109). The scenarios run
// on every target (memory, and postgres in the integration tier). They are
// written from the plan and the record before the implementation.
//
// Expected behaviour of the targets:
//
//   - A Review is one entry of the Work Item's conversation, with a verdict,
//     the commit it judged, text, and inline comments with file, line range,
//     and side. It comes from the Reviewer, from anyone who reviews the
//     Change Proposal's pull request, or from a person in Omnigrex.
//   - The Reviewer's Review is still posted as a native review. What
//     review_approved and review_changes_requested verify is Omnigrex's
//     record: the Review of the declaring activation on the current head.
//     Neither another author's Review nor the state of GitHub's review list
//     counts, so a dismissal on GitHub changes nothing (UI-Q53).
//   - The trigger review: approved | changes_requested replaces
//     github_pull_request_review without an alias. It fires for a person's
//     verdict alone, from GitHub or from Omnigrex. GitHub triggers keep
//     checking repository roles; the core operation does not (UI-Q12).
//   - list_reviews replaces list_pull_request_reviews and reads the record;
//     list_review_threads keeps reading GitHub.
//   - A person's Review in Omnigrex appears on the pull request as a comment
//     under the person's name and never as a native review.
//   - A review of another pull request than the Change Proposal never counts.
//
// The Issue is #2 and the Change Proposal #3, so neither number is that of
// the Work Item W-1. What Omnigrex stores is read through
// configurabletarget.Reviews, configurabletarget.Conversation, and the Stage
// activations of the repositories; a person in Omnigrex acts through
// Intake.SubmitReview.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	listReviews       = "list_reviews"
	formerListReviews = "list_pull_request_reviews"
	reviewTrigger     = "review"
	formerTrigger     = "github_pull_request_review"

	// reviewedPull is the Change Proposal's pull request.
	reviewedPull = 3
)

// reviewedPullPath is the API path of the Change Proposal.
var reviewedPullPath = fmt.Sprintf("/repos/%s/%s/pulls/%d", scenario.Owner, scenario.Repository, reviewedPull)

// reviewedRun is a conversationRun whose recorded Reviews can be read, and in
// which a person can review in Omnigrex.
type reviewedRun struct {
	*conversationRun
	observed *configurabletarget.Intake
}

func newReviewedRun(t *testing.T, target conversationTarget, files map[string]string) *reviewedRun {
	t.Helper()
	run := &reviewedRun{}
	run.conversationRun = newConversationRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
		run.observed = observed
		return target(t, observed)
	}, files)
	run.GitHub().ReportPatches()
	return run
}

// reviewScenario runs play as the scenario name on every target, each on a
// new Run of the Workflow document.
func reviewScenario(t *testing.T, name, document string, play func(t *testing.T, run *reviewedRun)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		names := slices.Sorted(maps.Keys(conversationTargets))
		if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
			t.Fatalf("M8 S5 targets = %q, want every target", names)
		}
		for _, target := range names {
			t.Run(target, func(t *testing.T) { play(t, newReviewedRun(t, conversationTargets[target], workflowFile(document))) })
		}
	})
}

// propose binds the Issue #2, whose Developer Turn opens the Change Proposal
// #3 and declares published, and runs to quiescence.
func (run *reviewedRun) propose() {
	run.t.Helper()
	number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.bind(run.GitHub(), number, bindingLabelX)
	settle(run.Run)
	if pull := run.reviewed(); pull.State != "open" || pull.Head != branch || number != reviewedPull-1 {
		run.t.Fatalf("the Change Proposal of Issue #%d = %+v, want #%d open from %s", number, pull, reviewedPull, branch)
	}
}

// reviewed is the Change Proposal's pull request on GitHub.
func (run *reviewedRun) reviewed() fakegithub.ProjectedPullRequest {
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Number == reviewedPull {
			return pull
		}
	}
	return fakegithub.ProjectedPullRequest{}
}

// nativeReviews are the reviews of the Change Proposal as GitHub reports them.
func (run *reviewedRun) nativeReviews() []githubapi.Review {
	run.t.Helper()
	client, token := developerClient(run.t, run.Run)
	reviews, err := client.ListPullRequestReviews(run.t.Context(), token, scenario.Owner, scenario.Repository, reviewedPull)
	run.must(err)
	return reviews
}

// dismiss is a step that dismisses, as bob, the latest native review of the
// Change Proposal by the account login.
func (run *reviewedRun) dismiss(login string) error {
	client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
	if err != nil {
		return err
	}
	app, _ := run.GitHub().App(scenario.DeveloperApp)
	token, err := client.CreateInstallationToken(context.Background(), run.GitHub().AppJWT(scenario.DeveloperApp), app.InstallationID)
	if err != nil {
		return err
	}
	reviews, err := client.ListPullRequestReviews(context.Background(), token.Token, scenario.Owner, scenario.Repository, reviewedPull)
	if err != nil {
		return err
	}
	for _, review := range slices.Backward(reviews) {
		if review.User.Login == login {
			return run.GitHub().DismissReview(run.bob, reviewedPull, review.ID, "This is settled elsewhere.")
		}
	}
	return fmt.Errorf("no review by %s to dismiss", login)
}

// during is a Hook that acts while the Turn is live and lets the target
// process what that caused. A failed act stops the test through the driver.
func (run *reviewedRun) during(acts ...func() error) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		for _, act := range acts {
			if err := act(); err != nil {
				return err
			}
			if err := run.StepOthers(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

// submit is the Reviewer's call of submit_review.
func submit(event githubapi.ReviewEvent, body string, comments ...any) scriptedagent.Intent {
	arguments := map[string]any{"event": string(event), "body": body}
	if len(comments) != 0 {
		arguments["comments"] = comments
	}
	return scriptedagent.Invoke("submit_review", arguments)
}

// attempts are the Attempts of W-1.
func (run *reviewedRun) attempts() []repository.Attempt {
	run.t.Helper()
	id, err := run.repositories().WorkItems.Numbered(run.t.Context(), 1)
	run.must(err)
	item, err := run.repositories().WorkItems.Get(run.t.Context(), id)
	run.must(err)
	return item.Attempts
}

// stageActivations are the activations of stage of W-1, of every Attempt.
func (run *reviewedRun) stageActivations(stage string) []repository.Activation {
	run.t.Helper()
	var activations []repository.Activation
	for _, attempt := range run.attempts() {
		activations = append(activations, activationsOf(attempt, stage)...)
	}
	return activations
}

// wantDeclarations checks that the Reviewer's calls of complete_stage ended
// with statuses, in order.
func (run *reviewedRun) wantDeclarations(statuses ...scriptedagent.Status) {
	run.t.Helper()
	calls := toolResults(run.Run, baseline.Reviewer, "complete_stage")
	got := make([]scriptedagent.Status, 0, len(calls))
	for _, call := range calls {
		got = append(got, call.Status)
	}
	if !slices.Equal(got, statuses) {
		run.t.Errorf("the Reviewer's declarations = %+v, want the statuses %q (UI-Q25, Q53)", calls, statuses)
	}
}

// wantSubmitted checks that count calls of submit_review were made and all
// succeeded, so that a declaration is not refused for the lack of a review
// that the scenario means to exist.
func (run *reviewedRun) wantSubmitted(count int) {
	run.t.Helper()
	calls := toolResults(run.Run, baseline.Reviewer, "submit_review")
	if len(calls) != count || slices.ContainsFunc(calls, func(call toolResult) bool { return call.Status != scriptedagent.Succeeded }) {
		run.t.Fatalf("the Reviewer's submit_review calls = %+v, want %d that succeeded", calls, count)
	}
}

// Whoever writes a Review: a GitHub account, or the Reviewer.
func onGitHub(kind configurabletarget.PersonKind, account githubapi.User) configurabletarget.Person {
	return configurabletarget.Person{Kind: kind, Name: account.Login, ExternalID: strconv.FormatInt(account.ID, 10)}
}

var theReviewer = configurabletarget.Person{Kind: configurabletarget.PersonAgent, Name: baseline.Reviewer}

// recorded is the Review that a conversation entry of the kind Review holds.
func recorded(author configurabletarget.Person, verdict configurabletarget.Verdict, commit, text string, comments ...configurabletarget.InlineComment) configurabletarget.Review {
	return configurabletarget.Review{
		ConversationEntry: configurabletarget.ConversationEntry{Kind: configurabletarget.EntryReview, Author: author, Text: text},
		Verdict:           verdict, Commit: commit, Comments: comments,
	}
}

// ingested is the recorded Review of a review that was submitted on GitHub.
func ingested(native githubapi.Review, kind configurabletarget.PersonKind, verdict configurabletarget.Verdict, comments ...configurabletarget.InlineComment) configurabletarget.Review {
	review := recorded(onGitHub(kind, native.User), verdict, native.CommitID, native.Body, comments...)
	review.URL = native.HTMLURL
	return review
}

// of is review as submitted by the Stage activation.
func of(activation string, review configurabletarget.Review) configurabletarget.Review {
	review.Activation = activation
	return review
}

// describedReviews are the reviews as failure messages and comparisons show
// them: all that the scenarios prescribe of a Review.
func describedReviews(reviews []configurabletarget.Review) []string {
	lines := make([]string, 0, len(reviews))
	for _, review := range reviews {
		author := review.Author
		if author.Kind == configurabletarget.PersonAgent {
			// The record prescribes no external ID of an agent.
			author.ExternalID = ""
		}
		line := fmt.Sprintf("%s by %s %q (%s): %s on %s %q, activation %q, link %q, edited %t, deleted %t",
			review.Kind, author.Kind, author.Name, author.ExternalID, review.Verdict, review.Commit, review.Text, review.Activation, review.URL, review.Edited, review.Deleted)
		for _, comment := range review.Comments {
			line += fmt.Sprintf("\n    on %s lines %d-%d %s: %q", comment.Path, comment.StartLine, comment.Line, comment.Side, comment.Text)
		}
		lines = append(lines, line)
	}
	return lines
}

// wantReviews checks that the recorded Reviews of W-1 are exactly want, in
// that order, each one entry of the kind Review of the conversation.
func (run *reviewedRun) wantReviews(want ...configurabletarget.Review) {
	run.t.Helper()
	stored, err := configurabletarget.Reviews(run.t.Context(), run.repositories(), "W-1")
	run.must(err)
	if got, wanted := describedReviews(stored), describedReviews(want); !slices.Equal(got, wanted) {
		run.t.Errorf("the recorded Reviews =\n  %s\nwant (UI-Q25)\n  %s", strings.Join(got, "\n  "), strings.Join(wanted, "\n  "))
	}
	var positions, entries []int64
	for _, review := range stored {
		positions = append(positions, review.Position)
	}
	for _, entry := range run.conversation() {
		if entry.Kind == configurabletarget.EntryReview {
			entries = append(entries, entry.Position)
		}
	}
	if !slices.Equal(positions, entries) {
		run.t.Errorf("the Reviews are at the positions %v, but the entries of the kind Review at %v: want each Review to be one entry (UI-Q7, Q25)", positions, entries)
	}
}

// evidenceWorkflow reviews what development published. The outcomes of the
// review Stage have names of their own, so that a scenario submits each
// review itself.
const evidenceWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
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
    inputs: [change_proposal]
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      lgtm:
        kind: review_approved
        ends_attempt: true
      revise:
        kind: review_changes_requested
        ends_attempt: true
      stuck:
        kind: blocked
`

// wantAttempts checks the states of the Attempts of W-1.
func (run *reviewedRun) wantAttempts(states ...repository.AttemptState) {
	run.t.Helper()
	var got []repository.AttemptState
	for _, attempt := range run.attempts() {
		got = append(got, attempt.State)
	}
	if !slices.Equal(got, states) {
		run.t.Errorf("Attempts = %s, want %q", described(run.attempts()), states)
	}
}

// recorded-review-is-approval-evidence (UI-Q25, Q53; M8 plan section 2.5;
// decision 0109), for either verdict: alice gives the same verdict on the
// same head on GitHub, which is recorded but is no evidence of the Reviewer's
// declaration. The Reviewer's own Review is posted as one native review with
// its inline comment, and recorded once, as the agent wrote it. bob then
// gives the opposite verdict and dismisses the Reviewer's review on GitHub,
// and the declaration is accepted all the same.
func TestRecordedReviewIsApprovalEvidence(t *testing.T) {
	t.Parallel()
	const (
		byAlice = "This is my own judgement."
		byBob   = "I see it differently."
		text    = "Judged the whole file."
		inline  = "This line decides it."
	)
	approve, revise := githubapi.ReviewApprove, githubapi.ReviewRequestChanges
	approved, changes := configurabletarget.VerdictApproved, configurabletarget.VerdictChangesRequested
	for _, verdict := range []struct {
		name, outcome      string
		event, opposite    githubapi.ReviewEvent
		recorded, contrary configurabletarget.Verdict
	}{
		{"approved", "lgtm", approve, revise, approved, changes},
		{"changes requested", "revise", revise, approve, changes, approved},
	} {
		reviewScenario(t, "recorded-review-is-approval-evidence/"+verdict.name, evidenceWorkflow, func(t *testing.T, run *reviewedRun) {
			run.Script(baseline.Reviewer,
				run.during(func() error { return run.GitHub().SubmitReview(run.alice, reviewedPull, verdict.event, byAlice) }),
				scriptedagent.Declare(verdict.outcome, "Declared without a review of mine."),
				submit(verdict.event, text, map[string]any{"path": fakegithub.PublicationFile, "line": 1, "side": "RIGHT", "body": inline}),
				run.during(
					func() error { return run.GitHub().SubmitReview(run.bob, reviewedPull, verdict.opposite, byBob) },
					func() error { return run.dismiss(reviewerBot) }),
				scriptedagent.Finish(verdict.outcome, "Reviewed the Change Proposal."))
			run.propose()

			run.wantSubmitted(1)
			native := run.nativeReviews()
			if len(native) != 3 || native[1].User.Login != reviewerBot || native[1].State != "DISMISSED" || !strings.Contains(native[1].Body, text) {
				t.Fatalf("native reviews = %+v, want alice's, the Reviewer's, which bob dismissed, and bob's", native)
			}
			client, token := developerClient(t, run.Run)
			comments, err := client.ListPullRequestReviewComments(t.Context(), token, scenario.Owner, scenario.Repository, reviewedPull, native[1].ID)
			run.must(err)
			if len(comments) != 1 || !strings.Contains(comments[0].Body, inline) {
				t.Errorf("inline comments of the native review = %+v, want the Reviewer's one", comments)
			}

			run.wantDeclarations(scriptedagent.ToolError, scriptedagent.Succeeded)
			run.wantAttempts(repository.AttemptCompleted)
			activations := run.stageActivations("review")
			if len(activations) != 1 {
				t.Fatalf("review activations = %+v, want one", activations)
			}
			person := configurabletarget.PersonGitHubUser
			run.wantReviews(
				ingested(native[0], person, verdict.recorded),
				of(activations[0].ID, recorded(theReviewer, verdict.recorded, run.reviewed().HeadSHA, text,
					configurabletarget.InlineComment{Path: fakegithub.PublicationFile, StartLine: 1, Line: 1, Side: "RIGHT", Text: inline})),
				ingested(native[2], person, verdict.contrary))
		})
	}
}

// native-review-alone-is-no-evidence (UI-Q25; M8 plan section 2.5): GitHub's
// review list no longer counts. The Reviewer App approves the current head on
// GitHub, outside of submit_review, and the Reviewer declares the approval:
// no Review of its activation is recorded, so the declaration is refused.
func TestNativeReviewAloneIsNoEvidence(t *testing.T) {
	t.Parallel()
	reviewScenario(t, "native-review-alone-is-no-evidence", evidenceWorkflow, func(t *testing.T, run *reviewedRun) {
		run.Script(baseline.Reviewer,
			run.during(func() error {
				return run.GitHub().BotReview(scenario.ReviewerApp, reviewedPull, githubapi.ReviewApprove, "Approved by hand.")
			}),
			scriptedagent.Finish("lgtm", "Declared without a review of mine."))
		run.propose()

		if native := run.nativeReviews(); len(native) != 1 || native[0].User.Login != reviewerBot || native[0].State != "APPROVED" || native[0].CommitID != run.reviewed().HeadSHA {
			t.Fatalf("native reviews = %+v, want the Reviewer App's approval of the current head", native)
		}
		run.wantDeclarations(scriptedagent.ToolError)
	})
}

// review-of-another-activation-is-no-evidence (M8 plan section 2.5): the
// Reviewer approves the head and stops for a human. After the resume, a new
// activation of the Stage cannot declare that approval on the same head, and
// can once it submitted a Review of its own. Neither approval starts the Stage
// celebrate, whose trigger is a person's approval.
func TestReviewOfAnotherActivationIsNoEvidence(t *testing.T) {
	t.Parallel()
	const first, second = "Good, but the licence is unclear.", "The licence is fine too."
	reviewScenario(t, "review-of-another-activation-is-no-evidence", evidenceWorkflow+celebrating(), func(t *testing.T, run *reviewedRun) {
		run.Script(baseline.Reviewer, submit(githubapi.ReviewApprove, first), scriptedagent.Finish("stuck", "The licence needs a decision."))
		run.propose()
		run.wantAttempts(repository.AttemptHumanHandoff)
		run.Script(baseline.Reviewer,
			scriptedagent.Declare("lgtm", "Approved before."),
			submit(githubapi.ReviewApprove, second), scriptedagent.Finish("lgtm", "Approved now."))
		run.again(reviewedPull-1, legacyStartLabel)
		settle(run.Run)

		run.wantSubmitted(2)
		run.wantDeclarations(scriptedagent.Succeeded, scriptedagent.ToolError, scriptedagent.Succeeded)
		run.wantStages("the Reviewer's approvals", "review", "review")
		activations := run.stageActivations("review")
		if len(activations) != 2 {
			t.Fatalf("review activations = %+v, want one before and one after the resume", activations)
		}
		head := run.reviewed().HeadSHA
		run.wantReviews(
			of(activations[0].ID, recorded(theReviewer, configurabletarget.VerdictApproved, head, first)),
			of(activations[1].ID, recorded(theReviewer, configurabletarget.VerdictApproved, head, second)))
	})
}

// review-of-old-head-is-no-evidence (UI-Q25; M8 plan section 2.5): the
// Reviewer approves the head, bob pushes to the branch, and the declaration
// of the approval is refused. Only the push tells this from
// recorded-review-is-approval-evidence, where the same steps are accepted.
// The Review stays recorded with the commit it judged. After the resume the
// Reviewer approves the new head, and that declaration is accepted.
func TestReviewOfOldHeadIsNoEvidence(t *testing.T) {
	t.Parallel()
	const first, second = "The greeting is right.", "The greeting is still right."
	reviewScenario(t, "review-of-old-head-is-no-evidence", evidenceWorkflow, func(t *testing.T, run *reviewedRun) {
		var reviewed, pushed string
		run.Script(baseline.Reviewer,
			submit(githubapi.ReviewApprove, first),
			run.during(func() (err error) {
				reviewed = run.reviewed().HeadSHA
				pushed, err = run.GitHub().PushBranch(run.bob, branch, map[string]string{"greeting.txt": "Welcome!\n"})
				return err
			}),
			scriptedagent.Declare("lgtm", "Approved the earlier head."),
			scriptedagent.Finish("stuck", "The head moved."))
		run.propose()
		run.wantAttempts(repository.AttemptHumanHandoff)
		run.Script(baseline.Reviewer, submit(githubapi.ReviewApprove, second), scriptedagent.Finish("lgtm", "Approved the new head."))
		run.again(reviewedPull-1, legacyStartLabel)
		settle(run.Run)

		run.wantSubmitted(2)
		if head := run.reviewed().HeadSHA; reviewed == pushed || head != pushed {
			t.Fatalf("the head was %s, and is %s after the push of %s, want it moved by the push", reviewed, head, pushed)
		}
		run.wantDeclarations(scriptedagent.ToolError, scriptedagent.Succeeded, scriptedagent.Succeeded)
		activations := run.stageActivations("review")
		if len(activations) != 2 {
			t.Fatalf("review activations = %+v, want one before and one after the resume", activations)
		}
		run.wantReviews(
			of(activations[0].ID, recorded(theReviewer, configurabletarget.VerdictApproved, reviewed, first)),
			of(activations[1].ID, recorded(theReviewer, configurabletarget.VerdictApproved, pushed, second)))
	})
}

// The inline comments of a person's review: one on a line range of the new
// file, one on a line of the old one.
var inlineOnGitHub = []fakegithub.ReviewComment{
	{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "RIGHT", Body: "Say this in one sentence."},
	{Path: "docs/former.md", Line: 41, Side: "LEFT", Body: "Keep this line."},
}

// inlineRecorded are the same comments as a Review holds them.
var inlineRecorded = []configurabletarget.InlineComment{
	{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "RIGHT", Text: "Say this in one sentence."},
	{Path: "docs/former.md", StartLine: 41, Line: 41, Side: "LEFT", Text: "Keep this line."},
}

// comment-only-review-is-listed (UI-Q7, Q25, Q53; M8 plan section 2.5):
// alice and another App's bot review without a verdict, and bob requests
// changes and dismisses that review on GitHub. All three are recorded,
// whatever their state or author, and list_reviews shows them from the
// record, without reading GitHub's reviews: with author, text, inline
// comments, and bob's verdict as he gave it. list_conversation shows or names
// them too. list_pull_request_reviews is gone, and list_review_threads still
// reads GitHub.
func TestCommentOnlyReviewIsListed(t *testing.T) {
	t.Parallel()
	const (
		byAlice = "A few remarks, nothing that blocks."
		byBot   = "ci-helper: coverage went up."
		byBob   = "The tone is too formal."
	)
	reviewScenario(t, "comment-only-review-is-listed", evidenceWorkflow, func(t *testing.T, run *reviewedRun) {
		var before, listed, threads int
		requests := func(count *int) scriptedagent.Intent {
			return scriptedagent.Hook(func(context.Context) error { *count = len(run.GitHub().Requests()); return nil })
		}
		run.Script(baseline.Reviewer,
			run.during(
				func() error {
					return run.GitHub().SubmitInlineReview(run.alice, reviewedPull, "COMMENT", byAlice, inlineOnGitHub...)
				},
				func() error {
					return run.GitHub().BotReview(scenario.ThirdPartyApp, reviewedPull, "COMMENT", byBot)
				},
				func() error {
					return run.GitHub().SubmitReview(run.bob, reviewedPull, githubapi.ReviewRequestChanges, byBob)
				},
				func() error { return run.dismiss(run.bob.Login) }),
			requests(&before), scriptedagent.Read(listReviews, nil), requests(&listed),
			scriptedagent.Read("list_review_threads", nil), requests(&threads),
			scriptedagent.Read(listConversation, nil), scriptedagent.Read(formerListReviews, nil),
			scriptedagent.Finish("stuck", "Read the reviews."))
		run.propose()

		native := run.nativeReviews()
		if len(native) != 3 || native[0].State != "COMMENTED" || native[1].State != "COMMENTED" || native[2].State != "DISMISSED" {
			t.Fatalf("native reviews = %+v, want two without a verdict and a dismissed one", native)
		}
		none, person := configurabletarget.VerdictNone, configurabletarget.PersonGitHubUser
		run.wantReviews(ingested(native[0], person, none, inlineRecorded...),
			ingested(native[1], configurabletarget.PersonBot, none),
			ingested(native[2], person, configurabletarget.VerdictChangesRequested))

		shown := run.succeeded(baseline.Reviewer, listReviews, 0)
		wantToolShows(t, listReviews, shown, []string{byAlice, byBot, byBob}, nil)
		for _, text := range []string{
			run.alice.Login, thirdPartyBot, run.bob.Login, run.reviewed().HeadSHA,
			"docs/greeting.md", "12", "17", "Say this in one sentence.", "docs/former.md", "41", "Keep this line.",
		} {
			wantToolShows(t, listReviews, shown, []string{text}, nil)
		}
		if shown != "" && (!regexp.MustCompile(`(?i)changes[ _]requested`).MatchString(shown) || regexp.MustCompile(`(?i)dismissed`).MatchString(shown)) {
			t.Errorf("list_reviews = %s, want bob's verdict as he gave it, whatever GitHub shows since (UI-Q53)", shown)
		}
		if shown != "" && !regexp.MustCompile(`(?i)\bleft\b`).MatchString(shown) {
			t.Errorf("list_reviews = %s, want the side of the comment on the old file (UI-Q25)", shown)
		}
		reads := func(from, to int, path string) bool {
			return slices.ContainsFunc(run.GitHub().Requests()[from:to], func(request fakegithub.Request) bool {
				return strings.HasPrefix(request.Path, path)
			})
		}
		if reads(before, listed, reviewedPullPath+"/reviews") || reads(before, listed, reviewedPullPath+"/comments") {
			t.Errorf("list_reviews read %+v from GitHub, want Omnigrex's record alone", run.GitHub().Requests()[before:listed])
		}
		// The fake serves no GraphQL, so only the read itself shows.
		if !reads(listed, threads, "/graphql") {
			t.Errorf("list_review_threads made the requests %+v, want it to keep reading GitHub's threads", run.GitHub().Requests()[listed:threads])
		}
		conversation := run.succeeded(baseline.Reviewer, listConversation, 0)
		for _, text := range []string{byAlice, byBot, byBob} {
			if !strings.Contains(conversation, text) && !strings.Contains(conversation, listReviews) {
				t.Errorf("list_conversation shows neither the Review %q nor list_reviews, which reads it (UI-Q7): %s", text, conversation)
			}
		}
		if former := toolResults(run.Run, baseline.Reviewer, formerListReviews); len(former) != 1 || former[0].Status == scriptedagent.Succeeded {
			t.Errorf("calls of %s = %+v, want it gone: %s replaces it", formerListReviews, former, listReviews)
		}
	})
}

// triggeredBy is triggerWorkflow with the review trigger named trigger.
func triggeredBy(trigger string) string {
	return strings.ReplaceAll(triggerWorkflow, "{review}", trigger)
}

// takesTrigger reports whether a Workflow Definition may declare the trigger
// "<trigger>: <value>", and why not.
func takesTrigger(trigger, value string) error {
	_, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(strings.ReplaceAll(triggeredBy(trigger), ": changes_requested", ": "+value)))
	return err
}

// reactingWorkflow is triggerWorkflow with the trigger review. While the
// Definition language does not know that trigger, it declares the former one,
// so that a scenario fails for its own behaviour instead of a Workflow that
// never starts; TestHumanPullRequestReviewStartsStage alone requires the new
// name.
func reactingWorkflow() string {
	if takesTrigger(reviewTrigger, "changes_requested") != nil {
		return triggeredBy(formerTrigger)
	}
	return triggeredBy(reviewTrigger)
}

// triggerWorkflow answers a requested change and an approval with a Stage of
// its own each. The Attempt is idle in between.
const triggerWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  respond:
    profile: developer
    instructions: Respond to the Review.
    inputs: [change_proposal, review]
    max_activations_per_attempt: 5
    triggers:
      - {review}: changes_requested
    outcomes:
      responded:
        kind: done
` + celebrateStage

// celebrateStage is the Stage that a person's approval starts.
const celebrateStage = `  celebrate:
    profile: developer
    instructions: Celebrate the approval.
    inputs: [change_proposal, review]
    max_activations_per_attempt: 5
    triggers:
      - {review}: approved
    outcomes:
      responded:
        kind: done
`

// celebrating is celebrateStage with the trigger of reactingWorkflow.
func celebrating() string {
	_, stage, _ := strings.Cut(reactingWorkflow(), "  celebrate:\n")
	return "  celebrate:\n" + stage
}

// react scripts one Developer Turn that answers a Review.
func (run *reviewedRun) react() {
	run.Script(baseline.Developer, scriptedagent.Finish("responded", "Answered the Review."))
}

// wantStages checks which Stages were admitted after development.
func (run *reviewedRun) wantStages(what string, stages ...string) {
	run.t.Helper()
	if got := admittedStages(run.Run); !slices.Equal(got, append([]string{"development"}, stages...)) {
		run.t.Errorf("admitted Stages after %s = %q, want %q after development", what, got, stages)
	}
}

// wantReviewPrompt checks that the prompt reports a Review by author with
// text and the comments, each with its file and its lines.
func wantReviewPrompt(t *testing.T, prompt, author, text string, comments []configurabletarget.InlineComment) {
	t.Helper()
	wantAttributed(t, "the Review", prompt, text, author)
	for _, comment := range comments {
		wantAttributed(t, "the inline comment", prompt, comment.Text, comment.Path)
		for _, line := range strings.Split(prompt, "\n") {
			if !strings.Contains(line, reported(comment.Text)) {
				continue
			}
			for _, number := range []int{comment.StartLine, comment.Line} {
				if !regexp.MustCompile(fmt.Sprintf(`\b%d\b`, number)).MatchString(line) {
					t.Errorf("the prompt reports the comment on %s as %q, want its lines %d to %d (UI-Q25)", comment.Path, line, comment.StartLine, comment.Line)
				}
			}
		}
	}
}

// human-pull-request-review-starts-stage (UI-Q12, Q25; M8 plan sections 2.4
// and 2.5): a review on the Change Proposal is recorded whoever submits it,
// and starts a Stage only as a verdict of a person who may write to the
// repository. So alice's remarks without a verdict, another App's request for
// changes, and that of rob, who may only read, start nothing. alice's request
// for changes starts respond, once although GitHub delivers it twice, and the
// Turn reads her text and inline comments; bob's approval without a text
// starts celebrate. His review of another pull request, which even copies the
// Work Item's marker, starts nothing and is not recorded. The trigger is
// review, and github_pull_request_review is gone.
func TestHumanPullRequestReviewStartsStage(t *testing.T) {
	t.Parallel()
	const (
		remarks = "Some remarks first."
		byBot   = "ci-helper: the build is red."
		byRob   = "I would write it in Latin."
		byAlice = "Please greet them in one sentence."
		other   = "Please drop this."
	)
	reviewScenario(t, "human-pull-request-review-starts-stage", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		rob := run.User("rob", fakegithub.Read)
		run.must(run.GitHub().AddAppCollaborator(scenario.ThirdPartyApp, fakegithub.Write))
		run.propose()
		settled := func() {
			run.Step()
			settle(run.Run)
		}

		run.SubmitReview(run.alice, reviewedPull, "COMMENT", remarks)
		run.must(run.GitHub().BotReview(scenario.ThirdPartyApp, reviewedPull, githubapi.ReviewRequestChanges, byBot))
		run.SubmitReview(rob, reviewedPull, githubapi.ReviewRequestChanges, byRob)
		settled()
		run.wantStages("reviews that are no person's verdict with write permission")

		id, err := run.repositories().WorkItems.Numbered(t.Context(), 1)
		run.must(err)
		run.PushBranch(run.alice, "alice/idea", map[string]string{"idea.txt": "An idea.\n"})
		unrelated, err := run.GitHub().OpenPullRequest(run.alice, "alice/idea", "main", "An idea", "Copied.\n\n"+workItemMarker(t, id))
		run.must(err)
		run.SubmitReview(run.bob, unrelated, githubapi.ReviewRequestChanges, other)
		settled()
		run.wantStages("a review of another pull request")

		run.react()
		run.SubmitInlineReview(run.alice, reviewedPull, githubapi.ReviewRequestChanges, byAlice, inlineOnGitHub...)
		submitted := run.GitHub().Deliveries()
		delivery := submitted[len(submitted)-1]
		if delivery.Event != "pull_request_review" || delivery.Action != "submitted" {
			t.Fatalf("last delivery = %s.%s, want alice's review", delivery.Event, delivery.Action)
		}
		settled()
		run.Redeliver(delivery.ID)
		settled()
		run.wantStages("alice's request for changes", "respond")
		run.react()
		run.SubmitReview(run.bob, reviewedPull, githubapi.ReviewApprove, "")
		settled()
		run.wantStages("bob's approval", "respond", "celebrate")

		wantReviewPrompt(t, onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 1, "Developer"), run.alice.Login, byAlice, inlineRecorded)
		native := run.nativeReviews()
		if len(native) != 5 {
			t.Fatalf("native reviews = %+v, want five", native)
		}
		person, changes := configurabletarget.PersonGitHubUser, configurabletarget.VerdictChangesRequested
		run.wantReviews(
			ingested(native[0], person, configurabletarget.VerdictNone),
			ingested(native[1], configurabletarget.PersonBot, changes),
			ingested(native[2], person, changes),
			ingested(native[3], person, changes, inlineRecorded...),
			ingested(native[4], person, configurabletarget.VerdictApproved))

		if err := takesTrigger(reviewTrigger, "changes_requested"); err != nil {
			t.Errorf("a Stage cannot declare the trigger review (UI-Q25): %v", err)
		}
		if takesTrigger(reviewTrigger, "commented") == nil {
			t.Error("a Stage can declare review: commented, want approved and changes_requested alone (UI-Q25)")
		}
		if takesTrigger(formerTrigger, "changes_requested") == nil {
			t.Error("a Stage can still declare github_pull_request_review, want review in its place without an alias (UI-Q25)")
		}
	})
}

// carol and dan are people who use Omnigrex and have no GitHub account.
var (
	carol = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Carol Nowak", ExternalID: "carol@example.com"}
	dan   = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Dan Kowal", ExternalID: "dan@example.com"}
)

// core-review-posts-comment-not-approval (UI-Q12, Q18, Q25, Q26, Q33; M8 plan
// sections 2.4 and 2.5): carol, who has no GitHub account, requests changes
// in Omnigrex, with inline comments. The Review is recorded once, of the
// Change Proposal's current head, and starts respond, whose Turn reads it. It
// appears on the pull request as one comment under her name, with her
// verdict, her text, and her inline comments with file and lines, without her
// email address, and neither as a native review nor on the Linked Issue. When
// dan submits under the same key, he gets carol's Review back and nothing
// happens again. carol's approval under a key of its own starts celebrate.
func TestCoreReviewPostsCommentNotApproval(t *testing.T) {
	t.Parallel()
	const (
		text     = "Please greet them by name."
		late     = "Please greet them in Latin."
		approval = "Now it reads well."
	)
	reviewScenario(t, "core-review-posts-comment-not-approval", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		commentsBefore, requestsBefore := len(run.commentsOn(reviewedPull)), len(run.GitHub().Requests())
		submitted := func(submission configurabletarget.ReviewSubmission) configurabletarget.Review {
			t.Helper()
			review, err := run.observed.SubmitReview(t.Context(), "W-1", submission)
			run.must(err)
			run.Step()
			settle(run.Run)
			return review
		}

		run.react()
		first := submitted(configurabletarget.ReviewSubmission{
			Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: text, Comments: inlineRecorded,
		})
		run.wantStages("carol's request for changes", "respond")
		repeated := submitted(configurabletarget.ReviewSubmission{Person: dan, Key: "review-1", Verdict: configurabletarget.VerdictApproved, Text: late})
		run.wantStages("the repeated key", "respond")

		head := run.reviewed().HeadSHA
		requested := recorded(carol, configurabletarget.VerdictChangesRequested, head, text, inlineRecorded...)
		for what, review := range map[string]configurabletarget.Review{"the submission": first, "the repeated key": repeated} {
			if got, want := describedReviews([]configurabletarget.Review{review}), describedReviews([]configurabletarget.Review{requested}); !slices.Equal(got, want) {
				t.Errorf("%s returned\n  %s\nwant carol's Review (UI-Q12)\n  %s", what, got[0], want[0])
			}
		}
		if first.Position != repeated.Position {
			t.Errorf("the submission returned the entry %d and the repeated key the entry %d, want the same", first.Position, repeated.Position)
		}
		if posted := run.commentsOn(reviewedPull)[commentsBefore:]; len(posted) != 1 {
			t.Errorf("comments on the pull request since the Review = %+v, want one (UI-Q26)", posted)
		} else {
			wantPostedReview(t, posted[0], carol, regexp.MustCompile(`(?i)request(?:s|ed)?[ _]changes|changes[ _]requested`), text, inlineRecorded)
		}

		run.react()
		submitted(configurabletarget.ReviewSubmission{Person: carol, Key: "review-2", Verdict: configurabletarget.VerdictApproved, Text: approval})
		run.wantStages("carol's approval", "respond", "celebrate")
		if posted := run.commentsOn(reviewedPull)[commentsBefore:]; len(posted) != 2 {
			t.Errorf("comments on the pull request since both Reviews = %+v, want one for each (UI-Q26)", posted)
		} else {
			wantPostedReview(t, posted[1], carol, regexp.MustCompile(`(?i)approve`), approval, nil)
		}
		run.wantReviews(requested, recorded(carol, configurabletarget.VerdictApproved, head, approval))
		for _, entry := range run.conversation() {
			if entry.Kind != configurabletarget.EntryReview && (strings.Contains(entry.Text, text) || strings.Contains(entry.Text, approval)) {
				t.Errorf("the entry %+v repeats a Review, want its comment on the pull request not ingested again", entry)
			}
		}

		if prompts := profilePrompts(run.Run, baseline.Developer); len(prompts) == 3 {
			wantReviewPrompt(t, prompts[1], carol.Name, text, inlineRecorded)
			wantReviewPrompt(t, prompts[2], carol.Name, approval, nil)
		}
		if native := run.nativeReviews(); len(native) != 0 {
			t.Errorf("native reviews = %+v, want none: nobody on GitHub gave a verdict (UI-Q26)", native)
		}
		for _, request := range run.GitHub().Requests()[requestsBefore:] {
			if request.Method != http.MethodGet && strings.HasPrefix(request.Path, reviewedPullPath+"/reviews") {
				t.Errorf("Omnigrex called %s %s, want no native review of a person in Omnigrex (UI-Q26)", request.Method, request.Path)
			}
		}
		for _, comment := range run.commentsOn(reviewedPull - 1) {
			if strings.Contains(comment.Body, text) || strings.Contains(comment.Body, approval) {
				t.Errorf("the Linked Issue has the comment %q, want a Review only on the pull request that holds it (UI-Q33)", comment.Body)
			}
		}
	})
}

// wantPostedReview checks the comment on the pull request that shows a Review
// of a person in Omnigrex.
func wantPostedReview(t *testing.T, comment githubapi.IssueComment, person configurabletarget.Person, verdict *regexp.Regexp, text string, comments []configurabletarget.InlineComment) {
	t.Helper()
	if !omnigrexApp.MatchString(comment.User.Login) {
		t.Errorf("the comment is by %s, want an Omnigrex App", comment.User.Login)
	}
	first, _, _ := strings.Cut(comment.Body, "\n")
	if !strings.Contains(first, person.Name) {
		t.Errorf("the comment starts with %q, want it under the name %s (UI-Q26)", first, person.Name)
	}
	if strings.Contains(comment.Body, person.ExternalID) {
		t.Errorf("the comment %q shows %s, want the display name only", comment.Body, person.ExternalID)
	}
	if !verdict.MatchString(strings.ReplaceAll(comment.Body, text, "")) {
		t.Errorf("the comment %q does not show the verdict", comment.Body)
	}
	wanted := []string{text}
	for _, inline := range comments {
		wanted = append(wanted, inline.Path, strconv.Itoa(inline.StartLine), strconv.Itoa(inline.Line), inline.Text)
	}
	for _, fragment := range wanted {
		if !strings.Contains(comment.Body, fragment) {
			t.Errorf("the comment %q does not show %q (UI-Q26)", comment.Body, fragment)
		}
	}
}

// core-review-is-not-the-reviewers-evidence (UI-Q25, Q26): carol approves the
// head in Omnigrex while the Reviewer works. The Reviewer cannot declare an
// approval on it, and can once it submitted a Review of its own.
func TestCoreReviewIsNotTheReviewersEvidence(t *testing.T) {
	t.Parallel()
	const byCarol, text = "Fine with me.", "The greeting is right."
	reviewScenario(t, "core-review-is-not-the-reviewers-evidence", evidenceWorkflow, func(t *testing.T, run *reviewedRun) {
		run.Script(baseline.Reviewer,
			run.during(func() error {
				_, err := run.observed.SubmitReview(context.Background(), "W-1", configurabletarget.ReviewSubmission{
					Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictApproved, Text: byCarol,
				})
				return err
			}),
			scriptedagent.Declare("lgtm", "Declared without a review of mine."),
			submit(githubapi.ReviewApprove, text), scriptedagent.Finish("lgtm", "Approved it."))
		run.propose()

		run.wantSubmitted(1)
		run.wantDeclarations(scriptedagent.ToolError, scriptedagent.Succeeded)
		activations := run.stageActivations("review")
		if len(activations) != 1 {
			t.Fatalf("review activations = %+v, want one", activations)
		}
		head := run.reviewed().HeadSHA
		run.wantReviews(recorded(carol, configurabletarget.VerdictApproved, head, byCarol),
			of(activations[0].ID, recorded(theReviewer, configurabletarget.VerdictApproved, head, text)))
	})
}
