package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ErrInvalidIssue reports a new Issue that GitHub would refuse.
var ErrInvalidIssue = errors.New("invalid GitHub Issue")

// CreateIssueRequest is a new Issue: its title, its body, to which the
// hidden marker is appended, and its labels.
type CreateIssueRequest struct {
	Title  string
	Body   string
	Labels []string
	Marker string
}

// CreateIssue creates an Issue in the repository, with the marker after its
// body, and returns it as GitHub created it.
func (client *APIClient) CreateIssue(ctx context.Context, installationToken, owner, repository string, input CreateIssueRequest) (Issue, error) {
	if err := validateRepository(owner, repository); err != nil {
		return Issue{}, err
	}
	if strings.TrimSpace(input.Title) == "" {
		return Issue{}, &ConfigurationError{Cause: ErrInvalidIssue}
	}
	for _, label := range input.Labels {
		if !validLabelName(label) {
			return Issue{}, &ConfigurationError{Cause: ErrInvalidLabel}
		}
	}
	if !validMarker(input.Marker) {
		return Issue{}, &ConfigurationError{Cause: ErrInvalidMarker}
	}
	body := JoinBodyParts(input.Body, input.Marker)
	payload := struct {
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Labels []string `json:"labels,omitempty"`
	}{Title: input.Title, Body: body, Labels: input.Labels}
	path := fmt.Sprintf("/repos/%s/%s/issues", url.PathEscape(owner), url.PathEscape(repository))
	var issue Issue
	if err := client.doJSON(ctx, http.MethodPost, path, installationToken, payload, &issue); err != nil {
		return Issue{}, err
	}
	if issue.ID <= 0 || issue.NodeID == "" || issue.Number <= 0 || issue.Title != input.Title || issue.Body != body {
		return Issue{}, fmt.Errorf("%w: created Issue response is incomplete or does not match request", ErrInvalidAPIResponse)
	}
	if err := client.isIssue(ctx, installationToken, owner, repository, issue.Number, issue.HTMLURL); err != nil {
		return Issue{}, err
	}
	return issue, nil
}

// AddSubIssue adds the Issue whose ID, not number, is subIssueID as the
// last sub-issue of the Issue number in the repository. GitHub refuses an
// Issue that already is a sub-issue of it or has another parent, and a
// Pull Request on either side, with a 422 APIError.
func (client *APIClient) AddSubIssue(ctx context.Context, installationToken, owner, repository string, number int, subIssueID int64) error {
	if err := validateRepository(owner, repository); err != nil {
		return err
	}
	if number <= 0 || subIssueID <= 0 {
		return &ConfigurationError{Cause: ErrInvalidIssue}
	}
	payload := struct {
		SubIssueID int64 `json:"sub_issue_id"`
	}{SubIssueID: subIssueID}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/sub_issues", url.PathEscape(owner), url.PathEscape(repository), number)
	return client.doJSON(ctx, http.MethodPost, path, installationToken, payload, nil)
}

// HasSubIssue reports whether the Issue whose ID, not number, is subIssueID is a
// sub-issue of the Issue number in the repository. GitHub allows an Issue at most
// 100 sub-issues, so one page lists them all.
func (client *APIClient) HasSubIssue(ctx context.Context, installationToken, owner, repository string, number int, subIssueID int64) (bool, error) {
	if err := validateRepository(owner, repository); err != nil {
		return false, err
	}
	if number <= 0 || subIssueID <= 0 {
		return false, &ConfigurationError{Cause: ErrInvalidIssue}
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/sub_issues?per_page=100", url.PathEscape(owner), url.PathEscape(repository), number)
	var nested []Issue
	if err := client.doJSON(ctx, http.MethodGet, path, installationToken, nil, &nested); err != nil {
		return false, err
	}
	return slices.ContainsFunc(nested, func(issue Issue) bool { return issue.ID == subIssueID }), nil
}

// VisitNewestIssues visits the repository's Issues and Pull Requests, open
// and closed, newest first by creation, until visit returns false or none
// is left: GitHub lists them with state=all, sort=created, and
// direction=desc, in pages of 100 that follow the Link header. An Issue
// that GitHub lists again on a later page, as page boundaries shift forward
// while Issues are created, is visited once. An Issue deleted while the
// pages are read shifts them back instead, which can, very rarely, skip an
// Issue at a page boundary.
func (client *APIClient) VisitNewestIssues(ctx context.Context, installationToken, owner, repository string, visit func(Issue) bool) error {
	if err := validateRepository(owner, repository); err != nil {
		return err
	}
	query := url.Values{"state": {"all"}, "sort": {"created"}, "direction": {"desc"}, "per_page": {"100"}}
	path := fmt.Sprintf("/repos/%s/%s/issues?%s", url.PathEscape(owner), url.PathEscape(repository), query.Encode())
	seenPages := map[string]bool{}
	seenNumbers := map[int]bool{}
	for path != "" {
		if seenPages[path] {
			return fmt.Errorf("%w: repeated pagination link", ErrInvalidAPIResponse)
		}
		seenPages[path] = true
		var page []Issue
		header, err := client.doJSONWithHeaders(ctx, http.MethodGet, path, installationToken, nil, &page)
		if err != nil {
			return err
		}
		for _, issue := range page {
			issuePath := fmt.Sprintf("/%s/%s/issues/%d", url.PathEscape(owner), url.PathEscape(repository), issue.Number)
			pullPath := fmt.Sprintf("/%s/%s/pull/%d", url.PathEscape(owner), url.PathEscape(repository), issue.Number)
			if issue.ID <= 0 || issue.NodeID == "" || issue.Number <= 0 || issue.CreatedAt.IsZero() ||
				!resourcePathMatches(issue.HTMLURL, issuePath) && !resourcePathMatches(issue.HTMLURL, pullPath) {
				return fmt.Errorf("%w: listed Issue response is incomplete or does not match request", ErrInvalidAPIResponse)
			}
			if seenNumbers[issue.Number] {
				continue
			}
			seenNumbers[issue.Number] = true
			if !visit(issue) {
				return nil
			}
		}
		next := nextLink(header.Get("Link"))
		if next == "" {
			return nil
		}
		if path, err = client.paginationPath(next); err != nil {
			return err
		}
	}
	return nil
}
