package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// maxLabelLength is GitHub's limit of a label name, in characters.
const maxLabelLength = 50

// startOperation is the operation of the Omnigrex marker that a Started
// Work Item's Issue and the Source Issue's comment linking it carry under
// the Source Work Item, by the key of the Started Work Item.
func startOperation(key string) string { return "started:" + key }

// CheckStart implements integration.Provider (M7-Q22): no label of a
// Started Work Item is one that Omnigrex owns, such as a binding label or
// omnigrex:run, or an indicator label of the started Workflow, in any
// case, since Omnigrex adds the binding label itself and presents the
// indicators; and its body, rendered as its Issue publishes it with every
// mention broken, which is its largest, fits beside its marker within
// GitHub's limit of a body.
func (provider *Integration) CheckStart(start integration.WorkItemStart) string {
	indicators := indicatorLabels(start.Definition)
	for _, label := range start.Labels {
		if strings.TrimSpace(label) == "" || utf8.RuneCountInString(label) > maxLabelLength {
			return fmt.Sprintf("the label %q is not a GitHub label name of 1 to %d characters", label, maxLabelLength)
		}
		if owned(label) {
			return fmt.Sprintf("the label %s is one that Omnigrex owns, such as a binding label or %s; Omnigrex adds the Workflow's binding label itself", label, resumeLabel)
		}
		if indicator, found := indicatorNamed(indicators, label); found {
			return fmt.Sprintf("the label %s is the indicator label of %s in the Workflow `%s`, which Omnigrex presents", label, indicator.owner, start.Definition.Name())
		}
	}
	subject, err := DecodeSubject(start.Source.Subject)
	if err != nil {
		return "the Source Work Item is not a GitHub Issue"
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: string(start.Source.ID), OperationID: startOperation(start.Key)})
	if err != nil {
		return fmt.Sprintf("the key %s cannot name a Started Work Item of this Work Item", start.Key)
	}
	if size := len(githubapi.JoinBodyParts(startedBody(subject, start.Body, nil), marker)); size > githubapi.MaxPostedBodyLength {
		return fmt.Sprintf("the body is too large: its Issue would publish it in %d bytes, over GitHub's limit of %d bytes; shorten it by at least %d bytes, since Omnigrex never cuts it",
			size, githubapi.MaxPostedBodyLength, size-githubapi.MaxPostedBodyLength)
	}
	return ""
}

// startedBody is the body of a Started Work Item's Issue without its
// marker: a "Started from #N" line that links the Source Issue, and the
// body rendered like a Stage output, whose mentions stay live only for
// the logins of live (M7-Q22, decision 0093).
func startedBody(source Subject, body string, live mentionable) string {
	return githubapi.JoinBodyParts(fmt.Sprintf("Started from #%d.", source.Issue.Number), markdown(body, live))
}

// StartWorkItem implements integration.Provider (M7 plan section 3.2): it
// creates the Started Work Item's Issue in the Source Issue's repository
// through the Developer App, once, with the title, the rendered body and
// the marker of the Source Work Item and the key, the labels, and the
// started Workflow's binding label, which shows the binding; the label
// event this causes is ignored like every event Omnigrex causes, so it
// binds nothing (M7-Q41, Q71). It then comments on the Source Issue with
// a link to it, once (comment). A start whose key an earlier call reserved
// first looks for the Issue that call created among the repository's
// newest Issues (createdIssue), as a retry of github_issue_create does, so
// a lost response never creates a second.
func (provider *Integration) StartWorkItem(ctx context.Context, start integration.WorkItemStart) (integration.WorkItemReference, error) {
	subject, err := DecodeSubject(start.Source.Subject)
	if err != nil {
		return integration.WorkItemReference{}, err
	}
	source, err := provider.issue(ctx, "", start.Source, 0)
	if err != nil {
		return integration.WorkItemReference{}, err
	}
	operation := startOperation(start.Key)
	created, found := githubapi.Issue{}, false
	if !start.Reserved.IsZero() {
		if created, found, err = source.createdIssue(ctx, string(start.Source.ID), operation, start.Reserved); err != nil {
			return integration.WorkItemReference{}, err
		}
	}
	if !found {
		if created, err = source.createStarted(ctx, subject, start, operation); err != nil {
			return integration.WorkItemReference{}, err
		}
	}
	return source.linkStarted(ctx, subject, start, created)
}

// FindStartedWorkItem implements integration.Provider: it looks for the
// Issue of the reserved start among the repository's newest Issues back to
// the reservation (createdIssue), as StartWorkItem does on a call again,
// open or closed, and never creates or comments.
func (provider *Integration) FindStartedWorkItem(ctx context.Context, start integration.WorkItemStart) (integration.WorkItemReference, bool, error) {
	if start.Reserved.IsZero() {
		return integration.WorkItemReference{}, false, fmt.Errorf("find the Started Work Item %s: the start was never reserved", start.Key)
	}
	subject, err := DecodeSubject(start.Source.Subject)
	if err != nil {
		return integration.WorkItemReference{}, false, err
	}
	source, err := provider.issue(ctx, "", start.Source, 0)
	if err != nil {
		return integration.WorkItemReference{}, false, err
	}
	created, found, err := source.createdIssue(ctx, string(start.Source.ID), startOperation(start.Key), start.Reserved)
	if err != nil || !found {
		return integration.WorkItemReference{}, false, err
	}
	reference, err := startedReference(subject, created.ID, int64(created.Number))
	return reference, err == nil, err
}

// LinkStartedWorkItem implements integration.Provider: it comments on the
// Source Issue with a link to the Started Work Item's Issue, once
// (linkStarted). A Source Issue that is gone, deleted or transferred, or
// that the App may no longer comment on, is integration.ErrPermanent.
func (provider *Integration) LinkStartedWorkItem(ctx context.Context, start integration.WorkItemStart, started integration.WorkItemReference) error {
	subject, err := DecodeSubject(start.Source.Subject)
	if err != nil {
		return err
	}
	created, err := DecodeSubject(started.Subject)
	if err != nil {
		return err
	}
	source, err := provider.issue(ctx, "", start.Source, 0)
	if err != nil {
		return permanent(err)
	}
	_, err = source.linkStarted(ctx, subject, start, githubapi.Issue{ID: created.Issue.ID, Number: int(created.Issue.Number)})
	return permanent(err)
}

// linkStarted comments on the Source Issue with a link to the Started Work
// Item's Issue created, once, and returns the Started Work Item's
// reference. The comment is found by its marker before it is posted, so a
// call again never posts a second; only a call again and the coordinator's
// completion of the same key that post at the same moment can both post
// it, which repeats the link and changes nothing else.
func (issue issueOf) linkStarted(ctx context.Context, subject Subject, start integration.WorkItemStart, created githubapi.Issue) (integration.WorkItemReference, error) {
	link := fmt.Sprintf("Omnigrex started #%d from this Issue in the Workflow `%s`.", created.Number, start.Definition.Name())
	if err := issue.comment(ctx, string(start.Source.ID), startOperation(start.Key), fixedText(link)); err != nil {
		return integration.WorkItemReference{}, err
	}
	return startedReference(subject, created.ID, int64(created.Number))
}

// startedReference is the reference of the Started Work Item whose Issue
// is id and number in the Source Issue's repository.
func startedReference(source Subject, id, number int64) (integration.WorkItemReference, error) {
	return NewSubject(source.Repository, Issue{ID: id, Number: number}).Reference()
}

// createStarted creates the Issue of a Started Work Item, whose body
// mentions only the human participants of the Source Issue.
func (issue issueOf) createStarted(ctx context.Context, subject Subject, start integration.WorkItemStart, operation string) (githubapi.Issue, error) {
	repository, github := issue.repository, issue.provider.config.GitHub
	comments, err := github.ListIssueComments(ctx, issue.credential, repository.Owner, repository.Name, int(issue.number))
	if err != nil {
		return githubapi.Issue{}, fmt.Errorf("read the comments of Issue #%d: %w", issue.number, err)
	}
	live, err := issue.participants(ctx, comments)
	if err != nil {
		return githubapi.Issue{}, err
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: string(start.Source.ID), OperationID: operation})
	if err != nil {
		return githubapi.Issue{}, err
	}
	labels := append(slices.Clone(start.Labels), webhook.WorkflowBindingLabelPrefix+start.Definition.Name())
	created, err := github.CreateIssue(ctx, issue.credential, repository.Owner, repository.Name, githubapi.CreateIssueRequest{
		Title: start.Title, Body: startedBody(subject, start.Body, live), Labels: labels, Marker: marker,
	})
	if err != nil {
		return githubapi.Issue{}, fmt.Errorf("create the Issue: %w", err)
	}
	return created, nil
}

// NameSubject implements integration.Provider: a Work Item's Issue by its
// number.
func (*Integration) NameSubject(raw json.RawMessage) (string, error) {
	subject, err := DecodeSubject(raw)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Issue #%d", subject.Issue.Number), nil
}
