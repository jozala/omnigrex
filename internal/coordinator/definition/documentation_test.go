package definition_test

import (
	"regexp"
	"strings"
	"testing"
)

// TestTheDocumentedWorkflowsAreValid loads each complete Definition of the
// README and the guide, which readers copy, together with the Agent Profiles
// that it names.
func TestTheDocumentedWorkflowsAreValid(t *testing.T) {
	t.Parallel()
	for page, want := range map[string]int{"README.md": 1, "docs/repository-owners/write-a-workflow.md": 2} {
		examples := regexp.MustCompile("(?s)\n```yaml\n(version: 1\n.*?)```\n").FindAllStringSubmatch(string(repositoryFile(t, page)), -1)
		if len(examples) != want {
			t.Fatalf("found %d complete Definitions in %s, want %d", len(examples), page, want)
		}
		for _, example := range examples {
			files := repositoryFiles(map[string]string{definitionX: example[1]})
			files[".omnigrex/team/security-reviewer.md"] = strings.Replace(reviewerProfile, "name: reviewer", "name: security-reviewer", 1)
			if _, err := load(newFakeSource(map[string]map[string]string{commitA: files}, commitA)); err != nil {
				t.Errorf("%s: %v", page, err)
			}
		}
	}
}

// TestTheMemberReferenceNamesEveryMember keeps the reference complete: it
// names every member and every fixed value of the published schema.
func TestTheMemberReferenceNamesEveryMember(t *testing.T) {
	t.Parallel()
	reference := string(repositoryFile(t, "docs/reference/workflow-definition-members.md"))
	names := map[string]bool{}
	var visit func(schema any)
	visit = func(schema any) {
		switch schema := schema.(type) {
		case map[string]any:
			if properties, ok := schema["properties"].(map[string]any); ok {
				for name := range properties {
					names[name] = true
				}
			}
			if values, ok := schema["enum"].([]any); ok {
				for _, value := range values {
					names[value.(string)] = true
				}
			}
			for _, child := range schema {
				visit(child)
			}
		case []any:
			for _, child := range schema {
				visit(child)
			}
		}
	}
	visit(generatedSchema(t))
	if len(names) < 50 {
		t.Fatalf("found only %d names in the schema", len(names))
	}
	for name := range names {
		if !regexp.MustCompile("`[^`\n]*\\b" + regexp.QuoteMeta(name) + "\\b[^`\n]*`").MatchString(reference) {
			t.Errorf("the reference does not name %s", name)
		}
	}
}
