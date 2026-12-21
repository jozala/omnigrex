package role_test

// M7 slice S6, get-plan-returns-index-and-own-plan (M7-Q34, decision 0100,
// M7 plan section 3.8): get_plan is in every Role's policy. A scenario
// observes the grant only for the Roles it runs, so this unit test checks
// every Role of the built-in catalog; the scenario of the same name checks
// the tool through the MCP gateway
// (internal/scenario/configurabletarget/m7_s6_test.go).

import (
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestGetPlanReturnsIndexAndOwnPlan(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	if len(catalog.Roles()) == 0 {
		t.Fatal("the built-in Role Policy catalog has no Roles")
	}
	for _, id := range catalog.Roles() {
		policy, _ := catalog.Lookup(id)
		if _, granted := policy.CredentialAuthorityForTool("get_plan"); !granted {
			t.Errorf("the %s Role Policy does not grant get_plan, want it in every Role's policy (M7-Q34)", id)
		}
	}
}
