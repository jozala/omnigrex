package definition

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
)

// The change_proposal_published outcome kind declares that the Turn published
// the Work Item's Change Proposal (Q5, Q20). Only a Developer may declare it
// (Q18). Its evidence contract is the associated, open Change Proposal whose
// current head is the head Omnigrex published for the declaring Turn; that
// head is the verified revision the declaration records.
func init() {
	registerOutcomeKind(outcomeKind{
		name:         "change_proposal_published",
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
			case proposal.PublishedHead == "":
				return "", fmt.Errorf("%w: the Turn published nothing to the Change Proposal", ErrOutcomeEvidence)
			case proposal.Head != proposal.PublishedHead:
				return "", fmt.Errorf("%w: the Change Proposal head is not the published head", ErrOutcomeEvidence)
			}
			return proposal.PublishedHead, nil
		},
	})
}
