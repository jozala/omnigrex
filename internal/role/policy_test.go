package role_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestPolicyCatalogValidatesExactWorkflowRoleSet(t *testing.T) {
	developer := testPolicy(role.Developer)
	reviewer := testPolicy(role.Reviewer)
	tests := []struct {
		name       string
		referenced []role.ID
		policies   []role.Policy
	}{
		{name: "missing referenced policy", referenced: []role.ID{role.Developer, role.Reviewer}, policies: []role.Policy{developer}},
		{name: "unreferenced policy", referenced: []role.ID{role.Developer}, policies: []role.Policy{developer, reviewer}},
		{name: "duplicate policy", referenced: []role.ID{role.Developer}, policies: []role.Policy{developer, developer}},
		{name: "duplicate reference", referenced: []role.ID{role.Developer, role.Developer}, policies: []role.Policy{developer}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := role.NewPolicyCatalog(test.referenced, test.policies); !errors.Is(err, role.ErrInvalidPolicyCatalog) {
				t.Fatalf("NewPolicyCatalog() error = %v, want ErrInvalidPolicyCatalog", err)
			}
		})
	}
}

func TestPolicyCatalogRejectsInvalidPolicyDetails(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*role.Policy)
	}{
		{name: "invalid Role", mutate: func(policy *role.Policy) { policy.Role = "developer" }},
		{name: "no tools", mutate: func(policy *role.Policy) { policy.MCPTools = nil }},
		{name: "duplicate tool", mutate: func(policy *role.Policy) { policy.MCPTools = []string{"get_work_item", "get_work_item"} }},
		{name: "unknown authority", mutate: func(policy *role.Policy) { policy.RepositoryCredentialAuthority = "DEVELOPER" }},
		{name: "Reviewer repository authority", mutate: func(policy *role.Policy) { policy.RepositoryCredentialAuthority = role.ReviewerAuthority }},
		{name: "override for ungranted tool", mutate: func(policy *role.Policy) {
			policy.ToolCredentialAuthorities = map[string]role.CredentialAuthority{"submit_review": role.ReviewerAuthority}
		}},
		{name: "Reviewer authority for another tool", mutate: func(policy *role.Policy) {
			policy.ToolCredentialAuthorities = map[string]role.CredentialAuthority{"get_work_item": role.ReviewerAuthority}
		}},
		{name: "submit review without Reviewer authority", mutate: func(policy *role.Policy) {
			policy.MCPTools = append(policy.MCPTools, "submit_review")
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := testPolicy(role.Developer)
			test.mutate(&policy)
			if _, err := role.NewPolicyCatalog([]role.ID{role.Developer}, []role.Policy{policy}); !errors.Is(err, role.ErrInvalidPolicyCatalog) {
				t.Fatalf("NewPolicyCatalog() error = %v, want ErrInvalidPolicyCatalog", err)
			}
		})
	}
}

func TestPolicyCatalogDefensiveCopiesMutableValues(t *testing.T) {
	policy := testPolicy(role.Developer)
	policy.MCPTools = append(policy.MCPTools, "submit_review")
	policy.ToolCredentialAuthorities = map[string]role.CredentialAuthority{"submit_review": role.ReviewerAuthority}
	catalog, err := role.NewPolicyCatalog([]role.ID{role.Developer}, []role.Policy{policy})
	if err != nil {
		t.Fatal(err)
	}

	policy.MCPTools[0] = "mutated"
	policy.ToolCredentialAuthorities["submit_review"] = role.OrchestratorAuthority
	first, ok := catalog.Lookup(role.Developer)
	if !ok {
		t.Fatal("Lookup() did not find Developer")
	}
	first.MCPTools[0] = "also_mutated"
	first.ToolCredentialAuthorities["submit_review"] = role.OrchestratorAuthority
	roles := catalog.Roles()
	roles[0] = role.Reviewer

	got, ok := catalog.Lookup(role.Developer)
	if !ok || !reflect.DeepEqual(got.MCPTools, []string{"get_work_item", "submit_review"}) || got.ToolCredentialAuthorities["submit_review"] != role.ReviewerAuthority ||
		!reflect.DeepEqual(catalog.Roles(), []role.ID{role.Developer}) {
		t.Fatalf("catalog was mutated: %#v, Roles %v", got, catalog.Roles())
	}
}

func TestBuiltinPolicySeparatesRoleFromCredentialAuthority(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	reviewer, ok := catalog.Lookup(role.Reviewer)
	if !ok {
		t.Fatal("Reviewer policy is missing")
	}
	for _, tool := range []string{"get_work_item", "comment_on_pull_request"} {
		if authority, granted := reviewer.CredentialAuthorityForTool(tool); !granted || authority != role.OrchestratorAuthority {
			t.Errorf("Reviewer %s authority = (%q, %t), want Orchestrator", tool, authority, granted)
		}
	}
	if authority, granted := reviewer.CredentialAuthorityForTool("submit_review"); !granted || authority != role.ReviewerAuthority {
		t.Errorf("Reviewer submit_review authority = (%q, %t), want Reviewer", authority, granted)
	}
	if _, granted := reviewer.CredentialAuthorityForTool("publish_changes"); granted {
		t.Fatal("Reviewer unexpectedly granted publish_changes")
	}
}

func TestBuiltinPolicyCatalogSupportsReferencedSubset(t *testing.T) {
	catalog, err := role.NewBuiltinPolicyCatalog([]role.ID{role.Developer})
	if err != nil {
		t.Fatalf("NewBuiltinPolicyCatalog() error = %v", err)
	}
	if !reflect.DeepEqual(catalog.Roles(), []role.ID{role.Developer}) || catalog.Contains(role.Reviewer) {
		t.Fatalf("subset catalog Roles = %v", catalog.Roles())
	}
}

func testPolicy(id role.ID) role.Policy {
	return role.Policy{
		Role:                          id,
		MCPTools:                      []string{"get_work_item"},
		RepositoryCredentialAuthority: role.OrchestratorAuthority,
	}
}

// Phase-two V1 PostgreSQL part: the built-in Role Policy is the current Role
// Policy of the configurable coordinator. Every Role may declare its Stage
// outcome through complete_stage (Q5); which outcome kinds a Role may
// declare is the coordinator's check (Q18). V6 returns the clarification
// tools to the Developer and the Reviewer (clarification_tools_test.go),
// under the Orchestrator authority without an override, and M6-Q7 grants
// them to the Planner too, and M7-Q19 to the Dispatcher, so every built-in
// Role has them.
func TestBuiltinPolicyGrantsCompleteStageAndClarificationOnlyToClarifyingRoles(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	tools := []string{"request_clarification", "resolve_clarification", "assess_human_input", "get_collaboration_record"}
	for _, id := range catalog.Roles() {
		policy, _ := catalog.Lookup(id)
		if authority, granted := policy.CredentialAuthorityForTool("complete_stage"); !granted || authority != role.OrchestratorAuthority {
			t.Errorf("%s complete_stage = (%q, %t), want granted with the Orchestrator authority", id, authority, granted)
		}
		clarifying := id == role.Developer || id == role.Reviewer || id == role.Planner || id == role.Dispatcher
		for _, tool := range tools {
			authority, granted := policy.CredentialAuthorityForTool(tool)
			if granted != clarifying || (granted && authority != role.OrchestratorAuthority) {
				t.Errorf("%s %s = (%q, %t), want granted with the Orchestrator authority exactly to the Developer, the Reviewer, the Planner, and the Dispatcher", id, tool, authority, granted)
			}
			if _, overridden := policy.ToolCredentialAuthorities[tool]; overridden {
				t.Errorf("%s has a credential authority override for %s", id, tool)
			}
		}
	}
}
