package definition_test

// M6 slice P4, added by the implementation step (M6 plan section 3.4,
// M6-Q26): the github_issue_description_update action takes the context
// form of github_comment, whose text it may leave out, so that the
// description is the agent's output alone; it must still write something.
// The schema and the strict validator agree, and the canonical form of an
// action without text restores from its snapshot.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestDescriptionUpdateTakesTheContextFormWithOptionalText(t *testing.T) {
	schema := generatedSchema(t)
	outcome := func(action string) string { return walkingSkeleton + "        actions: [{ " + action + " }]\n" }
	for name, tc := range map[string]struct {
		content         string
		valid, semantic bool
	}{
		"text alone":                        {content: outcome("github_issue_description_update: The plan."), valid: true},
		"agent output alone":                {content: outcome("github_issue_description_update: { include_agent_output: true }"), valid: true},
		"text and agent output":             {content: outcome("github_issue_description_update: { text: The plan., include_agent_output: true, redact: false }"), valid: true},
		"ignoring its failure":              {content: outcome("github_issue_description_update: { include_agent_output: true }, ignore_failure: true"), valid: true},
		"an empty object":                   {content: outcome("github_issue_description_update: {}")},
		"no text and no agent output":       {content: outcome("github_issue_description_update: { include_agent_output: false }"), semantic: true},
		"redact alone":                      {content: outcome("github_issue_description_update: { redact: false }"), semantic: true},
		"empty text":                        {content: outcome("github_issue_description_update: { text: \"\", include_agent_output: true }")},
		"text over the bound":               {content: outcome("github_issue_description_update: " + strings.Repeat("a", 4097))},
		"a Change Proposal target":          {content: outcome("github_issue_description_update: The plan., on: change_proposal")},
		"agent output in on_start":          {content: strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start: [{ github_issue_description_update: { include_agent_output: true } }]\n", 1), semantic: true},
		"Handoff cause alone in on_handoff": {content: strings.Replace(walkingSkeleton, "version: 1\n", "version: 1\non_handoff: [{ github_issue_description_update: { include_handoff_cause: true } }]\n", 1), valid: true},
		"github_comment still needs text":   {content: outcome("github_comment: { include_agent_output: true }")},
	} {
		schemaErr := validateDocument(t, schema, tc.content)
		_, parseErr := definition.Parse(definitionX, []byte(tc.content))
		if !tc.semantic && (schemaErr == nil) != tc.valid {
			t.Errorf("%s: schema verdict %v, want valid %t", name, schemaErr, tc.valid)
		}
		if (parseErr == nil) != tc.valid {
			t.Errorf("%s: Parse() error = %v, want valid %t", name, parseErr, tc.valid)
		}
	}
}

func TestDescriptionUpdateWithoutTextRestoresFromItsSnapshot(t *testing.T) {
	parsed := mustParse(t, definitionX, walkingSkeleton+"        actions: [{ github_issue_description_update: { include_agent_output: true } }]\n")
	snapshot, err := parsed.Snapshot(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapshot.Canonical), `"text"`) {
		t.Errorf("canonical form %s holds a text, want the action without one", snapshot.Canonical)
	}
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	stage, _ := restored.Stage("development")
	actions := stage.OutcomeActions("published")
	if len(actions) != 1 || actions[0].Kind != "github_issue_description_update" || actions[0].Value != "" || !actions[0].IncludeAgentOutput {
		t.Errorf("restored actions = %+v, want the description update of the agent output alone", actions)
	}
}
