package main

// Phase-two V6 (Q13, Q26): the production composition serves the reusable
// clarification group, so a Developer or Reviewer Stage can ask a human on
// the Issue, read what was asked and answered, assess the answer, and
// resolve its round before it declares an outcome. The planning tools stay
// deleted: the production composition serves none of them.

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestProductionToolsServeTheClarificationGroup(t *testing.T) {
	var served []string
	for _, capability := range productionTools(t, role.BuiltinPolicyCatalog()) {
		served = append(served, capability.Definition().Name)
	}
	for _, tool := range []string{"request_clarification", "resolve_clarification", "assess_human_input", "get_collaboration_record"} {
		if !slices.Contains(served, tool) {
			t.Errorf("production tools %v do not serve the clarification tool %s", served, tool)
		}
	}
	for _, tool := range []string{"publish_plan_checkpoint", "complete_planning", "report_blocked", "confirm_prior_terminal_intent"} {
		if slices.Contains(served, tool) {
			t.Errorf("production tools serve the deleted tool %s", tool)
		}
	}
}
