package definition

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
)

// The needs_human_input outcome kind declares that the Turn asked the humans
// of the Work Item a question and waits for the answer in the same Stage
// (Q13, decision 0055). Only a Developer or a Reviewer may declare it, the
// Roles whose Role Policy grants the clarification tools (Q18). Its evidence
// contract is a durable clarification request of the declaring activation
// whose publication on the Issue was verified and that no accepted answer
// ended yet. It verifies no head, and its declaration keeps the activation:
// the outcome never ends the Attempt and runs no action.
func init() {
	registerOutcomeKind(outcomeKind{
		name:      "needs_human_input",
		declarers: []role.ID{role.Developer, role.Reviewer},
		waits:     true,
		verify: func(_ context.Context, _ Evidence, clarification ClarificationEvidence) (string, error) {
			for _, request := range clarification.Requests {
				if request.Published && !request.Answered {
					return "", nil
				}
			}
			return "", fmt.Errorf("%w: the activation has no published clarification request that waits for an answer", ErrOutcomeEvidence)
		},
	})
}
