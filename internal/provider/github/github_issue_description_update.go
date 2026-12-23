package github

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// ActionDescriptionUpdate replaces the description of the Work Item's
// Issue (M6-Q4, plan section 3.4).
const ActionDescriptionUpdate = "github_issue_description_update"

// The github_issue_description_update action replaces the body of the Work
// Item's Issue, through the Developer App, with its text and what of the
// action context it includes, rendered as github_comment renders a comment
// (renderComment), and a hidden Omnigrex marker of a description, with no
// header. What Omnigrex added to the body before stays after it (addedTo).
// Its object form may leave the text out, so that the description
// is the agent's output alone. It never compares the body with an earlier
// read, so a description that a human edited while the agent worked, or
// whose marker was removed, is overwritten (M6-Q4); a retry whose earlier
// try was applied finds that try's marker and writes nothing, so a human
// edit made since stays (replaceBody).
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:      ActionDescriptionUpdate,
		Ignorable: true,
		Context: &definition.ContextForm{
			Description:  "The new description of the Work Item's Issue, which replaces the whole body: its text, or its text, if any, with what of the action context it appends (M6-Q4, Q20).",
			Object:       "The text of the description, if any, and what of the action context it appends; it must write something.",
			TextOptional: true,
		},
		Value: func() map[string]any {
			return map[string]any{
				"description": "The text of the description.",
				"type":        "string", "minLength": 1, "maxLength": MaxCommentLength,
			}
		},
	})
}

// descriptionOperation prefixes the operation of a description's marker,
// so it is told from the marker of any other text.
const descriptionOperation = "description:"

// descriptionMarker is the marker of the description that the action of
// key writes for the Work Item workItem.
func descriptionMarker(workItem, key string) githubapi.Marker {
	return githubapi.Marker{WorkflowID: workItem, OperationID: descriptionOperation + key}
}

// describes reports whether the edit is one of replaceBody, which adds a
// description marker to the body.
func describes(edit webhook.IssueEdit) bool {
	return edit.BodyBefore != nil && slices.ContainsFunc(githubapi.ParseMarkers(edit.Issue.Body), func(marker githubapi.Marker) bool {
		return strings.HasPrefix(marker.OperationID, descriptionOperation) && !slices.Contains(githubapi.ParseMarkers(*edit.BodyBefore), marker)
	})
}

// replaceBody replaces the body of the Work Item's Issue with the rendered
// description of request and its description marker (descriptionMarker).
// A body that already carries that marker was written by an earlier try
// whose response was lost, so nothing is written again and a human edit
// made since stays. It returns the title and description that it wrote, or
// nil when it wrote none or the description says something else by now. A
// description that renders empty, such as the agent output of an on_handoff
// hook whose Human Handoff no declaration caused, leaves the body as it is.
func (issue issueOf) replaceBody(ctx context.Context, request integration.ActionRequest) (*repository.TextRevision, error) {
	identity := descriptionMarker(request.WorkItem.ID, request.Key)
	marker, err := githubapi.RenderMarker(identity)
	if err != nil {
		return nil, err
	}
	target, github := issue.repository, issue.provider.config.GitHub
	current, err := github.GetIssue(ctx, issue.credential, target.Owner, target.Name, int(issue.number))
	if err != nil {
		return nil, fmt.Errorf("read the %s: %w", issue.noun, err)
	}
	// Only a Stage output keeps the mentions of the Issue's human
	// participants (decision 0093); any other text mentions nobody.
	var live mentionable
	if request.IncludeAgentOutput && strings.TrimSpace(request.Context.Output) != "" {
		comments, err := github.ListIssueComments(ctx, issue.credential, target.Owner, target.Name, int(issue.number))
		if err != nil {
			return nil, fmt.Errorf("read the %s comments: %w", issue.noun, err)
		}
		if live, err = issue.participants(ctx, comments); err != nil {
			return nil, err
		}
	}
	text, err := renderComment(request, roomForAdded(marker), live)
	if err != nil {
		// complete_stage refused an output that would not fit (M6-Q24), so
		// no retry publishes it; it is never cut.
		return nil, fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	if !slices.Contains(githubapi.ParseMarkers(current.Body), identity) {
		added, others := addedTo(current.Body)
		others = slices.DeleteFunc(others, func(other string) bool { return strings.Contains(other, " operation="+descriptionOperation) })
		current, err = github.UpdateIssueBody(ctx, issue.credential, target.Owner, target.Name, int(issue.number), githubapi.CommentRequest{
			Body: strings.TrimSuffix(joinedBody(text, added, append(others, marker)...), marker), Marker: marker,
		})
		if err != nil {
			return nil, fmt.Errorf("replace the %s description: %w", issue.noun, err)
		}
	} else if description(current.Body) != text {
		return nil, nil
	}
	written, err := issue.provider.texts(ctx, current)
	if err != nil {
		return nil, err
	}
	written.Author, written.At = repository.OmnigrexPerson, written.Updated
	return &written, nil
}
