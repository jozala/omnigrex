package configurabletarget

import (
	"context"
	"errors"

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
		review.Comments = append(review.Comments, InlineComment(comment))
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
// coordinator that was composed over observed.
//
// It is a stub until slice S5 adds the operation (M8 plan sections 2.4 and
// 2.5). It must record the Review of the Change Proposal's current head,
// admit the review trigger of its verdict, have the Review posted on the pull
// request as a comment under the person's name, and return the recorded
// Review. A repeated key does none of that again and returns the first
// Review. It checks no role on GitHub. A scenario runs the workers itself, so
// the operation need not wait for the comment or the Stage.
func (observed *Intake) SubmitReview(context.Context, string, ReviewSubmission) (Review, error) {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	if observed.adapter == nil {
		return Review{}, errors.New("no coordinator is composed over the Intake")
	}
	return Review{}, nil
}
