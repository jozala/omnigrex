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
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// triggerResume is the trigger of an activation that resumes a Work Item in
// Human Handoff in a new Attempt, through the resume label (Q12), or that
// restarts a dormant one whose Attempt the closure of its Issue cancelled.
const triggerResume = githubsettings.ResumeLabel

// triggerBinding is the trigger of the activation with which the binding
// label of a dormant Work Item restarts it in a new Attempt, at the Stage
// of workflow.started (Q12).
const triggerBinding = definition.EventWorkflowStarted

// branchPrefix starts the head branch of a Work Item's Change Proposal,
// omnigrex/issue-<number> (Turn.branch).
const branchPrefix = "omnigrex/issue-"

// humanEvent is one normalized event that a human caused on GitHub and that
// may fire a human trigger of the Work Item's Definition (plan section 3.5)
// or resume it (Q12). kind is a human trigger kind, triggerResume, or
// triggerBinding for the binding label of a dormant Work Item (rebind);
// value is the label, command name, review state, push target, or Workflow;
// revision is the reviewed commit or the pushed head, which the request
// carries (Q15).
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
	if event.kind == triggerResume || event.kind == triggerBinding {
		return event.kind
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
		human.kind, human.value, human.label = githubprovider.TriggerLabel, event.Label, event.Label
		if githubsettings.SameLabel(event.Label, githubsettings.ResumeLabel) {
			human.kind, human.value = triggerResume, ""
		}
	case event.EventName == "issue_comment" && event.Command != nil:
		human.kind, human.value = githubprovider.TriggerCommand, event.Command.Name
	case event.EventName == "pull_request_review" && event.Review != nil && event.PullRequest != nil:
		if event.Review.State != githubprovider.ReviewStateApproved && event.Review.State != githubprovider.ReviewStateChangesRequested {
			return humanEvent{}, false, nil
		}
		human.kind, human.value, human.revision, human.pullRequest = githubprovider.TriggerReview, event.Review.State, event.Review.CommitID, event.PullRequest
		human.actor = webhook.Actor{}
		if event.Review.User != nil {
			human.actor = *event.Review.User
		}
	case event.EventName == "push" && event.Push != nil:
		human.kind, human.value, human.revision, human.branch = githubprovider.TriggerPush, githubprovider.PushChangeProposal, event.Push.After, event.Push.Branch
	default:
		return humanEvent{}, false, nil
	}
	if event.Issue != nil {
		human.issue = Issue{ID: event.Issue.ID, Number: event.Issue.Number}
	}
	if human.actor.ID <= 0 || human.actor.Login == "" || human.repository.ID <= 0 || human.repository.Owner == "" || human.repository.Name == "" ||
		(human.kind == githubprovider.TriggerLabel || human.kind == triggerResume || human.kind == githubprovider.TriggerCommand) && (human.issue.ID <= 0 || human.issue.Number <= 0) {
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
	// The credential and the App list are read only for an event that
	// concerns a Work Item (V5 r1 nit).
	var credential string
	resolve := func() (string, error) {
		if credential != "" {
			return credential, nil
		}
		resolved, err := coordinator.credential(ctx, event.repository)
		credential = resolved
		return resolved, err
	}
	id, found, err := coordinator.humanWorkItem(ctx, resolve, event)
	if err != nil || !found {
		return err
	}
	for attempt := range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", id, err)
		}
		if attempt == 0 {
			apps, err := coordinator.apps(ctx)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(apps, func(app string) bool { return strings.EqualFold(app, event.actor.Login) }) {
				return nil
			}
			if _, err := resolve(); err != nil {
				return err
			}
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
		if event.label != "" && (outcome != changed || event.kind == triggerResume) {
			issue := issueOf{coordinator: coordinator, credential: credential, reference: subject{Repository: event.repository, Issue: event.issue}}
			if err := issue.remove(ctx, event.label); err != nil {
				return fmt.Errorf("consume the label %s: %w", event.label, err)
			}
		}
		if outcome == changed || outcome == refused {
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
	// changed is a change of the Work Item. The resume label is consumed
	// with it; a trigger label is consumed by the effect that starts or
	// drops its activation (V5 r1 D9).
	changed
	// refused is a change that the budget refused, whose label is
	// consumed with it (V5 r1 D3).
	refused
)

// humanWorkItem finds the Work Item a human event concerns: the one of its
// Issue for a label or a command; for a review, the one whose Omnigrex
// marker the Change Proposal carries, if the Pull Request is that Work
// Item's Change Proposal; for a push, the one of the Issue whose Change
// Proposal branch it updated.
func (coordinator *Coordinator) humanWorkItem(ctx context.Context, credential func() (string, error), event humanEvent) (string, bool, error) {
	switch event.kind {
	case githubprovider.TriggerReview:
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
	case githubprovider.TriggerPush:
		number, err := strconv.Atoi(strings.TrimPrefix(event.branch, branchPrefix))
		if !strings.HasPrefix(event.branch, branchPrefix) || err != nil || number <= 0 || strconv.Itoa(number) != strings.TrimPrefix(event.branch, branchPrefix) {
			return "", false, nil
		}
		token, err := credential()
		if err != nil {
			return "", false, err
		}
		issue, err := coordinator.config.GitHub.GetIssue(ctx, token, event.repository.Owner, event.repository.Name, number)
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
		// (decision 1 of the V5 tests), or restarts one whose Attempt the
		// closure of its Issue cancelled (V7 r2 M6); anywhere else it is
		// consumed, so that no later Human Handoff resumes from a stale
		// label.
		if latest.State != repository.AttemptHumanHandoff && latest.State != repository.AttemptCancelled || requested(item, event.delivery) {
			return consumed, nil
		}
		if item.Closed {
			return coordinator.refuseClosed(ctx, credential, event, item, "Reopen it, then trigger it again.")
		}
		// A Turn that the handoff or the closure stops may still mutate
		// GitHub until it finishes: no new Attempt starts beside it (V5 r1
		// D5).
		if unfinishedTurn(*latest) {
			return coordinator.refuseAttempt(ctx, credential, event, item, finishingRefusal(*latest, fmt.Sprintf("Add `%s` again once it has finished.", githubsettings.ResumeLabel)))
		}
		return coordinator.newAttempt(ctx, credential, event, item, resumedStage(*latest), nil)
	}
	associated, concerns, err := coordinator.concernsChangeProposal(ctx, credential, item, event)
	if err != nil {
		return ignored, err
	}
	if !concerns {
		coordinator.config.Logger.DebugContext(ctx, "a review or push that does not concern the Work Item's Change Proposal fires no trigger",
			"work_item", item.ID, "trigger", event.trigger(), "delivery", event.delivery)
		return ignored, nil
	}
	// A trigger on the Pull Request a resume would adopt records it as the
	// association in the save of its request, so a later dequeue checks
	// the request's revision against its head (V5 r2, D12 extension).
	item.ChangeProposal = associated
	if latest.State == repository.AttemptActive && completing(item, latest.Number) {
		// The Attempt completes once its ending outcome's actions took
		// effect (Q28): a trigger then starts nothing (V3 carry-over 2).
		return ignored, nil
	}
	subscription, found, err := coordinator.subscription(ctx, credential, item, event.kind, event.value)
	if err != nil || !found {
		return ignored, err
	}
	stage, trigger := subscription.stage, subscription.trigger
	allowed, err := coordinator.actorHas(ctx, credential, event, trigger.Actor)
	if err != nil || !allowed {
		return ignored, err
	}
	if queuedRequest(item, event.delivery) {
		// A redelivery of an occurrence whose request is still queued
		// leaves its label on the Issue until the request starts or ends
		// (V5 r1 D9, V5 r2 nit).
		return ignored, nil
	}
	if requested(item, event.delivery) {
		return consumed, nil
	}
	if latest.State != repository.AttemptActive {
		// A closed Issue starts no work (Q12, V7 r2 M6).
		if item.Closed {
			return coordinator.refuseClosed(ctx, credential, event, item, "Reopen it, then trigger it again.")
		}
		if subscription.refused != "" {
			return coordinator.refuseAttempt(ctx, credential, event, item, subscription.refused)
		}
		// A Turn that the handoff or the closure stops may still mutate
		// GitHub until it finishes: no new Attempt starts beside it (V5 r1
		// D5, V5 r2 nit).
		if unfinishedTurn(*latest) {
			return coordinator.refuseAttempt(ctx, credential, event, item, finishingRefusal(*latest, "Trigger it again once it has finished."))
		}
		return coordinator.newAttempt(ctx, credential, event, item, stage.Name(), subscription.set)
	}
	head, err := coordinator.queueHead(ctx, item, event.revision != "" || slices.ContainsFunc(latest.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationPending && activation.Revision != ""
	}))
	if err != nil {
		return ignored, err
	}
	next := item.Clone()
	changing := &engine{item: &next, attempt: len(next.Attempts) - 1, definition: subscription.definition, stepBudget: coordinator.config.StepBudget, head: head, now: coordinator.config.Now()}
	outcome := changed
	if _, admitted := changing.request(stage, event.trigger(), event.revision, event.delivery); admitted {
		changing.startNext()
	} else {
		// The refusal records the occurrence in the save that hands off, so
		// a retried or redelivered occurrence changes nothing more but the
		// consumption of its label, which is retried now (V5 r1 D3).
		changing.refuse(stage, event.trigger(), event.delivery)
		outcome = refused
	}
	if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, next); err != nil {
		if errors.Is(err, repository.ErrStale) {
			return ignored, err
		}
		return ignored, fmt.Errorf("request Stage %s of Work Item %s: %w", stage.Name(), item.ID, err)
	}
	coordinator.logChange(ctx, item, next)
	return outcome, nil
}

// concernsChangeProposal reports whether a review or a push concerns the
// Work Item's associated Change Proposal (V5 r1 D12): a review of that Pull
// Request in the Work Item's repository, or a push to its recorded head
// branch there. Before an outcome recorded the association, the Change
// Proposal is the one Pull Request that a resume would adopt (Q20): the
// open one of the Work Item's branch that the Developer App opened with the
// Work Item's marker, such as one its running Turn just opened. Without
// either, neither concerns the Work Item. Any other human event concerns
// it. It returns the Work Item's association, the adopted one for a review
// or push that concerns an adoptable Pull Request.
func (coordinator *Coordinator) concernsChangeProposal(ctx context.Context, credential string, item repository.WorkItem, event humanEvent) (json.RawMessage, bool, error) {
	if event.kind != githubprovider.TriggerReview && event.kind != githubprovider.TriggerPush {
		return item.ChangeProposal, true, nil
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil || reference.Repository.ID != event.repository.ID {
		return nil, false, nil
	}
	associated := item.ChangeProposal
	if len(associated) == 0 {
		if associated, err = coordinator.adoptChangeProposal(ctx, credential, item); err != nil || len(associated) == 0 {
			return nil, false, err
		}
	}
	association, err := completestage.DecodePullRequest(associated)
	if err != nil {
		return nil, false, nil
	}
	if event.kind == githubprovider.TriggerReview {
		return associated, event.pullRequest != nil && event.pullRequest.ID == association.ID && event.pullRequest.Number == association.Number, nil
	}
	head := association.HeadRef
	if head == "" {
		head = branchPrefix + strconv.FormatInt(reference.Issue.Number, 10)
	}
	return associated, event.branch == head, nil
}

// SubscribesTriggerCommand reports whether the Work Item's Workflow
// subscribes the trigger command name on the Definition that a command
// would be matched on now (V5 r1 D10), so that the collaboration intake
// answers any other /omnigrex command as an invalid one (V5 r1 D11). An
// Attempt that is completing subscribes the commands of its snapshot,
// though they start nothing.
func (coordinator *Coordinator) SubscribesTriggerCommand(ctx context.Context, workItemID, name string) (bool, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Work Item %s: %w", workItemID, err)
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return false, err
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return false, err
	}
	_, found, err := coordinator.subscription(ctx, credential, item, githubprovider.TriggerCommand, name)
	return found, err
}

var _ webhook.TriggerCommands = (*Coordinator)(nil)

// subscribed is the Stage and trigger that a human trigger occurrence
// activates, of the Definition it is matched on.
type subscribed struct {
	definition definition.Definition
	stage      definition.Stage
	trigger    definition.Trigger
	// set is the default branch's Definition set that a finished Attempt's
	// subscription was matched on, which the new Attempt snapshots.
	set *definition.Set
	// refused is why a finished Attempt's reactivating trigger starts no
	// Attempt, when the default branch cannot run it (V5 r2, D10 nit).
	refused string
}

// subscription matches a human trigger occurrence of kind with value on the
// Work Item's Definition (V5 r1 D10): an ACTIVE Attempt's own snapshot; for
// a finished Attempt, in Human Handoff, COMPLETED, or CANCELLED, the
// Definition of the Work Item's Workflow at the current default branch, the
// one a new Attempt would snapshot, whose trigger must reactivate from the
// Attempt's state. When the default branch's
// Definitions do not load, or no longer define the Workflow, the
// occurrence is matched on the finished Attempt's snapshot instead: a
// reactivating trigger there is refused with the reason (V5 r2, D10 nit),
// and anything else subscribes nothing.
func (coordinator *Coordinator) subscription(ctx context.Context, credential string, item repository.WorkItem, kind, value string) (subscribed, bool, error) {
	latest := item.Attempts[len(item.Attempts)-1]
	if latest.State == repository.AttemptActive {
		restored, err := coordinator.restore(ctx, latest.Definition)
		if err != nil {
			return subscribed{}, false, err
		}
		stage, trigger, found := restored.Triggered(kind, value)
		return subscribed{definition: restored, stage: stage, trigger: trigger}, found, nil
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return subscribed{}, false, err
	}
	set, err := coordinator.definitions.Load(ctx, credential, reference.Repository.Owner, reference.Repository.Name)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return coordinator.refusedSubscription(ctx, latest, kind, value, "the Workflow Definitions of the default branch do not load: "+err.Error())
	}
	if err != nil {
		return subscribed{}, false, fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	loaded, found := set.Definition(item.Workflow)
	if !found {
		return coordinator.refusedSubscription(ctx, latest, kind, value,
			fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), item.Workflow, definition.Directory))
	}
	stage, trigger, found := loaded.Triggered(kind, value)
	if !found || !reactivatesFrom(trigger, latest.State) {
		return subscribed{}, false, nil
	}
	return subscribed{definition: loaded, stage: stage, trigger: trigger, set: &set}, true, nil
}

// refusedSubscription matches a human trigger occurrence on the snapshot of
// the finished Attempt latest when the default branch cannot run the Work
// Item's Workflow: a reactivating trigger there is refused with reason, so
// the occurrence is reported and its label consumed (V5 r2, D10 nit).
func (coordinator *Coordinator) refusedSubscription(ctx context.Context, latest repository.Attempt, kind, value, reason string) (subscribed, bool, error) {
	restored, err := coordinator.restore(ctx, latest.Definition)
	if err != nil {
		return subscribed{}, false, err
	}
	stage, trigger, found := restored.Triggered(kind, value)
	if !found || !reactivatesFrom(trigger, latest.State) {
		return subscribed{}, false, nil
	}
	return subscribed{definition: restored, stage: stage, trigger: trigger, refused: reason}, true, nil
}

// reactivatesFrom reports whether trigger starts a new Attempt after an
// Attempt that ended in state (Q12, decision E4 of F2a): after COMPLETED or
// Human Handoff when it names that state, and after the closure of the
// Issue cancelled the Attempt when it names any, since the dormant Work
// Item waits for a human to start it in any of these ways (V7 r2 M6).
func reactivatesFrom(trigger definition.Trigger, state repository.AttemptState) bool {
	switch state {
	case repository.AttemptCompleted:
		return trigger.Reactivates.Completed
	case repository.AttemptHumanHandoff:
		return trigger.Reactivates.HumanHandoff
	case repository.AttemptCancelled:
		return trigger.Reactivates.Any()
	}
	return false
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
		if attempt.Handoff != nil && attempt.Handoff.Occurrence == occurrence {
			return true
		}
		if slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.Occurrence == occurrence }) {
			return true
		}
	}
	return false
}

// queuedRequest reports whether the human trigger occurrence requested an
// activation that is still queued.
func queuedRequest(item repository.WorkItem, occurrence string) bool {
	for _, attempt := range item.Attempts {
		if slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
			return activation.Occurrence == occurrence && activation.State == repository.ActivationPending
		}) {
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
// restarts: for a human trigger's budget refusal while an activation was
// active, the Stage of that interrupted activation (V5 r2 E4); otherwise the
// refused Stage of an exhausted budget (decision 6 of the V5 tests); then
// the Stage of the activation the handoff interrupted (V5 r1 D4); and, when
// none was active or queued, such as after the Attempt's ending outcome,
// the Stage of the activation the Handoff names, which owned the failed
// effect. An Attempt without a Handoff, which the closure of its Issue
// cancelled, has nothing to resume: it is "", and the restart begins at the
// Stage of workflow.started (newAttempt, V7 r2 M6).
func resumedStage(attempt repository.Attempt) string {
	if attempt.Handoff == nil {
		return ""
	}
	if attempt.Handoff.Stage != "" && (attempt.Handoff.Occurrence == "" || attempt.Handoff.Interrupted == "") {
		return attempt.Handoff.Stage
	}
	named := attempt.Handoff.Interrupted
	if named == "" {
		named = attempt.Handoff.Activation
	}
	index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == named })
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

// newAttempt starts a new Attempt of the Work Item at stage (Q12), the one
// path of every Attempt after the first: a resume from Human Handoff, a
// reactivation from Human Handoff or COMPLETED, and the restart of a
// dormant Work Item, whose Issue was reopened, by its binding label, the
// resume label, or a reactivating trigger. A stage of "" is the Stage of
// workflow.started, at which a restart without a Human Handoff begins
// (V7 r2 M6). It binds the snapshot of the default branch's Definition of
// the Work Item's Workflow and the GitHub settings at that time (Q8,
// decision 7 of the V5 tests), and emits no workflow.started: its one
// activation of the Stage starts at once, with a fresh budget (Q11), on the
// Change Proposal that the Work Item's earlier work opened, which it adopts
// when no outcome verified it yet. Its first effects release the Work
// Item's Participant retention (V1p r2, V5 r1 D7), so the release takes
// effect only with the Attempt that commits, and retire the clarification
// rounds of the earlier Attempts, so that no answer to one reaches the new
// Attempt (V7 r2 M7). The Attempt clears Dormant. A default branch that
// cannot run the Stage consumes the label and reports why on the Issue, as
// a binding that does not bind does.
func (coordinator *Coordinator) newAttempt(ctx context.Context, credential string, event humanEvent, item repository.WorkItem, stageName string, matched *definition.Set) (fired, error) {
	var set definition.Set
	if matched != nil {
		set = *matched
	} else {
		loaded, err := coordinator.definitions.Load(ctx, credential, event.repository.Owner, event.repository.Name)
		if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
			return coordinator.refuseAttempt(ctx, credential, event, item, "the Workflow Definitions of the default branch do not load: "+err.Error())
		}
		if err != nil {
			return ignored, fmt.Errorf("load the Workflow Definitions: %w", err)
		}
		set = loaded
	}
	loaded, found := set.Definition(item.Workflow)
	if !found {
		return coordinator.refuseAttempt(ctx, credential, event, item, fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), item.Workflow, definition.Directory))
	}
	var stage definition.Stage
	if stageName == "" {
		if stage, found = loaded.Activated(definition.EventWorkflowStarted); !found {
			return coordinator.refuseAttempt(ctx, credential, event, item, fmt.Sprintf("no Stage of Workflow `%s` of the default branch at %s is activated by %s.", item.Workflow, set.CommitSHA(), definition.EventWorkflowStarted))
		}
	} else if stage, found = loaded.Stage(stageName); !found {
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
	if refusal, err := coordinator.newAttemptChangeProposal(ctx, credential, event, &next, stage, set.CommitSHA()); err != nil {
		return ignored, err
	} else if refusal.reason != "" {
		return coordinator.reportRefusal(ctx, credential, item, refusal.operation(event), refusal.reason)
	}
	// A reactivation by a request whose revision is no longer the Change
	// Proposal's head starts nothing, as a queued one is dropped at dequeue
	// (Q15, V5 r1 D1).
	if event.revision != "" {
		head, err := coordinator.queueHead(ctx, next, true)
		if err != nil {
			return ignored, err
		}
		if head != "" && head != event.revision {
			coordinator.config.Logger.InfoContext(ctx, "a reactivation by a stale revision started no Attempt",
				"work_item", item.ID, "stage", stage.Name(), "revision", event.revision, "head", head)
			return consumed, nil
		}
	}
	// A github_checks Stage evaluates the checks of a Change Proposal head
	// (Q10): the revision of its trigger, or for a resume the live head,
	// on which a fresh evaluation starts.
	evaluated := event.revision
	if stage.Kind() == githubprovider.StageKindChecks && evaluated == "" {
		if evaluated, err = coordinator.queueHead(ctx, next, true); err != nil {
			return ignored, err
		}
		if evaluated == "" {
			return coordinator.refuseAttempt(ctx, credential, event, item, fmt.Sprintf("the Work Item has no open Change Proposal whose checks the Stage `%s` would evaluate.", stage.Name()))
		}
	}
	number := len(next.Attempts) + 1
	next.Dormant = false
	next.Attempts = append(next.Attempts, repository.Attempt{
		Number: number, Definition: snapshot.Hash, SourceCommit: snapshot.SourceCommit, State: repository.AttemptActive,
		CompletedLabel: settings.CompletedLabel, HandoffLabel: settings.HumanHandoffLabel,
	})
	starting := &engine{item: &next, attempt: number - 1, definition: loaded, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now()}
	id := starting.activate(stage, event.trigger(), evaluated)
	first := &next.Attempts[number-1].Activations[0]
	first.Revision, first.Occurrence = event.revision, event.delivery
	if coordinator.config.Retention != nil {
		starting.enqueue(id, listRetention, 0, effectReleaseRetention, "")
	}
	starting.enqueue(id, listRetire, 0, effectRetireRounds, "")
	starting.start(0)
	if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, next); err != nil {
		if errors.Is(err, repository.ErrStale) {
			return ignored, err
		}
		return ignored, fmt.Errorf("start Attempt %d of Work Item %s: %w", number, item.ID, err)
	}
	coordinator.logChange(ctx, item, next)
	return changed, nil
}

// carriedState is what became of the Pull Request of a Work Item's
// association when a new Attempt starts (V5 r2 E5).
type carriedState int

const (
	// carriedOpen is an open Pull Request, which the new Attempt carries.
	carriedOpen carriedState = iota
	// carriedClosed was closed without being merged.
	carriedClosed
	// carriedMerged was merged.
	carriedMerged
	// carriedReplaced no longer has the association's identity.
	carriedReplaced
)

// carriedChangeProposal returns what became of the Pull Request of the Work
// Item's association, and its number (V5 r2 E5): a new Attempt carries it
// only while it is open.
func (coordinator *Coordinator) carriedChangeProposal(ctx context.Context, credential string, item repository.WorkItem) (carriedState, int64, error) {
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return 0, 0, err
	}
	association, err := completestage.DecodePullRequest(item.ChangeProposal)
	if err != nil {
		return 0, 0, err
	}
	pullRequest, err := coordinator.changeProposal(ctx, credential, reference.Repository, association.ID, association.Number)
	switch {
	case errors.Is(err, errChangeProposalReplaced):
		return carriedReplaced, association.Number, nil
	case err != nil:
		return 0, 0, err
	case pullRequest.Merged:
		return carriedMerged, association.Number, nil
	case pullRequest.State != "open":
		return carriedClosed, association.Number, nil
	}
	return carriedOpen, association.Number, nil
}

// attemptRefusal is why a new Attempt cannot start, and the identity of the
// one comment that reports it: by default the refused delivery's, so each
// refused delivery is reported once, or, for a refusal that does not change
// from one delivery to the next, such as that of every push to the branch
// of a closed Change Proposal, its own, so it is reported once however many
// deliveries it refuses (V5 r4 K3).
type attemptRefusal struct {
	reason string
	once   string
}

// operation is the comment operation of the refusal of event.
func (refusal attemptRefusal) operation(event humanEvent) string {
	if refusal.once != "" {
		return "attempt-refused-" + refusal.once
	}
	return "attempt-refused-" + event.delivery
}

// newAttemptChangeProposal settles the Change Proposal of a new Attempt
// whose first activation runs stage (V5 r2 E5, r3 F2, F3, N2), on next, and
// returns why the Attempt cannot start, if it cannot. The Attempt carries
// the association while its Pull Request is open; without one it adopts the
// one open Pull Request of the Work Item's branch that the Developer App
// opened with the Work Item's marker. No Attempt starts on merged work: an
// associated Pull Request, or one of the branch, that was merged. A review
// or push that concerns an associated Pull Request that was closed starts
// none either, reported once per closed Pull Request, kind of trigger, and
// Attempt that it follows (V7 r2 M11), so a Pull Request closed again after
// a later Attempt is reported again; and neither does a Stage that takes
// change_proposal and whose Role cannot open a Pull Request, when none is
// open.
func (coordinator *Coordinator) newAttemptChangeProposal(ctx context.Context, credential string, event humanEvent, next *repository.WorkItem, stage definition.Stage, commit string) (attemptRefusal, error) {
	if len(next.ChangeProposal) != 0 {
		state, number, err := coordinator.carriedChangeProposal(ctx, credential, *next)
		if err != nil {
			return attemptRefusal{}, err
		}
		switch state {
		case carriedMerged:
			return attemptRefusal{reason: mergedRefusal(number)}, nil
		case carriedClosed:
			if event.revision != "" {
				what := "push"
				if event.kind == githubprovider.TriggerReview {
					what = "review"
				}
				return attemptRefusal{
					reason: fmt.Sprintf("its Change Proposal, Pull Request #%d, was closed without being merged, so the %s starts no Stage on it. "+
						"Reopen the Pull Request to work on it again.", number, what),
					once: fmt.Sprintf("closed-%d-%d-%s", len(next.Attempts), number, what),
				}, nil
			}
			next.ChangeProposal = nil
		case carriedReplaced:
			next.ChangeProposal = nil
		}
	}
	if len(next.ChangeProposal) == 0 {
		reference, err := decodeSubject(next.Subject)
		if err != nil {
			return attemptRefusal{}, err
		}
		proposals, err := coordinator.branchProposals(ctx, credential, reference.Repository, reference.Issue.Number, next.ID)
		if err != nil {
			return attemptRefusal{}, err
		}
		switch {
		case proposals.adoptable != nil:
			if next.ChangeProposal, err = completestage.EncodePullRequest(*proposals.adoptable); err != nil {
				return attemptRefusal{}, err
			}
		case len(proposals.merged) != 0:
			return attemptRefusal{reason: mergedRefusal(proposals.merged[len(proposals.merged)-1])}, nil
		}
	}
	if len(next.ChangeProposal) != 0 || stage.Kind() == githubprovider.StageKindChecks || !slices.Contains(stage.Inputs(), definition.InputChangeProposal) {
		return attemptRefusal{}, nil
	}
	reference, err := decodeSubject(next.Subject)
	if err != nil {
		return attemptRefusal{}, err
	}
	_, policy, err := coordinator.profile(ctx, credential, reference.Repository, commit, stage.Profile())
	if err != nil {
		return attemptRefusal{}, err
	}
	if slices.Contains(policy.MCPTools, "open_pr") {
		return attemptRefusal{}, nil
	}
	return attemptRefusal{reason: fmt.Sprintf("the Work Item has no open Change Proposal for the Stage `%s`, whose Role `%s` cannot open one.", stage.Name(), policy.Role)}, nil
}

// refuseClosed refuses a human trigger that would start an Attempt of a
// Work Item whose Issue is closed (Q12, V7 r2 M6), with a comment: once per
// refused label or command, and, as for a closed Change Proposal, once per
// kind of trigger and Attempt for the reviews and pushes, however many of
// them arrive (V5 r4 K3). again says how to trigger the work once the Issue
// is reopened.
func (coordinator *Coordinator) refuseClosed(ctx context.Context, credential string, event humanEvent, item repository.WorkItem, again string) (fired, error) {
	refusal := attemptRefusal{reason: "the Issue is closed, and a closed Issue starts no work. " + again}
	if event.kind == githubprovider.TriggerReview || event.kind == githubprovider.TriggerPush {
		refusal.once = fmt.Sprintf("issue-closed-%d-%s", len(item.Attempts), event.kind)
	}
	return coordinator.reportRefusal(ctx, credential, item, refusal.operation(event), refusal.reason)
}

// finishingRefusal is why no new Attempt starts after latest while a Turn
// that its Human Handoff or the closure of its Issue stopped is still
// finishing (V5 r1 D5), with what to do then.
func finishingRefusal(latest repository.Attempt, again string) string {
	if latest.State == repository.AttemptCancelled {
		return fmt.Sprintf("the Turn that the closure of the Issue stopped in Attempt %d is still finishing. %s", latest.Number, again)
	}
	return fmt.Sprintf("the Turn that the Human Handoff of Attempt %d stopped is still finishing. %s", latest.Number, again)
}

// mergedRefusal is why no new Attempt starts on merged work.
func mergedRefusal(number int64) string {
	return fmt.Sprintf("its Change Proposal, Pull Request #%d, was merged, so no Stage works on it again. Open a new Issue for further work.", number)
}

// adoptChangeProposal returns the association of the Change Proposal that
// the Work Item's interrupted work opened without declaring an outcome that
// verified it (Q20): the one open Pull Request of the Work Item's branch
// that the Developer App opened with the Work Item's Omnigrex marker
// (branchProposals). It is nil when there is none.
func (coordinator *Coordinator) adoptChangeProposal(ctx context.Context, credential string, item repository.WorkItem) (json.RawMessage, error) {
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return nil, err
	}
	proposals, err := coordinator.branchProposals(ctx, credential, reference.Repository, reference.Issue.Number, item.ID)
	if err != nil || proposals.adoptable == nil {
		return nil, err
	}
	return completestage.EncodePullRequest(*proposals.adoptable)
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
	return coordinator.reportRefusal(ctx, credential, item, attemptRefusal{reason: reason}.operation(event), reason)
}

// reportRefusal consumes the label of an event whose new Attempt cannot
// start and reports why in the Omnigrex comment of operation on the Issue,
// which is posted once.
func (coordinator *Coordinator) reportRefusal(ctx context.Context, credential string, item repository.WorkItem, operation, reason string) (fired, error) {
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return ignored, err
	}
	issue := issueOf{coordinator: coordinator, credential: credential, reference: reference}
	body := fmt.Sprintf("Omnigrex did not start a new Attempt of Workflow `%s`: %s", item.Workflow, bounded(reason, maxReportedReason))
	if err := issue.comment(ctx, item.ID, operation, body); err != nil {
		return ignored, fmt.Errorf("report the refused Attempt: %w", err)
	}
	return consumed, nil
}
