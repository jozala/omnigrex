package definition_test

// M6 slice P5 (M6-Q16): the new-Issue planning template is this
// repository's Workflow Definition .omnigrex/workflows/planning.yaml, bound
// by omnigrex:workflow:planning, tested like the legacy-equivalent
// template: it passes the strict validator and the published JSON Schema
// and names this repository's Agent Profiles. It is one planning Stage of
// the planner Profile, with the Role PLANNER, that the binding starts,
// whose plan outcome planned, of kind plan_published, creates the new
// Issue with the plan and ends the Attempt. Its scenario,
// new-issue-starts-development-when-human-binds in
// internal/scenario/configurabletarget, runs it with development.yaml.

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

const planningTemplatePath = ".omnigrex/workflows/planning.yaml"

func TestPlanningTemplateValidatesStrictlyAndAgainstThePublishedSchema(t *testing.T) {
	content := repositoryFile(t, planningTemplatePath)
	parsed, err := definition.Parse(planningTemplatePath, content)
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	if parsed.Name() != "planning" {
		t.Errorf("Workflow name = %q, want planning, bound by omnigrex:workflow:planning", parsed.Name())
	}
	if err := validateDocument(t, generatedSchema(t), string(content)); err != nil {
		t.Errorf("the published schema of omnigrex workflow-schema rejects the template: %v", err)
	}
}

func TestPlanningTemplateIsOnePlanningStageWhosePlanCreatesTheNewIssue(t *testing.T) {
	parsed, err := definition.Parse(planningTemplatePath, repositoryFile(t, planningTemplatePath))
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	if names := parsed.StageNames(); !slices.Equal(names, []string{"planning"}) {
		t.Fatalf("Stages = %q, want the one Stage planning", names)
	}
	stage, _ := parsed.Stage("planning")
	if stage.Kind() != "agent" || stage.Profile() != "planner" {
		t.Errorf("Stage planning kind %q, profile %q; want agent, planner", stage.Kind(), stage.Profile())
	}
	if started, ok := parsed.Activated("workflow.started"); !ok || started.Name() != "planning" {
		t.Errorf("the Stage that workflow.started activates = %q (%t), want planning: the binding starts planning", started.Name(), ok)
	}
	const profilePath = ".omnigrex/team/planner.md"
	profile, err := agentprofile.Parse(profilePath, repositoryFile(t, profilePath), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatalf("this repository's Agent Profile %s: %v", profilePath, err)
	}
	if string(profile.Name()) != "planner" || profile.Role() != role.Planner {
		t.Errorf("Agent Profile %s is %s with Role %s, want planner with Role %s", profilePath, profile.Name(), profile.Role(), role.Planner)
	}

	var planned *definition.Outcome
	for _, outcome := range stage.Outcomes() {
		if outcome.Name == "planned" {
			planned = &outcome
		}
	}
	if planned == nil || planned.Kind != "plan_published" || !planned.EndsAttempt {
		t.Fatalf("outcome planned = %+v, want an outcome planned of kind plan_published that ends the Attempt", planned)
	}
	creates := slices.ContainsFunc(stage.OutcomeActions("planned"), func(action definition.Action) bool {
		return action.Kind == "github_issue_create" && action.IncludeAgentOutput
	})
	if !creates {
		t.Errorf("the actions of planned = %+v, want a github_issue_create that includes the agent output", stage.OutcomeActions("planned"))
	}
}
