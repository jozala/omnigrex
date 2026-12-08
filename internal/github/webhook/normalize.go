package webhook

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jozala/omnigrex/internal/collaboration"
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
	// NormalizationProvisioning means Provisioning contains repository label work.
	// Provisioning never starts a Workflow and never applies a state label.
	NormalizationProvisioning NormalizationOutcome = "PROVISIONING"
)

// Normalization is the result of parsing one durable delivery.
type Normalization struct {
	Outcome      NormalizationOutcome
	Event        *NormalizedEvent
	Provisioning *ProvisioningEvent
}

// ProvisioningEvent contains the repository identities that must receive managed labels.
type ProvisioningEvent struct {
	DeliveryID     string `json:"delivery_id"`
	EventName      string `json:"event"`
	Action         string `json:"action"`
	InstallationID int64  `json:"installation_id"`
	// Repositories holds webhook-listed targets for added and created events.
	// Installation creation enumerates accessible repositories through the
	// installation-token API instead of trusting the webhook list, so this
	// field is empty for installation.created.
	Repositories []Repository `json:"repositories,omitempty"`
	// Invalid describes webhook-listed entries that could not be trusted.
	// Valid entries still receive durable provisioning jobs while invalid
	// entries fail the delivery observably, preserving per-repository
	// failure isolation.
	Invalid []string `json:"invalid,omitempty"`
}

// NormalizedEvent contains only GitHub identities and revisions needed by workflow transitions.
type NormalizedEvent struct {
	PlanningAuthorized bool                           `json:"planning_authorized,omitempty"`
	PlanningRequest    *collaboration.OriginalRequest `json:"planning_request,omitempty"`
	DeliveryID         string                         `json:"delivery_id"`
	EventName          string                         `json:"event"`
	Action             string                         `json:"action"`
	Repository         Repository                     `json:"repository"`
	Installation       *Installation                  `json:"installation,omitempty"`
	Sender             *Actor                         `json:"sender,omitempty"`
	Issue              *Issue                         `json:"issue,omitempty"`
	Label              string                         `json:"label,omitempty"`
	PullRequest        *PullRequest                   `json:"pull_request,omitempty"`
	Review             *Review                        `json:"review,omitempty"`
	// WorkflowBinding is set only for an issues.labeled delivery of a
	// binding label.
	WorkflowBinding *WorkflowBinding `json:"workflow_binding,omitempty"`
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

// Actor is a GitHub user or App identity.
type Actor struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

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
	if (workflowEvent(delivery.EventName) || provisioningEvent(delivery.EventName)) && delivery.Action == "" {
		return Normalization{}, malformed("missing action for %s event", delivery.EventName)
	}
	if provisioningEvent(delivery.EventName) {
		return normalizeProvisioning(delivery)
	}
	if !supportedEventAction(delivery.EventName, delivery.Action) {
		return Normalization{Outcome: NormalizationIgnored}, nil
	}
	var payload struct {
		Before     string `json:"before"`
		Action     string `json:"action"`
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
		Sender *struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"sender"`
		Issue *struct {
			ID     int64 `json:"id"`
			Number int64 `json:"number"`
		} `json:"issue"`
		Label *struct {
			Name string `json:"name"`
		} `json:"label"`
		PullRequest *struct {
			ID     int64  `json:"id"`
			Number int64  `json:"number"`
			NodeID string `json:"node_id"`
			Body   string `json:"body"`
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
			ID       int64  `json:"id"`
			NodeID   string `json:"node_id"`
			State    string `json:"state"`
			CommitID string `json:"commit_id"`
			User     *struct {
				ID    int64  `json:"id"`
				Login string `json:"login"`
			} `json:"user"`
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
	switch delivery.EventName {
	case "issues":
		switch delivery.Action {
		case "labeled":
			if payload.Label == nil || strings.TrimSpace(payload.Label.Name) == "" {
				return Normalization{}, malformed("issues.labeled has no label identity")
			}
			if payload.Label.Name != "omnigrex:run" && payload.Label.Name != "omnigrex:plan" && !strings.HasPrefix(payload.Label.Name, WorkflowBindingLabelPrefix) {
				return Normalization{Outcome: NormalizationIgnored}, nil
			}
		case "closed", "reopened":
		default:
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
	case "pull_request":
		if delivery.Action == "labeled" {
			if payload.Label == nil || strings.TrimSpace(payload.Label.Name) == "" {
				return Normalization{}, malformed("pull_request.labeled has no label identity")
			}
			if payload.Label.Name != "omnigrex:run" {
				return Normalization{Outcome: NormalizationIgnored}, nil
			}
		} else if delivery.Action != "opened" && delivery.Action != "synchronize" {
			return Normalization{Outcome: NormalizationIgnored}, nil
		}
		if delivery.Action == "synchronize" && strings.TrimSpace(payload.Before) == "" {
			return Normalization{}, malformed("pull_request.synchronize has no previous head SHA")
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
		event.Sender = &Actor{ID: payload.Sender.ID, Login: payload.Sender.Login}
	}

	switch delivery.EventName {
	case "issues":
		if payload.Issue == nil || payload.Issue.ID <= 0 || payload.Issue.Number <= 0 {
			return Normalization{}, malformed("issues.%s has no Issue identity", delivery.Action)
		}
		event.Issue = &Issue{ID: payload.Issue.ID, Number: payload.Issue.Number}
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
		}
		if delivery.EventName == "pull_request" && delivery.Action == "labeled" {
			if payload.Label == nil || payload.Label.Name != "omnigrex:run" {
				return Normalization{}, malformed("pull_request.labeled has no trigger label identity")
			}
			event.Label = payload.Label.Name
		}
		if delivery.Action == "synchronize" {
			event.PullRequest.BeforeSHA = payload.Before
		}
		markerInspection := githubapi.InspectMarkers(payload.PullRequest.Body)
		event.PullRequest.WorkflowMarkerInvalid = markerInspection.Untrusted
		for _, marker := range markerInspection.Markers {
			workflowID, ok := canonicalUUID(marker.WorkflowID)
			if !ok {
				event.PullRequest.WorkflowMarkerInvalid = true
				continue
			}
			if event.PullRequest.WorkflowMarkerID != "" && event.PullRequest.WorkflowMarkerID != workflowID {
				event.PullRequest.WorkflowMarkerInvalid = true
				continue
			}
			event.PullRequest.WorkflowMarkerID = workflowID
		}
		if event.PullRequest.WorkflowMarkerInvalid {
			event.PullRequest.WorkflowMarkerID = ""
		}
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
			event.Review.User = &Actor{ID: payload.Review.User.ID, Login: payload.Review.User.Login}
		}
	}
	return Normalization{Outcome: NormalizationSupported, Event: event}, nil
}

func supportedEventAction(eventName, action string) bool {
	switch eventName {
	case "issues":
		return action == "labeled" || action == "closed" || action == "reopened"
	case "pull_request":
		return action == "opened" || action == "synchronize" || action == "labeled"
	case "pull_request_review":
		return action == "submitted"
	default:
		return false
	}
}

func provisioningEvent(eventName string) bool {
	return eventName == "installation" || eventName == "installation_repositories" || eventName == "repository"
}

// normalizeProvisioning parses installation lifecycle deliveries into label work.
// Installation creation is enumerated through the installation-token API, so its
// webhook repository list is intentionally ignored as possibly incomplete.
func normalizeProvisioning(delivery Delivery) (Normalization, error) {
	if _, ok := canonicalUUID(delivery.DeliveryID); !ok {
		return Normalization{}, malformed("invalid delivery ID")
	}
	var payload struct {
		Action       string `json:"action"`
		Installation *struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		RepositoriesAdded []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			FullName string `json:"full_name"`
		} `json:"repositories_added"`
		Repository *struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Owner struct {
				Login string `json:"login"`
			} `json:"owner"`
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
		return Normalization{}, malformed("decode JSON: %v", err)
	}
	if payload.Action != delivery.Action {
		return Normalization{}, malformed("payload action %q does not match durable action %q", payload.Action, delivery.Action)
	}
	switch delivery.EventName + "." + delivery.Action {
	case "installation.created", "installation_repositories.added", "repository.created":
	default:
		return Normalization{Outcome: NormalizationIgnored}, nil
	}
	if payload.Installation == nil || payload.Installation.ID <= 0 {
		return Normalization{}, malformed("%s.%s has no installation identity", delivery.EventName, delivery.Action)
	}
	event := &ProvisioningEvent{
		DeliveryID: delivery.DeliveryID, EventName: delivery.EventName, Action: delivery.Action,
		InstallationID: payload.Installation.ID,
	}
	switch delivery.EventName + "." + delivery.Action {
	case "installation.created":
		// Enumerated through the installation-token API; do not trust the webhook list.
	case "installation_repositories.added":
		if len(payload.RepositoriesAdded) == 0 {
			event.Invalid = append(event.Invalid, "installation_repositories.added names no repositories")
			break
		}
		seen := make(map[int64]struct{}, len(payload.RepositoriesAdded))
		for index, entry := range payload.RepositoriesAdded {
			if entry.ID <= 0 || strings.TrimSpace(entry.Name) == "" || strings.TrimSpace(entry.FullName) == "" {
				event.Invalid = append(event.Invalid, fmt.Sprintf("repositories_added[%d] has an incomplete repository entry", index))
				continue
			}
			owner, name, found := splitProvisioningFullName(entry.FullName)
			if !found || !strings.EqualFold(name, entry.Name) {
				event.Invalid = append(event.Invalid, fmt.Sprintf("repositories_added[%d] full name does not match name", index))
				continue
			}
			if strings.TrimSpace(owner) == "" || strings.Contains(owner, "/") || strings.Contains(name, "/") {
				event.Invalid = append(event.Invalid, fmt.Sprintf("repositories_added[%d] owner and name are invalid", index))
				continue
			}
			if _, exists := seen[entry.ID]; exists {
				continue
			}
			seen[entry.ID] = struct{}{}
			event.Repositories = append(event.Repositories, Repository{ID: entry.ID, Owner: owner, Name: name})
		}
	case "repository.created":
		if payload.Repository == nil || payload.Repository.ID <= 0 || strings.TrimSpace(payload.Repository.Name) == "" ||
			strings.TrimSpace(payload.Repository.Owner.Login) == "" {
			return Normalization{}, malformed("repository.created has no complete repository identity")
		}
		if payload.Repository.FullName != "" {
			owner, name, found := splitProvisioningFullName(payload.Repository.FullName)
			if !found || !strings.EqualFold(owner, payload.Repository.Owner.Login) || !strings.EqualFold(name, payload.Repository.Name) {
				return Normalization{}, malformed("repository.created full name does not match owner and name")
			}
		}
		if strings.Contains(payload.Repository.Owner.Login, "/") || strings.Contains(payload.Repository.Name, "/") {
			return Normalization{}, malformed("repository.created repository owner and name are invalid")
		}
		event.Repositories = append(event.Repositories, Repository{
			ID: payload.Repository.ID, Owner: payload.Repository.Owner.Login, Name: payload.Repository.Name,
		})
	}
	return Normalization{Outcome: NormalizationProvisioning, Provisioning: event}, nil
}

func splitProvisioningFullName(fullName string) (string, string, bool) {
	owner, name, found := strings.Cut(fullName, "/")
	if !found || strings.TrimSpace(owner) == "" || strings.TrimSpace(name) == "" ||
		strings.Contains(name, "/") || owner != strings.TrimSpace(owner) || name != strings.TrimSpace(name) {
		return "", "", false
	}
	return owner, name, true
}

func malformed(format string, arguments ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformedPayload, fmt.Sprintf(format, arguments...))
}
