package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// maxReportedReason bounds the reason a rejection report quotes.
const maxReportedReason = 2000

// identities derives the coordinator's identities as name-based UUIDs, so
// that a retried binding derives the same ones.
var identities = uuid.MustParse("4f6d6e69-6772-4578-8000-636f6f726469")

// Repository is a GitHub repository by identity and current name.
type Repository struct {
	ID    int64  `json:"id"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// Issue is the GitHub Issue of a Work Item.
type Issue struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

// subject is the GitHub integration's reference to a Work Item (Q21).
type subject struct {
	Integration string     `json:"integration"`
	Repository  Repository `json:"repository"`
	Issue       Issue      `json:"issue"`
}

func decodeSubject(raw json.RawMessage) (subject, error) {
	var decoded subject
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Integration != "github" || decoded.Repository.ID <= 0 || decoded.Issue.Number <= 0 {
		return subject{}, fmt.Errorf("the Work Item subject %s is not a GitHub Issue", raw)
	}
	return decoded, nil
}

// workItemID is the provider-neutral identity of the Work Item of a GitHub
// Issue.
func workItemID(repository Repository, issue Issue) string {
	return uuid.NewSHA1(identities, fmt.Appendf(nil, "github:%d:issue:%d", repository.ID, issue.ID)).String()
}

// bindingEvent is the normalized event of a binding label added to an Issue.
type bindingEvent struct {
	deliveryID  string
	label       string
	workflow    string
	senderID    int64
	senderLogin string
	repository  Repository
	issue       Issue
}

var _ webhook.Coordinator = (*Coordinator)(nil)

// ApplyPending implements webhook.Coordinator. Complete applies every event
// before it completes the event's delivery, so the coordinator never leaves
// an event pending.
func (coordinator *Coordinator) ApplyPending(context.Context) (bool, error) { return false, nil }

// Complete implements webhook.Coordinator: it applies one normalized event
// and then completes its claimed delivery. Only a binding label added to an
// Issue is a trigger of V1; every other event completes its delivery with no
// other effect. Every effect of a binding is idempotent, so a delivery that
// is delivered again after an effect, because a failure was returned before
// its completion, applies once. A binding event that lacks its sender,
// repository, or Issue identity can never be applied and fails permanently.
func (coordinator *Coordinator) Complete(ctx context.Context, claim webhook.Claim, event webhook.NormalizedEvent, _ json.RawMessage) error {
	if event.WorkflowBinding != nil {
		binding, err := decodeBinding(event)
		if err != nil {
			return webhook.Permanent(err)
		}
		if err := coordinator.applyBinding(ctx, binding); err != nil {
			return err
		}
	}
	if err := coordinator.config.Deliveries.CompleteDelivery(ctx, claim.DeliveryID, claim.ClaimToken); err != nil {
		return fmt.Errorf("complete webhook delivery %s: %w", claim.DeliveryID, err)
	}
	return nil
}

func decodeBinding(event webhook.NormalizedEvent) (bindingEvent, error) {
	if event.EventName != "issues" || event.Action != "labeled" || event.Sender == nil || event.Sender.ID <= 0 || event.Sender.Login == "" ||
		event.Repository.ID <= 0 || event.Repository.Owner == "" || event.Repository.Name == "" ||
		event.Issue == nil || event.Issue.ID <= 0 || event.Issue.Number <= 0 {
		return bindingEvent{}, fmt.Errorf("the binding event of delivery %s lacks its sender, repository, or Issue identity", event.DeliveryID)
	}
	return bindingEvent{
		deliveryID: event.DeliveryID, label: event.Label, workflow: event.WorkflowBinding.Workflow,
		senderID: event.Sender.ID, senderLogin: event.Sender.Login,
		repository: Repository{ID: event.Repository.ID, Owner: event.Repository.Owner, Name: event.Repository.Name},
		issue:      Issue{ID: event.Issue.ID, Number: event.Issue.Number},
	}, nil
}

// applyBinding applies the binding label of a human with write permission or
// above (Q9, Q16); any other actor's label has no effect at all.
func (coordinator *Coordinator) applyBinding(ctx context.Context, event bindingEvent) error {
	// Events of Omnigrex's own Apps never trigger (Q16), whatever
	// permission GitHub reports for the App.
	apps, err := coordinator.apps(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(apps, func(app string) bool { return strings.EqualFold(app, event.senderLogin) }) {
		return nil
	}
	credential, err := coordinator.credential(ctx, event.repository)
	if err != nil {
		return err
	}
	allowed, err := coordinator.config.GitHub.CanDecideWorkItem(ctx, credential, event.repository.Owner, event.repository.Name, event.senderLogin, event.senderID)
	if err != nil {
		return fmt.Errorf("check the binding actor's permission: %w", err)
	}
	if !allowed {
		return nil
	}
	return coordinator.bind(ctx, credential, event)
}

// bind binds the Issue's Work Item to the label's Workflow and starts its
// first Attempt, or rejects the label. A Work Item bound to the same
// Workflow resumes the submission of its active activation, so a repeated
// binding is idempotent; one bound to another Workflow keeps its binding.
func (coordinator *Coordinator) bind(ctx context.Context, credential string, event bindingEvent) error {
	id := workItemID(event.repository, event.issue)
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	switch {
	case err == nil:
		return coordinator.rebind(ctx, credential, event, item)
	case !errors.Is(err, repository.ErrNotFound):
		return fmt.Errorf("read Work Item %s: %w", id, err)
	}
	if !definition.ValidWorkflowName(event.workflow) {
		return coordinator.reject(ctx, credential, event, id, fmt.Sprintf("`%s` is not a Workflow name.", event.workflow))
	}
	set, err := coordinator.definitions.Load(ctx, credential, event.repository.Owner, event.repository.Name)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return coordinator.reject(ctx, credential, event, id, "the Workflow Definitions of the default branch do not load: "+err.Error())
	}
	if err != nil {
		return fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	loaded, found := set.Definition(event.workflow)
	if !found {
		return coordinator.reject(ctx, credential, event, id, fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), event.workflow, definition.Directory))
	}
	stage, found := loaded.Activated(definition.EventWorkflowStarted)
	if !found {
		return coordinator.reject(ctx, credential, event, id, fmt.Sprintf("no Stage of Workflow `%s` is activated by %s.", event.workflow, definition.EventWorkflowStarted))
	}
	profile, _ := set.Profile(stage.Profile())
	snapshot, err := loaded.Snapshot(set.CommitSHA())
	if err != nil {
		return err
	}
	if err := coordinator.config.Repositories.Snapshots.Put(ctx, repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}); err != nil {
		return fmt.Errorf("store the Definition snapshot: %w", err)
	}
	reference, err := json.Marshal(subject{Integration: "github", Repository: event.repository, Issue: event.issue})
	if err != nil {
		return err
	}
	participant := participantOf(id, string(profile.Name()))
	activationID := activationIdentity(id, 1, 1)
	item = repository.WorkItem{
		ID: id, Subject: reference, Workflow: event.workflow,
		Attempts: []repository.Attempt{{
			Number: 1, Definition: snapshot.Hash, SourceCommit: snapshot.SourceCommit, State: repository.AttemptActive,
			Activations: []repository.Activation{{
				ID: activationID, Stage: stage.Name(), Trigger: definition.EventWorkflowStarted, State: repository.ActivationActive,
				Participant: participant.ID, TurnRequestID: activationID,
			}},
		}},
		Participants: []repository.Participant{participant},
	}
	created, err := coordinator.config.Repositories.WorkItems.Create(ctx, item)
	if errors.Is(err, repository.ErrExists) {
		return coordinator.rebind(ctx, credential, event, created)
	}
	if err != nil {
		return fmt.Errorf("create Work Item %s: %w", id, err)
	}
	return coordinator.submit(ctx, credential, created)
}

// rebind handles a binding label of an already bound Work Item.
func (coordinator *Coordinator) rebind(ctx context.Context, credential string, event bindingEvent, item repository.WorkItem) error {
	if item.Workflow != event.workflow {
		return coordinator.reject(ctx, credential, event, item.ID, fmt.Sprintf("this Issue is already bound to Workflow `%s`, and a binding never changes.", item.Workflow))
	}
	return coordinator.submit(ctx, credential, item)
}

// participantOf is the one Participant of a Work Item's Workflow for an
// Agent Profile, with its Agent Session (Q22).
func participantOf(workItem, profile string) repository.Participant {
	return repository.Participant{
		ID:        uuid.NewSHA1(identities, []byte(workItem+":participant:"+profile)).String(),
		Profile:   profile,
		SessionID: uuid.NewSHA1(identities, []byte(workItem+":session:"+profile)).String(),
	}
}

// activationIdentity is the identity of an Attempt's activation, which is
// also the identity of its Turn request. It starts with the Work Item ID.
func activationIdentity(workItem string, attempt, activation int) string {
	return fmt.Sprintf("%s.%d.%d", workItem, attempt, activation)
}

// workItemOfRequest returns the Work Item ID a Turn request identity starts
// with.
func workItemOfRequest(requestID string) string {
	id, _, _ := strings.Cut(requestID, ".")
	return id
}

// reject removes a binding label that does not bind and reports why in one
// Omnigrex comment on the Issue. Both effects are level-based, so a retried
// delivery repeats neither.
func (coordinator *Coordinator) reject(ctx context.Context, credential string, event bindingEvent, workItem, reason string) error {
	github := coordinator.config.GitHub
	owner, name, number := event.repository.Owner, event.repository.Name, int(event.issue.Number)
	if err := github.RemoveIssueLabel(ctx, credential, owner, name, number, event.label); err != nil && !notFound(err) {
		return fmt.Errorf("remove the rejected binding label: %w", err)
	}
	operation := "binding-rejected-" + event.deliveryID
	comments, err := github.ListIssueComments(ctx, credential, owner, name, number)
	if err != nil {
		return fmt.Errorf("read the Issue comments: %w", err)
	}
	for _, comment := range comments {
		if slices.ContainsFunc(githubapi.ParseMarkers(comment.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == workItem && marker.OperationID == operation
		}) {
			return nil
		}
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: operation})
	if err != nil {
		return err
	}
	if runes := []rune(reason); len(runes) > maxReportedReason {
		reason = string(runes[:maxReportedReason]) + "..."
	}
	body := fmt.Sprintf("Omnigrex did not bind this Issue to Workflow `%s` and removed the label `%s`: %s", event.workflow, event.label, reason)
	if _, err := github.CreateIssueComment(ctx, credential, owner, name, number, githubapi.CommentRequest{Body: body, Marker: marker}); err != nil {
		return fmt.Errorf("report the rejected binding: %w", err)
	}
	return nil
}
