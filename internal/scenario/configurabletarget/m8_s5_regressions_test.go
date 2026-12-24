package configurabletarget_test

// M8 slice S5, scenarios beside the acceptance ones: what becomes of a Review
// when events cross, repeat, or lose their answer, and Reviews in Omnigrex
// that start nothing.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func (run *reviewedRun) settled() {
	run.t.Helper()
	run.Step()
	settle(run.Run)
}

// rewritten is review with the text that it was edited to.
func rewritten(review configurabletarget.Review, text string) configurabletarget.Review {
	review.Text, review.Edited = text, true
	return review
}

// An edit of a review on GitHub changes the text of the recorded Review and
// marks it edited; the verdict, the judged commit, and the inline comments
// stay, also when the review was dismissed before (UI-Q6, Q25, Q53). Neither
// the edit nor the dismissal starts a Stage. A review that was edited before
// Omnigrex handled its submission is recorded with its text as it is now.
func TestAnEditedReviewKeepsWhatItJudged(t *testing.T) {
	t.Parallel()
	const first, second, third = "Too formal.", "Too formal for a greeting.", "Never mind the tone."
	reviewScenario(t, "edited-review", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		run.react()
		run.SubmitInlineReview(run.alice, reviewedPull, githubapi.ReviewRequestChanges, first, inlineOnGitHub...)
		run.settled()
		native := run.nativeReviews()[0]
		submitted := ingested(native, configurabletarget.PersonGitHubUser, configurabletarget.VerdictChangesRequested, inlineRecorded...)
		run.wantReviews(submitted)

		run.must(run.GitHub().EditReview(run.alice, reviewedPull, native.ID, second))
		run.settled()
		run.wantReviews(rewritten(submitted, second))
		run.must(run.dismiss(run.alice.Login))
		run.must(run.GitHub().EditReview(run.alice, reviewedPull, native.ID, third))
		run.settled()
		run.wantReviews(rewritten(submitted, third))
		run.wantStages("the edits", "respond")

		run.react()
		run.SubmitReview(run.bob, reviewedPull, githubapi.ReviewApprove, first)
		late := run.nativeReviews()[1]
		run.must(run.GitHub().EditReview(run.bob, reviewedPull, late.ID, second))
		run.settled()
		run.wantReviews(rewritten(submitted, third),
			rewritten(ingested(late, configurabletarget.PersonGitHubUser, configurabletarget.VerdictApproved), second))
		run.wantStages("bob's approval", "respond", "celebrate")
	})
}

// A comment on a whole file is recorded on no line, although GitHub reports
// line 1 for it, and one on a range keeps the side that the range starts on,
// also when that line has the higher number.
func TestAReviewKeepsWhereItsCommentsAre(t *testing.T) {
	t.Parallel()
	reviewScenario(t, "review-comment-places", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		run.SubmitInlineReview(run.alice, reviewedPull, "COMMENT", "Two remarks.",
			fakegithub.ReviewComment{Path: "docs/greeting.md", SubjectType: "file", Body: "Is this file needed?"},
			fakegithub.ReviewComment{Path: "docs/greeting.md", StartSide: "LEFT", StartLine: 633, Side: "RIGHT", Line: 630, Body: "Why this change?"})
		run.settled()
		id, err := run.repositories().WorkItems.Numbered(t.Context(), 1)
		run.must(err)
		entries, err := run.repositories().Conversation.List(t.Context(), id)
		run.must(err)
		entries = slices.DeleteFunc(entries, func(entry repository.Entry) bool {
			return entry.Kind != repository.EntryReview || entry.Activation != ""
		})
		want := []repository.InlineComment{
			{Path: "docs/greeting.md", Side: repository.ReviewSideRight, Text: "Is this file needed?"},
			{Path: "docs/greeting.md", StartSide: repository.ReviewSideLeft, StartLine: 633, Line: 630, Side: repository.ReviewSideRight, Text: "Why this change?"},
		}
		if len(entries) != 1 || !slices.Equal(entries[0].Review.Comments, want) {
			t.Errorf("alice's Reviews = %+v, want one with the comments %+v", entries, want)
		}
	})
}

// A Review in Omnigrex of a Work Item without a Change Proposal is recorded
// without a commit and starts nothing, and one of the pull request that the
// running Turn just opened judges its head and starts its Stage, before an
// outcome associated it (UI-Q26).
func TestACoreReviewJudgesTheChangeProposalThatThereIs(t *testing.T) {
	t.Parallel()
	const early, late = "Go on like this.", "Greet them by name."
	reviewScenario(t, "core-review-without-an-association", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		give := func(key string, verdict configurabletarget.Verdict, text string) scriptedagent.Intent {
			return run.during(func() error {
				_, err := run.observed.SubmitReview(context.Background(), "W-1", configurabletarget.ReviewSubmission{Person: carol, Key: key, Verdict: verdict, Text: text})
				return err
			})
		}
		number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer,
			give("review-1", configurabletarget.VerdictApproved, early),
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
			give("review-2", configurabletarget.VerdictChangesRequested, late),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.react()
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)

		run.wantStages("carol's Reviews", "respond")
		run.wantReviews(recorded(carol, configurabletarget.VerdictApproved, "", early),
			recorded(carol, configurabletarget.VerdictChangesRequested, run.reviewed().HeadSHA, late))
		for number, texts := range map[int][2]string{reviewedPull - 1: {early, late}, reviewedPull: {late, early}} {
			var bodies string
			for _, comment := range run.commentsOn(number) {
				bodies += comment.Body + "\n"
			}
			if strings.Count(bodies, texts[0]) != 1 || strings.Contains(bodies, texts[1]) {
				t.Errorf("comments on #%d = %q, want %q once and not %q (UI-Q33)", number, bodies, texts[0], texts[1])
			}
		}
	})
}

// A Review in Omnigrex that starts nothing is recorded all the same: one
// without a verdict, and a verdict that no trigger admits, or that is refused
// because the Issue is closed. The Linked Issue hears nothing of a refusal. A
// Review that says nothing, has no such verdict, or names nobody is not
// recorded.
func TestACoreReviewThatStartsNothingIsRecorded(t *testing.T) {
	t.Parallel()
	const remark, verdict = "Some remarks.", "Greet them by name."
	reactivating := strings.Replace(reactingWorkflow(), "review: changes_requested\n", "review: changes_requested\n        reactivates: true\n", 1)
	reviewScenario(t, "core-review-starts-nothing", reactivating, func(t *testing.T, run *reviewedRun) {
		run.propose()
		run.CloseIssue(run.alice, reviewedPull-1)
		run.settled()
		issue := run.commentsOn(reviewedPull - 1)
		give := func(submission configurabletarget.ReviewSubmission) error {
			_, err := run.observed.SubmitReview(t.Context(), "W-1", submission)
			run.settled()
			return err
		}
		run.must(give(configurabletarget.ReviewSubmission{Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictNone, Text: remark}))
		run.must(give(configurabletarget.ReviewSubmission{Person: carol, Key: "review-2", Verdict: configurabletarget.VerdictChangesRequested, Text: verdict}))
		run.must(give(configurabletarget.ReviewSubmission{Person: carol, Key: "review-3", Verdict: configurabletarget.VerdictApproved}))
		for name, invalid := range map[string]configurabletarget.ReviewSubmission{
			"without a key":                 {Person: carol, Verdict: configurabletarget.VerdictApproved},
			"without a person":              {Key: "review-4", Verdict: configurabletarget.VerdictApproved},
			"of a GitHub account":           {Person: onGitHub(configurabletarget.PersonGitHubUser, githubapi.User{ID: 7, Login: "alice"}), Key: "review-4", Verdict: configurabletarget.VerdictApproved},
			"of an unknown verdict":         {Person: carol, Key: "review-4", Verdict: "excellent", Text: remark},
			"with a comment without a file": {Person: carol, Key: "review-4", Verdict: configurabletarget.VerdictNone, Comments: []configurabletarget.InlineComment{{Line: 1, StartLine: 1, Side: "RIGHT", Text: remark}}},
		} {
			if err := give(invalid); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("a Review %s = %v, want ErrInvalid", name, err)
			}
		}

		if err := give(configurabletarget.ReviewSubmission{Person: carol, Key: "review-4", Verdict: configurabletarget.VerdictChangesRequested, Text: " \n"}); err == nil || errors.Is(err, repository.ErrInvalid) {
			t.Errorf("a request for changes without a word = %v, want a refusal with its reason", err)
		}

		head := run.reviewed().HeadSHA
		run.wantReviews(recorded(carol, configurabletarget.VerdictNone, head, remark),
			recorded(carol, configurabletarget.VerdictChangesRequested, head, verdict),
			recorded(carol, configurabletarget.VerdictApproved, head, ""))
		run.wantStages("carol's Reviews")
		if got := run.commentsOn(reviewedPull - 1); len(got) != len(issue) {
			t.Errorf("comments of the Linked Issue = %+v, want none about the Reviews after %+v", got, issue)
		}
	})
}

// GitHub accepts the comment of carol's first Review and its response is lost,
// and it refuses the one of her second Review at first. Each Review is on the
// pull request once all the same, in their order, also after dan and carol
// repeat the keys, and none is ingested as a comment (UI-Q12, Q26, Q41).
func TestACoreReviewIsPostedOnce(t *testing.T) {
	t.Parallel()
	const first, second = "Greet them by name.", "Now it reads well."
	reviewScenario(t, "core-review-posted-once", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		run.react()
		comments := issuePathOf(reviewedPull) + "/comments"
		lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: comments, Body: first, Status: http.StatusBadGateway, AfterApply: true, Times: 1})
		down := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: comments, Body: second, Status: http.StatusServiceUnavailable, Times: 2})
		before := len(run.commentsOn(reviewedPull))
		give := func(person configurabletarget.Person, key string, verdict configurabletarget.Verdict, text string) {
			t.Helper()
			_, err := run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{Person: person, Key: key, Verdict: verdict, Text: text})
			run.must(err)
		}
		give(carol, "review-1", configurabletarget.VerdictNone, first)
		give(carol, "review-2", configurabletarget.VerdictApproved, second)
		run.settled()
		give(dan, "review-1", configurabletarget.VerdictApproved, "Not mine.")
		give(carol, "review-2", configurabletarget.VerdictApproved, second)
		run.settled()

		if lost() != 1 || down() != 2 {
			t.Errorf("lost responses = %d and refused comments = %d, want 1 and 2", lost(), down())
		}
		posted := run.commentsOn(reviewedPull)[before:]
		if len(posted) != 2 || !strings.Contains(posted[0].Body, first) || !strings.Contains(posted[1].Body, second) {
			t.Errorf("comments on the pull request = %+v, want one for each Review in their order", posted)
		}
		head := run.reviewed().HeadSHA
		run.wantReviews(recorded(carol, configurabletarget.VerdictNone, head, first), recorded(carol, configurabletarget.VerdictApproved, head, second))
		for _, entry := range run.conversation() {
			if entry.Kind != configurabletarget.EntryReview && (strings.Contains(entry.Text, first) || strings.Contains(entry.Text, second)) {
				t.Errorf("the entry %+v repeats a Review, want its comment not ingested", entry)
			}
		}
	})
}

// Several submissions of one key at once record one Review, which every one
// returns, and start one Stage (UI-Q12).
func TestCoreReviewsOfOneKeyAtOnceActOnce(t *testing.T) {
	t.Parallel()
	reviewScenario(t, "core-reviews-at-once", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		run.react()
		const callers = 4
		results, failures := make([]configurabletarget.Review, callers), make([]error, callers)
		var group sync.WaitGroup
		for caller := range callers {
			group.Go(func() {
				person := carol
				if caller%2 == 1 {
					person = dan
				}
				results[caller], failures[caller] = run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
					Person: person, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: "By " + person.Name + ".",
				})
			})
		}
		group.Wait()
		run.must(errors.Join(failures...))
		run.settled()
		run.wantStages("the Reviews", "respond")
		run.wantReviews(results[0])
		for _, result := range results {
			if result.Position != results[0].Position || result.Text != results[0].Text {
				t.Errorf("Reviews = %+v, want the same one for every submission", results)
			}
		}
	})
}

// lostAnswer applies the first save that stores an entry of kind and then
// reports that its outcome is unknown.
type lostAnswer struct {
	repository.WorkItems
	kind repository.EntryKind
	lost bool
}

func (items *lostAnswer) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	matches := slices.ContainsFunc(item.Entries, func(entry repository.Entry) bool { return entry.Kind == items.kind })
	saved, err := items.WorkItems.Save(ctx, item)
	if err == nil && matches && !items.lost {
		items.lost = true
		return repository.WorkItem{}, repository.ErrOutcomeUnknown
	}
	return saved, err
}

// A submission whose save was stored but not answered finds its Review and
// does nothing again (UI-Q12).
func TestACoreReviewWhoseSaveWasNotAnsweredActsOnce(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	items := &lostAnswer{WorkItems: repositories.WorkItems, kind: repository.EntryReview}
	repositories.WorkItems = items
	run := newReviewedRun(t, func(_ *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
		return configurabletarget.MemoryObserved(repositories, observed), func() repository.Repositories { return repositories }
	}, workflowFile(reactingWorkflow()))
	run.propose()
	run.react()
	review, err := run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
		Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: "Greet them by name.",
	})
	run.must(err)
	run.settled()
	if !items.lost {
		t.Fatal("no answer was lost")
	}
	run.wantStages("the Review", "respond")
	run.wantReviews(review)
}

// While respond answers one Review, another one queues its Stage again, whose
// Turn reads the Review that asked for it (UI-Q25).
func TestAQueuedReviewIsReadByItsOwnTurn(t *testing.T) {
	t.Parallel()
	const first, second = "Greet them by name.", "And mention the licence."
	reviewScenario(t, "queued-core-review", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		give := func(key, text string) error {
			_, err := run.observed.SubmitReview(context.Background(), "W-1", configurabletarget.ReviewSubmission{
				Person: carol, Key: key, Verdict: configurabletarget.VerdictChangesRequested, Text: text,
			})
			return err
		}
		run.Script(baseline.Developer, run.during(func() error { return give("review-2", second) }), scriptedagent.Finish("responded", "Answered the first."))
		run.react()
		run.must(give("review-1", first))
		run.settled()
		run.wantStages("both Reviews", "respond", "respond")
		prompts := profilePrompts(run.Run, baseline.Developer)
		for index, text := range []string{first, second} {
			if line := "The Review by " + carol.Name + " (human)"; !strings.Contains(prompts[index+1], line) || !strings.Contains(prompts[index+1], reported(text)) {
				t.Errorf("the prompt of respond %d = %s, want %q by carol", index+1, prompts[index+1], text)
			}
		}
	})
}

// The Reviewer submits an inline comment without a text, which no conversation
// can hold. The call is refused before anything reaches GitHub, and tells what
// to correct, so the corrected review of the same Turn completes the Attempt.
func TestAReviewThatNobodyCanRecordIsNotPosted(t *testing.T) {
	t.Parallel()
	const text, refusal = "Looks good.", "The review was not submitted, because Omnigrex could not record it: inline comment 2 has no text. Correct it and submit the review again."
	remark := func(body string) map[string]any {
		return map[string]any{"path": fakegithub.PublicationFile, "line": 1, "side": "RIGHT", "body": body}
	}
	reviewScenario(t, "unrecordable-review", evidenceWorkflow, func(t *testing.T, run *reviewedRun) {
		run.Script(baseline.Reviewer,
			submit(githubapi.ReviewApprove, text, remark("Nice."), remark(" \n")),
			submit(githubapi.ReviewApprove, text, remark("Nice.")),
			scriptedagent.Finish("lgtm", "Approved it."))
		run.propose()

		calls := toolResults(run.Run, baseline.Reviewer, "submit_review")
		if len(calls) != 2 || calls[0].Status != scriptedagent.ToolError || calls[0].Text != refusal || calls[1].Status != scriptedagent.Succeeded {
			t.Errorf("the Reviewer's submit_review calls = %+v, want one refused with %q and one that succeeded", calls, refusal)
		}
		if native := run.nativeReviews(); len(native) != 1 {
			t.Errorf("native reviews = %+v, want the corrected one alone", native)
		}
		run.wantDeclarations(scriptedagent.Succeeded)
		run.wantAttempts(repository.AttemptCompleted)
		run.wantReviews(of(run.stageActivations("review")[0].ID, recorded(theReviewer, configurabletarget.VerdictApproved, run.reviewed().HeadSHA, text,
			configurabletarget.InlineComment{Path: fakegithub.PublicationFile, StartLine: 1, Line: 1, Side: "RIGHT", Text: "Nice."})))
	})
}

// While GitHub cannot tell the head of the pull request, carol's Review is an
// error and records nothing, so that her verdict is not lost: submitted again
// under the same key, it judges the head and starts its Stage (UI-Q26, Q41).
func TestACoreReviewDuringAnOutageIsSubmittedAgain(t *testing.T) {
	t.Parallel()
	const text = "Greet them by name."
	reviewScenario(t, "core-review-during-an-outage", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		run.react()
		submission := configurabletarget.ReviewSubmission{Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: text}
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: reviewedPullPath, Status: http.StatusServiceUnavailable})
		if review, err := run.observed.SubmitReview(t.Context(), "W-1", submission); err == nil {
			t.Errorf("a Review during the outage = %+v, want an error", review)
		}
		run.settled()
		run.wantReviews()
		run.wantStages("the outage", nil...)
		end()

		_, err := run.observed.SubmitReview(t.Context(), "W-1", submission)
		run.must(err)
		run.settled()
		run.wantReviews(recorded(carol, configurabletarget.VerdictChangesRequested, run.reviewed().HeadSHA, text))
		run.wantStages("the repeated Review", "respond")
	})
}

// What no store can hold in the text and the inline comments of a person's
// Review is left out or replaced, and the Review is recorded.
func TestACoreReviewIsRecordedInValidText(t *testing.T) {
	t.Parallel()
	reviewScenario(t, "core-review-in-valid-text", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		_, err := run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
			Person: carol, Key: "review-1", Verdict: configurabletarget.VerdictNone, Text: "A\x00 text\xff.",
			Comments: []configurabletarget.InlineComment{{Path: "docs/\x00greeting\xff.md", StartLine: 1, Line: 1, Side: "RIGHT", Text: "A\x00 remark\xff."}},
		})
		run.must(err)
		run.settled()
		run.wantReviews(recorded(carol, configurabletarget.VerdictNone, run.reviewed().HeadSHA, "A text\uFFFD.",
			configurabletarget.InlineComment{Path: "docs/greeting\uFFFD.md", StartLine: 1, Line: 1, Side: "RIGHT", Text: "A remark\uFFFD."}))
	})
}

// carol approves the head in Omnigrex while a Stage runs, and bob pushes before
// the Stage of her approval can start. Her Review keeps the commit that she
// judged, and the queued Stage is dropped, because nobody approved what bob
// pushed (UI-Q26, Q53).
func TestACoreReviewOfAnEarlierHeadStartsNothing(t *testing.T) {
	t.Parallel()
	const request, approval = "Greet them by name.", "Now it reads well."
	reviewScenario(t, "core-review-of-an-earlier-head", reactingWorkflow(), func(t *testing.T, run *reviewedRun) {
		run.propose()
		judged := run.reviewed().HeadSHA
		give := func(key string, verdict configurabletarget.Verdict, text string) error {
			_, err := run.observed.SubmitReview(context.Background(), "W-1", configurabletarget.ReviewSubmission{Person: carol, Key: key, Verdict: verdict, Text: text})
			return err
		}
		run.Script(baseline.Developer, run.during(
			func() error { return give("review-2", configurabletarget.VerdictApproved, approval) },
			func() error {
				_, err := run.GitHub().PushBranch(run.bob, branch, map[string]string{"greeting.txt": "Welcome!\n"})
				return err
			}), scriptedagent.Finish("responded", "Answered the first."))
		run.must(give("review-1", configurabletarget.VerdictChangesRequested, request))
		run.settled()

		if head := run.reviewed().HeadSHA; head == judged {
			t.Fatalf("the head is still %s, want bob's push", head)
		}
		run.wantStages("carol's approval of the earlier head", "respond")
		queued := run.stageActivations("celebrate")
		if len(queued) != 1 || queued[0].Dropped != repository.DropStaleRevision || queued[0].Revision != judged {
			t.Errorf("celebrate activations = %+v, want the one for %s dropped as %s", queued, judged, repository.DropStaleRevision)
		}
		run.wantReviews(recorded(carol, configurabletarget.VerdictChangesRequested, judged, request), recorded(carol, configurabletarget.VerdictApproved, judged, approval))
	})
}
