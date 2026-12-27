package definition

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
)

// KindChangeProposalPublished is the outcome kind that reports a published
// head of the Work Item's Change Proposal.
const KindChangeProposalPublished = "change_proposal_published"

// The change_proposal_published outcome kind declares that the Work Item's
// Change Proposal is published (Q5, Q20). Only a Developer may declare it
// (Q18). Its evidence contract is the associated, open Change Proposal whose
// current head Omnigrex published, either for the declaring Turn or for an
// earlier Turn of the Work Item without an accepted outcome of this kind that
// reported it (decision 0080, amended 2026-12-27); that head is the verified
// revision the declaration records.
func init() {
	registerOutcomeKind(outcomeKind{
		name:         KindChangeProposalPublished,
		declarers:    []role.ID{role.Developer},
		verifiesHead: true,
		verify: func(ctx context.Context, evidence Evidence, _ ClarificationEvidence) (string, error) {
			proposal, err := evidence.ChangeProposal(ctx)
			if err != nil {
				return "", fmt.Errorf("observe the Change Proposal: %w", err)
			}
			switch {
			case !proposal.Associated:
				return "", fmt.Errorf("%w: the Work Item has no associated Change Proposal", ErrOutcomeEvidence)
			case !proposal.Open:
				return "", fmt.Errorf("%w: the Change Proposal is not open", ErrOutcomeEvidence)
			case proposal.Head == "":
				return "", fmt.Errorf("%w: the Change Proposal has no head", ErrOutcomeEvidence)
			case proposal.Head == proposal.PublishedHead:
				return proposal.Head, nil
			case !proposal.PublishedEarlier:
				return "", fmt.Errorf("%w: Omnigrex did not publish the Change Proposal head", ErrOutcomeEvidence)
			case proposal.Reported:
				return "", fmt.Errorf("%w: an earlier outcome already reported the Change Proposal head", ErrOutcomeEvidence)
			}
			return proposal.Head, nil
		},
	})
}
