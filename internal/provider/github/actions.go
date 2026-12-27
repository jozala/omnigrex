package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Act implements integration.Provider: it runs a label or comment action on
// the Work Item's Issue, or on the Pull Request that the request names as
// its Change Proposal (plan section 3.8), with the Developer App's
// credential, the delivery's one for an action of a delivery
// (deliveryCredential). Every action is idempotent, so a try whose result
// was lost runs again safely (Q14): a label is added or removed only when
// the Issue or Pull Request needs it, in any case, a consumed label that is
// already gone is removed, and a comment carries the Omnigrex marker of the
// Work Item and the request's key and is never posted twice.
//
// The consumption of a trigger (integration.ActionConsume) removes the
// label that its delivery added, by the name the event reported, from the
// Issue or Pull Request it was added to, with one request (Q4); a trigger
// that added no label, such as a command, a review, or a push, needs no
// consumption, so it reads nothing.
//
// The removal of a binding (integration.ActionUnbind) removes the earlier
// Workflow's binding label, omnigrex:workflow:<name>, from the Issue. For a
// Work Item that its Workflow keeps open (integration.ActionKeepOpen), it takes
// the line that closes the Issue out of the Pull Request's body. A
// safety report (integration.ActionSafetyReport) is one Omnigrex comment
// under the report's key, or, for a Work Item without a Linked Issue, a text
// that its conversation alone holds.
//
// It returns the text of the comment it posted, for a github_comment action
// the action's own text alone, since other records hold what the action
// appends to it.
func (provider *Integration) Act(ctx context.Context, request integration.ActionRequest) (integration.Published, error) {
	published, err := provider.act(ctx, request)
	return published, permanent(err)
}

// permanent marks a failure that no retry can cure as
// integration.ErrPermanent: the App is no longer installed or lacks the
// permission, or the Issue or repository is gone. A 401, whose credential
// a later try mints again, is transient, and so is a rate limit, which the
// client reports as a RateLimitError, also for a 403 that names it.
func permanent(err error) error {
	if err == nil {
		return nil
	}
	var permission *githubapi.PermissionError
	if errors.As(err, &permission) && permission.APIError != nil && permission.StatusCode == http.StatusUnauthorized {
		return err
	}
	var apiError *githubapi.APIError
	if errors.As(err, &apiError) && (apiError.StatusCode == http.StatusNotFound || apiError.StatusCode == http.StatusGone) {
		return fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	var lasting interface{ Permanent() bool }
	if errors.As(err, &lasting) && lasting.Permanent() {
		return fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	return err
}

func (provider *Integration) act(ctx context.Context, request integration.ActionRequest) (integration.Published, error) {
	label, pullRequest := "", int64(0)
	if request.Kind == integration.ActionConsume {
		if label, pullRequest = deliveredLabel(ctx, request.Delivery); label == "" {
			return integration.Published{}, nil
		}
	}
	if len(request.ChangeProposal) != 0 {
		changeProposal, err := DecodePullRequest(request.ChangeProposal)
		if err != nil {
			return integration.Published{}, fmt.Errorf("%w: %w", integration.ErrPermanent, err)
		}
		pullRequest = changeProposal.Number
	}
	if request.Kind == integration.ActionSafetyReport && !linked(request.WorkItem) {
		return integration.Published{Message: safetyReport(request)}, nil
	}
	issue, err := provider.issue(ctx, request.Delivery, request.WorkItem, pullRequest)
	if err != nil {
		return integration.Published{}, err
	}
	message := func(text string, err error) (integration.Published, error) {
		return integration.Published{Message: text, ChangeProposal: pullRequest}, err
	}
	switch request.Kind {
	case ActionLabelAdd:
		return integration.Published{}, issue.addLabel(ctx, request.Value)
	case ActionLabelRemove:
		return integration.Published{}, issue.removeLabel(ctx, request.Value)
	case integration.ActionConsume:
		return integration.Published{}, issue.remove(ctx, label)
	case integration.ActionUnbind:
		return integration.Published{}, issue.removeLabel(ctx, webhook.WorkflowBindingLabelPrefix+request.Value)
	case integration.ActionKeepOpen:
		return integration.Published{}, issue.removeClosingLine(ctx)
	case ActionComment:
		marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: request.WorkItem.ID, OperationID: request.Key})
		if err != nil {
			return integration.Published{}, err
		}
		_, err = issue.comment(ctx, request.WorkItem.ID, request.Key, func(comments []githubapi.IssueComment) (string, error) {
			// Only a Stage output keeps the mentions of the Issue's human
			// participants (decision 0093); any other text mentions nobody.
			var live mentionable
			if request.IncludeAgentOutput && strings.TrimSpace(request.Context.Output) != "" {
				participants, err := issue.participants(ctx, comments)
				if err != nil {
					return "", err
				}
				live = participants
			}
			body, err := renderComment(request, marker, live)
			if err != nil {
				// complete_stage refused an output that would not fit
				// (M6-Q24), so no retry publishes it; it is never cut.
				return "", fmt.Errorf("%w: %w", integration.ErrPermanent, err)
			}
			return body, nil
		})
		return message(request.Value, err)
	case integration.ActionSafetyReport:
		return message(issue.comment(ctx, request.WorkItem.ID, request.Key, fixedText(safetyReport(request))))
	}
	return integration.Published{}, fmt.Errorf("the action kind %s is not the GitHub provider's", request.Kind)
}

// safetyReport is the text of the safety report of the exhausted Job whose
// kind is the request's value (decision 0074).
func safetyReport(request integration.ActionRequest) string {
	failing := "complete the work of an Agent Turn"
	switch turnexecution.ExhaustedJobKind(request.Value) {
	case turnexecution.ExhaustedResultDelivery:
		failing = "apply the result of an Agent Turn"
	case turnexecution.ExhaustedRuntimeStop:
		failing = "stop the Runtime Process of an interrupted Agent Turn"
	case turnexecution.ExhaustedMutationReconciliation:
		failing = "reconcile the GitHub changes of an interrupted Agent Turn"
	}
	return fmt.Sprintf("Omnigrex repeatedly failed to %s on this %s. It keeps retrying, at least every 15 minutes, and the Workflow goes on once a retry succeeds; "+
		"nothing about the Workflow's state has changed. An operator should check the Omnigrex logs for the failure.", failing, subjectNoun(request.WorkItem))
}

// issue is the Issue of a Work Item, or its Pull Request of number
// pullRequest if not 0, as the Developer App changes it.
func (provider *Integration) issue(ctx context.Context, delivery string, workItem integration.WorkItemReference, pullRequest int64) (issueOf, error) {
	needed := linkedTo
	if pullRequest != 0 {
		needed = inRepository
	}
	subject, err := needed(workItem)
	if err != nil {
		return issueOf{}, err
	}
	credential, err := provider.deliveryCredential(ctx, delivery, subject.Repository)
	if err != nil {
		return issueOf{}, err
	}
	target := issueOf{provider: provider, credential: credential, repository: subject.Repository, number: subject.Issue.Number, workItemIssue: subject.Issue.Number, noun: "Issue"}
	if pullRequest != 0 {
		target.number, target.noun = pullRequest, "Pull Request"
	}
	return target, nil
}

// labelNames are label names, which name GitHub labels in any case.
type labelNames []string

// find returns the name in names of the label that label names.
func (names labelNames) find(label string) (string, bool) {
	index := slices.IndexFunc(names, func(name string) bool { return sameLabel(name, label) })
	if index < 0 {
		return "", false
	}
	return names[index], true
}

// issueOf is the Work Item's Issue, or its Pull Request, which GitHub
// labels and comments on as an Issue, as the Developer App changes it.
type issueOf struct {
	provider   *Integration
	credential string
	repository Repository
	number     int64
	// workItemIssue is the number of the Work Item's Issue, whichever
	// number names.
	workItemIssue int64
	// noun names the Issue or the Pull Request in errors.
	noun string
}

// participants returns the logins of the human participants of the Work
// Item's Issue, whose mentions a Stage output keeps live (decision 0093):
// its author, its assignees, and the authors of its comments, each only
// when GitHub reports a User, as the work_item input attributes comments
// (attributedComments), so no App or bot is ever mentioned. Listed are the
// comments of the Issue or Pull Request that issue names, which it reuses
// when that is the Work Item's Issue.
func (issue issueOf) participants(ctx context.Context, listed []githubapi.IssueComment) (mentionable, error) {
	repository, number := issue.repository, int(issue.workItemIssue)
	github := issue.provider.config.GitHub
	read, err := github.GetIssue(ctx, issue.credential, repository.Owner, repository.Name, number)
	if err != nil {
		return nil, fmt.Errorf("read Issue #%d: %w", number, err)
	}
	comments := listed
	if issue.number != issue.workItemIssue {
		if comments, err = github.ListIssueComments(ctx, issue.credential, repository.Owner, repository.Name, number); err != nil {
			return nil, fmt.Errorf("read the comments of Issue #%d: %w", number, err)
		}
	}
	users := append([]githubapi.User{read.User}, read.Assignees...)
	for _, comment := range comments {
		users = append(users, comment.User)
	}
	live := mentionable{}
	for _, user := range users {
		if humanAuthor(user) {
			live[strings.ToLower(user.Login)] = true
		}
	}
	return live, nil
}

// mentionable reads the participants of the Work Item's Issue with its comments.
func (issue issueOf) mentionable(ctx context.Context) (mentionable, error) {
	repository, number := issue.repository, int(issue.workItemIssue)
	comments, err := issue.provider.config.GitHub.ListIssueComments(ctx, issue.credential, repository.Owner, repository.Name, number)
	if err != nil {
		return nil, fmt.Errorf("read the comments of Issue #%d: %w", number, err)
	}
	return issue.participants(ctx, comments)
}

// labels returns the Issue's labels, spelt as GitHub reports them.
func (issue issueOf) labels(ctx context.Context) (labelNames, error) {
	repository := issue.repository
	labels, err := issue.provider.config.GitHub.ListIssueLabels(ctx, issue.credential, repository.Owner, repository.Name, int(issue.number))
	if err != nil {
		return nil, fmt.Errorf("read the %s labels: %w", issue.noun, err)
	}
	present := make(labelNames, 0, len(labels))
	for _, label := range labels {
		present = append(present, label.Name)
	}
	return present, nil
}

func (issue issueOf) add(ctx context.Context, label string) error {
	repository := issue.repository
	if _, err := issue.provider.config.GitHub.AddIssueLabels(ctx, issue.credential, repository.Owner, repository.Name, int(issue.number), []string{label}); err != nil {
		return fmt.Errorf("add the label %s to the %s: %w", label, issue.noun, err)
	}
	return nil
}

// remove removes a label; a label the Issue no longer has is removed.
func (issue issueOf) remove(ctx context.Context, label string) error {
	repository := issue.repository
	err := issue.provider.config.GitHub.RemoveIssueLabel(ctx, issue.credential, repository.Owner, repository.Name, int(issue.number), label)
	if err != nil && !NotFound(err) {
		return fmt.Errorf("remove the label %s from the %s: %w", label, issue.noun, err)
	}
	return nil
}

// addLabel adds a label the Issue does not have in any case.
func (issue issueOf) addLabel(ctx context.Context, label string) error {
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	if _, found := present.find(label); found {
		return nil
	}
	return issue.add(ctx, label)
}

// removeLabel removes the Issue's label of that name in any case, by the
// name GitHub reports for it.
func (issue issueOf) removeLabel(ctx context.Context, label string) error {
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	name, found := present.find(label)
	if !found {
		return nil
	}
	return issue.remove(ctx, name)
}

// removeClosingLine takes the line with which Omnigrex closes the Work Item's
// Issue out of the body of the Pull Request. A try whose response was lost
// leaves nothing to write.
func (issue issueOf) removeClosingLine(ctx context.Context) error {
	repository := issue.repository
	pullRequest, err := issue.provider.config.GitHub.GetPullRequest(ctx, issue.credential, repository.Owner, repository.Name, int(issue.number))
	if err != nil {
		return fmt.Errorf("read the %s: %w", issue.noun, err)
	}
	body := githubapi.WithoutClosingLine(pullRequest.Body, int(issue.workItemIssue))
	if body == pullRequest.Body {
		return nil
	}
	if _, err := issue.provider.config.GitHub.UpdateIssue(ctx, issue.credential, repository.Owner, repository.Name, int(issue.number), githubapi.IssueUpdate{Body: &body}); err != nil {
		return fmt.Errorf("take the closing line out of the %s: %w", issue.noun, err)
	}
	return nil
}

// comment posts a comment on the Issue once, with the Omnigrex marker of
// the Work Item and the operation: a comment of the Developer App that
// already carries the marker was posted by an earlier try whose response
// was lost, so nothing is rendered or posted again. Anyone can copy a
// marker into a comment of their own, so only the Developer App's comments
// count. Render renders the comment's text from the comments of the Issue
// or Pull Request, which comment reads once. It returns the text of the
// comment without its marker.
func (issue issueOf) comment(ctx context.Context, workItem, operation string, render func([]githubapi.IssueComment) (string, error)) (string, error) {
	repository := issue.repository
	github, number := issue.provider.config.GitHub, int(issue.number)
	developer, err := issue.provider.developerLogin(ctx)
	if err != nil {
		return "", err
	}
	comments, err := github.ListIssueComments(ctx, issue.credential, repository.Owner, repository.Name, number)
	if err != nil {
		return "", fmt.Errorf("read the %s comments: %w", issue.noun, err)
	}
	for _, comment := range comments {
		if strings.EqualFold(comment.User.Login, developer) && slices.ContainsFunc(githubapi.ParseMarkers(comment.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == workItem && marker.OperationID == operation
		}) {
			return unmarked(stored(comment.Body)), nil
		}
	}
	text, err := render(comments)
	if err != nil {
		return "", err
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: operation})
	if err != nil {
		return "", err
	}
	if _, err := github.CreateIssueComment(ctx, issue.credential, repository.Owner, repository.Name, number, githubapi.CommentRequest{Body: text, Marker: marker}); err != nil {
		return "", fmt.Errorf("comment on the %s: %w", issue.noun, err)
	}
	return text, nil
}

// fixedText renders the text of a comment that is the same whatever the
// comments it follows.
func fixedText(text string) func([]githubapi.IssueComment) (string, error) {
	return func([]githubapi.IssueComment) (string, error) { return text, nil }
}
