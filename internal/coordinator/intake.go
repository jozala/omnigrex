package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// maxReportedReason bounds the reason a rejection report quotes.
const maxReportedReason = 2000

// bindingEvent is a binding trigger: the binding label added to an Issue.
type bindingEvent struct {
	deliveryID string
	label      string
	workflow   string
	permission integration.Permission
	workItem   integration.WorkItemReference
	repository githubprovider.Repository
	issue      githubprovider.Issue
}

var _ integration.Core = (*Coordinator)(nil)

// Receive implements integration.Core: it applies one trigger of the
// provider. A binding binds the Issue's Work Item (applyBinding); the
// closure and the reopening of an Issue change its Work Item's lifecycle
// (Q12); a human trigger may fire a human trigger of the Work Item's
// Definition or resume it (applyHuman). Every effect of a trigger is
// idempotent, so a trigger that is delivered again after an effect, because
// a failure was returned before its delivery completed, applies once. A
// trigger that lacks the Work Item it concerns can never be applied and is
// ErrInvalidTrigger.
func (coordinator *Coordinator) Receive(ctx context.Context, trigger integration.Trigger) error {
	switch trigger.Kind {
	case integration.TriggerBinding:
		reference, err := subjectOf(trigger)
		if err != nil {
			return err
		}
		if trigger.Permission == nil {
			return fmt.Errorf("%w: the binding of delivery %s carries no permission", integration.ErrInvalidTrigger, trigger.Delivery)
		}
		return coordinator.applyBinding(ctx, bindingEvent{
			deliveryID: trigger.Delivery, label: trigger.Label, workflow: trigger.Value, permission: trigger.Permission,
			workItem: trigger.WorkItem, repository: reference.Repository, issue: reference.Issue,
		})
	case integration.TriggerLifecycle:
		reference, err := subjectOf(trigger)
		if err != nil {
			return err
		}
		return coordinator.applyIssueState(ctx, trigger.WorkItem.ID, reference.Repository, reference.Issue)
	}
	human, err := humanOf(trigger)
	if err != nil {
		return err
	}
	if human.permission == nil {
		return fmt.Errorf("%w: the %s trigger of delivery %s carries no permission", integration.ErrInvalidTrigger, trigger.Kind, trigger.Delivery)
	}
	return coordinator.applyHuman(ctx, human)
}

// subjectOf decodes the subject of the Work Item a trigger concerns.
func subjectOf(trigger integration.Trigger) (githubprovider.Subject, error) {
	reference, err := githubprovider.DecodeSubject(trigger.WorkItem.Subject)
	if err != nil || trigger.WorkItem.ID == "" {
		return githubprovider.Subject{}, fmt.Errorf("%w: the %s trigger of delivery %s concerns no Work Item: %w", integration.ErrInvalidTrigger, trigger.Kind, trigger.Delivery, err)
	}
	return reference, nil
}

// applyBinding applies the binding label of a human with write permission or
// above (Q9, Q16); any other actor's label has no effect at all.
func (coordinator *Coordinator) applyBinding(ctx context.Context, event bindingEvent) error {
	level, err := event.permission.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("check the binding actor's permission: %w", err)
	}
	if !githubapi.RoleAtLeast(level, githubapi.RoleWrite) {
		return nil
	}
	// The rest of the binding, such as the restart of a dormant Work Item
	// (rebind), holds the actor to the level resolved here.
	event.permission = integration.FixedPermission(level)
	credential, err := coordinator.reads.DeliveryCredential(ctx, event.deliveryID, event.repository)
	if err != nil {
		return err
	}
	return coordinator.bind(ctx, credential, event)
}

// bind binds the Issue's Work Item to the label's Workflow and starts its
// first Attempt, or rejects the label. A binding of a closed Issue starts
// nothing (Q12): the Issue's state is read when the binding applies, so a
// binding label added while the Issue is closed never starts a Work Item;
// the label is removed with a comment that explains why. The Workflow's
// Definitions and the
// repository's GitHub settings file must both load at the default branch
// (Q7). The Attempt starts with the activation of the Stage of
// workflow.started, whose start effects run at once. A Work Item bound to
// the same Workflow resumes its due effects, so a repeated binding is
// idempotent; one bound to another Workflow keeps its binding.
func (coordinator *Coordinator) bind(ctx context.Context, credential string, event bindingEvent) error {
	id := event.workItem.ID
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	switch {
	case err == nil:
		return coordinator.rebind(ctx, credential, event, item)
	case !errors.Is(err, repository.ErrNotFound):
		return fmt.Errorf("read Work Item %s: %w", id, err)
	}
	if open, err := coordinator.issueOpen(ctx, credential, event.repository, event.issue); err != nil {
		return err
	} else if !open {
		// A closed Issue starts no work (Q12), and reopening it starts
		// none either, so the label is rejected like any binding that
		// does not bind.
		return coordinator.reject(ctx, event, "the Issue is closed, and a closed Issue starts no work. Reopen it, then add the label again.")
	}
	started, rejection, err := coordinator.startAttempt(ctx, credential, event, id)
	if err != nil || rejection != "" {
		if rejection != "" {
			return coordinator.reject(ctx, event, rejection)
		}
		return err
	}
	item = repository.WorkItem{ID: id, Subject: event.workItem.Subject, Workflow: event.workflow}
	started.begin(&item, coordinator.config.Now())
	created, err := coordinator.config.Repositories.WorkItems.Create(ctx, item)
	if errors.Is(err, repository.ErrExists) {
		return coordinator.rebind(ctx, credential, event, created)
	}
	if err != nil {
		return fmt.Errorf("create Work Item %s: %w", id, err)
	}
	coordinator.logChange(ctx, repository.WorkItem{}, created)
	return coordinator.drain(ctx, created.ID)
}

// attemptStart is the first Attempt of a Work Item, loaded for its binding:
// the Workflow's Definition at the default branch, its snapshot, and the
// Stage that workflow.started activates.
type attemptStart struct {
	definition definition.Definition
	snapshot   definition.Snapshot
	stage      definition.Stage
	profile    string
	stepBudget stepbudget.Limit
	// completedLabel and handoffLabel are the COMPLETED and Human Handoff
	// labels of the GitHub settings the Attempt starts with (V5 r1).
	completedLabel, handoffLabel string
}

// begin appends the first Attempt to item, with the activation of the
// workflow.started Stage in a new Participant of its Agent Profile (Q22),
// and starts it at now.
func (start attemptStart) begin(item *repository.WorkItem, now time.Time) {
	participant := participantFor(item, start.profile)
	activationID := activationIdentity(item.ID, 1, 1)
	item.Attempts = append(item.Attempts, repository.Attempt{
		Number: 1, Definition: start.snapshot.Hash, SourceCommit: start.snapshot.SourceCommit, State: repository.AttemptActive,
		CompletedLabel: start.completedLabel, HandoffLabel: start.handoffLabel,
		Activations: []repository.Activation{{
			ID: activationID, Stage: start.stage.Name(), Trigger: definition.EventWorkflowStarted, State: repository.ActivationPending,
			Participant: participant.ID, TurnRequestID: activationID,
		}},
	})
	(&engine{item: item, definition: start.definition, stepBudget: start.stepBudget, now: now}).start(0)
}

// startAttempt loads the first Attempt that a binding starts on Work Item
// id: the Workflow's Definitions must load at the default branch for the
// provider, its configuration of the repository there included (Q7), and
// every Definition has a Stage that workflow.started activates. It stores
// the Definition snapshot. A rejection is the reason the binding label is
// rejected for.
func (coordinator *Coordinator) startAttempt(ctx context.Context, credential string, event bindingEvent, id string) (attemptStart, string, error) {
	if !definition.ValidWorkflowName(event.workflow) {
		return attemptStart{}, fmt.Sprintf("`%s` is not a Workflow name.", event.workflow), nil
	}
	set, err := coordinator.definitions.Load(ctx, credential, event.repository.Owner, event.repository.Name)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return attemptStart{}, definition.LoadFailure(err), nil
	}
	if err != nil {
		return attemptStart{}, "", fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	loaded, found := set.Definition(event.workflow)
	if !found {
		return attemptStart{}, fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), event.workflow, definition.Directory), nil
	}
	stage, found := loaded.Activated(definition.EventWorkflowStarted)
	if !found {
		return attemptStart{}, "", fmt.Errorf("the loaded Workflow `%s` has no Stage that %s activates", event.workflow, definition.EventWorkflowStarted)
	}
	set, err = coordinator.definitions.Configured(ctx, credential, event.repository.Owner, event.repository.Name, set)
	if errors.Is(err, definition.ErrInvalidDefinition) {
		return attemptStart{}, definition.LoadFailure(err), nil
	}
	if err != nil {
		return attemptStart{}, "", fmt.Errorf("read the repository configuration: %w", err)
	}
	completedLabel, handoffLabel, err := githubprovider.PresentationLabels(set)
	if err != nil {
		return attemptStart{}, "", err
	}
	profile, _ := set.Profile(stage.Profile())
	snapshot, err := loaded.Snapshot(set.CommitSHA())
	if err != nil {
		return attemptStart{}, "", err
	}
	if err := coordinator.config.Repositories.Snapshots.Put(ctx, repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}); err != nil {
		return attemptStart{}, "", fmt.Errorf("store the Definition snapshot: %w", err)
	}
	return attemptStart{
		definition: loaded, snapshot: snapshot, stage: stage, profile: string(profile.Name()), stepBudget: coordinator.config.StepBudget,
		completedLabel: completedLabel, handoffLabel: handoffLabel,
	}, "", nil
}

// rebind handles a binding label of an already bound Work Item. A dormant
// Work Item, whose Issue was reopened after it was closed, starts its next
// Attempt at the Stage of workflow.started through the one path of every
// new Attempt (newAttempt, Q12): on the Change Proposal its earlier work
// opened, carried or adopted, in its own Participants and collaboration
// (Q22), once the Participant retention of the closure is released and the
// clarification rounds of its earlier Attempts are retired. A closed Issue
// (V7 r3 P2), merged work, or a Turn that the closure stopped and that is
// still finishing refuses the rebind with a comment, and the refused label
// stays on the Issue: the finishing refusal says to remove it and add it
// again (V7 r3 P7). A Work Item whose Issue was reopened after the closure,
// before the reopening applied, first applies it. Any other Work Item bound
// to the same Workflow resumes its due effects, so a repeated binding is
// idempotent; one bound to another Workflow keeps its binding.
func (coordinator *Coordinator) rebind(ctx context.Context, credential string, event bindingEvent, item repository.WorkItem) error {
	if item.Workflow != event.workflow {
		return coordinator.reject(ctx, event, fmt.Sprintf("this Issue is already bound to Workflow `%s`, and a binding never changes.", item.Workflow))
	}
	restart := humanEvent{
		delivery: event.deliveryID, repository: event.repository, kind: triggerBinding, value: event.workflow, issue: event.issue,
		workItem: event.workItem.ID, permission: event.permission,
	}
	if !item.Closed && !item.Dormant {
		return coordinator.drain(ctx, item.ID)
	}
	open, err := coordinator.issueOpen(ctx, credential, event.repository, event.issue)
	if err != nil {
		return err
	}
	if !open {
		// A closed Issue starts no work (Q12), as for every other human
		// trigger (V7 r3 P2). The refused label stays on the Issue, so it
		// starts work only when it is added again (V7 r4 Q3).
		again := fmt.Sprintf("Reopen the Issue, then remove the label `%s` and add it again.", event.label)
		_, err := coordinator.refuseClosed(ctx, restart, item, again)
		return err
	}
	if item.Closed {
		// The Issue's reopening has not applied yet: it applies now, as its
		// own delivery would, since the Issue state is level-based.
		if err := coordinator.applyIssueState(ctx, item.ID, event.repository, event.issue); err != nil {
			return err
		}
		if item, err = coordinator.config.Repositories.WorkItems.Get(ctx, item.ID); err != nil {
			return fmt.Errorf("read Work Item %s: %w", item.ID, err)
		}
	}
	for range staleRetries {
		if !item.Dormant {
			return coordinator.drain(ctx, item.ID)
		}
		latest := item.Attempts[len(item.Attempts)-1]
		var outcome fired
		if unfinishedTurn(latest) {
			again := fmt.Sprintf("Remove the label `%s` and add it again once it has finished.", event.label)
			outcome, err = coordinator.refuseAttempt(ctx, restart, item, finishingRefusal(latest, again))
		} else {
			outcome, err = coordinator.newAttempt(ctx, credential, restart, item, "", nil)
		}
		if errors.Is(err, repository.ErrStale) {
			if item, err = coordinator.config.Repositories.WorkItems.Get(ctx, item.ID); err != nil {
				return fmt.Errorf("read Work Item %s: %w", item.ID, err)
			}
			continue
		}
		if err != nil || outcome != changed {
			return err
		}
		return coordinator.drain(ctx, item.ID)
	}
	return fmt.Errorf("start the next Attempt of Work Item %s: %w", item.ID, repository.ErrStale)
}

// issueOpen reads whether the Issue is open now.
func (coordinator *Coordinator) issueOpen(ctx context.Context, credential string, repository githubprovider.Repository, issue githubprovider.Issue) (bool, error) {
	read, err := coordinator.reads.GitHub.GetIssue(ctx, credential, repository.Owner, repository.Name, int(issue.Number))
	if err != nil {
		return false, fmt.Errorf("read the state of Issue #%d: %w", issue.Number, err)
	}
	if read.ID != issue.ID {
		return false, fmt.Errorf("issue #%d is no longer the Issue %d", issue.Number, issue.ID)
	}
	return read.State == "open", nil
}

// applyIssueState brings the Work Item of an Issue that was closed or
// reopened to the Issue's state when the event applies, read from GitHub,
// so that a replayed or reordered delivery applies the current state (Q12).
// An Issue without a Work Item, id, changes nothing.
//
// The closure ends the Work Item: its ACTIVE Attempt, if any, is cancelled
// (engine.cancel), and the retention of its Participants is scheduled once
// per closure, if the platform keeps retention and the retention can
// succeed (retainable); a COMPLETED or handed-off Attempt stays as it is.
// The reopening leaves the closed Work Item dormant: nothing runs until a
// binding (rebind) or a human trigger (fire) starts its next Attempt.
func (coordinator *Coordinator) applyIssueState(ctx context.Context, id string, where githubprovider.Repository, issue githubprovider.Issue) error {
	if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, id); errors.Is(err, repository.ErrNotFound) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read Work Item %s: %w", id, err)
	}
	credential, err := coordinator.credential(ctx, where)
	if err != nil {
		return err
	}
	open, err := coordinator.issueOpen(ctx, credential, where, issue)
	if err != nil {
		return err
	}
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", id, err)
		}
		next := item.Clone()
		switch {
		case !open && !item.Closed:
			if err := coordinator.close(ctx, &next); err != nil {
				return err
			}
		case open && item.Closed:
			next.Closed, next.Dormant = false, true
		default:
			return coordinator.drain(ctx, id)
		}
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, next)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the Issue state of Work Item %s: %w", id, err)
		}
		coordinator.logChange(ctx, item, saved)
		if saved.Closed {
			cancelled := len(saved.Attempts) > 0 && saved.Attempts[len(saved.Attempts)-1].State == repository.AttemptCancelled && item.Attempts[len(item.Attempts)-1].State == repository.AttemptActive
			coordinator.config.Logger.InfoContext(ctx, "an Issue was closed; its Work Item ended", "work_item", id, "attempt", saved.Attempts[len(saved.Attempts)-1].Number, "cancelled", cancelled)
		} else {
			coordinator.config.Logger.InfoContext(ctx, "an Issue was reopened; its Work Item is dormant until a binding or a human trigger starts its next Attempt", "work_item", id)
		}
		return coordinator.drain(ctx, id)
	}
	return fmt.Errorf("record the Issue state of Work Item %s: %w", id, repository.ErrStale)
}

// close ends the Work Item of a closed Issue (Q12).
func (coordinator *Coordinator) close(ctx context.Context, item *repository.WorkItem) error {
	item.Closed, item.Dormant = true, false
	latest := len(item.Attempts) - 1
	restored, err := coordinator.restore(ctx, item.Attempts[latest].Definition)
	if err != nil {
		return err
	}
	changed := &engine{item: item, attempt: latest, definition: restored, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now()}
	if _, active := item.ActiveAttempt(); active {
		changed.cancel()
	}
	if coordinator.config.Retention == nil || !retainable(*item, item.Effects) {
		return nil
	}
	closures := 0
	for _, effect := range item.Effects {
		if effect.Kind == effectRetainParticipants {
			closures++
		}
	}
	activations := item.Attempts[latest].Activations
	deadline := coordinator.config.Now().Add(coordinator.config.ParticipantRetention).UTC().Truncate(time.Microsecond)
	changed.enqueue(activations[len(activations)-1].ID, fmt.Sprintf(listRetain, closures+1), 0, effectRetainParticipants, deadline.Format(time.RFC3339Nano))
	return nil
}

// live reports whether the platform holds the Participant (V7 r4 Q2): it is
// not retired because the platform collected it, and a Turn submission of
// an activation running it, which provisions its Agent Session first, was
// tried. A Participant that an Attempt appended, or re-pointed an
// activation to, whose first Turn submission was never tried, is not live.
func live(item repository.WorkItem, participant repository.Participant) bool {
	return !participant.Retired && slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool {
		if effect.Kind != effectSubmitTurn || effect.State != repository.EffectDone && effect.Tries == 0 {
			return false
		}
		activation := findActivation(&item, effect.Activation)
		return activation != nil && activation.Participant == participant.ID
	})
}

// retainable reports whether a Participant retention of the Work Item,
// queued after effects, can succeed (V7 r3 P5): one of its Participants is
// live on the platform (live), and no retention is live after effects
// (liveRetention), since the platform refuses to schedule a retention
// beside a live one, or for a Work Item without a live Participant. A
// closure queues the retention only when it is retainable, and the
// retention schedules nothing when it is no longer retainable once the
// effects before it ended (runEffect): a release that was still running
// when the closure queued it may have failed for good, or retired every
// Participant as collected, since.
func retainable(item repository.WorkItem, effects []repository.Effect) bool {
	return !liveRetention(effects) &&
		slices.ContainsFunc(item.Participants, func(participant repository.Participant) bool { return live(item, participant) })
}

// liveRetention reports whether effects leave a Participant retention of the
// Work Item live: the latest retention or release of the retention among
// them is a retention that a closure queued, or a release that failed for
// good and so left the retention it could not release live. A release that
// is DONE, or PENDING, which runs to its end before anything queued after
// it, releases the retention (V7 r3 P1). A release that a closure SKIPPED
// was never tried (engine.cancelSkips), so it never took effect, and the
// retention it would have released is still live (V7 r2 M14).
func liveRetention(effects []repository.Effect) bool {
	for index := len(effects) - 1; index >= 0; index-- {
		switch effect := effects[index]; effect.Kind {
		case effectReleaseRetention:
			if effect.State != repository.EffectSkipped {
				return effect.State == repository.EffectFailed
			}
		case effectRetainParticipants:
			return true
		}
	}
	return false
}

// participantOf is the Participant of a Work Item's Workflow for an Agent
// Profile, with its Agent Session (Q22): the generation of the Profile's
// Participants that retired before it, from 0, names a new identity.
func participantOf(workItem, profile string, generation int) repository.Participant {
	suffix := ""
	if generation > 0 {
		suffix = fmt.Sprintf(":%d", generation)
	}
	return repository.Participant{
		ID:        uuid.NewSHA1(integration.Identities, []byte(workItem+":participant:"+profile+suffix)).String(),
		Profile:   profile,
		SessionID: uuid.NewSHA1(integration.Identities, []byte(workItem+":session:"+profile+suffix)).String(),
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

// reject asks the provider to remove a binding label that does not bind
// and to report why in one Omnigrex comment on the Issue. Both actions are
// idempotent under their keys, so a retried delivery repeats neither.
func (coordinator *Coordinator) reject(ctx context.Context, event bindingEvent, reason string) error {
	operation := "binding-rejected-" + event.deliveryID
	if err := coordinator.act(ctx, event.deliveryID, event.workItem, operation+"-label", githubprovider.ActionLabelConsume, event.label); err != nil {
		return fmt.Errorf("remove the rejected binding label: %w", err)
	}
	if runes := []rune(reason); len(runes) > maxReportedReason {
		reason = string(runes[:maxReportedReason]) + "..."
	}
	body := fmt.Sprintf("Omnigrex did not bind this Issue to Workflow `%s` and removed the label `%s`: %s", event.workflow, event.label, reason)
	if err := coordinator.act(ctx, event.deliveryID, event.workItem, operation, githubprovider.ActionComment, body); err != nil {
		return fmt.Errorf("report the rejected binding: %w", err)
	}
	return nil
}

// act asks the provider to run one action on a Work Item under key, while
// the core applies the trigger of delivery, or as an effect if delivery is
// "".
func (coordinator *Coordinator) act(ctx context.Context, delivery string, workItem integration.WorkItemReference, key, kind, value string) error {
	return coordinator.config.Provider.Act(ctx, integration.ActionRequest{Key: key, WorkItem: workItem, Kind: kind, Value: value, Delivery: delivery})
}
