package github

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

var _ webhook.Conversation = (*Intake)(nil)

// person is the author of what user wrote, by its login and numeric ID
// (UI-Q18): a GitHub User, one of the Omnigrex Apps, which is Omnigrex, or
// any other App or bot. What a deleted account wrote, which GitHub reports
// without one, is by the User ghost, as GitHub shows it.
func (provider *Integration) person(ctx context.Context, user githubapi.User) (repository.Person, error) {
	author := repository.Person{Kind: repository.PersonGitHubUser, Name: user.Login, ExternalID: strconv.FormatInt(user.ID, 10)}
	switch {
	case user.Login == "":
		author.Name, author.ExternalID = "ghost", ""
	case !humanAuthor(user):
		apps, err := provider.apps(ctx)
		if err != nil {
			return repository.Person{}, err
		}
		author.Kind = repository.PersonBot
		if ownLogin(apps, user.Login) {
			author.Kind = repository.PersonOmnigrex
		}
	}
	return author, nil
}

// stored is text as the conversation stores it: without NUL characters, as
// what an agent reads (mcp), since PostgreSQL stores none.
func stored(text string) string { return strings.ReplaceAll(text, "\x00", "") }

// omnigrexMarker is an Omnigrex marker with the blank lines before it.
var omnigrexMarker = regexp.MustCompile(`\s*<!-- omnigrex:v1 [^>]*-->`)

// unmarked is text without the Omnigrex markers it carries.
func unmarked(text string) string { return omnigrexMarker.ReplaceAllString(text, "") }

// originLines are the lines with which Omnigrex starts the Issue of a Started
// Work Item: they link the Issues of its Source Work Item and of those it
// depends on (startedBody).
var originLines = regexp.MustCompile(`^Started from #[0-9]+\.(\r?\n|$)(Depends on #[0-9]+\.(\r?\n|$))*\s*`)

// texts are the title and description of issue, written by its opener. They
// leave out what Omnigrex adds to an Issue's body: its markers, and, on
// the Issue of a Started Work Item, the lines that link its Source.
func (provider *Integration) texts(ctx context.Context, issue githubapi.Issue) (repository.TextRevision, error) {
	author, err := provider.person(ctx, issue.User)
	if err != nil {
		return repository.TextRevision{}, err
	}
	description := unmarked(stored(issue.Body))
	if author.Kind == repository.PersonOmnigrex {
		description = originLines.ReplaceAllString(description, "")
	}
	return repository.TextRevision{Title: stored(issue.Title), Description: description, Author: author, At: issue.CreatedAt, Updated: issue.UpdatedAt}, nil
}

// commentEntry is the entry that ingests comment, and, for a comment that an
// Omnigrex App posted, the Work Item that its marker names.
func (provider *Integration) commentEntry(ctx context.Context, comment githubapi.IssueComment) (repository.Entry, string, error) {
	author, err := provider.person(ctx, comment.User)
	if err != nil {
		return repository.Entry{}, "", err
	}
	entry := repository.Entry{
		Kind: repository.EntryMessage, Author: author, At: comment.CreatedAt, Text: stored(comment.Body),
		CommentID: comment.ID, URL: comment.HTMLURL, Updated: comment.UpdatedAt,
	}
	if entry.Updated.IsZero() {
		entry.Updated = entry.At
	}
	if author.Kind != repository.PersonOmnigrex {
		return entry, "", nil
	}
	origin := ""
	if markers := githubapi.ParseMarkers(comment.Body); len(markers) == 1 {
		origin = markers[0].WorkflowID
	}
	entry.Text = unmarked(entry.Text)
	return entry, origin, nil
}

// IngestComment implements webhook.Conversation. A comment on a Pull Request
// concerns the Work Item that is associated with it, or else the one whose
// agent opened it, which the marker of an Omnigrex App names (claimedBy).
func (intake *Intake) IngestComment(ctx context.Context, event webhook.CommentEvent) (bool, error) {
	comment := integration.Comment{WorkItem: integration.WorkItemReference{Repository: Repository(event.Repository)}}
	if event.OnPullRequest {
		claimed, err := intake.claimedBy(ctx, event.Issue)
		if err != nil {
			return false, err
		}
		comment.WorkItem.ID = claimed
		if comment.ChangeProposal, err = json.Marshal(ChangeProposalReference{Repository: Repository(event.Repository), Number: int64(event.Issue.Number)}); err != nil {
			return false, err
		}
		if comment.Associated, err = numberedPullRequest(int64(event.Issue.Number)); err != nil {
			return false, err
		}
	} else {
		comment.WorkItem.Issue = Issue{ID: event.Issue.ID, Number: int64(event.Issue.Number)}
	}
	entry, origin, err := intake.provider.commentEntry(ctx, event.Comment)
	if err != nil {
		return false, err
	}
	if event.OnPullRequest {
		entry.ChangeProposal = int64(event.Issue.Number)
	}
	switch event.Action {
	case "edited":
		entry.Edited = true
	case "deleted":
		entry.Deleted, entry.Text = true, ""
	}
	comment.Entry, comment.Origin = entry, origin
	recorded, ingested, err := intake.core.Ingest(ctx, comment)
	if err != nil {
		return false, err
	}
	return !ingested || !recorded.Backfilled && !recorded.Deleted, nil
}

// claimedBy is the ID of the Work Item whose agent opened the Pull Request
// that pullRequest is, by the marker of an Omnigrex App, or "".
func (intake *Intake) claimedBy(ctx context.Context, pullRequest githubapi.Issue) (string, error) {
	markers := githubapi.ParseMarkers(pullRequest.Body)
	if humanAuthor(pullRequest.User) || len(markers) != 1 || markers[0].AgentParticipantID == "" {
		return "", nil
	}
	opener, err := intake.provider.person(ctx, pullRequest.User)
	if err != nil || opener.Kind != repository.PersonOmnigrex {
		return "", err
	}
	return markers[0].WorkflowID, nil
}

// IngestEdit implements webhook.Conversation: the author of the revision is
// who edited the Issue, now when GitHub tells no time.
func (intake *Intake) IngestEdit(ctx context.Context, event webhook.IssueEdit) error {
	texts, err := intake.provider.texts(ctx, event.Issue)
	if err != nil || texts.Title == "" {
		return err
	}
	if texts.Author, err = intake.provider.person(ctx, event.Editor); err != nil {
		return err
	}
	texts.At = event.Issue.UpdatedAt
	return intake.core.EditTexts(ctx, integration.WorkItemReference{Repository: Repository(event.Repository), Issue: Issue{ID: event.Issue.ID, Number: int64(event.Issue.Number)}}, texts)
}

// RecordInput implements webhook.Conversation: an accepted input makes the
// comment that gave it the entry of the input, and a rejected one is a
// refusal of Omnigrex's. Either carries the operation of the receipt's
// marker, so the published receipt is no entry of its own.
func (intake *Intake) RecordInput(ctx context.Context, workItemID string, comment githubapi.IssueComment, command string, receipt collaboration.Receipt) error {
	operation := webhook.ReceiptOperation(receipt)
	if receipt.ResponseID == "" {
		return intake.core.Record(ctx, workItemID, repository.Entry{
			Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson, Text: receipt.Feedback, Operation: operation,
		})
	}
	entry, _, err := intake.provider.commentEntry(ctx, comment)
	if err != nil {
		return err
	}
	entry.Kind, entry.Text, entry.Input, entry.Operation = repository.InputEntryKind(command), "", receipt.ResponseID, operation
	return intake.core.Record(ctx, workItemID, entry)
}
