package fakegithub

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// openPull returns the open Pull Request number. Callers hold the
// mutex.
func (server *Server) openPull(number int) (*item, error) {
	target := server.items[number]
	if target == nil || target.pull == nil {
		return nil, fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	if target.state != "open" {
		return nil, fmt.Errorf("fakegithub: Pull Request #%d is not open", number)
	}
	return target, nil
}

// ClosePullRequest closes the open Pull Request number as user without
// merging it.
func (server *Server) ClosePullRequest(user User, number int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target, err := server.openPull(number)
	if err != nil {
		return err
	}
	server.setState(actor, target, "closed")
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/pulls/%d", number)), map[string]string{"state": "closed"})
	return nil
}

// ReopenPullRequest reopens the Pull Request number as user, which was
// closed without being merged.
func (server *Server) ReopenPullRequest(user User, number int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	if target.state != "closed" || target.pull.merged {
		return fmt.Errorf("fakegithub: Pull Request #%d is not closed without being merged", number)
	}
	server.setState(actor, target, "open")
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/pulls/%d", number)), map[string]string{"state": "open"})
	return nil
}

// MergePullRequest squash-merges the open Pull Request number as user: its
// base branch advances to one commit with the files of its head, and the
// Pull Request is closed as merged.
func (server *Server) MergePullRequest(user User, number int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target, err := server.openPull(number)
	if err != nil {
		return err
	}
	merged := server.recordCommit(server.branches[target.pull.baseRef], server.commits[target.pull.headSHA].files)
	server.logMutation(actor, http.MethodPut, server.repositoryPath(fmt.Sprintf("/pulls/%d/merge", number)), map[string]string{"sha": target.pull.headSHA})
	server.advanceBranch(actor, target.pull.baseRef, merged)
	target.pull.merged, target.pull.mergedAt = true, server.now()
	server.setState(actor, target, "closed")
	return nil
}

// RetargetPullRequest changes the base branch of the open Pull Request
// number to the existing branch base as user.
func (server *Server) RetargetPullRequest(user User, number int, base string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target, err := server.openPull(number)
	if err != nil {
		return err
	}
	head, found := server.branches[base]
	if !found || base == target.pull.baseRef || base == target.pull.headRef {
		return fmt.Errorf("fakegithub: cannot retarget Pull Request #%d onto %q", number, base)
	}
	previous := target.pull.baseRef
	target.pull.baseRef, target.pull.baseSHA = base, head
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/pulls/%d", number)), map[string]string{"base": base})
	server.emit("pull_request", "edited", actor, map[string]any{
		"number": target.number, "changes": map[string]any{"base": map[string]any{"ref": map[string]any{"from": previous}}},
		"pull_request": server.pullRequestPayload(target),
	})
	return nil
}

// RenameBranch renames the branch from to to as user, as GitHub's branch
// rename does: every Pull Request from or onto it follows the new name. The
// default branch is not renamed.
func (server *Server) RenameBranch(user User, from, to string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	head, found := server.branches[from]
	if !found || from == server.defaultBranch || !validBranch(to) {
		return fmt.Errorf("fakegithub: cannot rename branch %q to %q", from, to)
	}
	if _, taken := server.branches[to]; taken {
		return fmt.Errorf("fakegithub: branch %q exists", to)
	}
	delete(server.branches, from)
	server.branches[to] = head
	if rules, found := server.rules[from]; found {
		delete(server.rules, from)
		server.rules[to] = rules
	}
	if required, protected := server.protections[from]; protected {
		delete(server.protections, from)
		server.protections[to] = required
	}
	for _, pull := range server.items {
		if pull.pull == nil {
			continue
		}
		if pull.pull.headRef == from {
			pull.pull.headRef = to
		}
		if pull.pull.baseRef == from {
			pull.pull.baseRef = to
		}
	}
	server.logMutation(actor, http.MethodPost, server.repositoryPath("/branches/"+from+"/rename"), map[string]string{"new_name": to})
	return nil
}

// TestMergeSHA returns the test merge commit of the open Pull Request
// number, onto the current tip of its base branch, which GitHub reports as
// its merge_commit_sha.
func (server *Server) TestMergeSHA(number int) (string, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	target, err := server.openPull(number)
	if err != nil {
		return "", err
	}
	return server.testMerge(server.branches[target.pull.baseRef], target.pull.headSHA), nil
}

// commitStatus is one commit status. GitHub keeps every status it was sent;
// the newest of a context is its current state.
type commitStatus struct {
	id                   int64
	sha, context         string
	state, targetURL     string
	createdAt, updatedAt time.Time
}

// SetCommitStatus reports a commit status of context on commit sha, a
// commit or a test merge commit, as the CI bot, with an optional link. A
// commit status reports no App. It emits no webhook.
func (server *Server) SetCommitStatus(sha, context, state, targetURL string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if server.resolveRef(sha) != sha {
		return fmt.Errorf("fakegithub: unknown commit %q", sha)
	}
	if strings.TrimSpace(context) == "" {
		return errors.New("fakegithub: status context is required")
	}
	switch state {
	case "pending", "success", "failure", "error":
	default:
		return fmt.Errorf("fakegithub: invalid status state %q", state)
	}
	now := server.now()
	server.statuses = append(server.statuses, &commitStatus{
		id: server.newID(checkRunIDs), sha: sha, context: context, state: state, targetURL: targetURL, createdAt: now, updatedAt: now,
	})
	server.logMutation(server.accounts[ciLogin], http.MethodPost, server.repositoryPath("/statuses/"+sha), map[string]string{
		"context": context, "state": state,
	})
	return nil
}

// listStatuses answers the commit statuses of ref, newest first.
func (server *Server) listStatuses(ref string) (int, any, *apiError) {
	sha := server.resolveRef(ref)
	if sha == "" {
		return 0, nil, failure(http.StatusNotFound, "No commit found for SHA: %s", ref)
	}
	statuses := []any{}
	for index := len(server.statuses) - 1; index >= 0; index-- {
		status := server.statuses[index]
		if status.sha != sha {
			continue
		}
		payload := map[string]any{
			"id": status.id, "node_id": fmt.Sprintf("SC_%d", status.id), "context": status.context, "state": status.state,
			"url": server.apiURL("/statuses/" + sha), "creator": accountPayload(server.accounts[ciLogin]),
			"created_at": status.createdAt, "updated_at": status.updatedAt,
		}
		if status.targetURL != "" {
			payload["target_url"] = status.targetURL
		}
		statuses = append(statuses, payload)
	}
	return ok(statuses)
}
