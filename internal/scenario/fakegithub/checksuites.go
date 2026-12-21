package fakegithub

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// checkSuite is the GitHub Actions check suite of one workflow run on a
// commit. GitHub reports no workflow name on a check suite; the fake keys
// its suites by it only so a scenario can move each one.
type checkSuite struct {
	id                   int64
	headSHA, workflow    string
	status, conclusion   string
	createdAt, updatedAt time.Time
}

// SetCheckSuite creates or updates the GitHub Actions check suite of the
// run of workflow on commit headSHA, as the CI bot. Like GitHub's, a suite
// stays queued or in_progress until every job of its run has finished,
// also the jobs that wait on others through needs: and so have no check run
// yet; its conclusion is set exactly when status is completed. The check
// runs of its jobs are set apart (SetCheckRun). It emits no webhook.
func (server *Server) SetCheckSuite(headSHA, workflow, status, conclusion string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if _, merge := server.merges[headSHA]; server.commits[headSHA] == nil && !merge {
		return fmt.Errorf("fakegithub: unknown commit %q", headSHA)
	}
	if strings.TrimSpace(workflow) == "" {
		return errors.New("fakegithub: check suite workflow is required")
	}
	switch status {
	case "queued", "in_progress":
		if conclusion != "" {
			return errors.New("fakegithub: only a completed check suite has a conclusion")
		}
	case "completed":
		switch conclusion {
		case "success", "failure", "neutral", "cancelled", "skipped", "timed_out", "action_required", "startup_failure", "stale":
		default:
			return fmt.Errorf("fakegithub: invalid check suite conclusion %q", conclusion)
		}
	default:
		return fmt.Errorf("fakegithub: invalid check suite status %q", status)
	}
	var suite *checkSuite
	for _, existing := range server.checkSuites {
		if existing.headSHA == headSHA && existing.workflow == workflow {
			suite = existing
		}
	}
	method := http.MethodPatch
	if suite == nil {
		suite = &checkSuite{id: server.newID(checkSuiteIDs), headSHA: headSHA, workflow: workflow, createdAt: server.now()}
		server.checkSuites = append(server.checkSuites, suite)
		method = http.MethodPost
	}
	suite.status, suite.conclusion, suite.updatedAt = status, conclusion, server.now()
	server.logMutation(server.accounts[ciLogin], method, server.repositoryPath("/check-suites"), map[string]string{
		"head_sha": headSHA, "status": status, "conclusion": conclusion,
	})
	return nil
}

// listCheckSuites answers the check suites of ref in creation order.
func (server *Server) listCheckSuites(ref string) (int, any, *apiError) {
	sha := server.resolveRef(ref)
	if sha == "" {
		return 0, nil, failure(http.StatusNotFound, "No commit found for SHA: %s", ref)
	}
	suites := []any{}
	for _, suite := range server.checkSuites {
		if suite.headSHA != sha {
			continue
		}
		payload := map[string]any{
			"id": suite.id, "node_id": fmt.Sprintf("CS_%d", suite.id), "head_branch": nil, "head_sha": suite.headSHA,
			"status": suite.status, "conclusion": nil, "created_at": suite.createdAt, "updated_at": suite.updatedAt,
			"app":            map[string]any{"id": ActionsAppID, "slug": "github-actions", "name": "GitHub Actions"},
			"check_runs_url": server.apiURL(fmt.Sprintf("/check-suites/%d/check-runs", suite.id)),
		}
		if server.branches[server.defaultBranch] == sha {
			payload["head_branch"] = server.defaultBranch
		}
		if suite.status == "completed" {
			payload["conclusion"] = suite.conclusion
		}
		suites = append(suites, payload)
	}
	return ok(map[string]any{"total_count": len(suites), "check_suites": suites})
}
