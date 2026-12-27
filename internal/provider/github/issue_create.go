package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// maxTitleLength is GitHub's limit of an Issue title, in characters.
const maxTitleLength = 256

// clockSkew bounds how far the coordinator's clock, which times when an
// Issue was asked for, may run ahead of GitHub's, which times an Issue's
// creation, for the lookup of a created Issue to stop early (createdIssue).
const clockSkew = time.Hour

// createdIssue returns the Issue that an earlier try created for the Work Item,
// if any: one with its marker by the Developer App, since anyone can copy a
// marker into an Issue of their own. It lists the repository's Issues newest
// first by creation and stops at the first from before asked, less the clock
// skew. It relies on no search index, which lags, and on no filter whose
// handling of App authors GitHub does not document. An Issue that was deleted,
// transferred, or stripped of its marker before a retry is not found, so the
// retry creates another.
func (issue issueOf) createdIssue(ctx context.Context, workItem string, asked time.Time) (githubapi.Issue, bool, error) {
	developer, err := issue.provider.developerLogin(ctx)
	if err != nil {
		return githubapi.Issue{}, false, err
	}
	repository := issue.repository
	var created githubapi.Issue
	found := false
	err = issue.provider.config.GitHub.VisitNewestIssues(ctx, issue.credential, repository.Owner, repository.Name, func(listed githubapi.Issue) bool {
		if listed.CreatedAt.Before(asked.Add(-clockSkew)) {
			return false
		}
		if strings.EqualFold(listed.User.Login, developer) && slices.ContainsFunc(githubapi.ParseMarkers(listed.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == workItem && marker.OperationID == createdOperation
		}) {
			created, found = listed, true
			return false
		}
		return true
	})
	if err != nil {
		return githubapi.Issue{}, false, fmt.Errorf("read the repository's Issues: %w", err)
	}
	return created, found, nil
}

// issueTitle is title, cut to GitHub's limit.
func issueTitle(title string) string {
	if utf8.RuneCountInString(title) <= maxTitleLength {
		return title
	}
	return string([]rune(title)[:maxTitleLength])
}
