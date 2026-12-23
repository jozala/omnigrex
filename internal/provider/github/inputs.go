package github

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// MaxReview bounds the body of the review input with its inline comments, as
// a Turn's prompt inlines them, in characters (Q17). A text over its bound is
// cut from its end, and the prompt names the MCP tool that reads the rest.
const MaxReview = 16000

// TriggerInput is the GitHub provider's record of what a trigger
// occurrence supplies to the inputs of the Stage it activates
// (integration.Trigger.Input), frozen with the activation's request: the
// core's own of an action, or the review of a github_pull_request_review
// trigger, which the prompt reads with its inline comments.
type TriggerInput struct {
	integration.TriggerInput
	Review *ReviewInput `json:"review,omitempty"`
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

// humanAuthor reports whether user is a human, a GitHub User, and not an
// App or another bot.
func humanAuthor(user githubapi.User) bool {
	return user.Type == "User"
}

// turnReads are the reads of one Turn's prompt, with the Developer App's
// credential, resolved when first needed.
type turnReads struct {
	provider   *Integration
	subject    integration.WorkItemReference
	credential string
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

// commandEntry renders the comment input: the text that a person gave the
// triggering action, after the command line of a comment or in Omnigrex,
// frozen and bounded at its request.
func commandEntry(command integration.ActionInput) string {
	none, given, whole := "The command comment of %s has no text after its command line.", "The text that %s wrote after the command line", fmt.Sprintf("the whole comment %d", command.Comment)
	if command.Comment == 0 {
		none, given, whole = "%s ran the action without a text.", "The text that %s gave the action", "the whole entry of the action"
	}
	var text strings.Builder
	if strings.TrimSpace(command.Text) == "" {
		fmt.Fprintf(&text, "- "+none+"\n", command.Author)
		return text.String()
	}
	fmt.Fprintf(&text, "- "+given+": %s\n", command.Author, strconv.Quote(command.Text))
	if command.Truncated {
		fmt.Fprintf(&text, "  The text was truncated to its first %d characters; read %s with list_conversation.\n", integration.MaxActionText, whole)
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
