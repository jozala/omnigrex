package agentturn_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The legacy Stage guidance composes the built-in Definition's Stage and
// purpose instructions with startup-loaded operator guidance.
func TestOperatorInstructionsAreLoadedOnceAndScopedByRole(t *testing.T) {
	dir := t.TempDir()
	writeOperatorInstructions(t, dir, "common.md", "COMMON_V1")
	writeOperatorInstructions(t, dir, "roles/DEVELOPER.md", "DEVELOPER_ONLY")
	writeOperatorInstructions(t, dir, "roles/REVIEWER.md", "REVIEWER_ONLY")
	policies := role.BuiltinPolicyCatalog()
	first, err := agentinstructions.Load(dir, policies)
	if err != nil {
		t.Fatal(err)
	}
	writeOperatorInstructions(t, dir, "common.md", "COMMON_V2")
	second, err := agentinstructions.Load(dir, policies)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	stage, _ := definition.Stage(workflow.StageImplementation)
	policy, _ := policies.Lookup(role.Developer)
	old := first.Compose(policy, agentturn.LegacyStage(stage, workflow.TurnPurposeRequestedChanges), "PERSONALITY")
	current := second.Compose(policy, agentturn.LegacyStage(stage, workflow.TurnPurposeRequestedChanges), "PERSONALITY")
	if !strings.Contains(old, "COMMON_V1") || strings.Contains(old, "COMMON_V2") || strings.Contains(current, "COMMON_V1") {
		t.Fatal("startup-loaded instructions changed in place or new startup retained old content")
	}
	for _, want := range []string{"COMMON_V2", "DEVELOPER_ONLY", "PERSONALITY", "changes since the previous review", "request_review"} {
		if !strings.Contains(current, want) {
			t.Errorf("current instructions missing %q", want)
		}
	}
	if strings.Contains(current, "REVIEWER_ONLY") || strings.Contains(current, "Current Stage: review") {
		t.Fatal("Developer received another Role/Stage's guidance")
	}
	review, _ := definition.Stage(workflow.StageReview)
	policy, _ = policies.Lookup(role.Reviewer)
	current = second.Compose(policy, agentturn.LegacyStage(review, workflow.TurnPurposeReview), "REVIEW_STYLE")
	for _, want := range []string{"REVIEWER_ONLY", "REVIEW_STYLE", "submit_review.comments", "without intentionally modifying tracked", "discards workspace"} {
		if !strings.Contains(current, want) {
			t.Errorf("Reviewer instructions missing %q", want)
		}
	}
	if strings.Contains(current, "DEVELOPER_ONLY") || strings.Contains(current, "Current Stage: implementation") {
		t.Fatal("Reviewer received another Role/Stage's guidance")
	}
}

func writeOperatorInstructions(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
