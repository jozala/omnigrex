package definition

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
)

// OutcomeKindReviewApproved is the outcome kind by which the Reviewer
// approves the Work Item's Change Proposal.
const OutcomeKindReviewApproved = "review_approved"

// The review_approved outcome kind declares that the Reviewer approved the
// Work Item's Change Proposal (Q5). Only a Reviewer may declare it (Q18).
// Its evidence contract is the associated, open Change Proposal whose latest
// Review by the declaring activation approves its current head; that head is
// the verified revision the declaration records.
func init() {
	registerOutcomeKind(outcomeKind{
		name:         OutcomeKindReviewApproved,
		declarers:    []role.ID{role.Reviewer},
		verifiesHead: true,
		verify: func(ctx context.Context, evidence Evidence, _ ClarificationEvidence) (string, error) {
			return verifyLatestReview(ctx, evidence, ReviewApproved)
		},
	})
}

// verifyLatestReview checks the evidence contract of a review outcome kind
// (Q5, UI-Q25): the Work Item's associated, open Change Proposal, on whose
// current head the latest recorded Review of the declaring activation gives
// verdict. It returns that head.
func verifyLatestReview(ctx context.Context, evidence Evidence, verdict string) (string, error) {
	review, err := evidence.Review(ctx)
	if err != nil {
		return "", fmt.Errorf("observe the review: %w", err)
	}
	switch {
	case !review.Associated:
		return "", fmt.Errorf("%w: the Work Item has no associated Change Proposal", ErrOutcomeEvidence)
	case !review.Open:
		return "", fmt.Errorf("%w: the Change Proposal is not open", ErrOutcomeEvidence)
	case review.Head == "":
		return "", fmt.Errorf("%w: the Change Proposal head is unknown", ErrOutcomeEvidence)
	case len(review.Reviews) == 0:
		return "", fmt.Errorf("%w: this Stage activation submitted no Review", ErrOutcomeEvidence)
	}
	latest := review.Reviews[len(review.Reviews)-1]
	switch {
	case latest.Verdict != verdict:
		return "", fmt.Errorf("%w: the latest Review of this Stage activation has the verdict %s, not %s", ErrOutcomeEvidence, latest.Verdict, verdict)
	case latest.Commit != review.Head:
		return "", fmt.Errorf("%w: the Review with the verdict %s judged %s, not the current head", ErrOutcomeEvidence, verdict, latest.Commit)
	}
	return review.Head, nil
}
