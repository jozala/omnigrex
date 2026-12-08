package definition

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
)

// The review_approved outcome kind declares that the Reviewer approved the
// Work Item's Change Proposal (Q5). Only a Reviewer may declare it (Q18).
// Its evidence contract is the associated, open Change Proposal whose latest
// native review by Reviewer authority approves its current head; that head
// is the verified revision the declaration records.
func init() {
	registerOutcomeKind(outcomeKind{
		name:         "review_approved",
		declarers:    []role.ID{role.Reviewer},
		verifiesHead: true,
		verify: func(ctx context.Context, evidence Evidence, _ ClarificationEvidence) (string, error) {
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
				return "", fmt.Errorf("%w: the Reviewer submitted no native review", ErrOutcomeEvidence)
			}
			latest := review.Reviews[len(review.Reviews)-1]
			switch {
			case latest.State != ReviewApproved:
				return "", fmt.Errorf("%w: the Reviewer's latest native review is %s, not an approval", ErrOutcomeEvidence, latest.State)
			case latest.Commit != review.Head:
				return "", fmt.Errorf("%w: the Reviewer's approval is of %s, not of the current head", ErrOutcomeEvidence, latest.Commit)
			}
			return review.Head, nil
		},
	})
}
