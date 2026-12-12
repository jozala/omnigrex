package clarification_test

// Phase-two V6, carry-over 1 (Q13, Q26): the reusable clarification group
// speaks the configurable coordinator's vocabulary. Planning is deleted, so
// no tool description, collection, disposition, or field of the group names
// a plan, a plan confirmation, or an implementation authorization, and every
// tool that a description names is granted to every Role the group is
// granted to. An agent that asks a human ends its Stage by declaring a
// needs_human_input outcome through complete_stage (Q18), so the
// request_clarification description says so.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// definitionChannel composes the group for its tool definitions; no tool
// executes.
type definitionChannel struct{ clarification.Channel }

func groupDefinitions(t *testing.T) map[string]mcp.ToolDefinition {
	t.Helper()
	capabilities, err := clarification.Capabilities(clarification.Config{Channel: definitionChannel{}})
	if err != nil {
		t.Fatal(err)
	}
	definitions := make(map[string]mcp.ToolDefinition, len(capabilities))
	for name, capability := range capabilities {
		definitions[name] = capability.Definition()
	}
	return definitions
}

var planningVocabulary = regexp.MustCompile(`(?i)\bplan(s|ning|ned)?\b|confirm-plan|invalidate_confirmation|handoff fence|authori[sz]e implementation|implementation authori[sz]ation|replacement pair|accepted_plan|planning_request|planning_history|\bimplement input\b`)

func TestClarificationToolsCarryNoPlanningVocabulary(t *testing.T) {
	for name, definition := range groupDefinitions(t) {
		schema, err := json.Marshal(definition.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for what, text := range map[string]string{"description": definition.Description, "input schema": string(schema)} {
			if found := planningVocabulary.FindAllString(text, -1); len(found) != 0 {
				t.Errorf("%s %s names deleted planning concepts %q", name, what, found)
			}
		}
	}
}

func TestCollaborationRecordCollectionsAreTheClarificationCollections(t *testing.T) {
	definition := groupDefinitions(t)[mcp.ToolGetCollaborationRecord]
	collection, _ := definition.InputSchema["properties"].(map[string]any)["collection"].(map[string]any)
	got, _ := collection["enum"].([]string)
	want := []string{"human_input", "human_input_history", "clarification_history", "assessment_history"}
	if !sameSet(got, want) {
		t.Fatalf("get_collaboration_record collections = %q, want exactly %q", got, want)
	}
}

func TestHumanInputAssessmentHasNoConfirmation(t *testing.T) {
	definition := groupDefinitions(t)[mcp.ToolAssessHumanInput]
	items, _ := definition.InputSchema["properties"].(map[string]any)["assessments"].(map[string]any)["items"].(map[string]any)
	properties, _ := items["properties"].(map[string]any)
	if _, found := properties["invalidate_confirmation"]; found {
		t.Error("assess_human_input still takes invalidate_confirmation, a plan confirmation field")
	}
	disposition, _ := properties["disposition"].(map[string]any)
	got, _ := disposition["enum"].([]string)
	if want := []string{"changed", "unchanged", "uncertain"}; !sameSet(got, want) {
		t.Errorf("assess_human_input dispositions = %q, want exactly %q", got, want)
	}
}

// toolName finds snake_case words that the closed MCP tool vocabulary names.
var toolName = regexp.MustCompile(`\b[a-z]+(_[a-z]+)+\b`)

func TestClarificationToolDescriptionsNameOnlyToolsTheirRolesAreGranted(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	var holders []role.Policy
	for _, id := range catalog.Roles() {
		policy, _ := catalog.Lookup(id)
		if slices.Contains(policy.MCPTools, mcp.ToolRequestClarification) {
			holders = append(holders, policy)
		}
	}
	if len(holders) == 0 {
		t.Fatal("no built-in Role is granted the clarification group")
	}
	for name, definition := range groupDefinitions(t) {
		for _, word := range toolName.FindAllString(definition.Description, -1) {
			if !agentevent.KnownMCPToolName(word) {
				continue
			}
			for _, policy := range holders {
				if !slices.Contains(policy.MCPTools, word) {
					t.Errorf("%s description names %s, which Role %s is not granted", name, word, policy.Role)
				}
			}
		}
	}
}

func TestRequestClarificationDescriptionEndsTheStageThroughCompleteStage(t *testing.T) {
	description := groupDefinitions(t)[mcp.ToolRequestClarification].Description
	for _, want := range []string{"complete_stage", "needs_human_input"} {
		if !strings.Contains(description, want) {
			t.Errorf("request_clarification description does not name %s: %q", want, description)
		}
	}
}

func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			return false
		}
	}
	return true
}
