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

func TestInitialDevelopmentExplainsConditionalPRInspection(t *testing.T) {
	policies := role.BuiltinPolicyCatalog()
	instructions, err := agentinstructions.Load("", policies)
	if err != nil {
		t.Fatal(err)
	}
	stage := agentinstructions.Stage{ID: "implementation", Role: role.Developer, Purpose: "INITIAL_DEVELOPMENT"}
	policy, _ := policies.Lookup(role.Developer)
	text := instructions.Compose(policy, stage, "")
	for _, want := range []string{"pull_request_context", "launch-time snapshot", "no_pr_target", "publish_changes", "open_pr", "overlapping external implementation PR", "not by itself a reason for Human Handoff"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestComposedGuidanceFingerprint(t *testing.T) {
	// Independent SHA-256 vector: no credential-bearing launch config is hashed.
	if got := agentinstructions.Fingerprint("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("fingerprint=%s", got)
	}
	if agentinstructions.Fingerprint("abc\n") == agentinstructions.Fingerprint("abc") {
		t.Fatal("fingerprint does not cover exact bytes")
	}
}

func TestPlatformOwnsHandoffCommunicationContractForEveryRole(t *testing.T) {
	instructions, err := agentinstructions.Load("", role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []agentinstructions.Stage{{ID: "planning", Role: role.Planner}, {ID: "implementation", Role: role.Developer}, {ID: "review", Role: role.Reviewer}} {
		id := stage.ID
		policy, _ := role.BuiltinPolicyCatalog().Lookup(stage.Role)
		text := instructions.Compose(policy, stage, "")
		for _, want := range []string{"report_blocked", "6000 JSON-encoded bytes", "completed_work", "uncertainty", "Orchestrator supplies authoritative artifact/head association", "Omit unavailable fields rather than guessing"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing %q", id, want)
			}
		}
	}
}
