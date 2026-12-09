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
// log nor a webhook, and the effective rules of every branch are empty, as
// for a repository without rulesets.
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
			"url": url + "/required_status_checks", "strict": false,
			"contexts": contexts, "contexts_url": url + "/required_status_checks/contexts", "checks": checks,
		}
	}
	return ok(payload)
}
