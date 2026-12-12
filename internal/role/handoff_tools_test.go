package role_test

// Phase-two V2 (carry-over 4 of the V1 PostgreSQL part): under the
// configurable coordinator a Stage ends only through complete_stage, and the
// next Stage is activated only by an omnigrex_event action of the declared
// outcome (Q4, Q5). Nothing consumes a request_review handoff or serves a
// get_handoff record, so the built-in Role Policy grants neither tool: a
// granted tool without a consumer would tell the agent that it hands off to
// the next Stage while nothing does. The Reviewer keeps submit_review, its
// native review, under Reviewer credential authority, which the
// review_approved evidence contract requires (Q5).

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

func TestBuiltinRolePolicyGrantsNoHandoffToolsWithoutAConsumer(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	for _, id := range catalog.Roles() {
		policy, _ := catalog.Lookup(id)
		for _, tool := range []string{"request_review", "get_handoff"} {
			if slices.Contains(policy.MCPTools, tool) {
				t.Errorf("the built-in Role Policy grants Role %s %s, which nothing consumes under the configurable coordinator", id, tool)
			}
		}
		if !slices.Contains(policy.MCPTools, "complete_stage") {
			t.Errorf("the built-in Role Policy does not grant Role %s complete_stage, the way its Stage ends", id)
		}
	}
	reviewer, _ := catalog.Lookup(role.Reviewer)
	if authority, granted := reviewer.CredentialAuthorityForTool("submit_review"); !granted || authority != role.ReviewerAuthority {
		t.Errorf("the Reviewer's submit_review = %q, %t, want it granted under Reviewer authority", authority, granted)
	}
}
