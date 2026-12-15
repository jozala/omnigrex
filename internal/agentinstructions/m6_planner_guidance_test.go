package agentinstructions_test

// M6 slice P1 (M6-Q5, Q6, Q7, M6 plan section 3.3): the built-in Planner
// guidance says how to write a plan as the output of plan_published and
// how to ask a human through clarification, and the repository's Planner
// Profile suggests plan sections as guidance. The scripted agent of the
// scenarios receives the Turn's prompt, not the composed instructions, so
// these are checked here.

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestPlannerGuidanceWritesThePlanAsTheOutputAndAsksThroughClarification(t *testing.T) {
	_, text := composedInstructions(t, role.Planner)
	planLine, asks, assesses := false, false, false
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "plan_published") && strings.Contains(line, "output") {
			planLine = true
		}
		if strings.Contains(line, "request_clarification") && strings.Contains(line, "needs_human_input") {
			asks = true
		}
		if strings.Contains(line, "assess_human_input") {
			assesses = true
		}
	}
	if !planLine {
		t.Error("the Planner instructions have no line that writes the plan as the output of a plan_published outcome")
	}
	if !asks {
		t.Error("the Planner instructions have no line that asks with request_clarification and declares a needs_human_input outcome")
	}
	if !assesses {
		t.Error("the Planner instructions do not name assess_human_input for delivered human input")
	}
}

func TestPlannerProfileSuggestsPlanSections(t *testing.T) {
	content, err := os.ReadFile("../../.omnigrex/team/planner.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, section := range []string{"requirements", "approach", "assumptions", "acceptance criteria"} {
		if !regexp.MustCompile(`(?i)\b` + section + `\b`).MatchString(text) {
			t.Errorf(".omnigrex/team/planner.md does not suggest the plan section %q", section)
		}
	}
	if !strings.Contains(text, "plan_published") && !strings.Contains(strings.ToLower(text), "output") {
		t.Error(".omnigrex/team/planner.md does not say that the plan is the output of plan_published")
	}
}
