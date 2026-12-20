package definition

import (
	"context"

	"github.com/jozala/omnigrex/internal/role"
)

// The blocked outcome kind declares that the Turn cannot go on and that a
// human must decide (Q5): its declaration moves the Attempt to Human Handoff
// with cause BLOCKED, the declared summary as the Handoff's reason (Q12).
// A Developer, a Reviewer, a Planner that cannot write a plan, or a
// Dispatcher may declare it (Q18, M6-Q21, M7-Q21). Its evidence contract is the declaration fence
// of every kind (decisions 0055 and 0062), which Declare checks on the
// clarification evidence it reads once; it reads no other evidence and
// verifies no head. Its outcome never ends the Attempt
// and emits no event, because an Attempt in Human Handoff activates no
// Stage; its GitHub actions run before the Workflow's on_handoff.
func init() {
	registerOutcomeKind(outcomeKind{
		name:      "blocked",
		declarers: []role.ID{role.Developer, role.Reviewer, role.Planner, role.Dispatcher},
		handsOff:  true,
		verify: func(context.Context, Evidence, ClarificationEvidence) (string, error) {
			return "", nil
		},
	})
}
