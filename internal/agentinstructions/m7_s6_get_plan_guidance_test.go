package agentinstructions_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
)

// M7 slice S6: every Role is granted get_plan (M7-Q34), so the platform
// instructions of every Role name it, and say that a plan it returns is
// Omnigrex-authored text, a requirement only where the Stage instructions
// name it.
func TestPlatformInstructionsNameGetPlanForEveryRole(t *testing.T) {
	policies := role.BuiltinPolicyCatalog()
	for _, id := range policies.Roles() {
		policy, _ := policies.Lookup(id)
		got := (agentinstructions.Operator{}).Compose(policy, agentinstructions.Stage{}, "")
		wantInOrder(t, got,
			"An Omnigrex-authored text, such as a plan in the Issue description or in a comment, is the requirement only when the current Stage instructions name it",
			"`get_plan` returns the plan revisions of this Work Item and the Pinned plans of the Work Items it was started from, which are Omnigrex-authored text too.",
		)
	}
}
