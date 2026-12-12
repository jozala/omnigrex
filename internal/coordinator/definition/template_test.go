package definition_test

// Phase-two F2 (plan sections 4 and 6.4, Q1, Q7): the legacy-equivalent
// template is this repository's own Workflow Definition
// .omnigrex/workflows/development.yaml, the single file a repository owner
// copies to get today's behavior, and the one the parity suite of
// internal/scenario/configurabletarget replays against every legacy golden.
// Here it must pass the strict validator, the published JSON Schema that
// omnigrex workflow-schema writes (cmd/omnigrex checks that the command
// writes definition.Schema()), and name this repository's Agent Profiles,
// with the legacy loop budgets.

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

const templatePath = ".omnigrex/workflows/development.yaml"

// repositoryFile reads path, relative to the repository root.
func repositoryFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read %s from the repository: %v", path, err)
	}
	return content
}

func TestLegacyEquivalentTemplateValidatesStrictlyAndAgainstThePublishedSchema(t *testing.T) {
	content := repositoryFile(t, templatePath)
	parsed, err := definition.Parse(templatePath, content)
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	if parsed.Name() != "development" {
		t.Errorf("Workflow name = %q, want development, bound by omnigrex:workflow:development", parsed.Name())
	}
	if err := validateDocument(t, generatedSchema(t), string(content)); err != nil {
		t.Errorf("the published schema of omnigrex workflow-schema rejects the template: %v", err)
	}
}

// The template's Stages are the ones DIVERGENCES entry 4 names, bound to
// this repository's Agent Profiles with the Roles their outcomes need, with
// the legacy CI repair budget of three, plan section 4's review budget of
// three, and the review-loop budget of two fixes (DIVERGENCES entry 14).
func TestLegacyEquivalentTemplateStagesProfilesAndBudgets(t *testing.T) {
	parsed, err := definition.Parse(templatePath, repositoryFile(t, templatePath))
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	for name, want := range map[string]struct {
		kind, profile string
		role          role.ID
		budget        int
	}{
		"development": {kind: "agent", profile: "developer", role: role.Developer},
		"ci":          {kind: "github_checks"},
		"ci_fix":      {kind: "agent", profile: "developer", role: role.Developer, budget: 3},
		"review":      {kind: "agent", profile: "reviewer", role: role.Reviewer, budget: 3},
		"review_fix":  {kind: "agent", profile: "developer", role: role.Developer, budget: 2},
	} {
		stage, ok := parsed.Stage(name)
		if !ok {
			t.Errorf("the template has no Stage %s", name)
			continue
		}
		if stage.Kind() != want.kind || stage.Profile() != want.profile {
			t.Errorf("Stage %s kind %q, profile %q; want %q, %q", name, stage.Kind(), stage.Profile(), want.kind, want.profile)
		}
		if want.budget != 0 && stage.MaxActivationsPerAttempt() != want.budget {
			t.Errorf("Stage %s max_activations_per_attempt = %d, want %d", name, stage.MaxActivationsPerAttempt(), want.budget)
		}
		if want.profile == "" {
			continue
		}
		path := ".omnigrex/team/" + want.profile + ".md"
		profile, err := agentprofile.Parse(path, repositoryFile(t, path), role.BuiltinPolicyCatalog())
		if err != nil {
			t.Errorf("Stage %s: this repository's Agent Profile %s: %v", name, path, err)
			continue
		}
		if string(profile.Name()) != want.profile || profile.Role() != want.role {
			t.Errorf("Stage %s: Agent Profile %s is %s with Role %s, want %s with Role %s", name, path, profile.Name(), profile.Role(), want.profile, want.role)
		}
	}
}

// Decision 0068 sets the default CI deadline to two hours, and the template
// a repository owner copies ships that default on its ci Stage. The parity
// suite of internal/scenario/configurabletarget replays the template at the
// baseline fixture's own deadline instead, the one its legacy goldens were
// recorded with.
func TestLegacyEquivalentTemplateWaitsTheDefaultTwoHoursForCI(t *testing.T) {
	parsed, err := definition.Parse(templatePath, repositoryFile(t, templatePath))
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	ci, ok := parsed.Stage("ci")
	if !ok || !ci.Evaluated() {
		t.Fatalf("the template has no evaluated Stage ci (found %t)", ok)
	}
	if ci.Deadline() != 2*time.Hour {
		t.Errorf("Stage ci deadline = %v, want the default %v of decision 0068", ci.Deadline(), 2*time.Hour)
	}
}
