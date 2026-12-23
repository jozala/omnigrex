package agentinstructions_test

// M6 slice P2 (M6 plan section 3.6; M6-Q13, Q14; decision 0094):
// role-guidance-names-human-comments-as-requirements. The work_item input
// inlines every comment, attributed as human, bot, or Omnigrex, so the
// built-in guidance of every Role that takes issue, the Developer, the
// Reviewer, and the Planner, says that requirements come from human
// comments and that bot and Omnigrex comments are context, unless the Stage
// instructions name an Omnigrex-authored text, such as the plan in the
// Issue description or a plan comment, as the requirement.
//
// The guidance is composed into the Agent instructions that the Runtime
// Process receives (Compose), not into the Turn's prompt that the scenario
// driver's scripted agent records, so this clause is checked here, in the
// composition the Pi adapter sends, and not through the scenario driver.
// The check is semantic: one line of the composition carries each part of
// the guidance, whatever its wording.

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
)

var (
	requirementWord  = regexp.MustCompile(`(?i)\brequirements?\b`)
	humanWord        = regexp.MustCompile(`(?i)\bhumans?\b`)
	commentWord      = regexp.MustCompile(`(?i)\bcomments?\b`)
	botWord          = regexp.MustCompile(`(?i)\bbots?\b`)
	omnigrexWord     = regexp.MustCompile(`(?i)\bomnigrex\b`)
	contextWord      = regexp.MustCompile(`(?i)\bcontext\b`)
	stageInstruction = regexp.MustCompile(`(?i)\bstage\b[^.]*\binstructions?\b|\binstructions?\b[^.]*\bstage\b`)
)

func TestRoleGuidanceNamesHumanCommentsAsRequirements(t *testing.T) {
	t.Parallel()
	// Each Role serves a Stage whose instructions name an Omnigrex-authored
	// text, the plan, without any word the guidance is checked for.
	stages := map[role.ID]agentinstructions.Stage{
		role.Developer: {ID: "development", Role: role.Developer, Instructions: "Implement the plan in the Issue description."},
		role.Reviewer:  {ID: "review", Role: role.Reviewer, Instructions: "Review the Change Proposal against the plan."},
		role.Planner:   {ID: "planning", Role: role.Planner, Instructions: "Investigate the Issue and write an implementation plan."},
	}
	for id, stage := range stages {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()
			policy, found := role.BuiltinPolicyCatalog().Lookup(id)
			if !found {
				t.Fatalf("the built-in Role Policy has no %s", id)
			}
			composed := (agentinstructions.Operator{}).Compose(policy, stage, "")
			if !strings.Contains(composed, stage.Instructions) {
				t.Fatalf("the composition lacks the Stage instructions %q:\n%s", stage.Instructions, composed)
			}
			lines := strings.Split(composed, "\n")
			wantLine(t, "says that requirements come from human comments", lines, requirementWord, humanWord, commentWord)
			wantLine(t, "says that bot and Omnigrex comments are context", lines, botWord, omnigrexWord, commentWord, contextWord)
			wantLine(t, "lets the Stage instructions name an Omnigrex-authored text as the requirement", lines, stageInstruction, omnigrexWord, requirementWord)
		})
	}
}
