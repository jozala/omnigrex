package configurabletarget_test

// A person's request for changes starts the Developer in the shipped Workflows
// development and planned-development. The scenarios run on the files of this
// repository, not on copies of them.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// requestedRun is a movingRun of a shipped Workflow, with the agent Stages that
// must have run so far.
type requestedRun struct {
	*movingRun
	stages []string
}

// requestScenario runs play as the scenario name on both shipped Workflows, on
// every target, once the Developer opened the Change Proposal and ci waits.
func requestScenario(t *testing.T, name string, play func(t *testing.T, run *requestedRun)) {
	t.Helper()
	for _, workflow := range []string{developmentFlow, plannedFlow} {
		movingScenario(t, name+"/"+workflow, shippedFiles(t), func(t *testing.T, moving *movingRun) {
			run := &requestedRun{movingRun: moving}
			develops := func() {
				run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("published", "Added the greeting."))
			}
			if workflow == plannedFlow {
				run.Script(planner, planned("# Greeting\n\nWrite greeting.txt."))
				run.acts(configurabletarget.ActionStart, workflow, "")
				develops()
				run.acts(configurabletarget.ActionDeclared, "implement", "")
				run.wantStages("the implementation", "planning", "development")
			} else {
				develops()
				run.acts(configurabletarget.ActionStart, workflow, "")
				run.wantStages("the start", "development")
			}
			play(t, run)
		})
	}
}

// wantStages checks that exactly stages ran since the last call.
func (run *requestedRun) wantStages(what string, stages ...string) {
	run.t.Helper()
	run.stages = append(run.stages, stages...)
	if got := admittedStages(run.Run); !slices.Equal(got, run.stages) {
		run.t.Fatalf("after %s the agent Stages %q ran, want %q", what, got, run.stages)
	}
}

// fixes scripts a Turn of the Developer that publishes a fix.
func (run *requestedRun) fixes() {
	run.Script(baseline.Developer, scriptedagent.PublishChanges("Revise the greeting."), scriptedagent.Finish("published", "Revised the greeting."))
}

// judges lets the checks of the head pass, after which the Reviewer declares outcome.
func (run *requestedRun) judges(outcome string) {
	run.t.Helper()
	run.Script(baseline.Reviewer, scriptedagent.Finish(outcome, "Looked at the greeting."))
	run.SetCheckRun(run.proposal().Head.SHA, baseline.CheckName, "completed", "success")
	run.passes(baseline.CIPollInterval)
	run.Step()
}

// completes lets the Reviewer approve the head, which completes the Attempt.
func (run *requestedRun) completes() {
	run.t.Helper()
	run.judges(baseline.OutcomeApproved)
	run.wantStages("the approval", "review")
	run.inState("completed")
}

// gives gives a Review of the head as Ann in the UI.
func (run *requestedRun) gives(review givenReview) {
	run.t.Helper()
	review.Commit = run.offered().ReviewCommit
	run.wantAccepted("Ann's Review", run.writes(actingAnn, reviewsPath, uuid.NewString(), review), actingAnn)
}

// The work is completed and its pull request open. Ann requests changes in the UI,
// with a text and inline comments: as the page told her before, a new Attempt
// starts at review_fix, whose Developer reads all of it. The checks and the
// Reviewer follow, and the work is completed again. Her approval and her mere
// comment start nothing.
func TestAPersonsRequestForChangesInTheUIStartsTheDeveloper(t *testing.T) {
	t.Parallel()
	const text = "Please greet them by name."
	requestScenario(t, "request-for-changes-in-the-ui", func(t *testing.T, run *requestedRun) {
		run.completes()
		run.wantReviewStarts("once the work is completed", reviewStart{Reason: "no Stage of the Workflow"},
			reviewStart{Stage: "review_fix"}, reviewStart{Reason: "no Stage of the Workflow"})
		for _, verdict := range []string{"approved", "commented"} {
			run.gives(givenReview{Verdict: verdict, Text: "It reads well."})
			run.wantStages("Ann's Review with the verdict " + verdict)
		}
		run.attemptsIn(repository.AttemptCompleted)

		reviewed := run.proposal().Head.SHA
		run.fixes()
		run.gives(givenReview{Verdict: "changes_requested", Text: text, Comments: []shownInlineComment{
			{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "after", Text: "Say this in one sentence."},
			{Path: "docs/former.md", StartLine: 41, Line: 41, Side: "before", Text: "Keep this line."},
		}})
		run.wantStages("Ann's request for changes", "review_fix")
		run.attemptsIn(repository.AttemptCompleted, repository.AttemptActive)
		wantReviewPrompt(t, run.latestPromptOf(baseline.Developer), ann.Name, text, inlineRecorded)
		if head := run.proposal().Head.SHA; head == reviewed {
			t.Errorf("the head is still %s, want the Developer's fix on the same Change Proposal", head)
		}
		run.completes()
		run.attemptsIn(repository.AttemptCompleted, repository.AttemptCompleted)
	})
}

// On GitHub the same is up to those who may write to the repository: a request for
// changes by rob, who may only read, starts nothing, and neither do an approval and
// a mere comment by bob, who may write. His request for changes starts review_fix.
func TestAPersonsRequestForChangesOnGitHubStartsTheDeveloper(t *testing.T) {
	t.Parallel()
	const text = "Please greet them in one sentence."
	requestScenario(t, "request-for-changes-on-github", func(t *testing.T, run *requestedRun) {
		run.completes()
		pull, rob := run.proposal().Number, run.User("rob", fakegithub.Read)
		for _, given := range []struct {
			what string
			by   fakegithub.User
			kind githubapi.ReviewEvent
		}{
			{"rob's request for changes", rob, githubapi.ReviewRequestChanges},
			{"bob's approval", run.bob, githubapi.ReviewApprove},
			{"bob's comment", run.bob, "COMMENT"},
		} {
			run.SubmitReview(given.by, pull, given.kind, "I looked at it.")
			run.Step()
			run.wantStages(given.what)
		}
		run.attemptsIn(repository.AttemptCompleted)

		run.fixes()
		run.SubmitInlineReview(run.bob, pull, githubapi.ReviewRequestChanges, text, inlineOnGitHub...)
		run.Step()
		run.wantStages("bob's request for changes", "review_fix")
		wantReviewPrompt(t, run.latestPromptOf(baseline.Developer), run.bob.Login, text, inlineRecorded)
		run.completes()
		run.attemptsIn(repository.AttemptCompleted, repository.AttemptCompleted)
	})
}

// The Reviewer's own requests for changes start review_fix once each, although each
// is a review on GitHub, too. They and those of people share the budget of two per
// Attempt: after the Reviewer's two, Ann's request on the completed work starts a
// new Attempt with a fresh budget, of which hers takes one and the Reviewer's next
// one the other, so that the one after it moves the work to Human Handoff.
func TestRequestsForChangesOfAgentsAndPeopleShareTheBudget(t *testing.T) {
	t.Parallel()
	requestScenario(t, "requests-for-changes-share-the-budget", func(t *testing.T, run *requestedRun) {
		for range 2 {
			run.fixes()
			run.judges(baseline.OutcomeChangesRequested)
			run.wantStages("the Reviewer's request for changes", "review", "review_fix")
		}
		native, err := reviewsOf(t, run.Run, run.proposal().Number)
		if run.must(err); len(native) != 2 {
			t.Fatalf("native reviews = %+v, want both of the Reviewer's", native)
		}
		run.completes()
		run.attemptsIn(repository.AttemptCompleted)

		run.fixes()
		run.gives(givenReview{Verdict: "changes_requested", Text: "Shorten it."})
		run.wantStages("Ann's request for changes", "review_fix")
		run.fixes()
		run.judges(baseline.OutcomeChangesRequested)
		run.wantStages("the Reviewer's request after Ann's", "review", "review_fix")
		run.judges(baseline.OutcomeChangesRequested)
		run.wantStages("the request over the budget", "review")
		run.attemptsIn(repository.AttemptCompleted, repository.AttemptHumanHandoff)
		if handoff := run.item(1).Attempts[1].Handoff; handoff == nil || handoff.Cause != repository.HandoffLimitExhausted {
			t.Errorf("the Human Handoff is %+v, want the used budget as its cause", handoff)
		}
	})
}

// Ann requests changes while the Reviewer works. When the Reviewer requests changes,
// too, the Developer runs once and reads both.
func TestRequestsForChangesOfTheReviewerAndAPersonAtOnceStartTheDeveloperOnce(t *testing.T) {
	t.Parallel()
	const text = "Please greet them by name."
	requestScenario(t, "requests-for-changes-at-once", func(t *testing.T, run *requestedRun) {
		run.Script(baseline.Reviewer, scriptedagent.Hook(func(context.Context) error {
			review := givenReview{Verdict: "changes_requested", Text: text, Commit: run.offered().ReviewCommit}
			if decided := run.writes(actingAnn, reviewsPath, uuid.NewString(), review); !decided.Accepted {
				return fmt.Errorf("Ann's Review was refused: %s", decided.Reason)
			}
			return nil
		}), scriptedagent.Finish(baseline.OutcomeChangesRequested, "The greeting is too long."))
		run.fixes()
		run.SetCheckRun(run.proposal().Head.SHA, baseline.CheckName, "completed", "success")
		run.passes(baseline.CIPollInterval)
		run.Step()
		run.wantStages("both requests for changes", "review", "review_fix")
		prompt := run.latestPromptOf(baseline.Developer)
		wantSaid(t, prompt, text, ann.Name)
		if !strings.Contains(prompt, "The greeting is too long.") {
			t.Errorf("the Developer's prompt does not hold the Reviewer's request:\n%s", prompt)
		}
		run.completes()
		run.attemptsIn(repository.AttemptCompleted)
	})
}
