package role_test

// Phase-two V6 (Q13, Q18, Q26): the reusable clarification group returns to
// the built-in Role Policy for the Roles whose Stages may ask a human and
// declare needs_human_input, the Developer and the Reviewer. The group is
// granted whole: asking without assessing the answer, or assessing without
// the record of what was asked, leaves a wait that the agent cannot finish.
// The Planner has no clarification Stage in phase two, and the deleted
// planning tools stay deleted (Q26).

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

var clarificationTools = []string{"request_clarification", "resolve_clarification", "assess_human_input", "get_collaboration_record"}

func TestBuiltinRolePolicyGrantsTheClarificationGroupToDeveloperAndReviewer(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	for _, id := range []role.ID{role.Developer, role.Reviewer} {
		policy, found := catalog.Lookup(id)
		if !found {
			t.Fatalf("the built-in Role Policy has no Role %s", id)
		}
		for _, tool := range clarificationTools {
			if !slices.Contains(policy.MCPTools, tool) {
				t.Errorf("the built-in Role Policy does not grant Role %s %s", id, tool)
			}
		}
	}
}

func TestBuiltinRolePolicyGrantsTheClarificationGroupWholeOrNotAtAll(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	for _, id := range catalog.Roles() {
		policy, _ := catalog.Lookup(id)
		var granted []string
		for _, tool := range clarificationTools {
			if slices.Contains(policy.MCPTools, tool) {
				granted = append(granted, tool)
			}
		}
		if len(granted) != 0 && len(granted) != len(clarificationTools) {
			t.Errorf("the built-in Role Policy grants Role %s only %v of the clarification group %v", id, granted, clarificationTools)
		}
	}
	planner, _ := catalog.Lookup(role.Planner)
	for _, tool := range clarificationTools {
		if slices.Contains(planner.MCPTools, tool) {
			t.Errorf("the built-in Role Policy grants the Planner %s, but no Planner Stage may declare needs_human_input", tool)
		}
	}
}

func TestBuiltinRolePolicyGrantsNoDeletedPlanningTool(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	for _, id := range catalog.Roles() {
		policy, _ := catalog.Lookup(id)
		for _, tool := range []string{"publish_plan_checkpoint", "complete_planning", "report_blocked", "confirm_prior_terminal_intent"} {
			if slices.Contains(policy.MCPTools, tool) {
				t.Errorf("the built-in Role Policy grants Role %s the deleted tool %s", id, tool)
			}
		}
	}
}
