package github

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// maxLabelLength is GitHub's limit of a label name, in characters.
const maxLabelLength = 50

// CheckStart implements integration.Provider (M7-Q22): no label of a
// Started Work Item is one that Omnigrex owns, such as a binding label or
// omnigrex:run, or an indicator label of the started Workflow, in any
// case, since Omnigrex presents the indicators; and its body, as its Issue
// shows it at its largest (describedSize), fits GitHub's limit of a body, also
// for a Work Item without an Issue, which can get one later.
func (provider *Integration) CheckStart(start integration.WorkItemStart) string {
	indicators := indicatorLabels(start.Definition)
	for _, label := range start.Labels {
		if strings.TrimSpace(label) == "" || utf8.RuneCountInString(label) > maxLabelLength {
			return fmt.Sprintf("the label %q is not a GitHub label name of 1 to %d characters", label, maxLabelLength)
		}
		if owned(label) {
			return fmt.Sprintf("the label %s is one that Omnigrex owns, such as a binding label or %s", label, resumeLabel)
		}
		if indicator, found := indicatorNamed(indicators, label); found {
			return fmt.Sprintf("the label %s is the indicator label of %s in the Workflow `%s`, which Omnigrex presents", label, indicator.owner, start.Definition.Name())
		}
	}
	// The Work Item has no ID yet, but every ID is as long as this one.
	marker, err := longestMarker(uuid.Nil.String())
	if err != nil {
		return err.Error()
	}
	if size := describedSize(start.Body, marker); size > githubapi.MaxPostedBodyLength {
		return fmt.Sprintf("the body is too large: an Issue of it would publish it in %d bytes, over GitHub's limit of %d bytes; shorten it by at least %d bytes, since Omnigrex never cuts it",
			size, githubapi.MaxPostedBodyLength, size-githubapi.MaxPostedBodyLength)
	}
	return ""
}

// nameOf names a Work Item in a text on GitHub: by its Linked Issue, which
// GitHub links, or by its own name.
func nameOf(workItem integration.WorkItemReference) string {
	if linked(workItem) {
		return fmt.Sprintf("#%d", workItem.Issue.Number)
	}
	return repository.WorkItemName(workItem.Number)
}

// report comments text on the Source Issue once under operation, and returns
// the comment's text. The conversation alone tells it for a Source Work Item
// without a Linked Issue.
func (provider *Integration) report(ctx context.Context, workItem integration.WorkItemReference, operation, text string) (string, error) {
	if !linked(workItem) {
		return text, nil
	}
	source, err := provider.issue(ctx, "", workItem, 0)
	if err != nil {
		return "", permanent(err)
	}
	posted, err := source.comment(ctx, workItem.ID, operation, fixedText(text))
	return posted, lasting(err)
}

// ReportOpenStarted implements integration.Provider (M7-Q72): it comments
// on the closed Source Issue, once under the report's key, with the name of
// each Started Work Item that stays open, and says that closing the Source
// Issue closed none of them. A Source Issue that is gone, that the
// App may no longer comment on, or that refuses the comment as GitHub
// refuses one on a locked conversation (422), is integration.ErrPermanent.
func (provider *Integration) ReportOpenStarted(ctx context.Context, report integration.OpenStartedReport) (string, error) {
	lines := []string{"This " + subjectNoun(report.Source) + " was closed, but closing it closes none of the Work Items that Omnigrex started from it. These stay open and continue:", ""}
	for _, open := range report.Open {
		lines = append(lines, fmt.Sprintf("- %s, `%s` in the Workflow `%s`", repository.WorkItemName(open.Number), open.Key, open.Workflow))
	}
	lines = append(lines, "", "Close each one whose work should stop.")
	return provider.report(ctx, report.Source, report.Key, strings.Join(lines, "\n"))
}

// NameSubject implements integration.Provider: a Linked Issue by its number.
func (*Integration) NameSubject(issue Issue) string { return fmt.Sprintf("Issue #%d", issue.Number) }

// SubjectKind implements integration.Provider.
func (*Integration) SubjectKind() string { return "Issue" }

// SubjectURL implements integration.Provider: GitHub shows the Issues of a
// repository below the address that its Git remote has, too.
func (provider *Integration) SubjectURL(repository Repository, issue Issue) string {
	remote, err := provider.config.RemoteBase.RepositoryURL(repository.Owner, repository.Name)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s/issues/%d", strings.TrimSuffix(remote, ".git"), issue.Number)
}

// NameChangeProposal implements integration.Provider: a Pull Request by its
// number, with the address that GitHub gave for it.
func (*Integration) NameChangeProposal(reference json.RawMessage) (name, url string) {
	pullRequest, err := DecodePullRequest(reference)
	if err != nil || httpsLink(pullRequest.URL) == "" {
		return "", ""
	}
	return fmt.Sprintf("Pull Request #%d", pullRequest.Number), pullRequest.URL
}
