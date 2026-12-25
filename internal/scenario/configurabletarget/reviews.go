package configurabletarget

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// EntryReview is a Review (UI-Q25), which Conversation returns in its place
// among the other entries.
const EntryReview EntryKind = "Review"

// Review is one Review of a Work Item (M8 slice S5; M8 plan section 2.5;
// UI-Q25): an entry of its conversation, whose Text is the review's text as
// its author wrote it, with what the review judged. Activation is the ID of
// the Stage activation that submitted it, "" for a Review by anyone but the
// Reviewer. URL is the link of a review that was submitted on GitHub by
// anyone but the Reviewer (UI-Q44).
type Review struct {
	ConversationEntry
	Verdict Verdict
	// Commit is the SHA of the commit that the Review judged.
	Commit   string
	Comments []InlineComment
}

// Verdict is the verdict of a Review.
type Verdict string

const (
	VerdictApproved         Verdict = "approved"
	VerdictChangesRequested Verdict = "changes requested"
	// VerdictNone is the verdict of a Review that only comments.
	VerdictNone Verdict = "commented"
)

// InlineComment is one comment of a Review on the lines StartLine to Line,
// which are equal for a comment on one line, of the file at Path, on Side of
// the diff, LEFT or RIGHT.
type InlineComment struct {
	Path            string
	StartLine, Line int
	Side            string
	Text            string
}

// Reviews reads the recorded Reviews of the Work Item reference, such as W-1,
// in the order of their positions in the conversation. It is the one query of
// recorded Reviews of the M8 S5 acceptance scenarios (m8_s5_test.go), over the
// repositories of either binding. Conversation returns them too, at the same
// positions.
func Reviews(ctx context.Context, repositories repository.Repositories, reference string) ([]Review, error) {
	stored, err := storedConversation(ctx, repositories, reference)
	if err != nil {
		return nil, err
	}
	var reviews []Review
	for _, entry := range stored {
		if entry.Kind == repository.EntryReview {
			reviews = append(reviews, reviewOf(entry))
		}
	}
	return reviews, nil
}

// reviewOf is the Review that entry records.
func reviewOf(entry repository.Entry) Review {
	review := Review{ConversationEntry: conversationEntry(entry), Verdict: verdicts[entry.Review.Verdict], Commit: entry.Review.Commit}
	for _, comment := range entry.Review.Comments {
		review.Comments = append(review.Comments, InlineComment{
			Path: comment.Path, StartLine: comment.StartLine, Line: comment.Line, Side: comment.Side, Text: comment.Text,
		})
	}
	return review
}

// verdicts are the verdicts of the acceptance scenarios by the stored one.
var verdicts = map[string]Verdict{
	definition.ReviewApproved: VerdictApproved, definition.ReviewChangesRequested: VerdictChangesRequested, definition.ReviewCommented: VerdictNone,
}

// ReviewSubmission is what a person submits as a Review in Omnigrex (UI-Q26):
// the person, the idempotency key of the submission (UI-Q12), the verdict,
// the text, and optional inline comments.
type ReviewSubmission struct {
	Person   Person
	Key      string
	Verdict  Verdict
	Text     string
	Comments []InlineComment
}

// SubmitReview runs the core operation for a person's Review, which the form
// of milestone M9 will call, on the Work Item reference, such as W-1, of the
// coordinator that was composed over observed (coordinator.SubmitReview). It
// returns the recorded Review, for a repeated key the first one. A scenario
// runs the workers itself, so the operation waits neither for the comment that
// shows the Review on the pull request nor for a Stage that it starts. The person
// saw the Work Item as it is now, so the Review names the commit that
// coordinator.AvailableActions tells.
func (observed *Intake) SubmitReview(ctx context.Context, reference string, submission ReviewSubmission) (Review, error) {
	observed.mutex.Lock()
	adapter := observed.adapter
	observed.mutex.Unlock()
	if adapter == nil {
		return Review{}, errors.New("no coordinator is composed over the Intake")
	}
	id, err := workItemOf(ctx, adapter.workItems, reference)
	if err != nil {
		return Review{}, err
	}
	by := repository.Person{Name: submission.Person.Name, ExternalID: submission.Person.ExternalID}
	for stored, kind := range personKinds {
		if kind == submission.Person.Kind {
			by.Kind = stored
		}
	}
	verdict := ""
	for stored, shown := range verdicts {
		if shown == submission.Verdict {
			verdict = stored
		}
	}
	// Without the Code Host the submission fails for that, too.
	available, err := adapter.Coordinator().AvailableActions(ctx, id)
	if err != nil {
		return Review{}, err
	}
	review := repository.Review{Verdict: verdict, Commit: available.ReviewCommit}
	for _, comment := range submission.Comments {
		review.Comments = append(review.Comments, repository.InlineComment{
			Path: comment.Path, StartLine: comment.StartLine, Line: comment.Line, Side: comment.Side, Text: comment.Text,
		})
	}
	result, err := adapter.Coordinator().SubmitReview(ctx, id, coordinator.Submission{By: by, Key: submission.Key, Text: submission.Text}, review)
	if err := refusedOr(err, result.Accepted, result.Reason); err != nil {
		return Review{}, err
	}
	entries, err := adapter.conversation.List(ctx, id)
	if err != nil {
		return Review{}, err
	}
	index := slices.IndexFunc(entries, func(entry repository.Entry) bool {
		return entry.Kind == repository.EntryReview && entry.Operation == "review:"+submission.Key
	})
	if index < 0 || entries[index].Author != result.By {
		return Review{}, fmt.Errorf("the conversation holds no Review %s by %s", submission.Key, result.By.Name)
	}
	return reviewOf(entries[index]), nil
}
