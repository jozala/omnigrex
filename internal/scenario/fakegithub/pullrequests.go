package fakegithub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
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

// headLag is a head that reads of a Pull Request still report after its
// head moved, for reads more of them.
type headLag struct {
	head  string
	reads int
}

// LagPullRequestHead makes the next reads reads of the open Pull Request
// number through the single Pull Request endpoint that come after its head
// moved still report its current head, as GitHub, which updates a Pull
// Request after a push asynchronously, may. Reads before the head moves
// report it as it is and use none of them.
func (server *Server) LagPullRequestHead(number, reads int) error {
	return server.lag(server.headLags, number, reads)
}

// LagPullRequestListHead makes the next reads lists of Pull Requests that
// hold the open Pull Request number and come after its head moved still
// report its current head, as LagPullRequestHead does for the single Pull
// Request endpoint.
func (server *Server) LagPullRequestListHead(number, reads int) error {
	return server.lag(server.listLags, number, reads)
}

func (server *Server) lag(lags map[int]*headLag, number, reads int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	target, err := server.openPull(number)
	if err != nil {
		return err
	}
	if reads <= 0 {
		return fmt.Errorf("fakegithub: a lag of %d reads", reads)
	}
	lags[target.number] = &headLag{head: target.pull.headSHA, reads: reads}
	return nil
}

// laggedHead is the head that a read of the Pull Request target reports:
// a stale head of lags while reads of it remain, which this read uses one
// of, or else its head. Callers hold the mutex.
func (server *Server) laggedHead(lags map[int]*headLag, target *item) string {
	lag := lags[target.number]
	if lag == nil || lag.head == target.pull.headSHA {
		return target.pull.headSHA
	}
	lag.reads--
	if lag.reads == 0 {
		delete(lags, target.number)
	}
	return lag.head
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
// Pull Request is closed as merged, with the Issues that its body references,
// as by a merge through the REST API.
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
	server.logMutation(actor, http.MethodPut, server.repositoryPath(fmt.Sprintf("/pulls/%d/merge", number)), map[string]string{"sha": target.pull.headSHA})
	server.merge(actor, target, !server.referencesStayOpen)
	return nil
}

// merge merges the open Pull Request target as actor: its base branch
// advances to one commit with the files of its head, whatever the merge
// method, since scenarios observe files, and the Pull Request is closed as
// merged. A merge into the default branch that closes references then
// closes, as actor, every open Issue that the Pull Request's body
// references with a closing keyword, such as "Closes #1", as GitHub does,
// each with its issues closed webhook. Callers hold the mutex.
func (server *Server) merge(actor *account, target *item, closesReferences bool) string {
	merged := server.recordCommit(server.branches[target.pull.baseRef], server.commits[target.pull.headSHA].files)
	server.advanceBranch(actor, target.pull.baseRef, merged, "pr_merge")
	target.pull.merged, target.pull.mergedAt = true, server.now()
	server.setState(actor, target, "closed")
	if closesReferences && target.pull.baseRef == server.defaultBranch {
		for _, match := range closingKeyword.FindAllStringSubmatch(target.body, -1) {
			number, _ := strconv.Atoi(match[1])
			if issue := server.items[number]; issue != nil && issue.pull == nil && issue.state == "open" {
				server.setState(actor, issue, "closed")
			}
		}
	}
	return merged
}

// KeepReferencedIssuesOpen makes a merge close no Issue that the Pull
// Request's body references, as GitHub closes none for a merge into a base
// other than the default branch, so a scenario can exercise what follows a
// merge whose Issue stays open.
func (server *Server) KeepReferencedIssuesOpen() {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.referencesStayOpen = true
}

// closingKeyword is a reference of a Pull Request body to an Issue of the
// same repository that the Pull Request closes when it merges into the
// default branch, as GitHub's closing keywords are.
var closingKeyword = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?\s+#([0-9]+)\b`)

// mergeability is a mergeable state that a scenario set on a Pull Request
// head.
type mergeability struct {
	head, state string
}

// SetMergeability sets the mergeable_state that GitHub reports for the
// current head of the open Pull Request number: unknown while GitHub
// computes it (mergeable null), dirty for a merge conflict (mergeable
// false), and clean, behind, blocked, unstable, or has_hooks for a
// mergeable head. Without one, an open Pull Request is clean. The state
// holds until the head moves, when GitHub computes it again, so a pushed
// resolution is clean. A merge through the REST API is refused while the
// state is dirty, and while it is behind on a base that requires
// up-to-date branches (RequireUpToDateBranches). Mergeability is GitHub's
// computation: neither a mutation of the log nor a webhook.
func (server *Server) SetMergeability(number int, state string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	target, err := server.openPull(number)
	if err != nil {
		return err
	}
	switch state {
	case "unknown", "dirty", "clean", "behind", "blocked", "unstable", "has_hooks":
	default:
		return fmt.Errorf("fakegithub: invalid mergeable state %q", state)
	}
	server.mergeability[number] = mergeability{head: target.pull.headSHA, state: state}
	return nil
}

// mergeableState is the mergeable_state of the open Pull Request target and
// its mergeable value, nil while GitHub computes it. Callers hold the mutex.
func (server *Server) mergeableState(target *item) (string, any) {
	state := "clean"
	if set, found := server.mergeability[target.number]; found && set.head == target.pull.headSHA {
		state = set.state
	}
	switch state {
	case "unknown":
		return state, nil
	case "dirty":
		return state, false
	}
	return state, true
}

// mergeAsApp answers PUT /pulls/{number}/merge the way GitHub does: the
// merge method is merge, squash, or rebase, merge by default; a sha that is
// not the head is refused with 409, and an unmergeable head, or one behind
// a base that requires up-to-date branches, with 405. A merge records the
// expected head sha it was given, empty without one, and the method.
func (server *Server) mergeAsApp(call *request, target *item) (int, any, *apiError) {
	var input struct {
		SHA           string `json:"sha"`
		MergeMethod   string `json:"merge_method"`
		CommitTitle   string `json:"commit_title"`
		CommitMessage string `json:"commit_message"`
	}
	decoder := json.NewDecoder(bytes.NewReader(call.body))
	decoder.DisallowUnknownFields()
	if len(call.body) != 0 && decoder.Decode(&input) != nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request")
	}
	if input.MergeMethod == "" {
		input.MergeMethod = "merge"
	}
	if input.MergeMethod != "merge" && input.MergeMethod != "squash" && input.MergeMethod != "rebase" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid merge_method %q", input.MergeMethod)
	}
	if target.state != "open" {
		return 0, nil, failure(http.StatusMethodNotAllowed, "Pull Request is not mergeable")
	}
	if input.SHA != "" && input.SHA != target.pull.headSHA {
		return 0, nil, failure(http.StatusConflict, "Head branch was modified. Review and try the merge again.")
	}
	switch state, _ := server.mergeableState(target); {
	case state == "dirty":
		return 0, nil, failure(http.StatusMethodNotAllowed, "Pull Request is not mergeable")
	case state == "behind" && server.upToDate[target.pull.baseRef]:
		return 0, nil, failure(http.StatusMethodNotAllowed, "Head branch is out of date. Review and try the merge again.")
	}
	merged := server.merge(call.actor, target, !server.referencesStayOpen)
	call.details = map[string]string{"sha": input.SHA, "merge_method": input.MergeMethod}
	return ok(map[string]any{"sha": merged, "merged": true, "message": "Pull Request successfully merged"})
}

// Branch returns the head commit of branch, and whether it exists.
func (server *Server) Branch(name string) (string, bool) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	head, found := server.branches[name]
	return head, found
}

// deleteBranchAsApp answers DELETE /git/refs/heads/{branch} the way GitHub
// does: the branch is deleted, and a missing branch is refused with 422. The
// default branch is never deleted. It emits no webhook, since nothing in a
// scenario reacts to the deletion of a branch by an Omnigrex App.
func (server *Server) deleteBranchAsApp(call *request, name string) (int, any, *apiError) {
	if _, found := server.branches[name]; !found {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Reference does not exist")
	}
	if name == server.defaultBranch {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Cannot delete the default branch")
	}
	server.recordActivity(call.actor, name, server.branches[name], zeroSHA, "branch_deletion")
	delete(server.branches, name)
	call.path = server.repositoryPath("/git/refs/heads/" + name)
	call.details = map[string]string{"branch": name}
	return http.StatusNoContent, nil, nil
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
	if server.upToDate[from] {
		delete(server.upToDate, from)
		server.upToDate[to] = true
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
	return server.pullTestMerge(target), nil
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

// RetainTestMerge keeps the currently reported merge while its base advances.
// A head change discards this cached mapping, as GitHub would.
func (server *Server) RetainTestMerge(number int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	target, err := server.openPull(number)
	if err != nil {
		return err
	}
	target.pull.retainedMerge = server.pullTestMerge(target)
	return nil
}

func (server *Server) pullTestMerge(target *item) string {
	if sha := target.pull.retainedMerge; sha != "" && server.merges[sha][1] == target.pull.headSHA {
		return sha
	}
	return server.testMerge(server.branches[target.pull.baseRef], target.pull.headSHA)
}
