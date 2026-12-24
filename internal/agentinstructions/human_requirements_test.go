package agentinstructions_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

// Everything that a human wrote in the conversation is a requirement, also
// what has no comment on GitHub, such as the text that a person gave the
// action implement in Omnigrex. A list that leaves one out lets the Developer
// skip what the Reviewer then holds against the change.
func TestEveryRoleTakesAllThatHumansWroteAsRequirements(t *testing.T) {
	for _, id := range role.BuiltinPolicyCatalog().Roles() {
		_, text := composedInstructions(t, id)
		wantInOrder(t, text,
			"Requirements come from the description, unless an agent or Omnigrex wrote it, and from everything that humans wrote in the conversation: "+
				"comments, messages, answers, the text of an action, the note of a resume, and Reviews.",
			// The Developer and the Reviewers settle a disagreement alike.
			"what a human wrote later wins over what was written earlier, and a plan that the Stage names as the requirement settles what was written before it.",
		)
	}
}
