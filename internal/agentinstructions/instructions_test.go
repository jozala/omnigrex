package agentinstructions_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
)

func TestOperatorInstructionsOptionalAndInvalidFiles(t *testing.T) {
	policies := role.BuiltinPolicyCatalog()
	if _, err := agentinstructions.Load("", policies); err != nil {
		t.Fatal(err)
	}
	if _, err := agentinstructions.Load(t.TempDir(), policies); err != nil {
		t.Fatal(err)
	}
	if _, err := agentinstructions.Load(filepath.Join(t.TempDir(), "absent"), policies); err == nil {
		t.Fatal("configured missing directory accepted")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "common.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := agentinstructions.Load(dir, policies); err == nil {
		t.Fatal("directory accepted as an instruction file")
	}
	for _, test := range []struct{ name, path, content string }{
		{"unknown Role", "roles/UNKNOWN.md", "private sentinel"},
		{"wrong extension", "roles/DEVELOPER.txt", "private sentinel"},
		{"unknown root file", "instructions.md", "private sentinel"},
		{"invalid UTF-8", "common.md", "private sentinel\xff"},
		{"NUL", "roles/REVIEWER.md", "private sentinel\x00"},
		{"oversized", "common.md", strings.Repeat("x", (64<<10)+1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, test.path, test.content)
			_, err := agentinstructions.Load(dir, policies)
			if err == nil || strings.Contains(err.Error(), "private sentinel") {
				t.Fatalf("invalid instruction diagnostic = %v", err)
			}
		})
	}
}

func TestComposeUsesStageInstructionsRatherThanRoleName(t *testing.T) {
	policy, _ := role.BuiltinPolicyCatalog().Lookup(role.Developer)
	stage := agentinstructions.Stage{ID: "design", Role: role.Developer, Instructions: "DESIGN_ONLY", Purpose: "INITIAL_DEVELOPMENT"}
	got := (agentinstructions.Operator{}).Compose(policy, stage, "STYLE")
	if !strings.Contains(got, "DESIGN_ONLY") || strings.Contains(got, "merge the default branch") {
		t.Fatalf("custom Stage inherited built-in implementation obligations: %s", got)
	}
}

func TestOperatorInstructionsRejectOversizedCombinedEncodedContent(t *testing.T) {
	for _, test := range []struct{ name, common, role string }{
		{"combined individually valid files", strings.Repeat("c", 40<<10), strings.Repeat("r", 40<<10)},
		{"JSON escaping expansion", strings.Repeat("<", 12000), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "common.md", test.common)
			write(t, dir, "roles/REVIEWER.md", test.role)
			_, err := agentinstructions.Load(dir, role.BuiltinPolicyCatalog())
			if err == nil || !strings.Contains(err.Error(), "JSON-encoded budget") {
				t.Fatalf("unsafe combined instructions accepted: %v", err)
			}
		})
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// LL9 (plan section 3.15; decision record of slice V9): the agent guidance
// names only what the 2.0 prompt renders. The prompt of a Turn states its
// Stage, its inputs, the open Change Proposal or the Work Item's existing
// branch it works on, the human input delivered to it, and its outcomes; it
// has no legacy Turn envelope, so no guidance names the envelope's
// pull_request_context snapshot, its collaboration_projection, or recovery
// instructions that no prompt supplies. This replaces the merged assertion
// that the Developer's guidance names pull_request_context and its
// "launch-time snapshot", which contradicts LL9. The guidance on expected
// no_pr_target absence, publication, and overlapping implementations stays.
func TestTheGuidanceNamesOnlyWhatThePromptRenders(t *testing.T) {
	policies := role.BuiltinPolicyCatalog()
	instructions, err := agentinstructions.Load("", policies)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range policies.Roles() {
		policy, _ := policies.Lookup(id)
		text := instructions.Compose(policy, agentinstructions.Stage{ID: "development", Role: id, Instructions: "Implement the Issue and open one Change Proposal."}, "")
		for _, legacy := range []string{"pull_request_context", "launch-time snapshot", "collaboration_projection", "envelope", "recovery instructions"} {
			if strings.Contains(strings.ToLower(text), strings.ToLower(legacy)) {
				t.Errorf("the %s guidance names %q, which the 2.0 prompt does not render", id, legacy)
			}
		}
		rendered := false
		for _, line := range strings.Split(text, "\n") {
			lower := strings.ToLower(line)
			if strings.Contains(lower, "prompt") && strings.Contains(lower, "input") && strings.Contains(lower, "outcome") {
				rendered = true
			}
		}
		if !rendered {
			t.Errorf("the %s guidance has no line that tells what the prompt states: its inputs and outcomes", id)
		}
	}
	policy, _ := policies.Lookup(role.Developer)
	text := instructions.Compose(policy, agentinstructions.Stage{ID: "development", Role: role.Developer, Instructions: "Implement the Issue and open one Change Proposal."}, "")
	for _, want := range []string{"no_pr_target", "publish_changes", "open_pr", "overlapping external implementation PR", "not by itself a reason for Human Handoff"} {
		if !strings.Contains(text, want) {
			t.Errorf("the Developer guidance lacks %s", want)
		}
	}
}
