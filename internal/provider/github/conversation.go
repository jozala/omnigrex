package github

import (
	"context"
	"encoding/json"
	"fmt"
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

// texts are the title and description of issue, written by its opener. They
// leave out what Omnigrex adds to an Issue's body (addedBlock).
func (provider *Integration) texts(ctx context.Context, issue githubapi.Issue) (repository.TextRevision, error) {
	author, err := provider.person(ctx, issue.User)
	if err != nil {
		return repository.TextRevision{}, err
	}
	return repository.TextRevision{Title: stored(issue.Title), Description: description(stored(issue.Body)), Author: author, At: issue.CreatedAt, Updated: issue.UpdatedAt}, nil
}

// commentEntry is the entry that ingests comment, and, for a comment that an
// Omnigrex App posted, the Work Item that its marker names. Its time is that of
// GitHub, as a Review's is, also when GitHub's clock is ahead (UI-Q42).
func (provider *Integration) commentEntry(ctx context.Context, comment githubapi.IssueComment) (repository.Entry, string, error) {
	author, text, origin, err := provider.written(ctx, comment.User, comment.Body)
	if err != nil {
		return repository.Entry{}, "", err
	}
	entry := repository.Entry{
		Kind: repository.EntryMessage, Author: author, At: comment.CreatedAt, Text: text,
		CommentID: comment.ID, URL: comment.HTMLURL, Updated: comment.UpdatedAt,
	}
	if entry.Updated.IsZero() {
		entry.Updated = entry.At
	}
	return entry, origin, nil
}

// written is the author and the text of the body that user wrote, and, for
// what an Omnigrex App posted, the Work Item that its marker names.
func (provider *Integration) written(ctx context.Context, user githubapi.User, body string) (author repository.Person, text, origin string, err error) {
	if author, err = provider.person(ctx, user); err != nil {
		return repository.Person{}, "", "", err
	}
	text = stored(body)
	if author.Kind != repository.PersonOmnigrex {
		return author, text, "", nil
	}
	if markers := githubapi.ParseMarkers(body); len(markers) == 1 {
		origin = markers[0].WorkflowID
	}
	return author, unmarked(text), origin, nil
}

// onPullRequest is a Comment, still without its entry, on pullRequest. It
// concerns the Work Item that is associated with the Pull Request, or else the
// one whose agent opened it, which the marker of an Omnigrex App names
// (claimedBy).
func (intake *Intake) onPullRequest(ctx context.Context, repository webhook.Repository, pullRequest githubapi.Issue) (integration.Comment, error) {
	number := int64(pullRequest.Number)
	claimed, err := intake.claimedBy(ctx, pullRequest)
	if err != nil {
		return integration.Comment{}, err
	}
	comment := integration.Comment{WorkItem: integration.WorkItemReference{ID: claimed, Repository: Repository(repository)}}
	if comment.ChangeProposal, err = json.Marshal(ChangeProposalReference{Repository: Repository(repository), Number: number}); err != nil {
		return integration.Comment{}, err
	}
	comment.Associated, err = numberedPullRequest(number)
	return comment, err
}

// IngestComment implements webhook.Conversation. While GitHub
// collaboration is off, a comment on an Issue is not recorded, and no command in it
// acts.
func (intake *Intake) IngestComment(ctx context.Context, event webhook.CommentEvent) (bool, error) {
	if intake.provider.config.CollaborationOff && !event.OnPullRequest {
		return false, nil
	}
	comment := integration.Comment{WorkItem: integration.WorkItemReference{
		Repository: Repository(event.Repository), Issue: Issue{ID: event.Issue.ID, Number: int64(event.Issue.Number)},
	}}
	if event.OnPullRequest {
		var err error
		if comment, err = intake.onPullRequest(ctx, event.Repository, event.Issue); err != nil {
			return false, err
		}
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

// reviewOperation is the operation of the entry that records the native review
// id.
func reviewOperation(id int64) string { return fmt.Sprintf("github-review-%d", id) }

// IngestReview implements webhook.Conversation. The verdict and the commit are
// those that the event of the submission tells, since GitHub reports neither of
// a review that was dismissed. The text and the inline comments, which that
// event lacks, are read as they are now, so an edit that is delivered before
// the submission is not lost.
func (intake *Intake) IngestReview(ctx context.Context, event webhook.ReviewEvent) error {
	comment, err := intake.onPullRequest(ctx, event.Repository, event.PullRequest)
	if err != nil {
		return err
	}
	native := event.Review
	author, submitted, origin, err := intake.provider.written(ctx, native.User, native.Body)
	if err != nil {
		return err
	}
	comment.Origin = origin
	comment.Entry = repository.Entry{
		Kind: repository.EntryReview, Author: author, At: native.SubmittedAt, Operation: reviewOperation(native.ID), URL: native.HTMLURL,
		ChangeProposal: int64(event.PullRequest.Number), Edited: event.Action == "edited",
	}
	return intake.core.IngestReview(ctx, comment, func(ctx context.Context, entry *repository.Entry) error {
		subject, number := Repository(event.Repository), event.PullRequest.Number
		credential, err := intake.provider.credential(ctx, subject)
		if err != nil {
			return err
		}
		github := intake.provider.config.GitHub
		current, err := github.GetPullRequestReview(ctx, credential, subject.Owner, subject.Name, number, native.ID)
		if err != nil {
			return fmt.Errorf("read review %d of Pull Request #%d: %w", native.ID, number, err)
		}
		if entry.Text = stored(current.Body); author.Kind == repository.PersonOmnigrex {
			entry.Text = unmarked(entry.Text)
		}
		if entry.Edited {
			return nil
		}
		entry.Edited = entry.Text != submitted
		inline, err := github.ListPullRequestReviewComments(ctx, credential, subject.Owner, subject.Name, number, native.ID)
		if err != nil {
			return fmt.Errorf("read the inline comments of review %d of Pull Request #%d: %w", native.ID, number, err)
		}
		entry.Review = &repository.Review{Verdict: native.State, Commit: native.CommitID}
		for _, comment := range inline {
			// One that has no text, or names no file, says nothing.
			if recorded := inlineComment(comment); recorded.Fault() == "" {
				entry.Review.Comments = append(entry.Review.Comments, recorded)
			}
		}
		return nil
	})
}

// inlineComment records comment on the lines of the commit that its review
// judged, which the original lines are, also once the comment is outdated; or
// on the whole file, for which GitHub reports line 1 too, and as which a
// comment on lines that no record can hold is recorded.
func inlineComment(comment githubapi.ReviewComment) repository.InlineComment {
	recorded := repository.InlineComment{Path: stored(comment.Path), Side: repository.ReviewSideRight, Text: stored(comment.Body)}
	if comment.Side == repository.ReviewSideLeft {
		recorded.Side = comment.Side
	}
	wholeFile := recorded
	line, start := comment.OriginalLine, comment.OriginalStartLine
	if line == nil {
		line, start = comment.Line, comment.StartLine
	}
	if line == nil || comment.SubjectType == "file" {
		return recorded
	}
	recorded.StartLine, recorded.Line = *line, *line
	if start != nil {
		recorded.StartLine = *start
		if comment.StartSide != recorded.Side {
			recorded.StartSide = comment.StartSide
		}
	}
	if recorded.Fault() != "" {
		return wholeFile
	}
	return recorded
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
// who edited the Issue, and only what the edit changed is told. An edit by
// Omnigrex is none: what it writes there is what the Work Item says already.
// While GitHub collaboration is off, no edit is one.
func (intake *Intake) IngestEdit(ctx context.Context, event webhook.IssueEdit) error {
	if intake.provider.config.CollaborationOff {
		return nil
	}
	editor, err := intake.provider.person(ctx, event.Editor)
	if err != nil || editor.Kind == repository.PersonOmnigrex {
		return err
	}
	texts := integration.IssueTexts{Author: editor, Updated: event.Issue.UpdatedAt}
	if title := stored(event.Issue.Title); event.TitleEdited && title != "" {
		texts.Title = &title
	}
	if event.BodyBefore != nil {
		body := description(stored(event.Issue.Body))
		texts.Description = &body
	}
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
