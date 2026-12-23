package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// The bounds of the text that a Turn's prompt inlines, in characters (Q17).
// A text over its bound is cut from its end, and the prompt names the MCP
// tool that reads the rest. The Issue body has no bound of its own: the
// issue input inlines it whole, up to GitHub's 65,536-byte maximum
// (decision 0094).
const (
	// MaxIssueComments bounds the comments of the issue input, whatever
	// their author, which keeps the newest whole comments that fit.
	MaxIssueComments = 16000
	// MaxCommandText bounds the text after a command's line, which the
	// trigger input freezes.
	MaxCommandText = 4000
	// MaxReview bounds the body of the review input with its inline
	// comments.
	MaxReview = 16000
	// MaxResumeComments bounds the Users' comments of the resume context
	// (LL5), which keeps the newest whole comments that fit.
	MaxResumeComments = 16000
)

// TriggerInput is the GitHub provider's record of what a trigger
// occurrence supplies to the inputs of the Stage it activates
// (integration.Trigger.Input), frozen with the activation's request: the
// command of a github_command trigger, with the text after its line, or the
// review of a github_pull_request_review trigger, which the prompt reads
// with its inline comments.
type TriggerInput struct {
	Command *CommandInput `json:"command,omitempty"`
	Review  *ReviewInput  `json:"review,omitempty"`
}

// CommandInput is a trigger command's comment: its ID, its author's login,
// and the text after its command line, bounded to MaxCommandText
// characters, with Truncated set when it was cut.
type CommandInput struct {
	Comment   int64  `json:"comment"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ReviewInput is a review that triggered a Stage, by its ID on the Pull
// Request of its number.
type ReviewInput struct {
	ID          int64 `json:"id"`
	PullRequest int64 `json:"pull_request"`
}

// DecodeTriggerInput decodes the provider's trigger input, or the zero
// TriggerInput for none.
func DecodeTriggerInput(raw json.RawMessage) (TriggerInput, error) {
	var input TriggerInput
	if len(raw) == 0 {
		return input, nil
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return TriggerInput{}, fmt.Errorf("decode the GitHub trigger input: %w", err)
	}
	return input, nil
}

// commandInput is the trigger input of a trigger command: the text after
// its command line, bounded (Q17), and its author.
func commandInput(command webhook.Command, author string) (json.RawMessage, error) {
	text, truncated := truncate(command.Text, MaxCommandText)
	return json.Marshal(TriggerInput{Command: &CommandInput{Comment: command.Comment, Author: author, Text: text, Truncated: truncated}})
}

// reviewInput is the trigger input of a submitted review.
func reviewInput(review webhook.Review, pullRequest int64) (json.RawMessage, error) {
	return json.Marshal(TriggerInput{Review: &ReviewInput{ID: review.ID, PullRequest: pullRequest}})
}

// truncate cuts text to its first limit characters and reports whether it
// cut any.
func truncate(text string, limit int) (string, bool) {
	runes := []rune(text)
	if len(runes) <= limit {
		return text, false
	}
	return string(runes[:limit]), true
}

// characters counts the characters of text.
func characters(text string) int { return len([]rune(text)) }

// inlinedComment is a comment as a prompt reports it: its attribution,
// its body, and when it was written.
type inlinedComment struct {
	author, body string
	created      time.Time
}

// The kinds of a comment's author that the issue input names (decision
// 0094): a GitHub User, either of the deployment's Omnigrex Apps, or any
// other App or bot.
const (
	authorHuman    = "human"
	authorOmnigrex = "Omnigrex"
	authorBot      = "bot"
)

// userComments are the comments of a list that GitHub Users wrote, in
// their order, for the resume context, which reports only what Users wrote
// (LL5). A User's comment that starts with /omnigrex is a User comment like
// any other: the prompt reports it, quoted and attributed, and never parses
// it.
func userComments(comments []githubapi.IssueComment) []inlinedComment {
	var users []inlinedComment
	for _, comment := range comments {
		if comment.User.Type == "User" {
			users = append(users, inlinedComment{author: comment.User.Login, body: comment.Body, created: comment.CreatedAt})
		}
	}
	return users
}

// attributedComments are every comment of a list, in their order, each
// attributed with its author's login and kind (decision 0094): human for a
// GitHub User, Omnigrex for one of apps, the Omnigrex Apps' bot logins,
// and bot for any other author. Nothing in a comment is parsed: the prompt
// reports it quoted, whoever wrote it, and its events never trigger
// (decision 0079).
func attributedComments(comments []githubapi.IssueComment, apps []string) []inlinedComment {
	attributed := make([]inlinedComment, 0, len(comments))
	for _, comment := range comments {
		attributed = append(attributed, inlinedComment{author: fmt.Sprintf("%s (%s)", comment.User.Login, authorKind(comment.User, apps)), body: comment.Body, created: comment.CreatedAt})
	}
	return attributed
}

// authorKind is the kind of the author user (decision 0094): human for a
// GitHub User, Omnigrex for one of apps, the Omnigrex Apps' bot logins,
// and bot for any other author.
func authorKind(user githubapi.User, apps []string) string {
	switch {
	case humanAuthor(user):
		return authorHuman
	case slices.ContainsFunc(apps, func(app string) bool { return strings.EqualFold(app, user.Login) }):
		return authorOmnigrex
	}
	return authorBot
}

// humanAuthor reports whether user is a human, a GitHub User, and not an
// App or another bot.
func humanAuthor(user githubapi.User) bool {
	return user.Type == "User"
}

// newestThatFit returns the newest of comments, oldest first, whose bodies
// fit in limit characters together, and how many older ones it left out.
// When not even the newest fits, it is cut to limit.
func newestThatFit(comments []inlinedComment, limit int) ([]inlinedComment, int, bool) {
	used, first := 0, len(comments)
	for first > 0 && used+characters(comments[first-1].body) <= limit {
		used += characters(comments[first-1].body)
		first--
	}
	if first == len(comments) && first > 0 {
		newest := comments[first-1]
		newest.body, _ = truncate(newest.body, limit)
		return []inlinedComment{newest}, first - 1, true
	}
	return comments[first:], first, false
}

// renderComments renders the newest comments that fit in limit
// characters, each on a line that names its author, with the lines that say
// what the bound cut or left out and the tool that reads it.
func renderComments(text *strings.Builder, comments []inlinedComment, limit int) {
	kept, left, cut := newestThatFit(comments, limit)
	for _, comment := range kept {
		fmt.Fprintf(text, "  - %s wrote: %s\n", comment.author, strconv.Quote(comment.body))
	}
	if cut {
		fmt.Fprintf(text, "  The newest comment was truncated to its first %d characters; read it whole with list_issue_comments.\n", limit)
	}
	if left > 0 {
		fmt.Fprintf(text, "  %d older comments were truncated from this list to keep it within %d characters; read them with list_issue_comments.\n", left, limit)
	}
}

// turnReads are the reads of one Turn's prompt, with the Developer App's
// credential, resolved when first needed, and the Issue's comments, read
// at most once for the issue input and the resume context together.
type turnReads struct {
	provider *Integration
	subject  integration.WorkItemReference
	// workItem is the ID of the Turn's Work Item.
	workItem      string
	credential    string
	issueComments []githubapi.IssueComment
	commentsRead  bool
}

func (reads *turnReads) token(ctx context.Context) (string, error) {
	if reads.credential != "" {
		return reads.credential, nil
	}
	credential, err := reads.provider.credential(ctx, reads.subject.Repository)
	if err != nil {
		return "", err
	}
	reads.credential = credential
	return credential, nil
}

// comments reads the comments of the Issue or Pull Request number.
func (reads *turnReads) comments(ctx context.Context, number int64) ([]githubapi.IssueComment, error) {
	issue := number == reads.subject.Issue.Number
	if issue && reads.commentsRead {
		return reads.issueComments, nil
	}
	token, err := reads.token(ctx)
	if err != nil {
		return nil, err
	}
	repository := reads.subject.Repository
	comments, err := reads.provider.config.GitHub.ListIssueComments(ctx, token, repository.Owner, repository.Name, int(number))
	if err != nil {
		return nil, fmt.Errorf("read the comments of #%d: %w", number, err)
	}
	if issue {
		reads.issueComments, reads.commentsRead = comments, true
	}
	return comments, nil
}

// issueEntry renders the issue input: the Issue's title and its whole
// body, by its author, and the newest of its comments that fit
// MaxIssueComments, oldest first, each attributed with its author's kind
// (decision 0094). An opener that is not a human is attributed with its
// kind too, so a Planned Issue, which a github_issue_create action opened
// through the Developer App, reads as opened by Omnigrex, and the Role
// guidance on Omnigrex-authored text applies to its body. A body that
// Omnigrex wrote, such as a plan that a github_issue_description_update
// action published, is not attributed to the Issue's opener: a line says
// that Omnigrex last wrote it, so the same guidance applies. GitHub does not
// report who edited a body last, so the line also says that a human may have
// edited it since; a human who removes Omnigrex's marker makes it a human
// description again, and any other marker, such as one copied from a
// comment, counts as none.
func (reads *turnReads) issueEntry(ctx context.Context) (string, error) {
	token, err := reads.token(ctx)
	if err != nil {
		return "", err
	}
	repository, number := reads.subject.Repository, reads.subject.Issue.Number
	issue, err := reads.provider.config.GitHub.GetIssue(ctx, token, repository.Owner, repository.Name, int(number))
	if err != nil {
		return "", fmt.Errorf("read Issue #%d: %w", number, err)
	}
	comments, err := reads.comments(ctx, number)
	if err != nil {
		return "", err
	}
	var apps []string
	if !humanAuthor(issue.User) || slices.ContainsFunc(comments, func(comment githubapi.IssueComment) bool { return !humanAuthor(comment.User) }) {
		if apps, err = reads.provider.apps(ctx); err != nil {
			return "", err
		}
	}
	opener := issue.User.Login
	if !humanAuthor(issue.User) {
		opener = fmt.Sprintf("%s (%s)", opener, authorKind(issue.User, apps))
	}
	var text strings.Builder
	fmt.Fprintf(&text, "- Issue #%d %s, opened by %s", number, strconv.Quote(issue.Title), opener)
	if strings.TrimSpace(issue.Body) == "" {
		text.WriteString(", without a body.\n")
	} else {
		fmt.Fprintf(&text, ", with the body %s.\n", strconv.Quote(issue.Body))
	}
	if omnigrexWrote(issue.Body, reads.workItem) {
		text.WriteString("  Omnigrex, not necessarily the Issue's opener, last wrote this description through a Workflow action, such as a published plan; a human may have edited it since.\n")
	}
	if len(comments) == 0 {
		text.WriteString("  It has no comments.\n")
		return text.String(), nil
	}
	text.WriteString("  Its comments, oldest first:\n")
	renderComments(&text, attributedComments(comments, apps), MaxIssueComments)
	return text.String(), nil
}

// omnigrexWrote reports whether body carries the marker of a description
// that github_issue_description_update wrote for the Work Item workItem
// (descriptionMarker). A marker of another Work Item, or of a comment, such
// as one a human copied into the request, does not count, and nor does a
// malformed one.
func omnigrexWrote(body, workItem string) bool {
	return slices.ContainsFunc(githubapi.ParseMarkers(body), func(marker githubapi.Marker) bool {
		return marker.WorkflowID == workItem && strings.HasPrefix(marker.OperationID, descriptionOperation)
	})
}

// commandEntry renders the comment input: the text after the triggering
// command's line, frozen and bounded at its request.
func commandEntry(command CommandInput) string {
	var text strings.Builder
	if strings.TrimSpace(command.Text) == "" {
		fmt.Fprintf(&text, "- The command comment of %s has no text after its command line.\n", command.Author)
		return text.String()
	}
	fmt.Fprintf(&text, "- The text that %s wrote after the command line: %s\n", command.Author, strconv.Quote(command.Text))
	if command.Truncated {
		fmt.Fprintf(&text, "  The text was truncated to its first %d characters; read the whole comment %d with list_issue_comments.\n", MaxCommandText, command.Comment)
	}
	return text.String()
}

// reviewEntry renders the review input: the triggering review's body, by
// its reviewer, and its inline comments, each with its file and line,
// bounded together (Q17).
func (reads *turnReads) reviewEntry(ctx context.Context, review ReviewInput) (string, error) {
	token, err := reads.token(ctx)
	if err != nil {
		return "", err
	}
	repository := reads.subject.Repository
	read, err := reads.provider.config.GitHub.GetPullRequestReview(ctx, token, repository.Owner, repository.Name, int(review.PullRequest), review.ID)
	if err != nil {
		return "", fmt.Errorf("read review %d of Pull Request #%d: %w", review.ID, review.PullRequest, err)
	}
	comments, err := reads.provider.config.GitHub.ListPullRequestReviewComments(ctx, token, repository.Owner, repository.Name, int(review.PullRequest), review.ID)
	if err != nil {
		return "", fmt.Errorf("read the inline comments of review %d of Pull Request #%d: %w", review.ID, review.PullRequest, err)
	}
	var text strings.Builder
	left := MaxReview
	body, cut := truncate(read.Body, left)
	left -= characters(body)
	fmt.Fprintf(&text, "- The review %d by %s of Pull Request #%d, %s at head %s", read.ID, read.User.Login, review.PullRequest, read.State, read.CommitID)
	if strings.TrimSpace(body) == "" {
		text.WriteString(", without a body.\n")
	} else {
		fmt.Fprintf(&text, ", with the body %s.\n", strconv.Quote(body))
	}
	for _, comment := range comments {
		if left == 0 {
			cut = true
			break
		}
		inline, inlineCut := truncate(comment.Body, left)
		left -= characters(inline)
		cut = cut || inlineCut
		// A path may hold any character Git allows, so it is quoted too.
		fmt.Fprintf(&text, "  - Inline comment on %s%s: %s\n", strconv.Quote(comment.Path), lineOf(comment), strconv.Quote(inline))
	}
	if cut {
		fmt.Fprintf(&text, "  The review was truncated to %d characters of its body and inline comments; read it whole with list_pull_request_reviews and list_review_threads.\n", MaxReview)
	}
	return text.String(), nil
}

// lineOf names the line of an inline comment, if it has one.
func lineOf(comment githubapi.ReviewComment) string {
	switch {
	case comment.Line != nil && comment.StartLine != nil && *comment.StartLine != *comment.Line:
		return fmt.Sprintf(" lines %d-%d", *comment.StartLine, *comment.Line)
	case comment.Line != nil:
		return fmt.Sprintf(" line %d", *comment.Line)
	}
	return ""
}

// resumeContext renders what Users wrote on the Issue and on the Pull
// Request the Turn works on after the Human Handoff that the Turn's
// activation resumes from (LL5): their comments, oldest first, bounded,
// each attributed.
func (reads *turnReads) resumeContext(ctx context.Context, since time.Time, pullRequest int64) (string, error) {
	numbers := []int64{reads.subject.Issue.Number}
	if pullRequest > 0 {
		numbers = append(numbers, pullRequest)
	}
	var written []inlinedComment
	for _, number := range numbers {
		comments, err := reads.comments(ctx, number)
		if err != nil {
			return "", err
		}
		// Each comment names where it was written beside its author.
		where := fmt.Sprintf(" on Issue #%d", number)
		if number == pullRequest {
			where = fmt.Sprintf(" on Pull Request #%d", number)
		}
		for _, comment := range userComments(comments) {
			if comment.created.After(since) {
				comment.author += where
				written = append(written, comment)
			}
		}
	}
	slices.SortStableFunc(written, func(left, right inlinedComment) int { return left.created.Compare(right.created) })
	if len(written) == 0 {
		if pullRequest > 0 {
			return fmt.Sprintf("No User commented on Issue #%d or Pull Request #%d since the Human Handoff.\n", reads.subject.Issue.Number, pullRequest), nil
		}
		return fmt.Sprintf("No User commented on Issue #%d since the Human Handoff.\n", reads.subject.Issue.Number), nil
	}
	var text strings.Builder
	text.WriteString("Since the Human Handoff, Users commented, oldest first:\n")
	renderComments(&text, written, MaxResumeComments)
	return text.String(), nil
}
