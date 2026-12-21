package definition

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/role"
)

// The needs_human_input outcome kind declares that the Turn asked the humans
// of the Work Item a question and waits for the answer in the same Stage
// (Q13, decision 0055). Only the Roles whose Role Policy grants the
// clarification tools may declare it: a Developer, a Reviewer, a Planner, or
// a Dispatcher (Q18, M6-Q7, M7-Q21). Its evidence contract is a durable clarification request of
// the declaring activation whose publication on the Issue was verified and
// to which no answer was delivered yet, or human input accepted for the
// declaring Participant and not yet delivered to it: the declaration then
// yields to that input, and the wait continues at once with it delivered. It verifies no head, and its
// declaration keeps the activation: the outcome never ends the Attempt and
// emits no event, and its label and comment actions run once the activation
// starts waiting, on every wait (Q13).
func init() {
	registerOutcomeKind(outcomeKind{
		name:      "needs_human_input",
		declarers: []role.ID{role.Developer, role.Reviewer, role.Planner, role.Dispatcher},
		waits:     true,
		verify: func(_ context.Context, _ Evidence, clarification ClarificationEvidence) (string, error) {
			if len(clarification.Pending) > 0 {
				return "", nil
			}
			for _, request := range clarification.Requests {
				if request.Published && !request.Answered {
					return "", nil
				}
			}
			return "", fmt.Errorf("%w: the activation has no published clarification request that waits for an answer, and no human input is pending for the Participant", ErrOutcomeEvidence)
		},
	})
}
