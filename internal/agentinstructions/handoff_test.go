package agentinstructions_test

// Phase-two V3 (carry-over 3; Q12): the platform instructions tell every
// Role's Turn what happens at Human Handoff, the section that F1b removed
// with report_blocked. A Turn that cannot reach any of its Stage's outcomes
// ends without declaring one, which moves the Work Item to Human Handoff,
// so the instructions say so in a sentence that names both Human Handoff
// and the outcome, and they name only tools the Role's built-in Role
// Policy grants (stage_tools_test.go and review_stage_tools_test.go check
// the whole text for the Developer and the Reviewer).

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

func TestEveryRoleIsToldWhatHappensAtHumanHandoff(t *testing.T) {
	for _, id := range []role.ID{role.Developer, role.Reviewer, role.Planner} {
		policy, found := role.BuiltinPolicyCatalog().Lookup(id)
		if !found {
			t.Fatalf("the built-in Role Policy has no %s", id)
		}
		stage := agentinstructions.Stage{ID: "stage", Role: id, Instructions: "Do the Stage's work."}
		text := (agentinstructions.Operator{}).Compose(policy, stage, "")
		var handoff []string
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "Human Handoff") && strings.Contains(line, "outcome") {
				handoff = append(handoff, line)
			}
		}
		if len(handoff) == 0 {
			t.Errorf("the %s instructions have no sentence on Human Handoff after a Turn that declares no outcome", id)
		}
		for _, line := range handoff {
			for _, name := range toolLike.FindAllString(line, -1) {
				if (agentevent.KnownMCPToolName(name) || name == "complete_stage") && !slices.Contains(policy.MCPTools, name) {
					t.Errorf("the %s Human Handoff guidance names %s, which the Role is not granted: %s", id, name, line)
				}
			}
		}
	}
}
