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

// bindingEvent is an issues.labeled delivery of a binding label.
type bindingEvent struct {
	deliveryID  string
	label       string
	workflow    string
	senderID    int64
	senderLogin string
	repository  Repository
	issue       Issue
}

// HandleDelivery handles one authenticated GitHub webhook delivery. Only a
// binding label added to an Issue is a trigger of V1; every other delivery
// is ignored.
func (coordinator *Coordinator) HandleDelivery(ctx context.Context, delivery webhook.Delivery) error {
	event, binding, err := decodeBinding(delivery)
	if err != nil || !binding {
		return err
	}
	// Events of Omnigrex's own Apps never trigger (Q16).
	if slices.Contains(coordinator.config.Apps, event.senderLogin) {
		return nil
	}
	credential, err := coordinator.credential(ctx, event.repository)
	if err != nil {
		return err
	}
	// The binding trigger's actor policy is write permission or above
	// (Q9, Q16); an actor below it has no effect at all.
	allowed, err := coordinator.config.GitHub.CanDecideWorkItem(ctx, credential, event.repository.Owner, event.repository.Name, event.senderLogin, event.senderID)
	if err != nil {
		return fmt.Errorf("check the binding actor's permission: %w", err)
	}
	if !allowed {
		return nil
	}
	return coordinator.bind(ctx, credential, event)
}

func decodeBinding(delivery webhook.Delivery) (bindingEvent, bool, error) {
	if delivery.EventName != "issues" || delivery.Action != "labeled" {
		return bindingEvent{}, false, nil
	}
	var payload struct {
		Label struct {
			Name string `json:"name"`
		} `json:"label"`
		Sender *struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
		} `json:"sender"`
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
	}
	if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
		return bindingEvent{}, false, fmt.Errorf("decode issues.labeled delivery %s: %w", delivery.DeliveryID, err)
	}
	workflow, binding := strings.CutPrefix(payload.Label.Name, BindingLabelPrefix)
	if !binding || len(payload.Issue.PullRequest) != 0 {
		return bindingEvent{}, false, nil
	}
	if payload.Sender == nil || payload.Sender.ID <= 0 || payload.Sender.Login == "" ||
		payload.Repository.ID <= 0 || payload.Repository.Name == "" || payload.Repository.Owner.Login == "" ||
		payload.Issue.ID <= 0 || payload.Issue.Number <= 0 {
		return bindingEvent{}, false, fmt.Errorf("issues.labeled delivery %s lacks its sender, repository, or Issue identity", delivery.DeliveryID)
	}
	event := bindingEvent{
		deliveryID: delivery.DeliveryID, label: payload.Label.Name, workflow: workflow,
		senderID: payload.Sender.ID, senderLogin: payload.Sender.Login,
		repository: Repository{ID: payload.Repository.ID, Owner: payload.Repository.Owner.Login, Name: payload.Repository.Name},
		issue:      Issue{ID: payload.Issue.ID, Number: payload.Issue.Number},
	}
	return event, true, nil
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
