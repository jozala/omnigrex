// Package workflowevents is the legacy coordinator behind GitHub webhook
// intake: it maps normalized events to legacy Workflow events and applies them
// through the Store, binds the intake inbox and collaboration ports to the
// Store, and runs the legacy pending-event reconciliation and collaboration
// status jobs.
package workflowevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/telemetry"
	"github.com/jozala/omnigrex/internal/uuidtext"
	"github.com/jozala/omnigrex/internal/workflow"
	"go.opentelemetry.io/otel/attribute"
)

var errInvalidPendingNormalizedEvent = store.ErrPendingNormalizedEventInvalid

// Store is the legacy Store binding of webhook intake and its coordinator.
type Store interface {
	ClaimWorkflowWebhookDelivery(context.Context, string, time.Duration) (*store.WebhookClaim, error)
	ClaimProvisioningWebhookDelivery(context.Context, string, time.Duration) (*store.WebhookClaim, error)
	CompleteWebhookDelivery(context.Context, string, string, store.WebhookCompletion) error
	CompleteWebhookTransition(context.Context, string, string, json.RawMessage, store.WorkflowLocator, store.WorkflowEventFactory) (store.WorkflowApplication, error)
	CompleteLabelProvisioningTransition(context.Context, string, string, int64, []store.LabelProvisioningRepository, []string, time.Duration) error
	RenewWebhookClaim(context.Context, string, string, time.Duration) error
	ApplyNextPendingNormalizedEvent(context.Context, store.PendingWorkflowEventFactory) (store.WorkflowApplication, bool, error)
	AcknowledgeWebhookDeliveryFailure(context.Context, string, string, int, error, bool) error
	AcknowledgeWebhookDeliveryFailureAfter(context.Context, string, string, int, error, bool, time.Duration) error
}

var _ Store = (*store.Store)(nil)

// Coordinator is the legacy Workflow coordinator of normalized webhook events.
type Coordinator struct {
	store                       Store
	assignmentRetentionDuration time.Duration
}

var _ webhook.Coordinator = (*Coordinator)(nil)

// NewCoordinator applies normalized events as legacy Workflow events; an
// Issue closure retains the Workflow's Assignments for retention.
func NewCoordinator(coordinatorStore Store, assignmentRetention time.Duration) (*Coordinator, error) {
	if coordinatorStore == nil {
		return nil, errors.New("webhook processor store is nil")
	}
	if assignmentRetention <= 0 {
		return nil, errors.New("webhook processor assignment retention duration must be positive")
	}
	return &Coordinator{store: coordinatorStore, assignmentRetentionDuration: assignmentRetention}, nil
}

// ApplyPending implements webhook.Coordinator.
func (coordinator *Coordinator) ApplyPending(ctx context.Context) (bool, error) {
	_, applied, err := coordinator.store.ApplyNextPendingNormalizedEvent(ctx, coordinator.pendingEventFactory)
	return applied, err
}

// Complete implements webhook.Coordinator.
func (coordinator *Coordinator) Complete(ctx context.Context, claim webhook.Claim, event webhook.NormalizedEvent, payload json.RawMessage) error {
	if event.WorkflowBinding != nil {
		// Workflow binding labels belong to the configurable coordinator;
		// the legacy Workflow ignores them.
		return coordinator.store.CompleteWebhookDelivery(ctx, claim.DeliveryID, claim.ClaimToken, store.WebhookCompletion{Outcome: store.WebhookOutcomeIgnored})
	}
	locator, eventFactory, err := coordinator.eventFactory(event)
	if err != nil {
		return classifyWebhookFailure(fmt.Errorf("map normalized webhook delivery %s: %w", claim.DeliveryID, err))
	}
	application, err := coordinator.store.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken, payload, locator, eventFactory)
	if err != nil {
		return classifyWebhookFailure(fmt.Errorf("complete webhook transition %s: %w", claim.DeliveryID, err))
	}
	telemetry.AddAttributes(ctx, attribute.String("workflow_id", application.WorkflowID))
	return nil
}

func classifyWebhookFailure(err error) error {
	if errors.Is(err, errInvalidPendingNormalizedEvent) ||
		errors.Is(err, store.ErrNormalizedEventDeliveryMismatch) ||
		errors.Is(err, store.ErrWorkflowLocatorMismatch) ||
		errors.Is(err, store.ErrWorkflowDecisionInvalid) {
		return webhook.Permanent(err)
	}
	return err
}

func (coordinator *Coordinator) pendingEventFactory(record store.NormalizedEventRecord) (store.WorkflowLocator, store.WorkflowEventFactory, error) {
	var event webhook.NormalizedEvent
	if err := json.Unmarshal(record.Payload, &event); err != nil {
		return store.WorkflowLocator{}, nil, fmt.Errorf("%w: decode normalized event %s: %v", errInvalidPendingNormalizedEvent, record.DeliveryID, err)
	}
	return coordinator.eventFactory(event)
}

func (coordinator *Coordinator) eventFactory(event webhook.NormalizedEvent) (store.WorkflowLocator, store.WorkflowEventFactory, error) {
	locator := store.WorkflowLocator{RepositoryID: event.Repository.ID, PlanningRequest: event.PlanningRequest}
	if event.Issue != nil {
		locator.IssueID, locator.IssueNumber = event.Issue.ID, event.Issue.Number
	}
	if event.PullRequest != nil {
		locator.PullRequestID, locator.PullRequestNumber = event.PullRequest.ID, event.PullRequest.Number
		locator.WorkflowID = event.PullRequest.WorkflowMarkerID
		locator.WorkflowMarkerInvalid = event.PullRequest.WorkflowMarkerInvalid
	}

	if event.EventName == "pull_request" && event.Action == "labeled" {
		locator.PullRequestActivation = true
	}

	var attemptID, closureID, retentionToken string
	var err error
	switch event.EventName + "." + event.Action {
	case "issues.labeled", "pull_request.labeled":
		attemptID, err = randomEventUUID()
	case "issues.closed":
		closureID, err = randomEventUUID()
		if err == nil {
			retentionToken, err = randomEventUUID()
		}
	case "issues.reopened", "pull_request.opened", "pull_request.synchronize", "pull_request_review.submitted":
	default:
		return store.WorkflowLocator{}, nil, fmt.Errorf("%w: unsupported normalized event %s.%s", errInvalidPendingNormalizedEvent, event.EventName, event.Action)
	}
	if err != nil {
		return store.WorkflowLocator{}, nil, err
	}

	eventFactory := func(context store.WorkflowEventContext) (workflow.Event, error) {
		metadata := context.Metadata
		switch event.EventName + "." + event.Action {
		case "issues.labeled":
			if event.Issue == nil || (event.Label != "omnigrex:run" && (event.Label != "omnigrex:plan" || !event.PlanningAuthorized || event.PlanningRequest == nil)) {
				return nil, fmt.Errorf("%w: invalid issues.labeled event", errInvalidPendingNormalizedEvent)
			}
			return workflow.TriggerEvent{PlanningOnly: event.Label == "omnigrex:plan", EventMetadata: metadata, AttemptID: attemptID, AttemptNumber: context.Snapshot.LastAttemptNumber + 1}, nil
		case "pull_request.labeled":
			if event.PullRequest == nil || event.Label != "omnigrex:run" {
				return nil, fmt.Errorf("%w: invalid pull_request.labeled event", errInvalidPendingNormalizedEvent)
			}
			return workflow.TriggerEvent{EventMetadata: metadata, AttemptID: attemptID, AttemptNumber: context.Snapshot.LastAttemptNumber + 1}, nil
		case "issues.closed":
			if event.Issue == nil {
				return nil, fmt.Errorf("%w: invalid issues.closed event", errInvalidPendingNormalizedEvent)
			}
			return workflow.IssueClosedEvent{EventMetadata: metadata, ClosureID: closureID, RetainUntil: metadata.ObservedAt.Add(coordinator.assignmentRetentionDuration), RetentionToken: retentionToken}, nil
		case "issues.reopened":
			return workflow.IssueReopenedEvent{EventMetadata: metadata}, nil
		case "pull_request.opened":
			if event.PullRequest == nil {
				return nil, fmt.Errorf("%w: invalid pull_request.opened event", errInvalidPendingNormalizedEvent)
			}
			return workflow.ChangeProposalObservedEvent{EventMetadata: metadata, ChangeProposal: workflow.ChangeProposal{ID: event.PullRequest.ID, Number: event.PullRequest.Number, HeadSHA: event.PullRequest.HeadSHA, Open: true}}, nil
		case "pull_request.synchronize":
			if event.PullRequest == nil {
				return nil, fmt.Errorf("%w: invalid pull_request.synchronize event", errInvalidPendingNormalizedEvent)
			}
			return workflow.SynchronizationEvent{EventMetadata: metadata, ChangeProposalID: event.PullRequest.ID, PreviousHeadSHA: event.PullRequest.BeforeSHA, HeadSHA: event.PullRequest.HeadSHA}, nil
		case "pull_request_review.submitted":
			if event.PullRequest == nil || event.Review == nil || event.Review.User == nil {
				return nil, fmt.Errorf("%w: invalid pull_request_review.submitted event", errInvalidPendingNormalizedEvent)
			}
			return workflow.ReviewObservedEvent{EventMetadata: metadata, Review: workflow.ReviewIdentity{ID: event.Review.ID, NodeID: event.Review.NodeID, ChangeProposalID: event.PullRequest.ID, ActorID: event.Review.User.ID, HeadSHA: event.Review.CommitID}}, nil
		default:
			return nil, fmt.Errorf("%w: unsupported normalized event %s.%s", errInvalidPendingNormalizedEvent, event.EventName, event.Action)
		}
	}
	return locator, eventFactory, nil
}

func randomEventUUID() (string, error) {
	value, err := uuidtext.NewRandom()
	if err != nil {
		return "", fmt.Errorf("generate Workflow event identity: %w", err)
	}
	return value, nil
}

// Inbox binds the webhook intake inbox to the Store.
type Inbox struct{ store Store }

var _ webhook.Inbox = Inbox{}

// NewInbox binds the webhook intake inbox to the Store.
func NewInbox(inboxStore Store) Inbox { return Inbox{store: inboxStore} }

func webhookClaim(claim *store.WebhookClaim) *webhook.Claim {
	if claim == nil {
		return nil
	}
	return &webhook.Claim{
		Delivery: webhook.Delivery{
			DeliveryID: claim.DeliveryID, EventName: claim.EventName, Action: claim.Action,
			RepositoryID: claim.RepositoryID, RepositoryOwner: claim.RepositoryOwner, RepositoryName: claim.RepositoryName,
			IssueID: claim.IssueID, IssueNumber: claim.IssueNumber, Headers: claim.Headers, Payload: claim.Payload,
		},
		ClaimToken: claim.ClaimToken, AttemptCount: claim.AttemptCount, ReceivedAt: claim.ReceivedAt,
	}
}

// ClaimWorkflowDelivery implements webhook.Inbox.
func (inbox Inbox) ClaimWorkflowDelivery(ctx context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	claim, err := inbox.store.ClaimWorkflowWebhookDelivery(ctx, owner, lease)
	return webhookClaim(claim), err
}

// ClaimProvisioningDelivery implements webhook.Inbox.
func (inbox Inbox) ClaimProvisioningDelivery(ctx context.Context, owner string, lease time.Duration) (*webhook.Claim, error) {
	claim, err := inbox.store.ClaimProvisioningWebhookDelivery(ctx, owner, lease)
	return webhookClaim(claim), err
}

// CompleteIgnored implements webhook.Inbox.
func (inbox Inbox) CompleteIgnored(ctx context.Context, deliveryID, claimToken string) error {
	return inbox.store.CompleteWebhookDelivery(ctx, deliveryID, claimToken, store.WebhookCompletion{Outcome: store.WebhookOutcomeIgnored})
}

// CompleteProvisioning implements webhook.Inbox.
func (inbox Inbox) CompleteProvisioning(ctx context.Context, deliveryID, claimToken string, installationID int64, repositories []webhook.ProvisioningRepository, invalid []string, lease time.Duration) error {
	provisioned := make([]store.LabelProvisioningRepository, 0, len(repositories))
	for _, repository := range repositories {
		provisioned = append(provisioned, store.LabelProvisioningRepository{ID: repository.ID, Owner: repository.Owner, Name: repository.Name})
	}
	err := inbox.store.CompleteLabelProvisioningTransition(ctx, deliveryID, claimToken, installationID, provisioned, invalid, lease)
	if errors.Is(err, errInvalidPendingNormalizedEvent) ||
		errors.Is(err, store.ErrLabelProvisioningInvalid) ||
		errors.Is(err, store.ErrNormalizedEventDeliveryMismatch) ||
		errors.Is(err, store.ErrWorkflowLocatorMismatch) ||
		errors.Is(err, store.ErrWorkflowDecisionInvalid) {
		return webhook.Permanent(err)
	}
	return err
}

// RenewClaim implements webhook.Inbox.
func (inbox Inbox) RenewClaim(ctx context.Context, deliveryID, claimToken string, lease time.Duration) error {
	return inbox.store.RenewWebhookClaim(ctx, deliveryID, claimToken, lease)
}

// AcknowledgeFailure implements webhook.Inbox.
func (inbox Inbox) AcknowledgeFailure(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool) error {
	return inbox.store.AcknowledgeWebhookDeliveryFailure(ctx, deliveryID, claimToken, attemptCount, cause, retryable)
}

// AcknowledgeFailureAfter implements webhook.Inbox.
func (inbox Inbox) AcknowledgeFailureAfter(ctx context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error {
	return inbox.store.AcknowledgeWebhookDeliveryFailureAfter(ctx, deliveryID, claimToken, attemptCount, cause, retryable, delay)
}

// DeliveryInbox binds the webhook handler's durable insert to the Store.
type DeliveryInbox struct {
	Store interface {
		InsertWebhookDelivery(context.Context, store.WebhookDelivery) (bool, error)
	}
}

var _ webhook.DeliveryInbox = DeliveryInbox{}

// InsertWebhookDelivery implements webhook.DeliveryInbox.
func (inbox DeliveryInbox) InsertWebhookDelivery(ctx context.Context, delivery webhook.Delivery) (bool, error) {
	return inbox.Store.InsertWebhookDelivery(ctx, store.WebhookDelivery{
		DeliveryID: delivery.DeliveryID, EventName: delivery.EventName, Action: delivery.Action,
		RepositoryID: delivery.RepositoryID, RepositoryOwner: delivery.RepositoryOwner, RepositoryName: delivery.RepositoryName,
		IssueID: delivery.IssueID, IssueNumber: delivery.IssueNumber, Headers: delivery.Headers, Payload: delivery.Payload,
	})
}

// CollaborationStore binds the Issue collaboration ports to the Store's
// Workflow-keyed collaboration persistence and planning activation state.
type CollaborationStore struct{ *store.Store }

var _ webhook.CollaborationStore = CollaborationStore{}

// AdmitHumanInput implements webhook.CollaborationStore.
func (binding CollaborationStore) AdmitHumanInput(ctx context.Context, input webhook.HumanInput) (collaboration.Receipt, error) {
	return binding.Store.AdmitHumanInput(ctx, store.HumanInputSubmission{
		SourceSequence: input.SourceSequence, WorkflowID: input.WorkItemID, Command: input.Command,
		Actor: input.Actor, Source: input.Source, Authorized: input.Authorized, At: input.At,
	})
}

// GetPlanningActivationState reports the legacy Workflow state that a
// planning or run activation targets.
func (binding CollaborationStore) GetPlanningActivationState(ctx context.Context, repositoryID, issueID, issueNumber int64) (webhook.PlanningActivationState, error) {
	state, err := binding.Store.GetPlanningActivationState(ctx, repositoryID, issueID, issueNumber)
	return webhook.PlanningActivationState{Exists: state.Exists, PlanningOnly: state.PlanningOnly, State: state.State}, err
}
