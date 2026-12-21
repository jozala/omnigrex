package role

import (
	"errors"
	"fmt"
	"strings"
)

var ErrInvalidPolicyCatalog = errors.New("invalid Role Policy Catalog")

// CredentialAuthority identifies the repository identity used for an operation.
// It is deliberately independent from the Role performing that operation.
type CredentialAuthority string

const (
	OrchestratorAuthority CredentialAuthority = "ORCHESTRATOR"
	ReviewerAuthority     CredentialAuthority = "REVIEWER"
)

// Policy owns capability and isolation decisions for one canonical Role.
type Policy struct {
	Role                          ID
	MCPTools                      []string
	RequiresChangeProposal        bool
	RepositoryCredentialAuthority CredentialAuthority
	ToolCredentialAuthorities     map[string]CredentialAuthority
	AllowFileEdits                bool
	DiscardWorkspace              bool
	AllowHumanSessionControl      bool
}

// PolicyCatalog is an immutable set of policies whose keys exactly match a Workflow Definition's referenced Roles.
type PolicyCatalog struct {
	ordered []ID
	byRole  map[ID]Policy
}

// NewPolicyCatalog validates and defensively copies policies for exactly the referenced Roles.
func NewPolicyCatalog(referenced []ID, policies []Policy) (PolicyCatalog, error) {
	if len(referenced) == 0 || len(policies) == 0 {
		return PolicyCatalog{}, fmt.Errorf("%w: no referenced Roles or policies", ErrInvalidPolicyCatalog)
	}
	references := make(map[ID]struct{}, len(referenced))
	ordered := make([]ID, 0, len(referenced))
	for _, id := range referenced {
		if !ValidID(id) {
			return PolicyCatalog{}, fmt.Errorf("%w: invalid referenced Role %q", ErrInvalidPolicyCatalog, id)
		}
		if _, duplicate := references[id]; duplicate {
			return PolicyCatalog{}, fmt.Errorf("%w: duplicate referenced Role %q", ErrInvalidPolicyCatalog, id)
		}
		references[id] = struct{}{}
		ordered = append(ordered, id)
	}

	catalog := PolicyCatalog{ordered: ordered, byRole: make(map[ID]Policy, len(policies))}
	for _, policy := range policies {
		if _, referenced := references[policy.Role]; !referenced {
			return PolicyCatalog{}, fmt.Errorf("%w: policy for unreferenced Role %q", ErrInvalidPolicyCatalog, policy.Role)
		}
		if _, duplicate := catalog.byRole[policy.Role]; duplicate {
			return PolicyCatalog{}, fmt.Errorf("%w: duplicate policy for Role %q", ErrInvalidPolicyCatalog, policy.Role)
		}
		if err := validatePolicy(policy); err != nil {
			return PolicyCatalog{}, fmt.Errorf("%w: Role %q: %v", ErrInvalidPolicyCatalog, policy.Role, err)
		}
		catalog.byRole[policy.Role] = clonePolicy(policy)
	}
	for _, id := range ordered {
		if _, ok := catalog.byRole[id]; !ok {
			return PolicyCatalog{}, fmt.Errorf("%w: missing policy for referenced Role %q", ErrInvalidPolicyCatalog, id)
		}
	}
	return catalog, nil
}

// BuiltinPolicyCatalog returns the startup policy for the built-in Workflow Definition.
func BuiltinPolicyCatalog() PolicyCatalog {
	catalog, err := NewBuiltinPolicyCatalog([]ID{Planner, Developer, Reviewer, Dispatcher})
	if err != nil {
		panic(err)
	}
	return catalog
}

// NewBuiltinPolicyCatalog validates the built-in policies against the Roles referenced by a Workflow Definition.
func NewBuiltinPolicyCatalog(referenced []ID) (PolicyCatalog, error) {
	// Every Role reads its Work Item's plans and the Pinned plans it was
	// started under through get_plan (M7-Q34).
	builtin := map[ID]Policy{
		Planner: {
			Role: Planner,
			MCPTools: []string{
				"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads", "get_check_runs",
				"get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs", "search_ci_job_logs",
				"refresh_default_branch", "comment_on_issue", "complete_stage",
				"request_clarification", "get_collaboration_record", "assess_human_input", "resolve_clarification",
				"get_plan",
			},
			RepositoryCredentialAuthority: OrchestratorAuthority,
			AllowFileEdits:                true, DiscardWorkspace: true, AllowHumanSessionControl: true,
		},
		Developer: {
			Role: Developer,
			MCPTools: []string{
				"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads", "get_check_runs",
				"get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs", "search_ci_job_logs",
				"refresh_default_branch", "publish_changes", "open_pr", "comment_on_issue", "comment_on_pull_request", "complete_stage",
				"request_clarification", "get_collaboration_record", "assess_human_input", "resolve_clarification",
				"get_plan",
			},
			RepositoryCredentialAuthority: OrchestratorAuthority,
			AllowFileEdits:                true,
			AllowHumanSessionControl:      true,
		},
		Reviewer: {
			Role: Reviewer,
			MCPTools: []string{
				"get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads", "get_check_runs",
				"get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs", "search_ci_job_logs",
				"refresh_default_branch", "submit_review", "comment_on_issue", "comment_on_pull_request", "complete_stage",
				"request_clarification", "get_collaboration_record", "assess_human_input", "resolve_clarification",
				"get_plan",
			},
			RequiresChangeProposal: true, RepositoryCredentialAuthority: OrchestratorAuthority,
			ToolCredentialAuthorities: map[string]CredentialAuthority{"submit_review": ReviewerAuthority},
			DiscardWorkspace:          true, AllowHumanSessionControl: true,
		},
		// The Dispatcher starts Work Items, reads the state of those it
		// started, and reads and comments on its own Issue (M7-Q19, Q28);
		// it alone holds create_work_item (M7-Q11), writes no repository
		// content, and has no tool that resumes, answers for, or closes
		// another Work Item (M7-Q4).
		Dispatcher: {
			Role: Dispatcher,
			MCPTools: []string{
				"get_issue", "list_issue_comments", "comment_on_issue", "create_work_item", "list_work_items", "complete_stage",
				"request_clarification", "get_collaboration_record", "assess_human_input", "resolve_clarification",
				"get_plan",
			},
			RepositoryCredentialAuthority: OrchestratorAuthority,
			DiscardWorkspace:              true, AllowHumanSessionControl: true,
		},
	}
	policies := make([]Policy, 0, len(referenced))
	for _, id := range referenced {
		policy, ok := builtin[id]
		if !ok {
			return PolicyCatalog{}, fmt.Errorf("%w: no built-in policy for Role %q", ErrInvalidPolicyCatalog, id)
		}
		policies = append(policies, policy)
	}
	return NewPolicyCatalog(referenced, policies)
}

// Lookup returns a defensive copy of one Role policy.
func (catalog PolicyCatalog) Lookup(id ID) (Policy, bool) {
	policy, ok := catalog.byRole[id]
	if !ok {
		return Policy{}, false
	}
	return clonePolicy(policy), true
}

// Contains reports whether the catalog has a policy for the Role.
func (catalog PolicyCatalog) Contains(id ID) bool {
	_, ok := catalog.byRole[id]
	return ok
}

// Roles returns policy keys in Workflow Definition reference order.
func (catalog PolicyCatalog) Roles() []ID {
	return append([]ID(nil), catalog.ordered...)
}

// CredentialAuthorityForTool returns the exact repository identity for a granted tool.
func (policy Policy) CredentialAuthorityForTool(tool string) (CredentialAuthority, bool) {
	if !containsString(policy.MCPTools, tool) {
		return "", false
	}
	if authority, overridden := policy.ToolCredentialAuthorities[tool]; overridden {
		return authority, true
	}
	return policy.RepositoryCredentialAuthority, true
}

func validatePolicy(policy Policy) error {
	if !ValidID(policy.Role) {
		return errors.New("invalid Role")
	}
	if len(policy.MCPTools) == 0 || policy.RepositoryCredentialAuthority != OrchestratorAuthority {
		return errors.New("missing capabilities or credential authority")
	}
	seen := make(map[string]struct{}, len(policy.MCPTools))
	for _, tool := range policy.MCPTools {
		if !validToolName(tool) {
			return fmt.Errorf("invalid MCP tool %q", tool)
		}
		if _, duplicate := seen[tool]; duplicate {
			return fmt.Errorf("duplicate MCP tool %q", tool)
		}
		seen[tool] = struct{}{}
		if tool == "submit_review" && policy.ToolCredentialAuthorities[tool] != ReviewerAuthority {
			return errors.New("submit_review must use Reviewer credential authority")
		}
	}
	for tool, authority := range policy.ToolCredentialAuthorities {
		if _, granted := seen[tool]; !granted || !validCredentialAuthority(authority) ||
			authority == ReviewerAuthority && tool != "submit_review" {
			return fmt.Errorf("invalid credential authority override for %q", tool)
		}
	}
	return nil
}

func clonePolicy(policy Policy) Policy {
	policy.MCPTools = append([]string(nil), policy.MCPTools...)
	authorities := policy.ToolCredentialAuthorities
	policy.ToolCredentialAuthorities = make(map[string]CredentialAuthority, len(policy.ToolCredentialAuthorities))
	for tool, authority := range authorities {
		policy.ToolCredentialAuthorities[tool] = authority
	}
	return policy
}

func validCredentialAuthority(authority CredentialAuthority) bool {
	return authority == OrchestratorAuthority || authority == ReviewerAuthority
}

func validToolName(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if !((character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || character == '_') {
			return false
		}
	}
	return true
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
