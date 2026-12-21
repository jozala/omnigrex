package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrInvalidMergeMethod is a merge method other than merge, squash, and
// rebase.
var ErrInvalidMergeMethod = errors.New("invalid merge method")

// The merge methods of a Pull Request merge (M7-Q26).
const (
	MergeMethodMerge  = "merge"
	MergeMethodSquash = "squash"
	MergeMethodRebase = "rebase"
)

// MergePullRequest merges the open Pull Request number with method, merge,
// squash, or rebase, only at head: GitHub verifies that head is still the
// Pull Request's head and refuses the merge with a 409 APIError otherwise
// (M7-Q26). GitHub refuses a Pull Request that is not mergeable, such as
// one that conflicts, is behind a base branch that requires up-to-date
// branches, or misses what branch protection requires, with a 405
// APIError. It returns the commit the merge created on the base branch.
func (client *APIClient) MergePullRequest(ctx context.Context, installationToken, owner, repository string, number int, head, method string) (string, error) {
	if err := validateRepository(owner, repository); err != nil {
		return "", err
	}
	if number <= 0 {
		return "", &ConfigurationError{Cause: ErrInvalidPullRequestNumber}
	}
	if !validCommitSHA(head) {
		return "", &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	if method != MergeMethodMerge && method != MergeMethodSquash && method != MergeMethodRebase {
		return "", &ConfigurationError{Cause: ErrInvalidMergeMethod}
	}
	payload := struct {
		SHA         string `json:"sha"`
		MergeMethod string `json:"merge_method"`
	}{SHA: head, MergeMethod: method}
	var merged struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/merge", url.PathEscape(owner), url.PathEscape(repository), number)
	if err := client.doJSON(ctx, http.MethodPut, path, installationToken, payload, &merged); err != nil {
		return "", err
	}
	if !merged.Merged || !validCommitSHA(merged.SHA) {
		return "", fmt.Errorf("%w: merge response is incomplete", ErrInvalidAPIResponse)
	}
	return merged.SHA, nil
}

// DeleteBranch deletes branch. A branch that does not exist is a 422
// APIError, which BranchMissing reports.
func (client *APIClient) DeleteBranch(ctx context.Context, installationToken, owner, repository, branch string) error {
	if err := validateRepository(owner, repository); err != nil {
		return err
	}
	if !validGitRefName(branch) {
		return &ConfigurationError{Cause: ErrInvalidBranch}
	}
	path := fmt.Sprintf("/repos/%s/%s/git/refs/heads/%s", url.PathEscape(owner), url.PathEscape(repository), escapeRef(branch))
	return client.doJSON(ctx, http.MethodDelete, path, installationToken, nil, nil)
}

// CommitsBehind returns how many commits of the head of the branch base
// the commit head lacks: GitHub's behind_by of the comparison of base with
// head, 0 when head contains every commit of base.
func (client *APIClient) CommitsBehind(ctx context.Context, installationToken, owner, repository, base, head string) (int, error) {
	if err := validateRepository(owner, repository); err != nil {
		return 0, err
	}
	if !validGitRefName(base) {
		return 0, &ConfigurationError{Cause: ErrInvalidBranch}
	}
	if !validCommitSHA(head) {
		return 0, &ConfigurationError{Cause: ErrInvalidCommitSHA}
	}
	var comparison struct {
		Status   string `json:"status"`
		BehindBy *int   `json:"behind_by"`
	}
	// per_page=1 lists at most one of the compared commits, while behind_by
	// still counts every one; the response also lists the changed files,
	// which no query parameter limits.
	path := fmt.Sprintf("/repos/%s/%s/compare/%s...%s?per_page=1", url.PathEscape(owner), url.PathEscape(repository), escapeRef(base), head)
	if err := client.doJSON(ctx, http.MethodGet, path, installationToken, nil, &comparison); err != nil {
		return 0, err
	}
	if comparison.Status == "" || comparison.BehindBy == nil || *comparison.BehindBy < 0 {
		return 0, fmt.Errorf("%w: comparison response is incomplete", ErrInvalidAPIResponse)
	}
	return *comparison.BehindBy, nil
}

// escapeRef escapes each slash-separated segment of a branch name for a
// path.
func escapeRef(branch string) string {
	segments := strings.Split(branch, "/")
	for index, segment := range segments {
		segments[index] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

// BranchMissing reports the error of a branch deletion that found no
// branch to delete.
func BranchMissing(err error) bool {
	var apiError *APIError
	return errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnprocessableEntity &&
		strings.EqualFold(strings.TrimSpace(apiError.Message), "Reference does not exist")
}
