package agentturn_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The legacy Profile translation composes the running deployment's code-owned,
// Stage, purpose, operator, and repository guidance, and translates the
// Profile's Pi permissions into checked runtime-local tools.
func TestLegacyProfileInputsComposeCurrentDeploymentGuidance(t *testing.T) {
	p, err := agentprofile.Parse(".omnigrex/team/developer.md", []byte("---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: openai/o4-mini\nthinking: low\npermissions:\n  read: allow\n  bash: allow\n  edit: deny\n  skill: allow\n---\nREPOSITORY_PERSONALITY\n"), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := role.BuiltinPolicyCatalog().Lookup(role.Developer)
	stage, _ := builtinDefinition(t).Stage(workflow.StageImplementation)
	directory := t.TempDir()
	for _, version := range []string{"FIRST_DEPLOYMENT", "CURRENT_DEPLOYMENT"} {
		if err := os.WriteFile(filepath.Join(directory, "common.md"), []byte(version), 0o600); err != nil {
			t.Fatal(err)
		}
		operator, err := agentinstructions.Load(directory, role.BuiltinPolicyCatalog())
		if err != nil {
			t.Fatal(err)
		}
		inputs, err := composition.ProfileInputs(p, policy, operator, agentturn.LegacyStage(stage, workflow.TurnPurposeRequestedChanges))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{version, "REPOSITORY_PERSONALITY", "changes since the previous review", "request_review", "Read the repository root `AGENTS.md` explicitly"} {
			if !strings.Contains(inputs.Instructions, text) {
				t.Fatalf("missing %q", text)
			}
		}
		if version == "CURRENT_DEPLOYMENT" && strings.Contains(inputs.Instructions, "FIRST_DEPLOYMENT") {
			t.Fatal("historical instructions replayed")
		}
		if inputs.Selection != (agent.ModelSelection{Model: "openai/o4-mini", Thinking: "low"}) || !slices.Equal(inputs.Tools, []string{"read", "bash"}) ||
			!inputs.RepositorySkills || inputs.StepBudget != nil || inputs.MCPTools != nil {
			t.Fatalf("checked inputs = %#v", inputs)
		}
	}
}

// A Profile that cannot serve the Stage's Role on the Pi runtime is an invalid
// binding, never silently repaired.
func TestLegacyProfileInputsRejectInvalidBindingWithRuntimeBinding(t *testing.T) {
	reviewer, err := agentprofile.Parse(".omnigrex/team/reviewer.md", []byte("---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: openai/o4-mini\npermissions:\n  read: allow\n---\nReview.\n"), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	skillsWithoutRead, err := agentprofile.Parse(".omnigrex/team/developer.md", []byte("---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: openai/o4-mini\npermissions:\n  bash: allow\n  skill: allow\n---\nImplement.\n"), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	developer, _ := role.BuiltinPolicyCatalog().Lookup(role.Developer)
	implementation, _ := builtinDefinition(t).Stage(workflow.StageImplementation)
	review, _ := builtinDefinition(t).Stage(workflow.StageReview)
	for name, tc := range map[string]struct {
		profile agentprofile.Profile
		stage   workflow.StageDefinition
	}{
		"Profile of another Role":                 {profile: reviewer, stage: implementation},
		"Stage of another Role":                   {profile: skillsWithoutRead, stage: review},
		"repository skills without the read tool": {profile: skillsWithoutRead, stage: implementation},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := composition.ProfileInputs(tc.profile, developer, agentinstructions.Operator{}, agentturn.LegacyStage(tc.stage, workflow.TurnPurposeInitialDevelopment)); !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("ProfileInputs() error = %v, want ErrRuntimeBinding", err)
			}
		})
	}
}
