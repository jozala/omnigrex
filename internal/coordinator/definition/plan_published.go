package definition

import (
	"context"

	"github.com/jozala/omnigrex/internal/role"
)

// The plan_published outcome kind declares that the Turn's Stage output is
// a plan for the Work Item (M6-Q5, decision 0092). Only a Planner may
// declare it (M6-Q5, Q21). Its evidence contract is the declaration fence
// of every kind (decisions 0055 and 0062), which Declare checks on the
// clarification evidence it reads once, and a non-empty Stage output, which
// the coordinator checks on the declaration (Declaration.RequiresOutput).
// The coordinator numbers its declarations per Work Item as plan revisions
// and records with each the default-branch commit the Turn investigated
// (Declaration.Revisioned, M6-Q6). It verifies no head and may end the
// Attempt, emit an event, or leave the Attempt idle like done.
func init() {
	registerOutcomeKind(outcomeKind{
		name:           "plan_published",
		declarers:      []role.ID{role.Planner},
		requiresOutput: true,
		revisioned:     true,
		verify: func(context.Context, Evidence, ClarificationEvidence) (string, error) {
			return "", nil
		},
	})
}
