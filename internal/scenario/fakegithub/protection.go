package fakegithub

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// RequiredCheck is one required status check of a protected branch: the
// check run or commit status context that must succeed, and the App that
// must produce it, or zero for any producer.
type RequiredCheck struct {
	Context string
	AppID   int64
}

// ProtectBranch makes branch a protected branch whose classic protection
// requires exactly the required status checks, replacing any earlier ones.
// No checks protects the branch without required status checks. Branch
// protection is repository configuration: it is neither a mutation of the
// log nor a webhook. The effective ruleset rules of a branch are empty
// unless SetBranchRules sets them.
func (server *Server) ProtectBranch(branch string, required ...RequiredCheck) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if _, found := server.branches[branch]; !found {
		return fmt.Errorf("fakegithub: no branch %q", branch)
	}
	seen := map[string]bool{}
	for _, check := range required {
		if strings.TrimSpace(check.Context) == "" || check.AppID < 0 {
			return fmt.Errorf("fakegithub: invalid required check %+v", check)
		}
		if seen[check.Context] {
			return errors.New("fakegithub: duplicate required check " + check.Context)
		}
		seen[check.Context] = true
	}
	server.protections[branch] = append([]RequiredCheck{}, required...)
	return nil
}

// branchProtection answers GET /branches/{branch}/protection the way GitHub
// does: GitHub's "Branch not protected" for a branch without classic
// protection, and otherwise the required status checks in both their
// contexts and checks forms, explicitly null when there are none.
func (server *Server) branchProtection(branch string) (int, any, *apiError) {
	if _, found := server.branches[branch]; !found {
		return 0, nil, failure(http.StatusNotFound, "Branch not found")
	}
	required, protected := server.protections[branch]
	if !protected {
		return 0, nil, failure(http.StatusNotFound, "Branch not protected")
	}
	url := server.apiURL("/branches/" + branch + "/protection")
	payload := map[string]any{"url": url, "required_status_checks": nil}
	if len(required) > 0 {
		contexts := make([]string, 0, len(required))
		checks := make([]any, 0, len(required))
		for _, check := range required {
			contexts = append(contexts, check.Context)
			var app any
			if check.AppID > 0 {
				app = check.AppID
			}
			checks = append(checks, map[string]any{"context": check.Context, "app_id": app})
		}
		payload["required_status_checks"] = map[string]any{
			"url": url + "/required_status_checks", "strict": server.upToDate[branch],
			"contexts": contexts, "contexts_url": url + "/required_status_checks/contexts", "checks": checks,
		}
	}
	return ok(payload)
}

// RulesetRule is one effective rule of a repository ruleset on a branch:
// its type, such as required_status_checks or workflows, the ruleset's ID,
// and, for required_status_checks, the checks it requires, whose AppID is
// the rule's integration ID.
type RulesetRule struct {
	Type      string
	RulesetID int64
	Required  []RequiredCheck
}

// SetBranchRules sets the effective ruleset rules of branch, replacing any
// earlier ones; no rules clears them. Like branch protection, rulesets are
// repository configuration: neither a mutation of the log nor a webhook.
func (server *Server) SetBranchRules(branch string, rules ...RulesetRule) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if _, found := server.branches[branch]; !found {
		return fmt.Errorf("fakegithub: no branch %q", branch)
	}
	for _, rule := range rules {
		if strings.TrimSpace(rule.Type) == "" || rule.RulesetID <= 0 || rule.Type != "required_status_checks" && len(rule.Required) > 0 {
			return fmt.Errorf("fakegithub: invalid ruleset rule %+v", rule)
		}
	}
	if len(rules) == 0 {
		delete(server.rules, branch)
		return nil
	}
	server.rules[branch] = append([]RulesetRule{}, rules...)
	return nil
}

// branchRules answers GET /rules/branches/{branch} the way GitHub does: the
// effective rules of the branch, each of a ruleset of the repository.
func (server *Server) branchRules(branch string) []any {
	rules := []any{}
	for _, rule := range server.rules[branch] {
		payload := map[string]any{
			"type": rule.Type, "ruleset_id": rule.RulesetID,
			"ruleset_source_type": "Repository", "ruleset_source": server.owner + "/" + server.repository,
		}
		if rule.Type == "required_status_checks" {
			checks := make([]any, 0, len(rule.Required))
			for _, check := range rule.Required {
				required := map[string]any{"context": check.Context}
				if check.AppID > 0 {
					required["integration_id"] = check.AppID
				}
				checks = append(checks, required)
			}
			payload["parameters"] = map[string]any{"required_status_checks": checks, "strict_required_status_checks_policy": server.upToDate[branch]}
		}
		rules = append(rules, payload)
	}
	return rules
}

// ReportBlockedOverBehind makes a Pull Request whose head is behind a base
// that requires up-to-date branches read as blocked instead of behind, as
// GitHub reports when another requirement of the base, such as an approving
// review that a bypassing App does not need, is also unmet. A merge of it
// through the REST API is still refused as out of date.
func (server *Server) ReportBlockedOverBehind() {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.blockedOverBehind = true
}

// RequireUpToDateBranches makes the required status checks of branch, of
// its classic protection and of its required_status_checks ruleset rules,
// require head branches to be up to date with it before merging: GitHub's
// strict status checks. The branch must require status checks already.
// Like branch protection, it is repository configuration: neither a
// mutation of the log nor a webhook.
func (server *Server) RequireUpToDateBranches(branch string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	required := len(server.protections[branch]) > 0
	for _, rule := range server.rules[branch] {
		required = required || rule.Type == "required_status_checks"
	}
	if !required {
		return fmt.Errorf("fakegithub: branch %q requires no status checks", branch)
	}
	server.upToDate[branch] = true
	return nil
}
