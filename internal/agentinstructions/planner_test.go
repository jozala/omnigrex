package agentinstructions_test

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
)

func TestPlannerDiscoveryComesFromCurrentDeploymentWithoutRepositorySkill(t *testing.T) {
	operator, err := agentinstructions.Load("", role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	policies, err := role.NewBuiltinPolicyCatalog([]role.ID{role.Planner})
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := policies.Lookup(role.Planner)
	// Composition is invoked on every launch, including retained Session continuation.
	for _, purpose := range []string{"INITIAL_PLANNING", "REACTIVATION", "RETRY"} {
		stage := agentinstructions.Stage{ID: "planning", Role: policy.Role, Instructions: "Plan only."}
		current := operator.Compose(policy, stage, "Repository preferences only.")
		for _, want := range []string{"Omnigrex discovery procedure v2", "top-level consequential questions in a round", `Word each question so "yes" accepts your recommended answer.`, "prerequisites", "Investigate repository facts", "unresolved", "confirmed human decisions", "no sub-agents"} {
			if !strings.Contains(current, want) {
				t.Errorf("%s instructions missing %q", purpose, want)
			}
		}
		// The legacy plan publication, plan confirmation, and planning
		// completion need planning tools that this deployment does not
		// have; M6 publishes a plan as the output of plan_published
		// (m6_planner_guidance_test.go).
		for _, removed := range []string{"at most five", "checkpoint", "requirements brief", "technical plan", "/omnigrex implement", "planning-ready"} {
			if strings.Contains(current, removed) {
				t.Errorf("%s instructions still describe the removed planning publication: %q", purpose, removed)
			}
		}
		if strings.Contains(current, "Load `grilling`") {
			t.Fatal("core procedure requires repository skill installation")
		}
	}
	developer, _ := role.BuiltinPolicyCatalog().Lookup(role.Developer)
	current := operator.Compose(developer, agentinstructions.Stage{ID: "implementation"}, "")
	if strings.Contains(current, "Omnigrex discovery procedure v2") {
		t.Fatal("Planner discovery leaked into Developer instructions")
	}
}
