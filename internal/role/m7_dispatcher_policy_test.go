package role_test

// M7 slice S1, dispatcher-starts-admitted-work-item (M7-Q11, Q18, Q19, M7
// plan section 3.1): the Dispatcher's catalog entry and the exact tool list
// of its Role Policy are no effect a scenario observes, so this unit test
// checks them; the scenario of the same name checks the grant through the
// MCP gateway (internal/scenario/configurabletarget/m7_s1_test.go). The
// policy holds only the tools that exist: S1 added create_work_item, S2
// list_work_items, and get_plan joins it in S6.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

// dispatcherRole is the Dispatcher's Role ID, written as text so this test
// compiles before the constant exists.
const dispatcherRole = role.ID("DISPATCHER")

func TestDispatcherRoleManagesWorkItems(t *testing.T) {
	metadata, found := role.BuiltinCatalog().Lookup(dispatcherRole)
	if !found {
		t.Fatal("the built-in Role catalog has no DISPATCHER")
	}
	// The plan quotes the description without the full stop that the
	// catalog's descriptions end with; either is accepted.
	if metadata.DisplayName != "Dispatcher" || strings.TrimSuffix(metadata.Description, ".") != "Manages Work Items on the human's behalf" {
		t.Errorf("DISPATCHER metadata = %+v, want the Dispatcher that manages Work Items on the human's behalf", metadata)
	}
}

func TestDispatcherRolePolicyStartsWorkItemsWithoutRepositoryWrites(t *testing.T) {
	policy, found := role.BuiltinPolicyCatalog().Lookup(dispatcherRole)
	if !found {
		t.Fatal("the built-in Role Policy has no DISPATCHER")
	}
	want := append([]string{"get_issue", "list_issue_comments", "comment_on_issue", "complete_stage", "create_work_item", "list_work_items"}, clarificationTools...)
	got := slices.Clone(policy.MCPTools)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the DISPATCHER Role Policy grants %q, want exactly %q (M7-Q19)", got, want)
	}
	for _, tool := range want {
		if authority, granted := policy.CredentialAuthorityForTool(tool); !granted || authority != role.OrchestratorAuthority {
			t.Errorf("the DISPATCHER Role Policy does not grant %s with the orchestrator authority", tool)
		}
	}
	if policy.AllowFileEdits || !policy.DiscardWorkspace || policy.RequiresChangeProposal {
		t.Errorf("DISPATCHER policy %+v, want no file edits, a discarded workspace, and no Change Proposal", policy)
	}
}

// Only the Dispatcher holds create_work_item in M7 (M7-Q11).
func TestOnlyTheDispatcherCreatesWorkItems(t *testing.T) {
	catalog := role.BuiltinPolicyCatalog()
	if policy, found := catalog.Lookup(dispatcherRole); !found || !slices.Contains(policy.MCPTools, "create_work_item") {
		t.Error("the DISPATCHER Role Policy does not grant create_work_item")
	}
	for _, id := range catalog.Roles() {
		if id == dispatcherRole {
			continue
		}
		if policy, _ := catalog.Lookup(id); slices.Contains(policy.MCPTools, "create_work_item") {
			t.Errorf("the %s Role Policy grants create_work_item, want only DISPATCHER", id)
		}
	}
}
