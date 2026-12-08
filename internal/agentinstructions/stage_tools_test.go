package agentinstructions_test

// V1 PostgreSQL part, review fix round 1 (T6): the instructions that the
// configurable coordinator composes for a production Developer Turn guide
// the agent only toward tools its Role Policy grants, and name complete_stage
// as the way the Stage ends (Q5). The coordinator composes them from the
// built-in Role Policy and the Stage alone, without a Turn purpose
// (coordinator Materialize).

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// toolLike matches every snake_case identifier, of which the MCP tool names
// are those of the closed tool vocabulary.
var toolLike = regexp.MustCompile(`\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b`)

func TestDeveloperStageInstructionsNameOnlyGrantedToolsAndCompleteStage(t *testing.T) {
	policy, found := role.BuiltinPolicyCatalog().Lookup(role.Developer)
	if !found {
		t.Fatal("the built-in Role Policy has no Developer")
	}
	stage := agentinstructions.Stage{ID: "development", Role: role.Developer, Instructions: "Implement the Issue and open one Change Proposal."}
	text := (agentinstructions.Operator{}).Compose(policy, stage, "")

	var ungranted []string
	for _, name := range toolLike.FindAllString(text, -1) {
		tool := agentevent.KnownMCPToolName(name) || name == "complete_stage"
		if tool && !slices.Contains(policy.MCPTools, name) && !slices.Contains(ungranted, name) {
			ungranted = append(ungranted, name)
		}
	}
	if len(ungranted) != 0 {
		t.Errorf("the Developer Stage instructions name tools the built-in Role Policy does not grant: %v", ungranted)
	}

	ends := false
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "`complete_stage`") && strings.Contains(line, "Stage") {
			ends = true
		}
	}
	if !ends {
		t.Error("the Developer Stage instructions do not name `complete_stage` as the way the Stage ends")
	}
}
