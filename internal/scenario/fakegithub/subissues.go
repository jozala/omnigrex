package fakegithub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
)

// addSubIssue answers POST /repos/{owner}/{repo}/issues/{number}/sub_issues
// as GitHub's REST API adds a sub-issue: sub_issue_id is the id, not the
// number, of an Issue of the repository, which becomes the last sub-issue
// of the target Issue. GitHub refuses a Pull Request on either side, the
// Issue itself, an Issue that is already a sub-issue of the target, and an
// Issue that has another parent unless replace_parent is true. The answer
// is 201 with the parent Issue, and the mutation is POST of the target's
// sub_issues path with Details "sub_issue", the sub-issue's number. The
// fake sends no sub_issues delivery, since no Omnigrex App subscribes to it.
func (server *Server) addSubIssue(call *request, target *item) (int, any, *apiError) {
	var input struct {
		SubIssueID    *int64 `json:"sub_issue_id"`
		ReplaceParent bool   `json:"replace_parent"`
	}
	decoder := json.NewDecoder(bytes.NewReader(call.body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.SubIssueID == nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub models only sub_issue_id and replace_parent of a new sub-issue")
	}
	var child *item
	for number := 1; number <= server.nextNumber; number++ {
		if found := server.items[number]; found != nil && found.id == *input.SubIssueID {
			child = found
		}
	}
	switch {
	case child == nil:
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	case target.pull != nil || child.pull != nil:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: a pull request cannot have or be a sub-issue")
	case child == target:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: an issue cannot be its own sub-issue")
	case child.parent == target:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: the issue may not contain duplicate sub-issues")
	case child.parent != nil && !input.ReplaceParent:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: the sub-issue already has a parent issue")
	}
	if previous := child.parent; previous != nil {
		for index, sibling := range previous.subIssues {
			if sibling == child {
				previous.subIssues = append(previous.subIssues[:index:index], previous.subIssues[index+1:]...)
				break
			}
		}
	}
	child.parent = target
	target.subIssues = append(target.subIssues, child)
	call.details = map[string]string{"sub_issue": strconv.Itoa(child.number)}
	return http.StatusCreated, server.issuePayload(target), nil
}

// listSubIssues answers GET /repos/{owner}/{repo}/issues/{number}/sub_issues
// with the target's sub-issues in the order they were added, in pages of
// per_page (30 by default, at most 100) with a Link header to the next
// page.
func (server *Server) listSubIssues(call *request, target *item) (int, any, *apiError) {
	for parameter := range call.query {
		if parameter != "per_page" && parameter != "page" {
			return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub does not model the sub-issue list parameter %s", parameter)
		}
	}
	perPage, page, answer := pageOf(call.query)
	if answer != nil {
		return 0, nil, answer
	}
	start := min((page-1)*perPage, len(target.subIssues))
	end := min(start+perPage, len(target.subIssues))
	if end < len(target.subIssues) {
		call.link = server.nextPage(server.repositoryPath("/issues/"+strconv.Itoa(target.number)+"/sub_issues"), call.query, page)
	}
	issues := make([]any, 0, end-start)
	for _, child := range target.subIssues[start:end] {
		issues = append(issues, server.issuePayload(child))
	}
	return ok(issues)
}

// SubIssues returns the numbers of the sub-issues of the Issue number, in
// the order they were added.
func (server *Server) SubIssues(number int) []int {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	found := server.items[number]
	if found == nil {
		return nil
	}
	numbers := make([]int, 0, len(found.subIssues))
	for _, child := range found.subIssues {
		numbers = append(numbers, child.number)
	}
	return numbers
}
