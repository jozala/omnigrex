package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	body, err := startedBody(subject, start, nil)
	if err != nil {
		return "a Work Item it depends on is not a GitHub Issue"
	}
	if size := len(githubapi.JoinBodyParts(body, marker)); size > githubapi.MaxPostedBodyLength {
		return fmt.Sprintf("the body is too large: its Issue would publish it in %d bytes, over GitHub's limit of %d bytes; shorten it by at least %d bytes, since Omnigrex never cuts it",
			size, githubapi.MaxPostedBodyLength, size-githubapi.MaxPostedBodyLength)
	}
	return ""
}

// startedBody is the body of a Started Work Item's Issue without its
// marker: a "Started from #N" line that links the Source Issue, a
// "Depends on #N" line for each Started Work Item it depends on, in the
// start's order (M7-Q40), and the body rendered like a Stage output, whose
// mentions stay live only for the logins of live (M7-Q22, decision 0093).
// The lines carry no marker and nothing GitHub mirrors, such as a
// dependency of the Issue: depends_on is shown, not enforced (M7-Q64).
func startedBody(source Subject, start integration.WorkItemStart, live mentionable) (string, error) {
	lines := []string{fmt.Sprintf("Started from #%d.", source.Issue.Number)}
	for _, dependency := range start.DependsOn {
		subject, err := DecodeSubject(dependency.Subject)
		if err != nil {
			return "", fmt.Errorf("decode the Work Item %s that the Started Work Item %s depends on: %w", dependency.ID, start.Key, err)
		}
		lines = append(lines, fmt.Sprintf("Depends on #%d.", subject.Issue.Number))
	}
	return githubapi.JoinBodyParts(strings.Join(lines, "\n"), markdown(start.Body, live)), nil
}

// StartWorkItem implements integration.Provider (M7 plan section 3.2): it
// creates the Started Work Item's Issue in the Source Issue's repository
// through the Developer App, once, with the title, the rendered body and
// the marker of the Source Work Item and the key, the labels, and the
// started Workflow's binding label, which shows the binding; the label
// event this causes is ignored like every event Omnigrex causes, so it
// binds nothing (M7-Q41, Q71). It does not link it from the Source Issue,
// which LinkStartedWorkItem does once the core recorded it, so no failure
// of that comment holds the record back. A start whose key an earlier
// call reserved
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
	return startedReference(subject, created.ID, int64(created.Number))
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
// Source Issue with a link to the Started Work Item's Issue, once. The
// comment is found by its marker before it is posted, so a later try
// never posts a second; only two tries that post at the same moment, such
// as a call again and the coordinator's completion of the same key, can
// both post it, which repeats the link and changes nothing else. A Source
// Issue that is gone, deleted or transferred, that the App may no longer
// comment on, or that refuses the comment as GitHub refuses one on a
// locked conversation (422), is integration.ErrPermanent.
func (provider *Integration) LinkStartedWorkItem(ctx context.Context, start integration.StartedLink) error {
	created, err := DecodeSubject(start.Started.Subject)
	if err != nil {
		return err
	}
	source, err := provider.issue(ctx, "", start.Source, 0)
	if err != nil {
		return permanent(err)
	}
	link := fmt.Sprintf("Omnigrex started #%d from this Issue in the Workflow `%s`.", created.Issue.Number, start.Workflow)
	err = source.comment(ctx, string(start.Source.ID), startOperation(start.Key), fixedText(link))
	var apiError *githubapi.APIError
	if errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnprocessableEntity {
		return fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	return permanent(err)
}

// ReportOpenStarted implements integration.Provider (M7-Q72): it comments
// on the closed Source Issue, once under the report's key, with a link to
// each Started Work Item's Issue that stays open, and says that closing the
// Source Issue closed none of them. A Source Issue that is gone, that the
// App may no longer comment on, or that refuses the comment as GitHub
// refuses one on a locked conversation (422), is integration.ErrPermanent.
func (provider *Integration) ReportOpenStarted(ctx context.Context, report integration.OpenStartedReport) error {
	lines := []string{"This Issue was closed, but closing it closes none of the Work Items that Omnigrex started from it. These stay open and continue:", ""}
	for _, open := range report.Open {
		started, err := DecodeSubject(open.Started.Subject)
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("- #%d, `%s` in the Workflow `%s`", started.Issue.Number, open.Key, open.Workflow))
	}
	lines = append(lines, "", "Close each one whose work should stop.")
	source, err := provider.issue(ctx, "", report.Source, 0)
	if err != nil {
		return permanent(err)
	}
	err = source.comment(ctx, string(report.Source.ID), report.Key, fixedText(strings.Join(lines, "\n")))
	var apiError *githubapi.APIError
	if errors.As(err, &apiError) && apiError.StatusCode == http.StatusUnprocessableEntity {
		return fmt.Errorf("%w: %w", integration.ErrPermanent, err)
	}
	return permanent(err)
}

// NestStartedWorkItem implements integration.Provider: it adds the Started
// Work Item's Issue as a sub-issue of the Source Issue through the App that
// links it, by the Issue's ID (M7-Q64). Only the link is mirrored: a
// dependency is not, so no Issue dependency is created.
func (provider *Integration) NestStartedWorkItem(ctx context.Context, start integration.StartedLink) error {
	created, err := DecodeSubject(start.Started.Subject)
	if err != nil {
		return err
	}
	source, err := provider.issue(ctx, "", start.Source, 0)
	if err != nil {
		return err
	}
	repository := source.repository
	if err := provider.config.GitHub.AddSubIssue(ctx, source.credential, repository.Owner, repository.Name, int(source.number), created.Issue.ID); err != nil {
		return fmt.Errorf("add Issue #%d as a sub-issue of Issue #%d: %w", created.Issue.Number, source.number, err)
	}
	return nil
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
	body, err := startedBody(subject, start, live)
	if err != nil {
		return githubapi.Issue{}, err
	}
	labels := append(slices.Clone(start.Labels), webhook.WorkflowBindingLabelPrefix+start.Definition.Name())
	created, err := github.CreateIssue(ctx, issue.credential, repository.Owner, repository.Name, githubapi.CreateIssueRequest{
		Title: start.Title, Body: body, Labels: labels, Marker: marker,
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
