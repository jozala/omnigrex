package definition

import (
	"context"

	"github.com/jozala/omnigrex/internal/role"
)

// The done outcome kind declares that the Stage finished without a Change
// Proposal artifact, such as a Stage that found nothing to change or
// refreshed its context (Q5), or a Dispatcher Stage that started the Work
// Items it could start (M7-Q21). Only a Developer, a Reviewer, or a
// Dispatcher may declare it (Q18, M7-Q21); a Planner never does, since a
// planning Stage that ends without a plan gives its Workflow nothing to
// continue with (M6-Q21). Its evidence
// contract is the declaration fence of every kind (decisions 0055 and
// 0062), which Declare checks on the clarification evidence it reads once; it reads no other evidence and verifies no head,
// so an event its outcome emits provides no change_proposal input (Q17). It
// may end the Attempt (Q28) and may have every action an outcome may have.
func init() {
	registerOutcomeKind(outcomeKind{
		name:      "done",
		declarers: []role.ID{role.Developer, role.Reviewer, role.Dispatcher},
		verify: func(context.Context, Evidence, ClarificationEvidence) (string, error) {
			return "", nil
		},
	})
}
