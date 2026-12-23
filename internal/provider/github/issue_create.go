package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// maxTitleLength is GitHub's limit of an Issue title, in characters.
const maxTitleLength = 256

// clockSkew bounds how far the coordinator's clock, which times an
// effect's first try, may run ahead of GitHub's, which times an Issue's
// creation, for the lookup of a created Issue to stop early (createdIssue).
const clockSkew = time.Hour

// issueCreateOptions are the members of a github_issue_create action that
// are its kind's own (definition.Action.Options).
type issueCreateOptions struct {
	TitlePrefix string   `json:"title_prefix"`
	Labels      []string `json:"labels"`
}

// decodeIssueCreateOptions reads the options of a github_issue_create
// action; "" holds none.
func decodeIssueCreateOptions(options string) (issueCreateOptions, error) {
	var decoded issueCreateOptions
	if options == "" {
		return decoded, nil
	}
	if err := json.Unmarshal([]byte(options), &decoded); err != nil {
		return issueCreateOptions{}, fmt.Errorf("decode the options of a %s action: %w", ActionIssueCreate, err)
	}
	return decoded, nil
}

// createIssue runs a github_issue_create action on the Work Item's Issue
// (M6-Q10, plan section 3.4): it creates the new Issue once, with the
// Omnigrex marker of the Work Item and the request's key, and then comments
// on the Work Item's Issue with a link to it, once (comment). The first try
// of the effect looks for no Issue, since no earlier try can have created
// one. A retry after a creation whose response was lost, or that stopped
// before the coordinator recorded it, finds the Issue it created among the
// repository's newest Issues (createdIssue), by the marker and the
// Developer App as its author, since anyone can copy a marker into an Issue
// of their own; it relies on no search index, which lags, and on no filter
// whose handling of App authors GitHub does not document. An Issue that was
// deleted, transferred, or stripped of its marker before a retry is not
// found, so the retry creates another. It returns the comment's text.
func (issue issueOf) createIssue(ctx context.Context, request integration.ActionRequest) (string, error) {
	options, err := decodeIssueCreateOptions(request.Options)
	if err != nil {
		return "", fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: request.WorkItem.ID, OperationID: request.Key})
	if err != nil {
		return "", err
	}
	number := 0
	if request.Try != 1 {
		created, found, err := issue.createdIssue(ctx, request.WorkItem.ID, request.Key, request.FirstTry)
		if err != nil {
			return "", err
		}
		if found {
			number = created.Number
		}
	}
	if number == 0 {
		if number, err = issue.create(ctx, request, options, marker); err != nil {
			return "", err
		}
	}
	return issue.comment(ctx, request.WorkItem.ID, request.Key, fixedText(fmt.Sprintf("Omnigrex created #%d from this Issue.", number)))
}

// createdIssue returns the Issue that the Developer App created with the marker of the Work Item and the operation, if any. It
// lists the repository's Issues newest first by creation and stops at the
// first that no try of the effect can have created: one created before the
// effect's first try, less the clock skew, when that is known, or the Work
// Item's Issue itself or an older one, since GitHub numbers a repository's
// Issues and Pull Requests in the order of their creation. So a retry reads
// only the Issues created since the effect first ran.
func (issue issueOf) createdIssue(ctx context.Context, workItem, operation string, firstTry time.Time) (githubapi.Issue, bool, error) {
	developer, err := issue.provider.developerLogin(ctx)
	if err != nil {
		return githubapi.Issue{}, false, err
	}
	repository := issue.repository
	var created githubapi.Issue
	found := false
	err = issue.provider.config.GitHub.VisitNewestIssues(ctx, issue.credential, repository.Owner, repository.Name, func(listed githubapi.Issue) bool {
		if int64(listed.Number) <= issue.workItemIssue || !firstTry.IsZero() && listed.CreatedAt.Before(firstTry.Add(-clockSkew)) {
			return false
		}
		if strings.EqualFold(listed.User.Login, developer) && slices.ContainsFunc(githubapi.ParseMarkers(listed.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == workItem && marker.OperationID == operation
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

// create creates the new Issue and returns its number: the title of the
// Work Item's Issue after the title prefix, cut to GitHub's limit, and the
// rendered body (renderIssueBody), whose Stage output mentions only the
// human participants of the Work Item's Issue (decision 0093).
func (issue issueOf) create(ctx context.Context, request integration.ActionRequest, options issueCreateOptions, marker string) (int, error) {
	repository, github := issue.repository, issue.provider.config.GitHub
	source, err := github.GetIssue(ctx, issue.credential, repository.Owner, repository.Name, int(issue.workItemIssue))
	if err != nil {
		return 0, fmt.Errorf("read Issue #%d: %w", issue.workItemIssue, err)
	}
	var live mentionable
	if request.IncludeAgentOutput && strings.TrimSpace(request.Context.Output) != "" {
		comments, err := github.ListIssueComments(ctx, issue.credential, repository.Owner, repository.Name, int(issue.workItemIssue))
		if err != nil {
			return 0, fmt.Errorf("read the comments of Issue #%d: %w", issue.workItemIssue, err)
		}
		if live, err = issue.participants(ctx, comments); err != nil {
			return 0, err
		}
	}
	body, err := renderIssueBody(request, marker, live)
	if err != nil {
		// complete_stage refused an output that would not fit (M6-Q24), so
		// no retry publishes it; it is never cut.
		return 0, fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	created, err := github.CreateIssue(ctx, issue.credential, repository.Owner, repository.Name, githubapi.CreateIssueRequest{
		Title: issueTitle(options.TitlePrefix, source.Title), Body: body, Labels: options.Labels, Marker: marker,
	})
	if err != nil {
		return 0, fmt.Errorf("create the Issue: %w", err)
	}
	return created.Number, nil
}

// issueTitle is the title prefix and the source title, cut to GitHub's
// limit of a title.
func issueTitle(prefix, source string) string {
	title := prefix + source
	if utf8.RuneCountInString(title) <= maxTitleLength {
		return title
	}
	return string([]rune(title)[:maxTitleLength])
}

// renderIssueBody renders the body of a github_issue_create action: a
// "Planned in #N" line that links the Work Item's Issue, and then its text
// and what of the action context it includes, as github_comment renders
// them (renderComment): a Stage output whole or not at all, with a
// definition.OutputTooLargeError when it would not fit beside the marker.
func renderIssueBody(request integration.ActionRequest, marker string, live mentionable) (string, error) {
	subject, err := linkedTo(request.WorkItem)
	if err != nil {
		return "", err
	}
	request.Value = githubapi.JoinBodyParts(fmt.Sprintf("Planned in #%d.", subject.Issue.Number), request.Value)
	return renderComment(request, marker, live)
}
