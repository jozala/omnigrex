package agentinstructions_test

// Phase-two V6, carry-over 1 (Q13, Q18, Q26): the composed instructions of
// every built-in Role name only tools its Role Policy grants, carry no
// deleted planning or legacy blocker vocabulary, and tell a Role that is
// granted the clarification group how to ask a human and how to continue
// with the answer: ask with request_clarification and end the Stage by
// declaring a needs_human_input outcome, and assess every delivered human
// input with assess_human_input before declaring an outcome.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

func composedInstructions(t *testing.T, id role.ID) (role.Policy, string) {
	t.Helper()
	policy, found := role.BuiltinPolicyCatalog().Lookup(id)
	if !found {
		t.Fatalf("the built-in Role Policy has no Role %s", id)
	}
	stage := agentinstructions.Stage{ID: "stage", Role: id, Instructions: "Do the Stage's work."}
	return policy, (agentinstructions.Operator{}).Compose(policy, stage, "")
}

func TestEveryRoleInstructionsNameOnlyGrantedTools(t *testing.T) {
	for _, id := range role.BuiltinPolicyCatalog().Roles() {
		policy, text := composedInstructions(t, id)
		var ungranted []string
		for _, name := range toolLike.FindAllString(text, -1) {
			tool := agentevent.KnownMCPToolName(name) || name == "complete_stage"
			if tool && !slices.Contains(policy.MCPTools, name) && !slices.Contains(ungranted, name) {
				ungranted = append(ungranted, name)
			}
		}
		if len(ungranted) != 0 {
			t.Errorf("the %s instructions name tools the built-in Role Policy does not grant: %v", id, ungranted)
		}
	}
}

// The legacy wording names mechanisms that the configurable coordinator
// does not have: blocker handling and a request for human direction outside
// the clarification group, shared collaboration instructions that no longer
// exist, and plan confirmations.
func TestEveryRoleInstructionsCarryNoLegacyCollaborationVocabulary(t *testing.T) {
	for _, id := range role.BuiltinPolicyCatalog().Roles() {
		_, text := composedInstructions(t, id)
		lower := strings.ToLower(text)
		for _, phrase := range []string{"blocker handling", "request human direction", "shared collaboration instructions", "invalidate_confirmation", "confirm-plan", "replacement pair"} {
			if strings.Contains(lower, phrase) {
				t.Errorf("the %s instructions still say %q", id, phrase)
			}
		}
	}
}

func TestClarifyingRoleInstructionsExplainAskingAndContinuing(t *testing.T) {
	for _, id := range []role.ID{role.Developer, role.Reviewer} {
		_, text := composedInstructions(t, id)
		asks, assesses := false, false
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "request_clarification") && strings.Contains(line, "needs_human_input") {
				asks = true
			}
			if strings.Contains(line, "assess_human_input") {
				assesses = true
			}
		}
		if !asks {
			t.Errorf("the %s instructions have no line that asks with request_clarification and declares a needs_human_input outcome", id)
		}
		if !assesses {
			t.Errorf("the %s instructions do not name assess_human_input for delivered human input", id)
		}
	}
}
