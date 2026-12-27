package definition_test

import (
	"regexp"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// TestTheGuideToWritingAWorkflowShowsValidDefinitions parses each complete
// Definition of the guide, which readers copy.
func TestTheGuideToWritingAWorkflowShowsValidDefinitions(t *testing.T) {
	t.Parallel()
	guide := string(repositoryFile(t, "docs/repository-owners/write-a-workflow.md"))
	examples := regexp.MustCompile("(?s)\n```yaml\n(version: 1\n.*?)```\n").FindAllStringSubmatch(guide, -1)
	if len(examples) != 2 {
		t.Fatalf("found %d complete Definitions in the guide, want 2", len(examples))
	}
	for _, example := range examples {
		if _, err := definition.Parse(".omnigrex/workflows/docs.yaml", []byte(example[1])); err != nil {
			t.Error(err)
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
