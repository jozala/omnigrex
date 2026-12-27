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

// fixes scripts a Turn of the Developer that makes the intents before and then
// publishes a fix.
func (run *requestedRun) fixes(before ...scriptedagent.Intent) {
	run.Script(baseline.Developer, append(before, scriptedagent.PublishChanges("Revise the greeting."), scriptedagent.Finish("published", "Revised the greeting."))...)
}

// checked ends the checks of the head with conclusion.
func (run *requestedRun) checked(conclusion string) {
	run.t.Helper()
	run.SetCheckRun(run.proposal().Head.SHA, baseline.CheckName, "completed", conclusion)
	run.passes(baseline.CIPollInterval)
	run.Step()
}

// judgement is what the Reviewer says of each head.
const judgement = "Looked at the greeting."

// judges lets the checks of the head pass, after which the Reviewer makes the intents
// before and declares outcome.
func (run *requestedRun) judges(outcome string, before ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Reviewer, append(before, scriptedagent.Finish(outcome, judgement))...)
	run.checked("success")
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

// inlineGiven are the comments of inlineRecorded as Ann gives them in the UI.
var inlineGiven = []shownInlineComment{
	{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "after", Text: "Say this in one sentence."},
	{Path: "docs/former.md", StartLine: 41, Line: 41, Side: "before", Text: "Keep this line."},
}

// requests is an intent during which Ann requests changes in the UI, with text and
// inlineGiven, while the agent of the Turn works.
func (run *requestedRun) requests(text string) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		review := givenReview{Verdict: "changes_requested", Text: text, Commit: run.offered().ReviewCommit, Comments: inlineGiven}
		if decided := run.writes(actingAnn, reviewsPath, uuid.NewString(), review); !decided.Accepted {
			return fmt.Errorf("Ann's Review was refused: %s", decided.Reason)
		}
		return nil
	})
}

// wantRead checks that the conversation in prompt has Ann's Review with text and
// inlineGiven.
func wantRead(t *testing.T, prompt, text string) {
	t.Helper()
	for _, said := range []string{text, "docs/greeting.md lines 12-17: Say this in one sentence.", "docs/former.md line 41 before the change: Keep this line."} {
		wantSaid(t, prompt, said, ann.Name)
	}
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
		run.gives(givenReview{Verdict: "changes_requested", Text: text, Comments: inlineGiven})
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
		run.fixes()
		run.judges(baseline.OutcomeChangesRequested, run.requests(text))
		run.wantStages("both requests for changes", "review", "review_fix")
		prompt := run.latestPromptOf(baseline.Developer)
		wantRead(t, prompt, text)
		if !strings.Contains(prompt, judgement) {
			t.Errorf("the Developer's prompt does not hold the Reviewer's request:\n%s", prompt)
		}
		run.completes()
		run.attemptsIn(repository.AttemptCompleted)
	})
}

// A request for changes that waits is lost when the Reviewer approves, which ends the
// Attempt, and when the Developer publishes a new commit first, whether in ci_fix or in
// review_fix itself. The timeline tells so.
func TestAWaitingRequestForChangesCanBeLost(t *testing.T) {
	t.Parallel()
	const text = "Please greet them by name."
	for name, tc := range map[string]struct {
		play func(run *requestedRun)
		told []string
	}{
		"the Reviewer approves": {func(run *requestedRun) {
			run.judges(baseline.OutcomeApproved, run.requests(text))
			run.wantStages("the approval", "review")
		}, []string{"stage_not_started"}},
		"ci_fix publishes": {func(run *requestedRun) {
			run.fixes(run.requests(text))
			run.checked("failure")
			run.wantStages("the repair", "ci_fix")
			run.completes()
		}, []string{"stage_dropped"}},
		"review_fix publishes": {func(run *requestedRun) {
			run.fixes(run.requests(text))
			run.judges(baseline.OutcomeChangesRequested)
			run.wantStages("the Reviewer's request for changes", "review", "review_fix")
			run.completes()
		}, []string{"stage_started", "stage_ended", "stage_dropped"}},
	} {
		requestScenario(t, "waiting-request-for-changes-is-lost when "+name, func(t *testing.T, run *requestedRun) {
			tc.play(run)
			run.attemptsIn(repository.AttemptCompleted)
			var told []string
			page, _ := run.page("completed")
			for _, entry := range page.Timeline {
				if entry.Stage == "review_fix" && strings.HasPrefix(entry.Kind, "stage_") {
					told = append(told, entry.Kind)
				}
			}
			if !slices.Equal(told, tc.told) {
				t.Errorf("the timeline tells %q of review_fix, want %q", told, tc.told)
			}
		})
	}
}

// During a Human Handoff a request for changes starts nothing, as the page tells
// before, neither in the UI nor on GitHub.
func TestARequestForChangesDuringAHumanHandoffStartsNothing(t *testing.T) {
	t.Parallel()
	requestScenario(t, "request-for-changes-in-human-handoff", func(t *testing.T, run *requestedRun) {
		run.judges(baseline.OutcomeBlocked)
		run.wantStages("the Reviewer that is blocked", "review")
		run.attemptsIn(repository.AttemptHumanHandoff)
		run.wantReviewStarts("in Human Handoff", reviewStart{Reason: "no Stage of the Workflow"},
			reviewStart{Reason: "the work is in Human Handoff"}, reviewStart{Reason: "no Stage of the Workflow"})
		run.gives(givenReview{Verdict: "changes_requested", Text: "Shorten it."})
		run.SubmitReview(run.bob, run.proposal().Number, githubapi.ReviewRequestChanges, "Shorten it.")
		run.Step()
		run.wantStages("the requests for changes")
		run.attemptsIn(repository.AttemptHumanHandoff)
	})
}

// Once review_fix used its two runs, Ann's request does not wait: it stops the Stage
// that runs and moves the work to Human Handoff at once. A resume starts that Stage
// again. When it is review_fix, its Developer then reads Ann's request; when it is ci,
// Ann gives the Review again, which has a fresh budget and waits as usual.
func TestARequestForChangesOverTheBudgetStopsTheRunningStage(t *testing.T) {
	t.Parallel()
	const text = "Please greet them by name."
	handedOff := func(run *requestedRun) {
		run.t.Helper()
		run.attemptsIn(repository.AttemptHumanHandoff)
		if cause := run.item(1).Attempts[0].Handoff.Cause; cause != repository.HandoffLimitExhausted {
			run.t.Errorf("the Human Handoff is for %s, want the used budget as its cause", cause)
		}
	}
	resumes := func(run *requestedRun) {
		run.t.Helper()
		run.wantAccepted("the resume", run.clicks(actingAnn, run.sees("resume"), ""), actingAnn)
	}
	requestScenario(t, "request-for-changes-over-the-budget stops review_fix", func(t *testing.T, run *requestedRun) {
		run.fixes()
		run.judges(baseline.OutcomeChangesRequested)
		run.Script(baseline.Developer, run.requests(text), scriptedagent.Hang())
		run.judges(baseline.OutcomeChangesRequested)
		run.wantStages("Ann's request over the budget", "review", "review_fix", "review", "review_fix")
		handedOff(run)
		run.fixes()
		resumes(run)
		run.wantStages("the resume", "review_fix")
		wantRead(t, run.latestPromptOf(baseline.Developer), text)
	})
	requestScenario(t, "request-for-changes-over-the-budget stops ci", func(t *testing.T, run *requestedRun) {
		for range 2 {
			run.fixes()
			run.judges(baseline.OutcomeChangesRequested)
		}
		request := givenReview{Verdict: "changes_requested", Text: text}
		run.gives(request)
		run.wantStages("Ann's request over the budget", "review", "review_fix", "review", "review_fix")
		handedOff(run)
		resumes(run)
		run.wantStages("the resume, which starts ci again")
		run.gives(request)
		run.wantStages("the request that waits for ci")
		run.fixes()
		run.checked("success")
		run.wantStages("the checks", "review_fix")
		wantSaid(t, run.latestPromptOf(baseline.Developer), text, ann.Name)
	})
}
