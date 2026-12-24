package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
)

type CollaborationHandler interface {
	HandleCollaboration(context.Context, Claim) (bool, error)
}

// CollaborationStore is the Work Item collaboration that Issue comments
// reach. FindCollaborationWorkItem resolves the Work Item whose
// collaboration is bound to a channel, such as an Issue's
// (identity.IssueChannel),
// or "" when none is.
type CollaborationStore interface {
	FindCollaborationWorkItem(context.Context, repository.CollaborationChannel) (string, error)
	// AdmitHumanInput admits one human input and returns its receipt; the
	// zero Receipt records that the Work Item ignored the input silently.
	AdmitHumanInput(context.Context, collaboration.HumanInput) (collaboration.Receipt, error)
	ReserveCollaborationReceipt(context.Context, string, string, collaboration.RenderedPublication) (collaboration.RenderedPublication, uint64, error)
	RejectCollaborationReceipt(context.Context, string, string, uint64) error
}
type CollaborationAPI interface {
	CanDecideWorkItem(context.Context, string, string, string, string, int64) (bool, error)
	ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error)
	CreateIssueComment(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.IssueComment, error)
}
type CollaborationCredentials interface {
	RepositoryCredential(context.Context, string, string, int64) (string, error)
}

// TriggerCommands reports whether a Work Item's Workflow subscribes a
// trigger command (plan section 3.5): a Stage of the Definition it matches
// triggers on it. WorkflowTriggerCommands lists every trigger command of
// the Work Item's Workflow with the Stage it runs, which the feedback for an
// invalid command lists (M7-Q61).
type TriggerCommands interface {
	SubscribesTriggerCommand(ctx context.Context, workItemID, name string) (bool, error)
	WorkflowTriggerCommands(ctx context.Context, workItemID string) ([]collaboration.TriggerCommand, error)
}

// Conversation takes what people write on GitHub into the conversations of
// the Work Items (UI-Q6).
type Conversation interface {
	// IngestComment records a comment that was created, edited, or deleted,
	// and reports whether a command in it may act: one that was written
	// before its Work Item existed, or that was deleted since, never does.
	IngestComment(ctx context.Context, comment CommentEvent) (acts bool, err error)
	// IngestReview records a review of a Pull Request that was submitted, or
	// whose text was edited (UI-Q25).
	IngestReview(ctx context.Context, review ReviewEvent) error
	// IngestEdit records an edit of the title or the body of an Issue.
	IngestEdit(ctx context.Context, edit IssueEdit) error
	// RecordInput records that comment gave the human input of receipt, or
	// that it was rejected.
	RecordInput(ctx context.Context, workItemID string, comment githubapi.IssueComment, command string, receipt collaboration.Receipt) error
}

// CommentEvent is an issue_comment event: the comment as it is now, on Issue,
// or on the Pull Request that Issue is.
type CommentEvent struct {
	Repository    Repository
	Action        string
	Issue         githubapi.Issue
	OnPullRequest bool
	Comment       githubapi.IssueComment
}

// ReviewEvent is a pull_request_review event: the review as Action left it, on
// the Pull Request that PullRequest is.
type ReviewEvent struct {
	Repository  Repository
	Action      string
	PullRequest githubapi.Issue
	Review      githubapi.Review
}

// IssueEdit is an issues.edited event: the Issue as Editor left it, whether its
// title was edited, and its body before, or nil when that was not edited.
type IssueEdit struct {
	Repository  Repository
	Issue       githubapi.Issue
	Editor      githubapi.User
	TitleEdited bool
	BodyBefore  *string
}

// ReceiptOperation is the operation of the marker of the comment that
// publishes receipt.
func ReceiptOperation(receipt collaboration.Receipt) string {
	return strings.TrimPrefix(receipt.ID, "A")
}

// IssueCollaboration translates new Issue commands to the same application
// ingestion operation that another transport can call. It never prompts a Session.
//
// Triggers, if set, decides which trigger commands are the coordinator's: a
// trigger command that the Work Item's Workflow subscribes passes on to
// Normalize, and any other one is an invalid command that gets the
// collaboration feedback, as before V5 (V5 r1 D11), which also lists the
// Workflow's trigger commands (M7-Q61). Without it every trigger command
// passes on.
type IssueCollaboration struct {
	Store       CollaborationStore
	API         CollaborationAPI
	Credentials CollaborationCredentials
	Triggers    TriggerCommands
	// Conversation, if set, gets every comment, every review, and every edit of
	// an Issue before a command or a verdict in it is considered.
	Conversation Conversation
}

func (adapter *IssueCollaboration) HandleCollaboration(ctx context.Context, claim Claim) (bool, error) {
	if claim.EventName == "issues" && claim.Action == "edited" {
		return true, adapter.ingestEdit(ctx, claim)
	}
	if claim.EventName == "pull_request_review" {
		// The verdict of a submitted review passes on to Normalize, since it
		// may be a trigger.
		return false, adapter.ingestReview(ctx, claim)
	}
	if claim.EventName != "issue_comment" {
		return false, nil
	}
	acts, err := adapter.ingestComment(ctx, claim)
	if err != nil || !acts {
		return true, err
	}
	// Edits/deletions, including changes to an accepted command, act on
	// nothing beyond the conversation.
	if claim.Action != "created" {
		return true, nil
	}
	var payload struct {
		Action     string `json:"action"`
		Repository struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Owner struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repository"`
		Issue struct {
			ID          int64           `json:"id"`
			Number      int64           `json:"number"`
			PullRequest json.RawMessage `json:"pull_request"`
		} `json:"issue"`
		Sender struct {
			ID int64 `json:"id"`
		} `json:"sender"`
		Comment struct {
			ID        int64     `json:"id"`
			Body      string    `json:"body"`
			HTMLURL   string    `json:"html_url"`
			CreatedAt time.Time `json:"created_at"`
			User      struct {
				ID    int64  `json:"id"`
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
		} `json:"comment"`
	}
	if json.Unmarshal(claim.Payload, &payload) != nil || payload.Action != claim.Action {
		return true, ErrMalformedPayload
	}
	// A trigger command is the coordinator's (plan section 3.5), so it
	// passes on to Normalize without a receipt or a reply, unless the Work
	// Item's Workflow subscribes no such command.
	trigger, isTrigger := TriggerCommand(payload.Comment.Body)
	if isTrigger && adapter.Triggers == nil {
		return false, nil
	}
	command, recognized := ParseCollaborationCommand(claim.EventName, claim.Action, payload.Comment.Body)
	if !recognized && !isTrigger {
		return true, nil
	}
	if payload.Repository.ID != claim.RepositoryID || payload.Repository.Name != claim.RepositoryName || payload.Repository.Owner.Login != claim.RepositoryOwner || payload.Issue.ID != claim.IssueID || payload.Issue.Number != claim.IssueNumber || payload.Comment.ID <= 0 || payload.Comment.CreatedAt.IsZero() || payload.Comment.User.ID <= 0 || payload.Comment.User.Login == "" || payload.Sender.ID != payload.Comment.User.ID {
		return true, ErrMalformedPayload
	}
	// On a Pull Request, a trigger command passes on to Normalize, since
	// only the coordinator knows whether the Pull Request is the Work Item's
	// Change Proposal and a Stage subscribes the command there (Q16); every
	// other command is ignored silently, since the clarification channel
	// is the Issue (decision 0055).
	if len(payload.Issue.PullRequest) > 0 && string(payload.Issue.PullRequest) != "null" {
		return !isTrigger, nil
	}
	// Bot commands are never admitted, including a command copied into an App comment.
	if payload.Comment.User.Type != "User" {
		return true, nil
	}
	channel, err := identity.IssueChannel(claim.RepositoryID, claim.IssueID)
	if err != nil {
		return true, fmt.Errorf("%w: %w", ErrMalformedPayload, err)
	}
	workItemID, err := adapter.Store.FindCollaborationWorkItem(ctx, channel)
	if err != nil {
		return true, err
	}
	if workItemID == "" {
		return true, nil
	}
	if isTrigger {
		subscribed, err := adapter.Triggers.SubscribesTriggerCommand(ctx, workItemID, trigger)
		if err != nil {
			return true, err
		}
		if subscribed {
			return false, nil
		}
		command = collaboration.Command{Kind: "invalid", Body: afterCommandLine(payload.Comment.Body)}
	}
	credential, err := adapter.Credentials.RepositoryCredential(ctx, claim.RepositoryOwner, claim.RepositoryName, claim.RepositoryID)
	if err != nil {
		return true, err
	}
	authorized, err := adapter.API.CanDecideWorkItem(ctx, credential, claim.RepositoryOwner, claim.RepositoryName, payload.Comment.User.Login, payload.Comment.User.ID)
	if err != nil {
		return true, err
	}
	// A command by an actor below write permission is no human input: it is
	// ignored without a receipt, as every unauthorized actor causes no
	// Omnigrex effect (Q16).
	if !authorized {
		return true, nil
	}
	input := collaboration.HumanInput{SourceSequence: uint64(payload.Comment.ID), WorkItemID: workItemID, Command: command, Actor: collaboration.Actor{ID: fmt.Sprint(payload.Comment.User.ID), Name: payload.Comment.User.Login}, Source: collaboration.Source{Channel: "github", ID: fmt.Sprint(payload.Comment.ID), URL: payload.Comment.HTMLURL}, At: claim.ReceivedAt}
	// The feedback for an invalid command lists the trigger commands of the
	// Work Item's Workflow (M7-Q61).
	if command.Kind == "invalid" && adapter.Triggers != nil {
		if input.TriggerCommands, err = adapter.Triggers.WorkflowTriggerCommands(ctx, workItemID); err != nil {
			return true, err
		}
	}
	receipt, err := adapter.Store.AdmitHumanInput(ctx, input)
	if err != nil {
		return true, err
	}
	// A Work Item that admits no input, such as one without an active
	// Attempt, ignores it silently: the zero Receipt publishes nothing.
	if receipt.ID == "" {
		return true, nil
	}
	if adapter.Conversation != nil {
		comment, err := commentOf(claim)
		if err != nil {
			return true, err
		}
		if err := adapter.Conversation.RecordInput(ctx, workItemID, comment.Comment, command.Kind, receipt); err != nil {
			return true, err
		}
	}
	return true, adapter.PublishReceipt(ctx, workItemID, receipt, credential, claim.RepositoryOwner, claim.RepositoryName, int(claim.IssueNumber))
}

// commentOf reads the comment of an issue_comment event.
func commentOf(claim Claim) (CommentEvent, error) {
	var payload struct {
		Issue struct {
			githubapi.Issue
			PullRequest json.RawMessage `json:"pull_request"`
		} `json:"issue"`
		Comment githubapi.IssueComment `json:"comment"`
	}
	if json.Unmarshal(claim.Payload, &payload) != nil || payload.Issue.ID != claim.IssueID || int64(payload.Issue.Number) != claim.IssueNumber ||
		payload.Comment.ID <= 0 || payload.Comment.HTMLURL == "" || payload.Comment.CreatedAt.IsZero() {
		return CommentEvent{}, ErrMalformedPayload
	}
	return CommentEvent{
		Repository: repositoryOf(claim), Action: claim.Action, Issue: payload.Issue.Issue, Comment: payload.Comment,
		OnPullRequest: len(payload.Issue.PullRequest) > 0 && string(payload.Issue.PullRequest) != "null",
	}, nil
}

func repositoryOf(claim Claim) Repository {
	return Repository{ID: claim.RepositoryID, Owner: claim.RepositoryOwner, Name: claim.RepositoryName}
}

// ingestComment records the comment of an issue_comment event and reports
// whether a command in it may act.
func (adapter *IssueCollaboration) ingestComment(ctx context.Context, claim Claim) (bool, error) {
	if adapter.Conversation == nil || claim.Action != "created" && claim.Action != "edited" && claim.Action != "deleted" {
		return true, nil
	}
	comment, err := commentOf(claim)
	if err != nil {
		return false, err
	}
	return adapter.Conversation.IngestComment(ctx, comment)
}

// ingestReview records the review of a pull_request_review event. A dismissal
// changes nothing of what the reviewer judged (UI-Q53).
func (adapter *IssueCollaboration) ingestReview(ctx context.Context, claim Claim) error {
	if adapter.Conversation == nil || claim.Action != "submitted" && claim.Action != "edited" {
		return nil
	}
	var payload struct {
		PullRequest githubapi.Issue  `json:"pull_request"`
		Review      githubapi.Review `json:"review"`
	}
	if json.Unmarshal(claim.Payload, &payload) != nil || payload.PullRequest.Number <= 0 || payload.Review.ID <= 0 ||
		payload.Review.State == "" || payload.Review.CommitID == "" || payload.Review.HTMLURL == "" || payload.Review.SubmittedAt.IsZero() {
		return ErrMalformedPayload
	}
	return adapter.Conversation.IngestReview(ctx, ReviewEvent{Repository: repositoryOf(claim), Action: claim.Action, PullRequest: payload.PullRequest, Review: payload.Review})
}

// ingestEdit records the edit of an issues.edited event.
func (adapter *IssueCollaboration) ingestEdit(ctx context.Context, claim Claim) error {
	if adapter.Conversation == nil {
		return nil
	}
	var payload struct {
		Issue   githubapi.Issue `json:"issue"`
		Sender  githubapi.User  `json:"sender"`
		Changes struct {
			Title *struct{} `json:"title"`
			Body  *struct {
				From string `json:"from"`
			} `json:"body"`
		} `json:"changes"`
	}
	if json.Unmarshal(claim.Payload, &payload) != nil || payload.Issue.ID != claim.IssueID || int64(payload.Issue.Number) != claim.IssueNumber || payload.Issue.ID <= 0 {
		return ErrMalformedPayload
	}
	edit := IssueEdit{Repository: repositoryOf(claim), Issue: payload.Issue, Editor: payload.Sender, TitleEdited: payload.Changes.Title != nil}
	if payload.Changes.Body != nil {
		edit.BodyBefore = &payload.Changes.Body.From
	}
	return adapter.Conversation.IngestEdit(ctx, edit)
}

// PublishReceipt publishes the exact reserved acknowledgment of one human
// input receipt on the Work Item Issue, reconciling an uncertain earlier post
// before posting again.
func (adapter *IssueCollaboration) PublishReceipt(ctx context.Context, workItemID string, receipt collaboration.Receipt, credential, owner, repository string, issue int) error {
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItemID, OperationID: ReceiptOperation(receipt)})
	if err != nil {
		return err
	}

	// Read-only failures must not consume POST ownership. Once reserved, a
	// contender may only reconcile uncertainty. A proven rejection can release
	// that exact attempt under the same serialized receipt boundary.
	comments, err := adapter.API.ListIssueComments(ctx, credential, owner, repository, issue)
	if err != nil {
		return err
	}
	artifact, attempt, err := adapter.Store.ReserveCollaborationReceipt(ctx, workItemID, receipt.ID, collaboration.RenderedPublication{Body: githubapi.JoinPostedBody(receipt.Feedback, marker), Marker: marker})
	if err != nil {
		return err
	}
	for _, comment := range comments {
		if comment.Body == artifact.Body {
			return nil
		}
	}
	if attempt == 0 {
		return errors.New("acknowledgment publication is uncertain; the reserved exact artifact has not been observed")
	}
	_, err = adapter.API.CreateIssueComment(ctx, credential, owner, repository, issue, githubapi.CommentRequest{Body: artifact.Body})
	if err != nil && receiptPostDefinitelyRejected(err) {
		if releaseErr := adapter.Store.RejectCollaborationReceipt(ctx, workItemID, receipt.ID, attempt); releaseErr != nil {
			return errors.Join(err, releaseErr)
		}
	}
	return err
}

// Only explicit client rejections establish non-application. Timeouts, server
// failures and transport/decoding failures retain uncertainty and POST ownership.
func receiptPostDefinitelyRejected(err error) bool {
	switch githubapi.SafeFailureDiagnostics(err).HTTPStatus {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusGone, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

// afterCommandLine returns the text of a comment body after its first
// nonblank line, the command line.
func afterCommandLine(body string) string {
	lines := strings.SplitAfter(body, "\n")
	for index, line := range lines {
		if strings.TrimSpace(line) != "" {
			return strings.Join(lines[index+1:], "")
		}
	}
	return ""
}
