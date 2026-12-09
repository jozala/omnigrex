package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// triggerResume is the trigger of an activation that resumes a Work Item in
// Human Handoff in a new Attempt, through the resume label (Q12).
const triggerResume = githubsettings.ResumeLabel

// branchPrefix starts the head branch of a Work Item's Change Proposal,
// omnigrex/issue-<number> (Turn.branch).
const branchPrefix = "omnigrex/issue-"

// humanEvent is one normalized event that a human caused on GitHub and that
// may fire a human trigger of the Work Item's Definition (plan section 3.5)
// or resume it (Q12). kind is a human trigger kind, or triggerResume; value
// is the label, command name, review state, or push target; revision is the
// reviewed commit or the pushed head, which the request carries (Q15).
type humanEvent struct {
	delivery   string
	repository Repository
	actor      webhook.Actor
	kind       string
	value      string
	revision   string
	// The Work Item is found by its Issue for a label or a command, by the
	// Change Proposal's Omnigrex marker for a review, and by the Change
	// Proposal's head branch for a push.
	issue       Issue
	pullRequest *webhook.PullRequest
	branch      string
	// label is the label that a firing consumes: the trigger label or the
	// resume label, which the Developer App removes once the request is
	// durable, so that adding it again fires again (Q4).
	label string
}

// trigger is the activation trigger a human event's request records.
func (event humanEvent) trigger() string {
	if event.kind == triggerResume {
		return triggerResume
	}
	return event.kind + ":" + event.value
}

// decodeHumanEvent reads the human event of a normalized event, if it is
// one: a label added to an Issue, a trigger command, a submitted review in
// a trigger state, or a push to a branch. One that lacks the identities a
// trigger needs can never be applied and is an error.
func decodeHumanEvent(event webhook.NormalizedEvent) (humanEvent, bool, error) {
	human := humanEvent{
		delivery:   event.DeliveryID,
		repository: Repository{ID: event.Repository.ID, Owner: event.Repository.Owner, Name: event.Repository.Name},
	}
	if event.Sender != nil {
		human.actor = *event.Sender
	}
	switch {
	case event.EventName == "issues" && event.Action == "labeled" && event.Label != "":
		human.kind, human.value, human.label = definition.TriggerLabel, event.Label, event.Label
		if githubsettings.SameLabel(event.Label, githubsettings.ResumeLabel) {
			human.kind, human.value = triggerResume, ""
		}
	case event.EventName == "issue_comment" && event.Command != nil:
		human.kind, human.value = definition.TriggerCommand, event.Command.Name
	case event.EventName == "pull_request_review" && event.Review != nil && event.PullRequest != nil:
		if event.Review.State != definition.ReviewStateApproved && event.Review.State != definition.ReviewStateChangesRequested {
			return humanEvent{}, false, nil
		}
		human.kind, human.value, human.revision, human.pullRequest = definition.TriggerReview, event.Review.State, event.Review.CommitID, event.PullRequest
		human.actor = webhook.Actor{}
		if event.Review.User != nil {
			human.actor = *event.Review.User
		}
	case event.EventName == "push" && event.Push != nil:
		human.kind, human.value, human.revision, human.branch = definition.TriggerPush, definition.PushChangeProposal, event.Push.After, event.Push.Branch
	default:
		return humanEvent{}, false, nil
	}
	if event.Issue != nil {
		human.issue = Issue{ID: event.Issue.ID, Number: event.Issue.Number}
	}
	if human.actor.ID <= 0 || human.actor.Login == "" || human.repository.ID <= 0 || human.repository.Owner == "" || human.repository.Name == "" ||
		(human.kind == definition.TriggerLabel || human.kind == triggerResume || human.kind == definition.TriggerCommand) && (human.issue.ID <= 0 || human.issue.Number <= 0) {
		return humanEvent{}, false, fmt.Errorf("the human event of delivery %s lacks its actor, repository, or Issue identity", event.DeliveryID)
	}
	return human, true, nil
}

// applyHuman applies a human event (plan sections 3.5, 3.9, and 3.10): an
// event that no GitHub User caused, that one of Omnigrex's Apps caused
// (Q16), or that fires no trigger of the Work Item has no effect at all. A
// trigger fires only for an actor whose repository role is at least its
// actor policy, and the resume label only for one with write or above.
func (coordinator *Coordinator) applyHuman(ctx context.Context, event humanEvent) error {
	if event.actor.Type != "User" {
		return nil
	}
	apps, err := coordinator.apps(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(apps, func(app string) bool { return strings.EqualFold(app, event.actor.Login) }) {
		return nil
	}
	credential, err := coordinator.credential(ctx, event.repository)
	if err != nil {
		return err
	}
	id, found, err := coordinator.humanWorkItem(ctx, credential, event)
	if err != nil || !found {
		return err
	}
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", id, err)
		}
		if event.issue.ID == 0 {
			reference, err := decodeSubject(item.Subject)
			if err != nil {
				return err
			}
			event.issue = reference.Issue
		}
		outcome, err := coordinator.fire(ctx, credential, event, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return err
		}
		if outcome == ignored {
			return nil
		}
		if event.label != "" {
			issue := issueOf{coordinator: coordinator, credential: credential, reference: subject{Repository: event.repository, Issue: event.issue}}
			if err := issue.remove(ctx, event.label); err != nil {
				return fmt.Errorf("consume the label %s: %w", event.label, err)
			}
		}
		if outcome == changed {
			return coordinator.drain(ctx, id)
		}
		return nil
	}
	return fmt.Errorf("apply the human event of delivery %s: %w", event.delivery, repository.ErrStale)
}

// fired is what a human event did to its Work Item.
type fired int

const (
	// ignored is no effect at all: the label stays.
	ignored fired = iota
	// consumed is no effect but the consumption of the event's label.
	consumed
	// changed is a change of the Work Item, whose label is consumed.
	changed
)

// humanWorkItem finds the Work Item a human event concerns: the one of its
// Issue for a label or a command; for a review, the one whose Omnigrex
// marker the Change Proposal carries, if the Pull Request is that Work
// Item's Change Proposal; for a push, the one of the Issue whose Change
// Proposal branch it updated.
func (coordinator *Coordinator) humanWorkItem(ctx context.Context, credential string, event humanEvent) (string, bool, error) {
	switch event.kind {
	case definition.TriggerReview:
		marker := event.pullRequest.WorkflowMarkerID
		if marker == "" {
			return "", false, nil
		}
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, marker)
		if errors.Is(err, repository.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("read Work Item %s: %w", marker, err)
		}
		reference, err := decodeSubject(item.Subject)
		if err != nil || reference.Repository.ID != event.repository.ID || event.pullRequest.HeadRef != branchPrefix+strconv.FormatInt(reference.Issue.Number, 10) {
			return "", false, nil
		}
		if len(item.ChangeProposal) != 0 {
			association, err := completestage.DecodePullRequest(item.ChangeProposal)
			if err != nil || association.ID != event.pullRequest.ID {
				return "", false, nil
			}
		}
		return item.ID, true, nil
	case definition.TriggerPush:
		number, err := strconv.Atoi(strings.TrimPrefix(event.branch, branchPrefix))
		if !strings.HasPrefix(event.branch, branchPrefix) || err != nil || number <= 0 || strconv.Itoa(number) != strings.TrimPrefix(event.branch, branchPrefix) {
			return "", false, nil
		}
		issue, err := coordinator.config.GitHub.GetIssue(ctx, credential, event.repository.Owner, event.repository.Name, number)
		if notFound(err) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("read Issue #%d of the pushed branch %s: %w", number, event.branch, err)
		}
		return workItemID(event.repository, Issue{ID: issue.ID, Number: int64(issue.Number)}), true, nil
	default:
		return workItemID(event.repository, event.issue), true, nil
	}
}

// fire applies a human event to its Work Item as stored, and saves the
// change; a stale save is ErrStale, for a retry on the Work Item as it is
// then. An occurrence that already requested an activation, delivered
// again, changes nothing more but its label's consumption.
func (coordinator *Coordinator) fire(ctx context.Context, credential string, event humanEvent, item repository.WorkItem) (fired, error) {
	latest := &item.Attempts[len(item.Attempts)-1]
	if event.kind == triggerResume {
		allowed, err := coordinator.actorHas(ctx, credential, event, githubapi.RoleWrite)
		if err != nil || !allowed {
			return ignored, err
		}
		// The resume label resumes only a Work Item in Human Handoff
		// (decision 1 of the V5 tests); anywhere else it is consumed, so
		// that no later Human Handoff resumes from a stale label.
		if latest.State != repository.AttemptHumanHandoff || requested(item, event.delivery) {
			return consumed, nil
		}
		return coordinator.newAttempt(ctx, credential, event, item, resumedStage(*latest))
	}
	restored, err := coordinator.restore(ctx, latest.Definition)
	if err != nil {
		return ignored, err
	}
	stage, trigger, subscribed := restored.Triggered(event.kind, event.value)
	if !subscribed {
		return ignored, nil
	}
	switch {
	case latest.State == repository.AttemptActive && completing(item, latest.Number):
		// The Attempt completes once its ending outcome's actions took
		// effect (Q28): a trigger then starts nothing (V3 carry-over 2).
		return ignored, nil
	case latest.State != repository.AttemptActive && !trigger.Reactivates:
		return ignored, nil
	}
	allowed, err := coordinator.actorHas(ctx, credential, event, trigger.Actor)
	if err != nil || !allowed {
		return ignored, err
	}
	if requested(item, event.delivery) {
		return consumed, nil
	}
	if latest.State != repository.AttemptActive {
		return coordinator.newAttempt(ctx, credential, event, item, stage.Name())
	}
	head, err := coordinator.queueHead(ctx, item, event.revision != "" || slices.ContainsFunc(latest.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationPending && activation.Revision != ""
	}))
	if err != nil {
		return ignored, err
	}
	next := item.Clone()
	changing := &engine{item: &next, attempt: len(next.Attempts) - 1, definition: restored, stepBudget: coordinator.config.StepBudget, head: head}
	if _, admitted := changing.request(stage, event.trigger(), event.revision, event.delivery); admitted {
		changing.startNext()
	} else {
		changing.refuse(stage, event.trigger())
	}
	if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, next); err != nil {
		if errors.Is(err, repository.ErrStale) {
			return ignored, err
		}
		return ignored, fmt.Errorf("request Stage %s of Work Item %s: %w", stage.Name(), item.ID, err)
	}
	coordinator.logChange(ctx, item, next)
	return changed, nil
}

// actorHas reports whether the event's actor has at least the repository
// role minimum (Q16).
func (coordinator *Coordinator) actorHas(ctx context.Context, credential string, event humanEvent, minimum string) (bool, error) {
	role, err := coordinator.config.GitHub.RepositoryRole(ctx, credential, event.repository.Owner, event.repository.Name, event.actor.Login, event.actor.ID)
	if err != nil {
		return false, fmt.Errorf("check the repository role of %s: %w", event.actor.Login, err)
	}
	return githubapi.RoleAtLeast(role, minimum), nil
}

// requested reports whether a trigger occurrence already requested an
// activation of the Work Item.
func requested(item repository.WorkItem, occurrence string) bool {
	for _, attempt := range item.Attempts {
		if slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.Occurrence == occurrence }) {
			return true
		}
	}
	return false
}

// completing reports whether an Attempt's ending outcome was consumed and
// its completion waits for the outcome's actions (Q28).
func completing(item repository.WorkItem, attempt int) bool {
	return slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool {
		return effect.Attempt == attempt && effect.Kind == effectCompleteAttempt && effect.State == repository.EffectPending
	})
}

// resumedStage is the Stage a resume of an Attempt in Human Handoff
// restarts: the refused Stage of an exhausted budget (decision 6 of the V5
// tests), and otherwise the Stage of the activation the Handoff names.
func resumedStage(attempt repository.Attempt) string {
	if attempt.Handoff.Stage != "" {
		return attempt.Handoff.Stage
	}
	index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == attempt.Handoff.Activation })
	return attempt.Activations[index].Stage
}

// queueHead returns the head of the Work Item's Change Proposal, against
// which a queued request's revision is checked at dequeue (Q15), when the
// Work Item has a Change Proposal and a revision may be checked: a request
// carries one, or a queued one does. It is "" otherwise, and for a Pull
// Request that is no longer the Change Proposal, whose Turns fail anyway.
func (coordinator *Coordinator) queueHead(ctx context.Context, item repository.WorkItem, revision bool) (string, error) {
	if len(item.ChangeProposal) == 0 {
		return "", nil
	}
	if attempt, active := item.ActiveAttempt(); !revision && (!active || !slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationPending && activation.Revision != ""
	})) {
		return "", nil
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return "", err
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return "", err
	}
	association, err := completestage.DecodePullRequest(item.ChangeProposal)
	if err != nil {
		return "", err
	}
	pullRequest, err := coordinator.changeProposal(ctx, credential, reference.Repository, association.ID, association.Number)
	if errors.Is(err, errChangeProposalReplaced) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return pullRequest.Head.SHA, nil
}

// newAttempt starts a new Attempt of the Work Item at stage (Q12): a resume
// from Human Handoff, or a reactivation from Human Handoff or COMPLETED. It
// binds the snapshot of the default branch's Definition of the Work Item's
// Workflow and the GitHub settings at that time (Q8, decision 7 of the V5
// tests), and runs no workflow.started: its one activation of the Stage
// starts at once, with a fresh budget (Q11), on the Change Proposal that
// the Work Item's earlier work opened, which it adopts when no outcome
// verified it yet. The Work Item's Participant
// retention is cancelled first (V1p r2), and a Participant whose retained
// state the platform collected retires, so its Agent Profile runs on a new
// Participant with a fresh Agent Session (decision 8 of the V5 tests). A
// default branch that cannot run the Stage consumes the label and reports
// why on the Issue, as a binding that does not bind does.
func (coordinator *Coordinator) newAttempt(ctx context.Context, credential string, event humanEvent, item repository.WorkItem, stageName string) (fired, error) {
	set, err := coordinator.definitions.Load(ctx, credential, event.repository.Owner, event.repository.Name)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return coordinator.refuseAttempt(ctx, credential, event, item, "the Workflow Definitions of the default branch do not load: "+err.Error())
	}
	if err != nil {
		return ignored, fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	loaded, found := set.Definition(item.Workflow)
	if !found {
		return coordinator.refuseAttempt(ctx, credential, event, item, fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), item.Workflow, definition.Directory))
	}
	stage, found := loaded.Stage(stageName)
	if !found {
		return coordinator.refuseAttempt(ctx, credential, event, item, fmt.Sprintf("the Workflow `%s` of the default branch at %s has no Stage `%s`.", item.Workflow, set.CommitSHA(), stageName))
	}
	settings, err := coordinator.settings(ctx, credential, event.repository, set.CommitSHA())
	if errors.Is(err, githubsettings.ErrInvalid) {
		return coordinator.refuseAttempt(ctx, credential, event, item, "the GitHub settings file of the default branch does not load: "+err.Error())
	} else if err != nil {
		return ignored, err
	}
	if reason, conflict := projectedLabelConflict(set, settings); conflict {
		return coordinator.refuseAttempt(ctx, credential, event, item, "the Workflow Definitions of the default branch do not load: "+reason)
	}
	snapshot, err := loaded.Snapshot(set.CommitSHA())
	if err != nil {
		return ignored, err
	}
	if err := coordinator.config.Repositories.Snapshots.Put(ctx, repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}); err != nil {
		return ignored, fmt.Errorf("store the Definition snapshot: %w", err)
	}
	next := item.Clone()
	if coordinator.config.Retention != nil {
		collected, err := coordinator.config.Retention.Reactivate(ctx, item.ID)
		if err != nil {
			return ignored, fmt.Errorf("reactivate the Participants of Work Item %s: %w", item.ID, err)
		}
		for index := range next.Participants {
			if slices.Contains(collected, next.Participants[index].ID) {
				next.Participants[index].Retired = true
			}
		}
	}
	if len(next.ChangeProposal) == 0 {
		if next.ChangeProposal, err = coordinator.adoptChangeProposal(ctx, credential, next); err != nil {
			return ignored, err
		}
	}
	number := len(next.Attempts) + 1
	id := activationIdentity(next.ID, number, 1)
	participant := participantFor(&next, stage.Profile())
	next.Attempts = append(next.Attempts, repository.Attempt{
		Number: number, Definition: snapshot.Hash, SourceCommit: snapshot.SourceCommit, State: repository.AttemptActive,
		Activations: []repository.Activation{{
			ID: id, Stage: stage.Name(), Trigger: event.trigger(), State: repository.ActivationPending,
			Participant: participant.ID, TurnRequestID: id, Revision: event.revision, Occurrence: event.delivery,
		}},
	})
	(&engine{item: &next, attempt: number - 1, definition: loaded, stepBudget: coordinator.config.StepBudget}).start(0)
	if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, next); err != nil {
		if errors.Is(err, repository.ErrStale) {
			return ignored, err
		}
		return ignored, fmt.Errorf("start Attempt %d of Work Item %s: %w", number, item.ID, err)
	}
	coordinator.logChange(ctx, item, next)
	return changed, nil
}

// adoptChangeProposal returns the association of the Change Proposal that
// the Work Item's interrupted work opened without declaring an outcome that
// verified it (Q20), so that the new Attempt works on it: the one open Pull
// Request of the Work Item's branch that the Developer App opened with the
// Work Item's Omnigrex marker. It is nil when there is none.
func (coordinator *Coordinator) adoptChangeProposal(ctx context.Context, credential string, item repository.WorkItem) (json.RawMessage, error) {
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return nil, err
	}
	developer, err := coordinator.developerLogin(ctx)
	if err != nil {
		return nil, err
	}
	branch := branchPrefix + strconv.FormatInt(reference.Issue.Number, 10)
	pullRequests, err := coordinator.config.GitHub.ListPullRequests(ctx, credential, reference.Repository.Owner, reference.Repository.Name, githubapi.ListPullRequestsRequest{Head: branch})
	if err != nil {
		return nil, fmt.Errorf("read the Pull Requests of the branch %s: %w", branch, err)
	}
	var adopted []completestage.PullRequest
	for _, pullRequest := range pullRequests {
		if pullRequest.State != "open" || !strings.EqualFold(pullRequest.User.Login, developer) || !slices.ContainsFunc(githubapi.ParseMarkers(pullRequest.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == item.ID
		}) {
			continue
		}
		adopted = append(adopted, completestage.PullRequest{ID: pullRequest.ID, Number: int64(pullRequest.Number)})
	}
	if len(adopted) != 1 {
		return nil, nil
	}
	return completestage.EncodePullRequest(adopted[0])
}

// participantFor returns the Participant of an Agent Profile that is not
// retired, adding a new one with a fresh Agent Session when there is none
// (Q22).
func participantFor(item *repository.WorkItem, profile string) repository.Participant {
	if participant, found := item.Participant(profile); found {
		return participant
	}
	generation := 0
	for _, participant := range item.Participants {
		if participant.Profile == profile {
			generation++
		}
	}
	participant := participantOf(item.ID, profile, generation)
	item.Participants = append(item.Participants, participant)
	return participant
}

// refuseAttempt consumes the label of an event whose new Attempt cannot
// start and reports why in one Omnigrex comment on the Issue; both are
// level-based, so a retried delivery repeats neither.
func (coordinator *Coordinator) refuseAttempt(ctx context.Context, credential string, event humanEvent, item repository.WorkItem, reason string) (fired, error) {
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return ignored, err
	}
	issue := issueOf{coordinator: coordinator, credential: credential, reference: reference}
	body := fmt.Sprintf("Omnigrex did not start a new Attempt of Workflow `%s`: %s", item.Workflow, bounded(reason, maxReportedReason))
	if err := issue.comment(ctx, item.ID, "attempt-refused-"+event.delivery, body); err != nil {
		return ignored, fmt.Errorf("report the refused Attempt: %w", err)
	}
	return consumed, nil
}
