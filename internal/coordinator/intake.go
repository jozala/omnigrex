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
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// bindingEvent is a binding trigger of the Work Item's subject to a
// Workflow.
type bindingEvent struct {
	deliveryID string
	workflow   string
	permission integration.Permission
	workItem   integration.WorkItemReference
	actor      repository.Person
}

var _ integration.Core = (*Coordinator)(nil)

// Receive implements integration.Core: it applies one trigger of the
// provider. A binding binds the Issue's Work Item (applyBinding); the
// closure and the reopening of an Issue change its Work Item's lifecycle
// (Q12); a change of what presents a Work Item's states has them presented
// again (present); a human trigger may fire a human trigger of the Work
// Item's Definition or resume it (applyHuman). Every effect of a trigger is
// idempotent, so a trigger that is delivered again after an effect, because
// a failure was returned before its delivery completed, applies once. A
// trigger that lacks the Work Item it concerns can never be applied and is
// ErrInvalidTrigger.
func (coordinator *Coordinator) Receive(ctx context.Context, trigger integration.Trigger) error {
	switch trigger.Kind {
	case integration.TriggerBinding:
		if err := namesIssue(trigger); err != nil {
			return err
		}
		if trigger.Permission == nil {
			return fmt.Errorf("%w: the binding of delivery %s carries no permission", integration.ErrInvalidTrigger, trigger.Delivery)
		}
		return coordinator.applyBinding(ctx, bindingEvent{
			deliveryID: trigger.Delivery, workflow: trigger.Value, permission: trigger.Permission, workItem: trigger.WorkItem, actor: trigger.Actor,
		})
	case integration.TriggerLifecycle:
		if err := namesIssue(trigger); err != nil {
			return err
		}
		workItem, _, found, err := coordinator.find(ctx, trigger.WorkItem)
		if err != nil || !found {
			return err
		}
		return coordinator.applyIssueState(ctx, workItem, trigger)
	case integration.TriggerPresentation:
		if err := namesIssue(trigger); err != nil {
			return err
		}
		workItem, _, found, err := coordinator.find(ctx, trigger.WorkItem)
		if err != nil || !found {
			return err
		}
		return coordinator.present(ctx, workItem.ID)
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

// namesIssue checks that a trigger names the Issue it concerns, in its
// repository.
func namesIssue(trigger integration.Trigger) error {
	if trigger.WorkItem.Repository.ID <= 0 || trigger.WorkItem.Issue.ID <= 0 || trigger.WorkItem.Issue.Number <= 0 {
		return fmt.Errorf("%w: the %s trigger of delivery %s concerns no Issue", integration.ErrInvalidTrigger, trigger.Kind, trigger.Delivery)
	}
	return nil
}

// find resolves the Work Item that a trigger names (integration.Trigger)
// and returns its whole reference, with the repository as the trigger names
// it now, if it names one: the Work Item linked to the trigger's Issue, the
// one of its number in the trigger's repository, or the one of its ID. The
// Issue of a Started Work Item that is not bound yet finds none, but its
// reference has the ID that its binding creates the Work Item with. A Work
// Item of another repository than the trigger's is none that the trigger
// names (UI-Q3): the reference is the zero value, on which nothing acts.
func (coordinator *Coordinator) find(ctx context.Context, named integration.WorkItemReference) (integration.WorkItemReference, repository.WorkItem, bool, error) {
	workItems := coordinator.config.Repositories.WorkItems
	id, err := named.ID, error(nil)
	switch {
	case named.Issue.ID != 0:
		id, err = workItems.Linked(ctx, named.Issue.ID)
	case named.Number != 0:
		id, err = workItems.Numbered(ctx, named.Number)
	}
	if errors.Is(err, repository.ErrNotFound) {
		return named, repository.WorkItem{}, false, nil
	}
	if err != nil {
		return named, repository.WorkItem{}, false, fmt.Errorf("find the Work Item of a trigger: %w", err)
	}
	named.ID = id
	item, err := workItems.Get(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return named, repository.WorkItem{}, false, nil
	}
	if err != nil {
		return named, repository.WorkItem{}, false, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	found := referenceOf(item)
	if named.Repository.ID != 0 {
		if named.Repository.ID != found.Repository.ID {
			return integration.WorkItemReference{}, repository.WorkItem{}, false, nil
		}
		found.Repository = named.Repository
	}
	return found, item, true, nil
}

// newWorkItem is a Work Item before its first Attempt: what workItem names,
// with its title and description as intake read them from its open Linked
// Issue, bound to workflow.
func newWorkItem(workItem integration.WorkItemReference, texts repository.TextRevision, workflow string) repository.WorkItem {
	return repository.WorkItem{
		ID: workItem.ID, Repository: workItem.Repository, Issue: workItem.Issue, Texts: []repository.TextRevision{texts}, Workflow: workflow,
		Mirror: repository.Mirror{
			Title: repository.MirroredText{Revision: 1, At: texts.Updated}, Description: repository.MirroredText{Revision: 1, At: texts.Updated},
		},
	}
}

// applyBinding applies the binding label of a human with write permission or
// above (Q9, Q16); any other actor's label has no effect at all.
func (coordinator *Coordinator) applyBinding(ctx context.Context, event bindingEvent) error {
	level, err := event.permission.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("check the binding actor's permission: %w", err)
	}
	if !integration.PermissionAtLeast(level, permissionWrite) {
		return nil
	}
	if event.workItem, _, _, err = coordinator.find(ctx, event.workItem); err != nil {
		return err
	}
	if event.workItem == (integration.WorkItemReference{}) {
		return nil
	}
	reads, err := coordinator.reads(ctx, event.deliveryID, event.workItem)
	if err != nil {
		return err
	}
	return coordinator.bind(ctx, reads, event)
}

// bind binds the subject's Work Item to the binding's Workflow and starts
// its first Attempt, or rejects the binding. A subject without a Work Item
// gets one, with the subject's title and description as its first revision
// (UI-Q5). A binding of a closed subject starts nothing (Q12): the
// subject's state is read when the binding applies, so a binding made while
// the subject is closed never starts a Work Item; the binding is consumed
// and its rejection reported. The Workflow's Definitions must load at the
// default branch (Q7). The Attempt starts with the activation of the Stage
// of workflow.started, whose start effects run at once. A Work Item bound
// to the same Workflow resumes its due effects, so a repeated binding is
// idempotent; one bound to another Workflow keeps its binding.
func (coordinator *Coordinator) bind(ctx context.Context, reads integration.Reads, event bindingEvent) error {
	id := event.workItem.ID
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	switch {
	case err == nil:
		return coordinator.rebind(ctx, reads, event, item)
	case !errors.Is(err, repository.ErrNotFound):
		return fmt.Errorf("read Work Item %s: %w", id, err)
	}
	open, texts, err := reads.Texts(ctx)
	if err != nil {
		return err
	}
	if !open {
		// A closed subject starts no work (Q12), and reopening it starts
		// none either, so the binding is rejected like any binding that
		// does not bind.
		return coordinator.reject(ctx, event, integration.Refusal{Cause: integration.RefusedSubjectClosed})
	}
	started, rejection, err := coordinator.startAttempt(ctx, reads, event, id)
	if err != nil || rejection != "" {
		if rejection != "" {
			return coordinator.reject(ctx, event, integration.Refusal{Reason: rejection})
		}
		return err
	}
	if event.workItem.ID == "" {
		event.workItem.ID = uuid.NewString()
	}
	item = newWorkItem(event.workItem, texts, event.workflow)
	started.begin(&item, coordinator.config.Now())
	// The comments are read last, so that the least can change before the
	// Work Item exists and takes the comment events itself.
	// The one webhook Processor handles the events of what changes from here on
	// after this one, so they find the Work Item, and nothing is read again.
	comments, err := reads.Comments(ctx)
	if err != nil {
		return err
	}
	item.Entries = append(backfilled(comments), coordinator.humanAction(event.actor, event.deliveryID, startedText(event.workflow))...)
	created, err := coordinator.config.Repositories.WorkItems.Create(ctx, item)
	if errors.Is(err, repository.ErrExists) || errors.Is(err, repository.ErrStale) {
		// The subject got its Work Item since, or belongs to a Started Work
		// Item since, so the binding applies to that one.
		return coordinator.applyBinding(ctx, event)
	}
	if err != nil {
		return fmt.Errorf("create Work Item %s: %w", item.ID, err)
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
	// stageRoles binds the Workflow's agent Stages to their Roles.
	stageRoles map[string]role.ID
}

// begin appends the first Attempt to item, with the activation of the
// workflow.started Stage in a new Participant of its Agent Profile (Q22),
// and starts it at now.
func (start attemptStart) begin(item *repository.WorkItem, now time.Time) {
	participant := participantFor(item, start.profile)
	activationID := activationIdentity(item.ID, 1, 1)
	item.Attempts = append(item.Attempts, repository.Attempt{
		Number: 1, Definition: start.snapshot.Hash, SourceCommit: start.snapshot.SourceCommit, State: repository.AttemptActive,
		StageRoles: start.stageRoles,
		Activations: []repository.Activation{{
			ID: activationID, Stage: start.stage.Name(), Trigger: definition.EventWorkflowStarted, State: repository.ActivationPending,
			Participant: participant.ID, TurnRequestID: activationID,
		}},
	})
	(&engine{item: item, definition: start.definition, stepBudget: start.stepBudget, now: now}).start(0)
}

// startAttempt loads the first Attempt that a binding starts on Work Item
// id: the Workflow's Definitions must load at the default branch for the
// provider, with the provider's rules of a Definition (Q7), every
// Definition has a Stage that workflow.started activates, and the
// Workflow admits a human's binding label (M7-Q23), unless it starts a
// Started Work Item whose subject was closed before its binding in the
// Workflow it was started into (restartsStarted). It stores the
// Definition snapshot. A rejection is the reason the binding is rejected
// for.
func (coordinator *Coordinator) startAttempt(ctx context.Context, reads integration.Reads, event bindingEvent, id string) (attemptStart, string, error) {
	if !definition.ValidWorkflowName(event.workflow) {
		return attemptStart{}, fmt.Sprintf("`%s` is not a Workflow name.", event.workflow), nil
	}
	set, err := coordinator.definitions.Load(ctx, reads)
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
	if !loaded.AdmitsHumanBinding() {
		restarts, err := coordinator.restartsStarted(ctx, id, event.workflow)
		if err != nil {
			return attemptStart{}, "", err
		}
		if !restarts {
			return attemptStart{}, noHumanBinding(event.workflow), nil
		}
	}
	start, err := coordinator.firstAttempt(ctx, set, loaded)
	return start, "", err
}

// noHumanBinding is the reason a human's binding of a Workflow whose
// started_by lists no human binding, such as github_label, is rejected for
// (M7-Q23).
func noHumanBinding(workflow string) string {
	return fmt.Sprintf("the Workflow `%s` admits no human binding: its started_by lists none, so only the Workflows it names start it.", workflow)
}

// firstAttempt loads the first Attempt of the Workflow loaded, a
// Definition of set, and stores its Definition snapshot.
func (coordinator *Coordinator) firstAttempt(ctx context.Context, set definition.Set, loaded definition.Definition) (attemptStart, error) {
	stage, found := loaded.Activated(definition.EventWorkflowStarted)
	if !found {
		return attemptStart{}, fmt.Errorf("the loaded Workflow `%s` has no Stage that %s activates", loaded.Name(), definition.EventWorkflowStarted)
	}
	profile, _ := set.Profile(stage.Profile())
	snapshot, err := loaded.Snapshot(set.CommitSHA())
	if err != nil {
		return attemptStart{}, err
	}
	if err := coordinator.config.Repositories.Snapshots.Put(ctx, repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}); err != nil {
		return attemptStart{}, fmt.Errorf("store the Definition snapshot: %w", err)
	}
	return attemptStart{
		definition: loaded, snapshot: snapshot, stage: stage, profile: string(profile.Name()), stepBudget: coordinator.config.StepBudget,
		stageRoles: stageRoles(set, loaded),
	}, nil
}

// rebind handles a binding of an already bound Work Item. A dormant Work
// Item, whose subject was reopened after it was closed, starts its next
// Attempt at the Stage of workflow.started through the one path of every
// new Attempt (newAttempt, Q12): on the Change Proposal its earlier work
// opened, carried or adopted, in its own Participants and collaboration
// (Q22), once the Participant retention of the closure is released and the
// clarification rounds of its earlier Attempts are retired. The closure
// ended the Workflow (Q9), so the binding may name another Workflow: the
// Work Item is bound to it in the write that starts the Attempt, with
// Participants of its own (decision 0082), and the earlier Workflow's
// binding is removed from the subject. A closed subject (V7 r3 P2), merged
// work, or a Turn that the closure stopped and that is still finishing
// refuses the rebind with a report, and the refused binding is not
// consumed: the finishing refusal says to make it again (V7 r3 P7). A Work
// Item whose subject was reopened after the closure, before the reopening
// applied, first applies it. Any other Work Item bound to the same Workflow
// resumes its due effects, so a repeated binding is idempotent; an open
// Work Item bound to another Workflow keeps its binding.
func (coordinator *Coordinator) rebind(ctx context.Context, reads integration.Reads, event bindingEvent, item repository.WorkItem) error {
	if item.Workflow != event.workflow && !item.Closed && !item.Dormant {
		return coordinator.reject(ctx, event, integration.Refusal{Cause: integration.RefusedBound, Bound: item.Workflow})
	}
	restart := humanEvent{
		delivery: event.deliveryID, kind: triggerBinding, value: event.workflow,
		workItem: event.workItem, permission: event.permission, actor: event.actor,
	}
	if !item.Closed && !item.Dormant {
		return coordinator.drain(ctx, item.ID)
	}
	open, err := reads.Open(ctx)
	if err != nil {
		return err
	}
	if !open && !item.Reopening() {
		// A closed subject starts no work (Q12), as for every other human
		// trigger (V7 r3 P2). The refused binding is not consumed, so it
		// starts work only when it is made again (V7 r4 Q3).
		_, err := coordinator.refuse(ctx, restart, item, closedRefusal(restart, item))
		return err
	}
	if item.Closed {
		// The subject's reopening has not applied yet: it applies now, as
		// its own delivery would, since the subject state is level-based.
		if err := coordinator.applyIssueState(ctx, event.workItem, integration.Trigger{}); err != nil {
			return err
		}
		if item, err = coordinator.config.Repositories.WorkItems.Get(ctx, item.ID); err != nil {
			return fmt.Errorf("read Work Item %s: %w", item.ID, err)
		}
		if item.Closed {
			// Its closing in Omnigrex is not on the Issue yet.
			_, err := coordinator.refuse(ctx, restart, item, closedRefusal(restart, item))
			return err
		}
	}
	for range staleRetries {
		if !item.Dormant {
			return coordinator.drain(ctx, item.ID)
		}
		latest := item.Attempts[len(item.Attempts)-1]
		admitted := refusing(finishingRefusal(latest))
		if !unfinishedTurn(latest) {
			if admitted, err = coordinator.newAttempt(ctx, reads, restart, item, "", nil); err != nil {
				return err
			}
			if admitted.refusal != nil {
				admitted.refusal.Workflow = event.workflow
			}
		}
		outcome, err := coordinator.enact(ctx, restart, item, admitted)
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

// rebound is the dormant Work Item item bound to workflow: when that is
// another Workflow, its Participants are superseded, since a Participant
// belongs to one Workflow (decision 0082), and the next Attempt runs
// Participants of its own.
func rebound(item repository.WorkItem, workflow string) repository.WorkItem {
	if item.Workflow == workflow {
		return item
	}
	next := item.Clone()
	next.Workflow = workflow
	for index := range next.Participants {
		if next.Participants[index].Current() {
			next.Participants[index].Superseded = true
		}
	}
	return next
}

// applyIssueState brings the Work Item of a subject that was closed or
// reopened to the subject's state when the trigger applies, read through
// the provider, so that a replayed or reordered delivery applies the
// current state (Q12). A subject without a Work Item changes nothing.
//
// The closure ends the Work Item: its ACTIVE Attempt, if any, ends
// (engine.closeAttempt), and the retention of its Participants is scheduled
// once per closure, if the platform keeps retention and the retention can
// succeed (retainable); a COMPLETED or handed-off Attempt stays as it is.
// A closure while an evaluated Stage that may close the Issue polls, such
// as a github_merge Stage, defers to that poll, which ends the Work Item
// (close); a Human Handoff that ends the Stage before its poll queues this
// state to be applied again (effectApplyIssueState).
// The reopening leaves the closed Work Item dormant: nothing runs until a
// binding (rebind) or a human trigger (fire) starts its next Attempt.
// A state that the Issue has because Omnigrex did not write the Work Item's
// there yet, or because it did, is no closure or reopening (UI-Q41).
// The Work Item's effects then run (drain).
func (coordinator *Coordinator) applyIssueState(ctx context.Context, workItem integration.WorkItemReference, cause integration.Trigger) error {
	found, err := coordinator.recordIssueState(ctx, workItem, cause)
	if err != nil || !found {
		return err
	}
	return coordinator.drain(ctx, workItem.ID)
}

// recordIssueState records the state of the Work Item's subject, as
// applyIssueState applies it, without running the Work Item's effects, and
// reports whether the Work Item exists.
func (coordinator *Coordinator) recordIssueState(ctx context.Context, workItem integration.WorkItemReference, cause integration.Trigger) (bool, error) {
	id := workItem.ID
	if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, id); errors.Is(err, repository.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	for range staleRetries {
		// The Work Item is read before its Issue: whatever Omnigrex records of
		// the Issue in between makes the save stale.
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if err != nil {
			return true, fmt.Errorf("read Work Item %s: %w", id, err)
		}
		reads, err := coordinator.reads(ctx, "", workItem)
		if err != nil {
			return true, err
		}
		open, err := reads.Open(ctx)
		if err != nil {
			return true, err
		}
		// A replayed or reordered delivery did not cause the state it applies,
		// so its actor did not either.
		if open != (cause.Value == "reopened") {
			cause.Actor = repository.Person{}
		}
		next := item.Clone()
		deferred := false
		waiting := item.Mirror.StateWaits
		switch {
		case open != item.Closed && !waiting:
			// The two agree.
			return true, nil
		case waiting:
			// Omnigrex's own closing or reopening stands until the Issue shows
			// it. The change has a write look at the Issue again: the response to
			// one that runs now may be older than this state (recordWritten).
			next.Mirror.StateWaits = open == item.Closed
			next.Mirror.Changes++
			if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, next); errors.Is(err, repository.ErrStale) {
				continue
			} else if err != nil {
				return true, fmt.Errorf("record the Issue state of Work Item %s: %w", id, err)
			}
			return true, nil
		case !open:
			if deferred, err = coordinator.close(ctx, &next, true); err != nil {
				return true, err
			}
			next.Entries = coordinator.humanAction(cause.Actor, cause.Delivery, "Closed the Linked Issue.")
		default:
			reopen(&next)
			next.Entries = coordinator.humanAction(cause.Actor, cause.Delivery, "Reopened the Linked Issue.")
		}
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, next)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return true, fmt.Errorf("record the Issue state of Work Item %s: %w", id, err)
		}
		coordinator.logChange(ctx, item, saved)
		switch {
		case deferred:
			coordinator.config.Logger.InfoContext(ctx, "an Issue was closed while an evaluated Stage that may close it polls; the end of its Work Item waits for its next poll", "work_item", id)
		case saved.Closed:
			coordinator.config.Logger.InfoContext(ctx, "an Issue was closed; its Work Item ended", append([]any{"work_item", id}, endedAttempt(item, saved)...)...)
		default:
			coordinator.config.Logger.InfoContext(ctx, "an Issue was reopened; its Work Item is dormant until a binding or a human trigger starts its next Attempt", "work_item", id)
		}
		return true, nil
	}
	return true, fmt.Errorf("record the Issue state of Work Item %s: %w", id, repository.ErrStale)
}

// endedAttempt are the log attributes of the latest Attempt of a Work Item
// that was closed, none when nobody started it.
func endedAttempt(before, closed repository.WorkItem) []any {
	latest := len(closed.Attempts) - 1
	if latest < 0 {
		return nil
	}
	cancelled := closed.Attempts[latest].State == repository.AttemptCancelled && before.Attempts[latest].State == repository.AttemptActive
	return []any{"attempt", closed.Attempts[latest].Number, "cancelled", cancelled}
}

// reopen leaves a closed Work Item dormant, or, when nobody ever started it,
// as it was before it was closed.
func reopen(item *repository.WorkItem) {
	item.Closed, item.Dormant = false, len(item.Attempts) != 0
}

// close ends the Work Item of a closed Issue (Q12): its ACTIVE Attempt, if
// any, ends (engine.closeAttempt), the built-in work_item.closed of a
// Started Work Item is sent to its source, whatever the Attempt's state
// (M7-Q78), a Source Work Item reports its Started Work Items that stay
// open (queueStartedReport), and the retention of its Participants is
// scheduled. When deferrable, the closure defers to an active activation of
// a Stage that may close the Issue (definition.Stage.Closes), such as a
// github_merge Stage whose merge closed it (M7-Q25): it ends nothing and
// reports deferred, and the activation's poll is due now, its claim, if a
// poll holds one, taken over, so the poll that started before the closure
// records nothing. That poll reads the Issue closed and ends the Work Item
// (integration.Evaluation.SubjectClosed) after the outcome the activation
// reached, such as merged, without acting further, or cancels the Attempt.
// When a Human Handoff ends the activation before that poll, the effect
// worker applies the Issue's state again (effectApplyIssueState), which
// ends the Work Item.
func (coordinator *Coordinator) close(ctx context.Context, item *repository.WorkItem, deferrable bool) (bool, error) {
	latest := len(item.Attempts) - 1
	if latest < 0 {
		// Nobody started it, so nothing ends with it.
		item.Closed = true
		return false, nil
	}
	restored, err := coordinator.restore(ctx, item.Attempts[latest].Definition)
	if err != nil {
		return false, err
	}
	now := coordinator.config.Now()
	changed := &engine{item: item, attempt: latest, definition: restored, stepBudget: coordinator.config.StepBudget, now: now}
	if _, active := item.ActiveAttempt(); active {
		if activation, closing := changed.closingActivation(); closing && deferrable {
			activation.Checks.NextPoll, activation.Checks.ClaimedUntil = now, time.Time{}
			return true, nil
		}
		changed.closeAttempt()
	}
	item.Closed, item.Dormant = true, false
	if _, err := coordinator.config.Repositories.StartedWorkItems.Source(ctx, item.ID); err == nil {
		changed.sendClosed()
	} else if !errors.Is(err, repository.ErrNotFound) {
		return false, fmt.Errorf("read the source of Work Item %s: %w", item.ID, err)
	}
	if err := coordinator.queueStartedReport(ctx, changed); err != nil {
		return false, err
	}
	if coordinator.config.Retention == nil || !retainable(*item, item.Effects) {
		return false, nil
	}
	closures := 0
	for _, effect := range item.Effects {
		if effect.Kind == effectRetainParticipants {
			closures++
		}
	}
	activations := item.Attempts[latest].Activations
	deadline := now.Add(coordinator.config.ParticipantRetention).UTC().Truncate(time.Microsecond)
	changed.enqueue(activations[len(activations)-1].ID, fmt.Sprintf(listRetain, closures+1), 0, effectRetainParticipants, deadline.Format(time.RFC3339Nano))
	return false, nil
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

// reject asks the provider to consume a binding that does not bind and to
// report why, its refusal, on the subject. Both are idempotent under their
// keys, so a retried delivery repeats neither.
func (coordinator *Coordinator) reject(ctx context.Context, event bindingEvent, refusal integration.Refusal) error {
	operation := "binding-rejected-" + event.deliveryID
	if event.workItem.ID == "" {
		// No Work Item exists, so the report's marker names one that only
		// the delivery's retry names again.
		event.workItem.ID = uuid.NewSHA1(integration.Identities, []byte(operation)).String()
	}
	if err := coordinator.act(ctx, event.deliveryID, event.workItem, operation+"-label", integration.ActionConsume, ""); err != nil {
		return fmt.Errorf("consume the rejected binding: %w", err)
	}
	refusal.Key, refusal.WorkItem, refusal.Delivery = operation, event.workItem, event.deliveryID
	refusal.Workflow, refusal.Trigger, refusal.Binding = event.workflow, integration.TriggerBinding, true
	report, err := coordinator.config.Provider.Refuse(ctx, refusal)
	if err != nil {
		return fmt.Errorf("report the rejected binding: %w", err)
	}
	return coordinator.recordRefusal(ctx, refusal, report)
}

// act asks the provider to run one action on a Work Item under key, while
// the core applies the trigger of delivery, or as an effect if delivery is
// "".
func (coordinator *Coordinator) act(ctx context.Context, delivery string, workItem integration.WorkItemReference, key, kind, value string) error {
	return coordinator.perform(ctx, integration.ActionRequest{Key: key, WorkItem: workItem, Kind: kind, Value: value, Delivery: delivery})
}
