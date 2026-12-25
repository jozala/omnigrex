package webhook

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// ErrMalformedPayload identifies an event-specific GitHub payload that cannot be normalized.
var ErrMalformedPayload = errors.New("malformed GitHub webhook payload")

// WorkflowBindingLabelPrefix starts the binding label
// omnigrex:workflow:<name>, which binds an Issue's Work Item to the
// repository-owned Workflow <name>.
const WorkflowBindingLabelPrefix = "omnigrex:workflow:"

// Delivery is one authenticated GitHub webhook delivery: the durable inbox
// record and the input consumed by Normalize, which reads only its identity,
// event, action, and payload.
type Delivery struct {
	DeliveryID      string
	EventName       string
	Action          string
	RepositoryID    int64
	RepositoryOwner string
	RepositoryName  string
	IssueID         int64
	IssueNumber     int64
	Headers         map[string]string
	Payload         []byte
}

// NormalizationOutcome distinguishes supported transitions from intentionally ignored deliveries.
type NormalizationOutcome string

const (
	// NormalizationSupported means Event contains a supported normalized transition.
	NormalizationSupported NormalizationOutcome = "SUPPORTED"
	// NormalizationIgnored means the authenticated delivery does not trigger a supported transition.
	NormalizationIgnored NormalizationOutcome = "IGNORED"
)

// Normalization is the result of parsing one durable delivery.
type Normalization struct {
	Outcome NormalizationOutcome
	Event   *NormalizedEvent
}

// NormalizedEvent contains only GitHub identities and revisions needed by workflow transitions.
type NormalizedEvent struct {
	DeliveryID   string        `json:"delivery_id"`
	EventName    string        `json:"event"`
	Action       string        `json:"action"`
	Repository   Repository    `json:"repository"`
	Installation *Installation `json:"installation,omitempty"`
	Sender       *Actor        `json:"sender,omitempty"`
	Issue        *Issue        `json:"issue,omitempty"`
	Label        string        `json:"label,omitempty"`
	PullRequest  *PullRequest  `json:"pull_request,omitempty"`
	Review       *Review       `json:"review,omitempty"`
	// WorkflowBinding is set only for an issues.labeled delivery of a
	// binding label.
	WorkflowBinding *WorkflowBinding `json:"workflow_binding,omitempty"`
	// Command is set for an issue_comment.created delivery whose first
	// nonblank line is "/omnigrex <name>" with a trigger command name.
	Command *Command `json:"command,omitempty"`
	// Push is set for a push delivery to a branch.
	Push *Push `json:"push,omitempty"`
	// InstallationsChanged tells that an owner changed on which repositories
	// the App is installed. Such an event concerns no single repository and
	// has nothing else.
	InstallationsChanged bool `json:"installations_changed,omitempty"`
}

// Command is a trigger command; the author of the comment that carries it
// is the event's Sender. Comment is the comment's ID, and Text the rest of
// the comment after the command line, which reaches the activated Stage as
// its comment input (Q17), never as a command (Q18).
type Command struct {
	Name    string `json:"name"`
	Comment int64  `json:"comment"`
	Text    string `json:"text,omitempty"`
}

// Push is the branch a push updated, with its new head.
type Push struct {
	Branch string `json:"branch"`
	After  string `json:"after"`
}

// WorkflowBinding is the Workflow that a binding label names, verbatim; the
// coordinator validates the name.
type WorkflowBinding struct {
	Workflow string `json:"workflow"`
}

// Repository is a durable GitHub repository identity.
type Repository struct {
	ID    int64  `json:"id"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// Installation is a GitHub App installation identity.
type Installation struct {
	ID int64 `json:"id"`
}

// Actor is a GitHub user or App identity with its account type (User, Bot,
// or Organization), so the coordinator ignores events that no User caused
// (Q16).
type Actor struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type,omitempty"`
}

// account is the payload of a GitHub account.
type account struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (payload account) actor() *Actor {
	return &Actor{ID: payload.ID, Login: payload.Login, Type: payload.Type}
}

// deletedHead is the head GitHub reports for a deleted branch.
const deletedHead = "0000000000000000000000000000000000000000"

// Issue is a durable GitHub Issue identity.
type Issue struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

// PullRequest is a durable GitHub Pull Request identity and revision.
type PullRequest struct {
	ID                    int64  `json:"id"`
	Number                int64  `json:"number"`
	NodeID                string `json:"node_id,omitempty"`
	BaseRef               string `json:"base_ref"`
	BaseSHA               string `json:"base_sha"`
	HeadRef               string `json:"head_ref"`
	HeadSHA               string `json:"head_sha"`
	Merged                bool   `json:"merged,omitempty"`
	BeforeSHA             string `json:"before_sha,omitempty"`
	WorkflowMarkerID      string `json:"workflow_marker_id,omitempty"`
	WorkflowMarkerInvalid bool   `json:"workflow_marker_invalid,omitempty"`
}

// Review is a durable GitHub Pull Request review identity and revision.
type Review struct {
	ID       int64  `json:"id"`
	NodeID   string `json:"node_id,omitempty"`
	State    string `json:"state"`
	CommitID string `json:"commit_id"`
	User     *Actor `json:"user,omitempty"`
}

// Normalize turns a durable raw delivery into a supported typed event or an ignored outcome.
func Normalize(delivery Delivery) (Normalization, error) {
	if workflowEvent(delivery.EventName) && delivery.EventName != "push" && delivery.Action == "" {
		return Normalization{}, malformed("missing action for %s event", delivery.EventName)
	}
	if installationsChanged(delivery.EventName, delivery.Action) {
		return Normalization{Outcome: NormalizationSupported, Event: &NormalizedEvent{
			DeliveryID: delivery.DeliveryID, EventName: delivery.EventName, Action: delivery.Action, InstallationsChanged: true,
		}}, nil
	}
	if !supportedEventAction(delivery.EventName, delivery.Action) {
		return Normalization{Outcome: NormalizationIgnored}, nil
	}
	var payload struct {
		Before     string  `json:"before"`
		After      string  `json:"after"`
		Ref        *string `json:"ref"`
		Deleted    bool    `json:"deleted"`
		Action     string  `json:"action"`
		Repository struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Owner struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repository"`
		Installation *struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Sender *account `json:"sender"`
		Issue  *struct {
			ID          int64           `json:"id"`
			Number      int64           `json:"number"`
			Body        string          `json:"body"`
			PullRequest json.RawMessage `json:"pull_request"`
		} `json:"issue"`
		Comment *struct {
			ID   int64    `json:"id"`
			Body string   `json:"body"`
			User *account `json:"user"`
		} `json:"comment"`
		Label *struct {
			Name string `json:"name"`
		} `json:"label"`
		PullRequest *struct {
			ID     int64  `json:"id"`
			Number int64  `json:"number"`
			NodeID string `json:"node_id"`
			Body   string `json:"body"`
			Merged bool   `json:"merged"`
			Base   struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"base"`
			Head struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
		Review *struct {
			ID       int64    `json:"id"`
			NodeID   string   `json:"node_id"`
			State    string   `json:"state"`
			CommitID string   `json:"commit_id"`
			User     *account `json:"user"`
		} `json:"review"`
	}
	if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
		return Normalization{}, malformed("decode JSON: %v", err)
	}
	if payload.Action != delivery.Action {
		return Normalization{}, malformed("payload action %q does not match durable action %q", payload.Action, delivery.Action)
	}
	if (delivery.EventName == "issues" || delivery.EventName == "pull_request" || delivery.EventName == "pull_request_review") && strings.TrimSpace(delivery.Action) == "" {
		return Normalization{}, malformed("%s event has no action", delivery.EventName)
	}
	var command *Command
	var push *Push
	// commentedPullRequest is set for a trigger command on a Pull Request.
	commentedPullRequest := false
	switch delivery.EventName {
	case "issues":
		switch delivery.Action {
		case "labeled":
			if payload.Label == nil || strings.TrimSpace(payload.Label.Name) == "" {
				return Normalization{}, malformed("issues.labeled has no label identity")
			}
			// Every added label may be a github_label trigger, which only
			// the Work Item's Definition tells (plan section 3.5).
		case "unlabeled":
			// A removed label triggers nothing, but it may be an indicator
			// that presents a state, which Omnigrex restores while the
			// state lasts (plan section 3.11). GitHub may send a removal
			// without its label, such as when a repository label is
			// deleted, which presents nothing to restore.
			if payload.Label == nil || strings.TrimSpace(payload.Label.Name) == "" {
				return Normalization{Outcome: NormalizationIgnored}, nil
			}
		case "closed", "reopened":
		default:
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
	case "pull_request":
		switch delivery.Action {
		case "opened":
		case "synchronize":
			if strings.TrimSpace(payload.Before) == "" {
				return Normalization{}, malformed("pull_request.synchronize has no previous head SHA")
			}
		case "closed", "reopened":
			if payload.PullRequest == nil {
				return Normalization{Outcome: NormalizationIgnored}, nil
			}
		case "labeled":
			if payload.Label == nil || strings.TrimSpace(payload.Label.Name) == "" {
				return Normalization{}, malformed("pull_request.labeled has no label identity")
			}
			// Every label added to a Pull Request may be a github_label
			// trigger on the Change Proposal, or omnigrex:run, which only
			// the Work Item tells (Q16), but a binding label binds only an
			// Issue (Q9).
			if strings.HasPrefix(payload.Label.Name, WorkflowBindingLabelPrefix) {
				return Normalization{Outcome: NormalizationIgnored}, nil
			}
		default:
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
	case "pull_request_review":
		if delivery.Action != "submitted" {
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
		if payload.Review == nil || strings.TrimSpace(payload.Review.State) == "" {
			return Normalization{}, malformed("pull_request_review.submitted has no review state")
		}
		if payload.Review.State != "approved" && payload.Review.State != "changes_requested" {
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
	case "issue_comment":
		// A trigger command is a new comment on an Issue or on a Pull
		// Request, which may be the Work Item's Change Proposal (plan
		// section 3.5, Q16).
		commentedPullRequest = payload.Issue != nil && len(payload.Issue.PullRequest) != 0 && string(payload.Issue.PullRequest) != "null"
		if payload.Comment == nil {
			return Normalization{}, malformed("issue_comment.created has no comment")
		}
		name, isCommand := TriggerCommand(payload.Comment.Body)
		if !isCommand {
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
		if payload.Issue == nil || payload.Issue.ID <= 0 || payload.Issue.Number <= 0 || payload.Comment.ID <= 0 ||
			payload.Comment.User == nil || payload.Comment.User.ID <= 0 || strings.TrimSpace(payload.Comment.User.Login) == "" {
			return Normalization{}, malformed("issue_comment.created trigger command has no complete Issue, comment, or author identity")
		}
		// The comment's author is the actor of its command.
		payload.Sender = payload.Comment.User
		command = &Command{Name: name, Comment: payload.Comment.ID, Text: afterCommandLine(payload.Comment.Body)}
	case "push":
		if payload.Ref == nil || strings.TrimSpace(*payload.Ref) == "" {
			return Normalization{}, malformed("push has no ref")
		}
		branch, isBranch := strings.CutPrefix(*payload.Ref, "refs/heads/")
		if !isBranch || payload.Deleted || payload.After == deletedHead {
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
		if strings.TrimSpace(branch) == "" || strings.TrimSpace(payload.After) == "" || payload.Sender == nil {
			return Normalization{}, malformed("push to a branch has no branch, head, or sender identity")
		}
		push = &Push{Branch: branch, After: payload.After}
	default:
		return Normalization{Outcome: NormalizationIgnored}, nil
	}
	if _, ok := canonicalUUID(delivery.DeliveryID); !ok {
		return Normalization{}, malformed("invalid delivery ID")
	}
	if payload.Repository.ID <= 0 || strings.TrimSpace(payload.Repository.Name) == "" || strings.TrimSpace(payload.Repository.Owner.Login) == "" {
		return Normalization{}, malformed("missing repository identity")
	}

	event := &NormalizedEvent{
		DeliveryID: delivery.DeliveryID,
		EventName:  delivery.EventName,
		Action:     delivery.Action,
		Repository: Repository{ID: payload.Repository.ID, Owner: payload.Repository.Owner.Login, Name: payload.Repository.Name},
		Command:    command,
		Push:       push,
	}
	if payload.Installation != nil {
		if payload.Installation.ID <= 0 {
			return Normalization{}, malformed("invalid installation identity")
		}
		event.Installation = &Installation{ID: payload.Installation.ID}
	}
	if payload.Sender != nil {
		if payload.Sender.ID <= 0 || strings.TrimSpace(payload.Sender.Login) == "" {
			return Normalization{}, malformed("invalid sender identity")
		}
		event.Sender = payload.Sender.actor()
	}

	switch delivery.EventName {
	case "issues", "issue_comment":
		if payload.Issue == nil || payload.Issue.ID <= 0 || payload.Issue.Number <= 0 {
			return Normalization{}, malformed("issues.%s has no Issue identity", delivery.Action)
		}
		event.Issue = &Issue{ID: payload.Issue.ID, Number: payload.Issue.Number}
		if commentedPullRequest {
			// The comment payload names the Pull Request only by its
			// number and its body, whose marker names its Work Item, so
			// the command costs no read.
			event.PullRequest = &PullRequest{Number: payload.Issue.Number}
			event.PullRequest.WorkflowMarkerID, event.PullRequest.WorkflowMarkerInvalid = workflowMarker(payload.Issue.Body)
		}
		if payload.Label != nil {
			event.Label = payload.Label.Name
		}
		if workflow, binding := strings.CutPrefix(event.Label, WorkflowBindingLabelPrefix); binding && delivery.Action == "labeled" {
			// The coordinator decides a binding by its sender's permission,
			// so a binding without its sender can never be applied.
			if event.Sender == nil {
				return Normalization{}, malformed("issues.labeled binding label has no sender identity")
			}
			event.WorkflowBinding = &WorkflowBinding{Workflow: workflow}
		}
	case "pull_request", "pull_request_review":
		if payload.PullRequest == nil || payload.PullRequest.ID <= 0 || payload.PullRequest.Number <= 0 ||
			strings.TrimSpace(payload.PullRequest.Base.Ref) == "" || strings.TrimSpace(payload.PullRequest.Base.SHA) == "" ||
			strings.TrimSpace(payload.PullRequest.Head.Ref) == "" || strings.TrimSpace(payload.PullRequest.Head.SHA) == "" {
			return Normalization{}, malformed("pull_request.%s has no complete Pull Request revision", delivery.Action)
		}
		event.PullRequest = &PullRequest{
			ID:      payload.PullRequest.ID,
			Number:  payload.PullRequest.Number,
			NodeID:  payload.PullRequest.NodeID,
			BaseRef: payload.PullRequest.Base.Ref,
			BaseSHA: payload.PullRequest.Base.SHA,
			HeadRef: payload.PullRequest.Head.Ref,
			HeadSHA: payload.PullRequest.Head.SHA,
			Merged:  payload.PullRequest.Merged,
		}
		if delivery.EventName == "pull_request" && delivery.Action == "labeled" {
			event.Label = payload.Label.Name
		}
		if delivery.Action == "synchronize" {
			event.PullRequest.BeforeSHA = payload.Before
		}
		event.PullRequest.WorkflowMarkerID, event.PullRequest.WorkflowMarkerInvalid = workflowMarker(payload.PullRequest.Body)
		if delivery.EventName == "pull_request_review" {
			if payload.Review.ID <= 0 || strings.TrimSpace(payload.Review.NodeID) == "" || strings.TrimSpace(payload.Review.CommitID) == "" || payload.Review.User == nil {
				return Normalization{}, malformed("pull_request_review.submitted has no complete review identity")
			}
			event.Review = &Review{
				ID:       payload.Review.ID,
				NodeID:   payload.Review.NodeID,
				State:    payload.Review.State,
				CommitID: payload.Review.CommitID,
			}
			if payload.Review.User.ID <= 0 || strings.TrimSpace(payload.Review.User.Login) == "" {
				return Normalization{}, malformed("invalid review user identity")
			}
			event.Review.User = payload.Review.User.actor()
		}
	}
	return Normalization{Outcome: NormalizationSupported, Event: event}, nil
}

// workflowMarker returns the Work Item that the Omnigrex marker of a Pull
// Request body names, or "" with invalid set when its markers cannot be
// trusted or disagree.
func workflowMarker(body string) (string, bool) {
	inspection := githubapi.InspectMarkers(body)
	invalid, found := inspection.Untrusted, ""
	for _, marker := range inspection.Markers {
		workflowID, ok := canonicalUUID(marker.WorkflowID)
		if !ok {
			invalid = true
			continue
		}
		if found != "" && found != workflowID {
			invalid = true
			continue
		}
		found = workflowID
	}
	if invalid {
		return "", true
	}
	return found, false
}

// installationsChanged reports whether the event changed on which repositories
// the App is installed.
func installationsChanged(eventName, action string) bool {
	switch eventName {
	case "installation":
		return action == "created" || action == "deleted" || action == "suspend" || action == "unsuspend"
	case "installation_repositories":
		return action == "added" || action == "removed"
	default:
		return false
	}
}

func supportedEventAction(eventName, action string) bool {
	switch eventName {
	case "issues":
		return action == "labeled" || action == "unlabeled" || action == "closed" || action == "reopened"
	case "pull_request":
		return action == "opened" || action == "synchronize" || action == "labeled" || action == "closed" || action == "reopened"
	case "pull_request_review":
		return action == "submitted"
	case "issue_comment":
		return action == "created"
	case "push":
		return action == ""
	default:
		return false
	}
}

func malformed(format string, arguments ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformedPayload, fmt.Sprintf(format, arguments...))
}
