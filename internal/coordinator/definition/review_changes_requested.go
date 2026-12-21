package definition

import (
	"context"

	"github.com/jozala/omnigrex/internal/role"
)

// ReviewChangesRequested is the state of a native review that requests
// changes.
const ReviewChangesRequested = "CHANGES_REQUESTED"

// OutcomeKindReviewChangesRequested is the outcome kind by which the
// Reviewer requests changes to the Work Item's Change Proposal.
const OutcomeKindReviewChangesRequested = "review_changes_requested"

// The review_changes_requested outcome kind declares that the Reviewer
// requested changes to the Work Item's Change Proposal (Q5). Only a
// Reviewer may declare it (Q18). Its evidence contract mirrors
// review_approved: the associated, open Change Proposal whose latest native
// review by Reviewer authority requests changes on its current head; that
// head is the verified revision the declaration records.
func init() {
	registerOutcomeKind(outcomeKind{
		name:         OutcomeKindReviewChangesRequested,
		declarers:    []role.ID{role.Reviewer},
		verifiesHead: true,
		verify: func(ctx context.Context, evidence Evidence, _ ClarificationEvidence) (string, error) {
			return verifyLatestReview(ctx, evidence, ReviewChangesRequested)
		},
	})
}
