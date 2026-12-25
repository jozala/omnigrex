package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// triggerResume is the trigger of an activation that resumes a Work Item in
// Human Handoff in a new Attempt, through the provider's resume trigger
// (Q12), or that restarts a dormant one whose Attempt the closure of its
// subject cancelled.
const triggerResume = integration.TriggerResume

// triggerBinding is the trigger of the activation with which the binding of
// a dormant Work Item restarts it in a new Attempt, at the Stage of
// workflow.started (Q12).
const triggerBinding = definition.EventWorkflowStarted

// permissionWrite is the permission level that the resume trigger and a
// binding require (Q16).
const permissionWrite = "write"

// refusalPrefix starts the key of every report of a refused new Attempt.
const refusalPrefix = "attempt-refused-"

// humanEvent is one human trigger of the provider that may fire a human
// trigger of the Work Item's Definition (plan section 3.5) or resume it
// (Q12). kind is a human trigger kind, triggerResume, or triggerBinding for
// the start of a Workflow (admitStart); value is the label, command
// name, verdict of a Review, push target, or Workflow; revision is the reviewed
// commit or the pushed head, which the request carries (Q15); and
// permission is the actor's permission, which the core resolves only once
// the event matched (permits), or nil for a person who acts through Omnigrex.
type humanEvent struct {
	delivery   string
	permission integration.Permission
	kind       string
	value      string
	revision   string
	// workItem names the Work Item the trigger concerns
	// (integration.Trigger.WorkItem): by its Issue for a label or a command,
	// and by its number for a push. For an occurrence on a Change Proposal it
	// holds the ID that the Change Proposal claims, or "" for none, and
	// associated the members of an association with that Change Proposal
	// (integration.Trigger.Associated), which name the Work Item before the
	// claim does (humanWorkItem).
	workItem   integration.WorkItemReference
	associated json.RawMessage
	// changeProposal is the provider's reference of the Change Proposal a
	// review is on, or of the branch a push updated, or on which a label,
	// a command, or the resume trigger was made.
	changeProposal json.RawMessage
	// onChangeProposal reports a label, a command, or the resume trigger
	// made on the Change Proposal (integration.Trigger.OnChangeProposal).
	onChangeProposal bool
	// input is the provider's record of what the trigger supplies to the
	// inputs of the Stage it activates (integration.Trigger.Input), if any.
	input json.RawMessage
	// actor is the human who caused the event, comment the comment that gave
	// a command, and text what the actor gave an action, or the note of a
	// resume (UI-Q40), for the entries in the conversation.
	actor   repository.Person
	comment int64
	text    string
	// review is the entry of a Review that a person gives in Omnigrex, which
	// is stored with what it starts.
	review *repository.Entry
	// asked marks an event that nobody caused: the query of the admissible
	// actions (AvailableActions), which knows no text yet.
	asked bool
}

// trigger is the activation trigger a human event's request records.
func (event humanEvent) trigger() string {
	if event.kind == triggerResume || event.kind == triggerBinding {
		return event.kind
	}
	return event.kind + ":" + event.value
}

// consumable reports whether the event's trigger needs its consumption once
// it fired or was refused, so that it fires again when it recurs (Q4): the
// resume trigger, and a trigger of a kind whose occurrences need it, such as
// a label.
func (event humanEvent) consumable() bool {
	return event.kind == triggerResume || definition.TriggerConsumption(event.kind) != ""
}

// permits reports whether the actor's permission is at least minimum,
// which it resolves. The core checks no repository role of a person who acts
// through Omnigrex (UI-Q12), and an action, which declares no actor policy,
// needs write.
func (event humanEvent) permits(ctx context.Context, minimum string) (bool, error) {
	if event.permission == nil {
		return true, nil
	}
	if minimum == "" {
		minimum = permissionWrite
	}
	level, err := event.permission.Resolve(ctx)
	if err != nil {
		return false, fmt.Errorf("check the repository role of the actor of delivery %s: %w", event.delivery, err)
	}
	return integration.PermissionAtLeast(level, minimum), nil
}

// supplied is what the event supplies to the inputs of the Stage that trigger
// activates: for an action the text that it takes, bounded.
func (event humanEvent) supplied(trigger definition.Trigger) (json.RawMessage, error) {
	if trigger.Kind != definition.TriggerAction {
		return event.input, nil
	}
	if trigger.Input == definition.ActionInputNone {
		return nil, nil
	}
	input := integration.ActionInput{Comment: event.comment, Author: event.actor.Name, Text: event.text}
	if text := []rune(event.text); len(text) > integration.MaxActionText {
		input.Text, input.Truncated = string(text[:integration.MaxActionText]), true
	}
	return json.Marshal(integration.TriggerInput{Command: &input})
}

// humanOf reads the human event of a human trigger.
func humanOf(trigger integration.Trigger) (humanEvent, error) {
	human := humanEvent{
		delivery: trigger.Delivery, permission: trigger.Permission, kind: trigger.Kind, value: trigger.Value, revision: trigger.Revision,
		workItem: trigger.WorkItem, changeProposal: trigger.ChangeProposal, input: trigger.Input,
		onChangeProposal: trigger.OnChangeProposal, associated: trigger.Associated, actor: trigger.Actor, comment: trigger.Comment, text: trigger.Text,
	}
	if len(human.input) != 0 && !json.Valid(human.input) {
		return humanEvent{}, fmt.Errorf("%w: the %s trigger of delivery %s supplies an input that is not JSON", integration.ErrInvalidTrigger, trigger.Kind, trigger.Delivery)
	}
	if human.workItem == (integration.WorkItemReference{}) || human.workItem.Issue.ID == 0 && len(human.changeProposal) == 0 ||
		(definition.TriggerProvidesChangeProposal(human.kind) || human.onChangeProposal) && len(human.changeProposal) == 0 {
		return humanEvent{}, fmt.Errorf("%w: the %s trigger of delivery %s lacks its Work Item or Change Proposal", integration.ErrInvalidTrigger, trigger.Kind, trigger.Delivery)
	}
	if human.onChangeProposal && human.kind != triggerResume && human.kind != definition.TriggerAction && !definition.TriggerTakesTarget(human.kind) {
		return humanEvent{}, fmt.Errorf("%w: the %s trigger of delivery %s cannot be made on a Change Proposal", integration.ErrInvalidTrigger, trigger.Kind, trigger.Delivery)
	}
	return human, nil
}

// applyHuman applies a human event (plan sections 3.5, 3.9, and 3.10): an
// event that fires no trigger of the Work Item has no effect at all. A
// trigger fires only for an actor whose permission is at least its actor
// policy, and the resume trigger only for one with write or above. The
// provider delivers the event only once the core told it that the event
// concerns a Work Item (Concerns), so that an event on a subject without a
// Work Item costs no read, and the core resolves the actor's permission
// only once the event matched (fire), so that one that matches no trigger
// reads none (V5 r1 nit). The core reads through the provider's reads of
// the delivery (Provider.Reads), which the provider opens once for all of
// it.
func (coordinator *Coordinator) applyHuman(ctx context.Context, event humanEvent) error {
	reference, _, found, err := coordinator.humanWorkItem(ctx, event)
	if err != nil || !found {
		return err
	}
	id := reference.ID
	var reads integration.Reads
	for attempt := range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", id, err)
		}
		// The trigger is applied in the repository as it names it now,
		// such as a renamed one (find).
		if attempt == 0 {
			if reads, err = coordinator.reads(ctx, event.delivery, reference); err != nil {
				return err
			}
		}
		outcome, err := coordinator.fire(ctx, reads, event, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return err
		}
		if outcome == ignored {
			return nil
		}
		if event.consumable() && (outcome != changed || event.kind == triggerResume) {
			if err := coordinator.act(ctx, event.delivery, reference, "consume-"+event.delivery, integration.ActionConsume, ""); err != nil {
				return fmt.Errorf("consume the trigger of delivery %s: %w", event.delivery, err)
			}
		}
		if outcome == changed || outcome == refused {
			return coordinator.drain(ctx, id)
		}
		return nil
	}
	return fmt.Errorf("apply the human event of delivery %s: %w", event.delivery, repository.ErrStale)
}

// match matches a human event that is no resume on its Work Item as
// stored, before the actor's permission decides it: a review or a push must
// concern the Work Item's Change Proposal, whose association it returns; an
// Attempt that is completing starts nothing (Q28, V3 carry-over 2); and the
// event must match a trigger of the Work Item's Workflow (subscription). A
// label or a command made on the Change Proposal matches a label trigger only
// with on: change_proposal, and only once it matched does it check that
// the Change Proposal is the Work Item's current one, as a review's is, so
// that one that matches nothing reads nothing more than the same
// occurrence on the Issue (Q16, decision 0021). An event that does not match
// has the reason.
func (coordinator *Coordinator) match(ctx context.Context, reads integration.Reads, event humanEvent, item repository.WorkItem, on *governing) (json.RawMessage, subscribed, string, error) {
	const notCurrent = "that Change Proposal is not the Work Item's current one."
	if !event.onChangeProposal {
		associated, concerns, err := coordinator.concernsChangeProposal(ctx, reads, item, event)
		if err != nil || !concerns {
			return nil, subscribed{}, notCurrent, err
		}
		item.ChangeProposal = associated
	}
	if latest := item.Attempts[len(item.Attempts)-1]; latest.State == repository.AttemptActive && completing(item, latest.Number) {
		return nil, subscribed{}, "the work is completing, so no further Stage starts in it.", nil
	}
	subscription, found, err := coordinator.subscription(ctx, reads, item, on, event.kind, event.value, event.onChangeProposal)
	if err != nil || !found {
		return nil, subscribed{}, unmatched(item, event, subscription.trigger.Kind != ""), err
	}
	if !event.onChangeProposal {
		return item.ChangeProposal, subscription, "", nil
	}
	associated, current, err := coordinator.concernsChangeProposal(ctx, reads, item, event)
	if err != nil || !current {
		return nil, subscribed{}, notCurrent, err
	}
	return associated, subscription, "", nil
}

// unmatched is why event, an action or a Review, starts nothing on item: its
// Workflow declares no trigger for it, or the latest Attempt ended and the trigger
// does not start another one after it.
func unmatched(item repository.WorkItem, event humanEvent, declared bool) string {
	name := fmt.Sprintf("the action `%s`", event.value)
	if event.kind == definition.TriggerReview {
		name = reviewNames[event.value]
	}
	switch latest := item.Attempts[len(item.Attempts)-1]; {
	case !declared && event.kind == definition.TriggerReview:
		return fmt.Sprintf("no Stage of the Workflow `%s` starts for %s.", item.Workflow, name)
	case !declared:
		return fmt.Sprintf("the Workflow `%s` declares no action `%s`.", item.Workflow, event.value)
	case item.Closed:
		return refusalReason(closedRefusal(humanEvent{}, item))
	case merged(item) && latest.State != repository.AttemptActive:
		return refusalReason(integration.Refusal{Cause: integration.RefusedMerged})
	case latest.State == repository.AttemptHumanHandoff:
		return fmt.Sprintf("the work is in Human Handoff, and %s does not start it again. Resume it first.", name)
	case latest.State == repository.AttemptCompleted:
		return fmt.Sprintf("the work is completed, and %s does not start it again.", name)
	default:
		return fmt.Sprintf("the work ended when the Work Item was closed, and %s does not start it again.", name)
	}
}

// merged reports whether the Work Item's Change Proposal was merged, as far as
// Omnigrex knows, after which no agent works on it again (UI-Q55).
func merged(item repository.WorkItem) bool {
	return item.ChangeProposalEnd.State == repository.ChangeProposalMerged
}

// worksAfterMerge reports whether stage still does its work once the Change Proposal was
// merged while the Attempt is active, such as one that publishes a plan, or one that
// merges, which takes the merge in. A Turn of an agent would only hand the Attempt off,
// and the checks of the Change Proposal's head gate nothing any more (UI-Q55).
func worksAfterMerge(stage definition.Stage) bool {
	return stage.Evaluated() && (!stage.OutcomesVerifyHead() || stage.UsesApprovedHead())
}

// wouldStart is the Stage that event, which subscription matches, starts in the ACTIVE
// Attempt of item: its own, or the one that runs in its place when it used up its budget
// (engine.refuse).
func (coordinator *Coordinator) wouldStart(item repository.WorkItem, event humanEvent, subscription subscribed) definition.Stage {
	next := item.Clone()
	trying := &engine{item: &next, attempt: len(next.Attempts) - 1, definition: subscription.definition, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now()}
	if _, admitted := trying.request(subscription.stage, event.trigger(), "", event.delivery, nil, false); admitted {
		return subscription.stage
	}
	trying.refuse(subscription.stage, event.trigger(), event.delivery, nil)
	if requested, found := requestOf(next, event.delivery); found {
		if stage, found := subscription.definition.Stage(requested.Stage); found {
			return stage
		}
	}
	return subscription.stage
}

// refusalReason is why a refusal starts nothing, for a person who acts through
// Omnigrex.
func refusalReason(refusal integration.Refusal) string {
	switch refusal.Cause {
	case integration.RefusedSubjectClosed:
		return "the Work Item is closed, and a closed Work Item starts no work. Reopen it first."
	case integration.RefusedActive:
		return fmt.Sprintf("Attempt %d of the Workflow `%s` is active. Start another Workflow once it has ended, or close and reopen the Work Item to end it.", refusal.Attempt, refusal.Active)
	case integration.RefusedFinishing:
		return fmt.Sprintf("a Turn of the ended Attempt %d is still finishing. Try again once it has finished.", refusal.Attempt)
	case integration.RefusedMerged:
		proposal := "the Change Proposal"
		if refusal.ChangeProposal != 0 {
			proposal = fmt.Sprintf("the Change Proposal #%d", refusal.ChangeProposal)
		}
		works := "Stage"
		if refusal.Attempt != 0 {
			// While the Attempt is active, a Stage without an agent may still start.
			works = "agent"
		}
		return fmt.Sprintf("%s of the Work Item was merged, so no %s works on it again. Further work needs a new Work Item.", proposal, works)
	case integration.RefusedAbandoned:
		return fmt.Sprintf("the Change Proposal #%d of the Work Item was closed without being merged, so no Stage works on it. Reopen it to work on it again.", refusal.ChangeProposal)
	}
	return refusal.Reason
}

// Concerns implements integration.Core: whether a human trigger concerns
// one of the core's Work Items, decided from the core's own records alone,
// so that the provider reads nothing more for an occurrence on a subject
// without one (V5 r1 nit).
func (coordinator *Coordinator) Concerns(ctx context.Context, trigger integration.Trigger) (bool, error) {
	_, found, err := coordinator.concerned(ctx, trigger)
	return found, err
}

// Presents implements integration.Core: the indicators that the latest
// Attempt of the Work Item a presentation trigger concerns shows now, of
// its own Definition snapshot (Q8, Q31), computed from the core's own
// records alone, so that the provider reads nothing more for a change of
// any other label (plan section 3.11).
func (coordinator *Coordinator) Presents(ctx context.Context, trigger integration.Trigger) ([]definition.Indicator, error) {
	item, found, err := coordinator.concerned(ctx, trigger)
	if err != nil || !found || len(item.Attempts) == 0 {
		return nil, err
	}
	latest, err := coordinator.presentedAttempt(ctx, item, len(item.Attempts)-1)
	if err != nil {
		return nil, err
	}
	return latest.Shown(), nil
}

// concerned reads the Work Item a human trigger concerns, if it has one.
func (coordinator *Coordinator) concerned(ctx context.Context, trigger integration.Trigger) (repository.WorkItem, bool, error) {
	event, err := humanOf(trigger)
	if err != nil {
		return repository.WorkItem{}, false, err
	}
	_, item, found, err := coordinator.humanWorkItem(ctx, event)
	return item, found, err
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

// humanWorkItem finds the Work Item a human event concerns, as find does: by
// the Issue of a label or a command, or by the number that a pushed branch
// carries; for an occurrence on a Change Proposal, the one that is associated
// with it, or, while none is, the one that it claims and may belong to
// (Provider.Claims). No event concerns a Work Item that nobody started, which
// runs no Workflow, and no label, command, or resume made on the Change Proposal
// of a Work Item without a Linked Issue concerns it, since these belong to the
// GitHub collaboration (UI-Q14); a push and a review belong to the Code Host.
func (coordinator *Coordinator) humanWorkItem(ctx context.Context, event humanEvent) (integration.WorkItemReference, repository.WorkItem, bool, error) {
	named, onChangeProposal := event.workItem, event.workItem.Issue.ID == 0 && event.workItem.Number == 0
	if onChangeProposal {
		var err error
		if named, err = coordinator.associatedWith(ctx, named, event.associated); err != nil {
			return integration.WorkItemReference{}, repository.WorkItem{}, false, err
		}
	}
	reference, item, found, err := coordinator.find(ctx, named)
	found = found && len(item.Attempts) != 0
	if err != nil || !found || !onChangeProposal {
		return reference, item, found, err
	}
	found = coordinator.config.Provider.Claims(reference, item.ChangeProposal, event.changeProposal)
	if found && event.onChangeProposal && coordinator.issueOf(item).ID == 0 {
		coordinator.config.Logger.InfoContext(ctx, "ignored a trigger on the Change Proposal: "+coordinator.withoutIssue(),
			"work_item", item.ID, "trigger", event.trigger(), "delivery", event.delivery)
		return reference, item, false, nil
	}
	return reference, item, found, nil
}

// admission is what a human event may do to its Work Item as stored (admit):
// outcome is what it does, and next the Work Item to save for changed and
// refused, with the Definition snapshot that it needs, if it needs one.
// Otherwise it starts nothing, for reason, or for refusal, which a provider
// reports on the subject of an occurrence that it delivered.
type admission struct {
	outcome  fired
	next     repository.WorkItem
	snapshot repository.DefinitionSnapshot
	stage    string
	// at is the time of the change to next.
	at      time.Time
	reason  string
	refusal *integration.Refusal
}

// admits reports whether the event acts.
func (admitted admission) admits() bool {
	return admitted.outcome == changed || admitted.outcome == refused
}

// refusing is the admission of an event that is reported as refused, and
// consumed.
func refusing(refusal integration.Refusal) admission {
	return admission{outcome: consumed, reason: refusalReason(refusal), refusal: &refusal}
}

// fire applies a human event to its Work Item as stored, and saves the
// change; a stale save is ErrStale, for a retry on the Work Item as it is
// then.
func (coordinator *Coordinator) fire(ctx context.Context, reads integration.Reads, event humanEvent, item repository.WorkItem) (fired, error) {
	admitted, err := coordinator.admit(ctx, reads, event, item, nil)
	if err != nil {
		return ignored, err
	}
	return coordinator.enact(ctx, event, item, admitted)
}

// enact saves what an occurrence that a provider delivered may do to item,
// or reports its refusal.
func (coordinator *Coordinator) enact(ctx context.Context, event humanEvent, item repository.WorkItem, admitted admission) (fired, error) {
	switch {
	case admitted.refusal != nil && (admitted.refusal.Binding || event.kind == triggerBinding && event.value != item.Workflow):
		// The binding of a Workflow that does not start is none of the Work
		// Item's.
		return consumed, coordinator.reject(ctx, bindingEvent{
			deliveryID: event.delivery, workflow: event.value, permission: event.permission, workItem: coordinator.referenceOf(item),
		}, *admitted.refusal)
	case admitted.refusal != nil:
		return coordinator.refuse(ctx, event, item, *admitted.refusal)
	case !admitted.admits():
		return admitted.outcome, nil
	}
	if err := coordinator.commit(ctx, event, item, admitted); err != nil {
		return ignored, err
	}
	return admitted.outcome, nil
}

// commit saves what event does to item, with its entries in the conversation.
// A closed Work Item that event starts (closedTo) is reopened in a save of its
// own before, since no closed one changes its Workflow. After a crash between
// the two, the event is delivered again and starts the open Work Item. One that
// event leaves closed, such as a Review that starts nothing, is saved once.
func (coordinator *Coordinator) commit(ctx context.Context, event humanEvent, item repository.WorkItem, admitted admission) error {
	next, err := admitted.next, error(nil)
	if next.Entries, err = coordinator.startAction(ctx, event, item.ID, admitted); err != nil {
		return err
	}
	if admitted.snapshot.Hash != "" {
		if err := coordinator.config.Repositories.Snapshots.Put(ctx, admitted.snapshot); err != nil {
			return fmt.Errorf("store the Definition snapshot: %w", err)
		}
	}
	if item.Closed && !next.Closed {
		opened := item.Clone()
		reopen(&opened)
		opened.Mirror.LeftApart = false
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, opened)
		if err != nil {
			return fmt.Errorf("reopen Work Item %s for %s: %w", item.ID, event.trigger(), err)
		}
		next.Revision = saved.Revision
	}
	if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, next); err != nil {
		return fmt.Errorf("save what %s does to Work Item %s: %w", event.trigger(), item.ID, err)
	}
	coordinator.logChange(ctx, item, next)
	return nil
}

// admit decides what a human event does to its Work Item as stored, by the
// one set of rules of every way to act (UI-Q12), and changes nothing. on is
// the Definition that human events of item are matched on now, or nil to load
// it. An occurrence that already requested an activation, delivered again,
// changes nothing more but its label's consumption.
func (coordinator *Coordinator) admit(ctx context.Context, reads integration.Reads, event humanEvent, item repository.WorkItem, on *governing) (admission, error) {
	item.Closed = ended(item)
	if event.kind == triggerBinding {
		return coordinator.admitStart(ctx, reads, event, item, on)
	}
	latest := &item.Attempts[len(item.Attempts)-1]
	if event.kind == triggerResume {
		// The resume trigger on a Change Proposal resumes as on the Issue,
		// but only on the Work Item's current Change Proposal (decision
		// 0021); a new Attempt adopts it itself when it is not associated.
		if event.onChangeProposal {
			if _, current, err := coordinator.concernsChangeProposal(ctx, reads, item, event); err != nil || !current {
				return admission{}, err
			}
		}
		if permitted, err := event.permits(ctx, permissionWrite); err != nil || !permitted {
			return admission{}, err
		}
		// The resume trigger resumes only a Work Item in Human Handoff
		// (decision 1 of the V5 tests), restarts one whose Attempt the
		// closure of its subject cancelled (V7 r2 M6), or starts a COMPLETED
		// one over at the Stage of workflow.started (Q12, Q28); on an ACTIVE
		// Attempt it is consumed, so that no later Human Handoff resumes
		// from a stale one.
		if latest.State == repository.AttemptActive || requested(item, event.delivery) {
			return admission{outcome: consumed, reason: "the work is active, so there is nothing to resume."}, nil
		}
		if closed, err := coordinator.closedTo(ctx, reads, event, &item); err != nil || closed {
			return refusing(closedRefusal(event, item)), err
		}
		// A Turn that the handoff or the closure stops may still mutate
		// the subject until it finishes: no new Attempt starts beside it
		// (V5 r1 D5).
		if unfinishedTurn(*latest) {
			return refusing(finishingRefusal(*latest)), nil
		}
		return coordinator.newAttempt(ctx, reads, event, item, resumedStage(*latest), on)
	}
	associated, subscription, reason, err := coordinator.match(ctx, reads, event, item, on)
	if err != nil || reason != "" {
		return admission{reason: reason}, err
	}
	// A trigger on the Change Proposal a resume would adopt records it as
	// the association in the save of its request, so a later dequeue checks
	// the request's revision against its head (V5 r2, D12 extension).
	associate(&item, associated)
	stage, trigger := subscription.stage, subscription.trigger
	if permitted, err := event.permits(ctx, trigger.Actor); err != nil || !permitted {
		return admission{}, err
	}
	if queuedRequest(item, event.delivery) {
		// A redelivery of an occurrence whose request is still queued
		// leaves its label on the Issue until the request starts or ends
		// (V5 r1 D9, V5 r2 nit).
		return admission{}, nil
	}
	if requested(item, event.delivery) {
		return admission{outcome: consumed}, nil
	}
	if event.input, err = event.supplied(trigger); err != nil {
		return admission{}, err
	}
	if latest.State != repository.AttemptActive {
		// A closed subject starts no work (Q12, V7 r2 M6).
		if closed, err := coordinator.closedTo(ctx, reads, event, &item); err != nil || closed {
			return refusing(closedRefusal(event, item)), err
		}
		if subscription.refused != "" {
			return refusing(integration.Refusal{Reason: subscription.refused}), nil
		}
		// A Turn that the handoff or the closure stops may still mutate
		// the subject until it finishes: no new Attempt starts beside it
		// (V5 r1 D5, V5 r2 nit).
		if unfinishedTurn(*latest) {
			return refusing(finishingRefusal(*latest)), nil
		}
		admitted, err := coordinator.newAttempt(ctx, reads, event, item, stage.Name(), &subscription.governing)
		if err == nil && admitted.admits() && event.lacksText(trigger) {
			return refusing(textRefusal(trigger)), nil
		}
		return admitted, err
	}
	// A Stage that verifies a Change Proposal head and evaluates the
	// trigger's, such as a github_checks Stage on the Change Proposal,
	// evaluates the live head when its trigger carried none, such as a
	// command, as a new Attempt does, and is refused without one. A Stage
	// that uses the approved head instead, such as github_merge, needs no
	// revision: its provider reads the head it evaluates (M7-Q25).
	revision := event.revision
	live := revision == "" && stage.Evaluated() && stage.OutcomesVerifyHead() && !stage.UsesApprovedHead()
	// No occurrence of an action carries the Change Proposal that its Stage
	// takes or evaluates, so the Work Item's current one does.
	if takes := stage.RequiresInput(definition.InputChangeProposal); trigger.Kind == definition.TriggerAction && (takes || live) {
		open, merged, err := coordinator.openChangeProposal(ctx, reads, item)
		if err != nil {
			return admission{}, err
		}
		item.ChangeProposal, item.ChangeProposalEnd = open, repository.ChangeProposalEnd{}
		if merged != 0 {
			return refusing(integration.Refusal{Cause: integration.RefusedMerged, ChangeProposal: merged}), nil
		}
		if takes && len(item.ChangeProposal) == 0 {
			return refusing(noChangeProposal(stage)), nil
		}
	}
	if merged(item) && !worksAfterMerge(coordinator.wouldStart(item, event, subscription)) {
		refusal := closedRefusal(event, item)
		refusal.Attempt = latest.Number
		return refusing(refusal), nil
	}
	// While an activation is active, no request is dequeued, so only live needs the
	// head, and an outage of the Code Host stops no other action (UI-Q41).
	head := ""
	if live || !slices.ContainsFunc(latest.Activations, func(activation repository.Activation) bool { return activation.State == repository.ActivationActive }) {
		if head, err = coordinator.queueHead(ctx, reads, item, live || revision != ""); err != nil {
			return admission{}, err
		}
	}
	if live {
		if head == "" {
			return refusing(integration.Refusal{
				Reason: fmt.Sprintf("the Work Item has no open Change Proposal for the Stage `%s` to evaluate.", stage.Name()),
			}), nil
		}
		revision = head
	}
	if event.lacksText(trigger) {
		return refusing(textRefusal(trigger)), nil
	}
	next := item.Clone()
	changing := &engine{item: &next, attempt: len(next.Attempts) - 1, definition: subscription.definition, stepBudget: coordinator.config.StepBudget, head: head, now: coordinator.config.Now()}
	outcome := changed
	if _, admitted := changing.request(stage, event.trigger(), revision, event.delivery, event.input, event.onChangeProposal); admitted {
		changing.startNext()
	} else {
		// The refusal records the occurrence in the save that hands off, so
		// a retried or redelivered occurrence changes nothing more but the
		// consumption of its label, which is retried now (V5 r1 D3).
		changing.refuse(stage, event.trigger(), event.delivery, event.input)
		outcome = refused
	}
	return admission{outcome: outcome, next: next, stage: stage.Name(), at: changing.now}, nil
}

// closedTo reports whether event, which starts an Attempt unless one is active,
// finds item closed. A label, a command, or a resume that people make on the
// Issue or on the Change Proposal goes by the state that the Issue has now when
// item was left apart from it (UI-Q42): on an open one it reopens item, which
// commit stores with the start, and on a closed one it starts no Attempt. What a
// person does in Omnigrex, a review, and a push go by item alone.
func (coordinator *Coordinator) closedTo(ctx context.Context, reads integration.Reads, event humanEvent, item *repository.WorkItem) (bool, error) {
	collaboration := event.workItem.Issue.ID != 0 || event.onChangeProposal
	if _, active := item.ActiveAttempt(); active || !item.Mirror.LeftApart || !collaboration || closing(*item) {
		return item.Closed, nil
	}
	open, err := reads.Open(ctx)
	if err != nil || !open {
		return true, err
	}
	if item.Closed {
		reopen(item)
	}
	item.Mirror.LeftApart = false
	return false, nil
}

// admitStart decides a person's start of a Workflow, in Omnigrex or by its
// binding (UI-Q28, Q29, decision 0110): on a Work Item that is not closed and
// has no ACTIVE Attempt, before the first Attempt, after a finished one, and on
// a dormant Work Item. The Workflow of a finished Attempt starts again only on
// a dormant Work Item: on an open one, the resume starts it again. on is the
// default branch's Definition of the Workflow, or nil to load it.
func (coordinator *Coordinator) admitStart(ctx context.Context, reads integration.Reads, event humanEvent, item repository.WorkItem, on *governing) (admission, error) {
	if requested(item, event.delivery) {
		return admission{outcome: consumed}, nil
	}
	if closed, err := coordinator.closedTo(ctx, reads, event, &item); err != nil || closed {
		return refusing(closedRefusal(event, item)), err
	}
	if attempt, active := item.ActiveAttempt(); active {
		if merged(item) {
			return refusing(integration.Refusal{Cause: integration.RefusedMerged, Attempt: attempt.Number}), nil
		}
		return refusing(integration.Refusal{Cause: integration.RefusedActive, Active: item.Workflow, Attempt: attempt.Number}), nil
	}
	if latest := len(item.Attempts) - 1; latest >= 0 && unfinishedTurn(item.Attempts[latest]) {
		return refusing(finishingRefusal(item.Attempts[latest])), nil
	}
	if !definition.ValidWorkflowName(event.value) {
		return refusing(integration.Refusal{Reason: fmt.Sprintf("`%s` is not a Workflow name.", event.value)}), nil
	}
	admitted, err := coordinator.newAttempt(ctx, reads, event, item, "", on)
	if err == nil && admitted.admits() && item.Workflow == event.value && !item.Dormant {
		return refusing(integration.Refusal{Reason: fmt.Sprintf("the Workflow `%s` ran on the Work Item already. Resume the work to start it again.", event.value)}), nil
	}
	return admitted, err
}

// lacksText reports whether the event runs an action without the text that
// the action requires (UI-Q11).
func (event humanEvent) lacksText(trigger definition.Trigger) bool {
	return trigger.Input == definition.ActionInputRequired && !event.asked && strings.TrimSpace(event.text) == ""
}

func textRefusal(trigger definition.Trigger) integration.Refusal {
	return integration.Refusal{Reason: fmt.Sprintf("the action `%s` requires a text, and it was run without one.", trigger.Value)}
}

func noChangeProposal(stage definition.Stage) integration.Refusal {
	return integration.Refusal{Reason: fmt.Sprintf("the Work Item has no open Change Proposal, which the Stage `%s` works on.", stage.Name())}
}

// currentChangeProposal is the reference of the Work Item's current Change
// Proposal, whatever its state: its association, or, before an outcome
// recorded one, the one that a resume would adopt (Q20), which is open; nil
// without one.
func currentChangeProposal(ctx context.Context, reads integration.Reads, item repository.WorkItem) (json.RawMessage, error) {
	if len(item.ChangeProposal) != 0 {
		return item.ChangeProposal, nil
	}
	branch, err := reads.Branch(ctx)
	return branch.Adoptable, err
}

// openChangeProposal is the Work Item's current Change Proposal while it is
// open: its association, or, before an outcome recorded one, the one that a
// resume would adopt (Q20); nil without one, and then the number of the one
// that was merged, if any.
func (coordinator *Coordinator) openChangeProposal(ctx context.Context, reads integration.Reads, item repository.WorkItem) (json.RawMessage, int64, error) {
	if len(item.ChangeProposal) == 0 {
		branch, err := reads.Branch(ctx)
		if err != nil || len(branch.Adoptable) != 0 || len(branch.Merged) == 0 {
			return branch.Adoptable, 0, err
		}
		return nil, branch.Merged[len(branch.Merged)-1], nil
	}
	read, err := reads.ChangeProposal(ctx, item.ChangeProposal)
	switch {
	case err != nil:
		return nil, 0, err
	case read.State == integration.ChangeProposalOpen:
		return item.ChangeProposal, 0, nil
	case read.State == integration.ChangeProposalMerged:
		return nil, read.Number, nil
	}
	return nil, 0, nil
}

// concernsChangeProposal reports whether a review, a push, or a label,
// command, or resume made on a Change Proposal concerns the Work Item's
// current Change Proposal (V5 r1 D12, Provider.Associated): such as a
// review of it, or a push to its recorded head branch. The current Change
// Proposal is the association, or, before an outcome recorded one, the
// Change Proposal that a resume would adopt (Q20): the one open Change
// Proposal of the Work Item's branch that the Work Item's work opened, such
// as one its running Turn just opened. Without either, none concerns the
// Work Item. Any other human event concerns it. It returns the Work Item's
// association, the adopted one for an event that concerns an adoptable
// Change Proposal.
func (coordinator *Coordinator) concernsChangeProposal(ctx context.Context, reads integration.Reads, item repository.WorkItem, event humanEvent) (json.RawMessage, bool, error) {
	if len(event.changeProposal) == 0 {
		return item.ChangeProposal, true, nil
	}
	associated, err := currentChangeProposal(ctx, reads, item)
	if err != nil || len(associated) == 0 {
		return nil, false, err
	}
	if !coordinator.config.Provider.Associated(coordinator.referenceOf(item), associated, event.changeProposal) {
		coordinator.config.Logger.DebugContext(ctx, "an occurrence on a Change Proposal that is not the Work Item's current one fires no trigger",
			"work_item", item.ID, "trigger", event.trigger(), "delivery", event.delivery)
		return nil, false, nil
	}
	return associated, true, nil
}

// Subscribes implements integration.Core: whether the Work Item's Workflow
// subscribes the human trigger of kind with value on the Definition that an
// occurrence would be matched on now (V5 r1 D10), such as a trigger command,
// so that the provider's collaboration intake answers any other /omnigrex
// command as an invalid one (V5 r1 D11). An Attempt that is completing
// subscribes the triggers of its snapshot, though they start nothing.
func (coordinator *Coordinator) Subscribes(ctx context.Context, workItemID, kind, value string) (bool, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Work Item %s: %w", workItemID, err)
	}
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(item))
	if err != nil {
		return false, err
	}
	_, found, err := coordinator.subscription(ctx, reads, item, nil, kind, value, false)
	return found, err
}

// Subscriptions implements integration.Core: every trigger of kind of the
// Work Item's Workflow on its latest Attempt's Definition snapshot, with
// the Stage it activates, in Stage name order and then in Definition order
// (M7-Q61). A Work Item that does not exist subscribes none.
func (coordinator *Coordinator) Subscriptions(ctx context.Context, workItemID, kind string) ([]integration.Subscription, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Work Item %s: %w", workItemID, err)
	}
	if len(item.Attempts) == 0 {
		return nil, nil
	}
	restored, err := coordinator.restore(ctx, item.Attempts[len(item.Attempts)-1].Definition)
	if err != nil {
		return nil, err
	}
	var subscriptions []integration.Subscription
	for _, name := range restored.StageNames() {
		stage, _ := restored.Stage(name)
		for _, trigger := range stage.Triggers() {
			if trigger.Kind == kind {
				subscriptions = append(subscriptions, integration.Subscription{Stage: name, Trigger: trigger})
			}
		}
	}
	return subscriptions, nil
}

// governing is the Definition that the human trigger occurrences of a Work
// Item are matched on now (V5 r1 D10): an ACTIVE Attempt's own snapshot; for
// a finished Attempt, in Human Handoff, COMPLETED, or CANCELLED, the
// Definition of the Work Item's Workflow at the current default branch, of
// set, the one a new Attempt snapshots. When the default branch's Definitions
// do not load, or no longer define the Workflow, it is the finished Attempt's
// snapshot instead, and refused is why the default branch starts no Attempt
// (V5 r2, D10 nit).
type governing struct {
	definition definition.Definition
	set        definition.Set
	refused    string
}

func (coordinator *Coordinator) governing(ctx context.Context, reads integration.Reads, item repository.WorkItem) (governing, error) {
	latest := item.Attempts[len(item.Attempts)-1]
	on := governing{}
	var err error
	if latest.State != repository.AttemptActive {
		if on, err = coordinator.defaultBranch(ctx, reads, item.Workflow); err != nil {
			return governing{}, err
		}
	}
	if latest.State == repository.AttemptActive || on.refused != "" {
		on.definition, err = coordinator.restore(ctx, latest.Definition)
	}
	return on, err
}

// defaultBranch loads the Definition of workflow at the current default
// branch, or tells why that branch cannot run it.
func (coordinator *Coordinator) defaultBranch(ctx context.Context, reads integration.Reads, workflow string) (governing, error) {
	set, refused, err := coordinator.loadDefinitions(ctx, reads)
	if err != nil || refused != "" {
		return governing{refused: refused}, err
	}
	loaded, found := set.Definition(workflow)
	if !found {
		return governing{refused: fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), workflow, definition.Directory)}, nil
	}
	return governing{definition: loaded, set: set}, nil
}

// subscribed is the Stage and trigger that a human trigger occurrence
// activates, of the Definition it is matched on.
type subscribed struct {
	governing
	stage   definition.Stage
	trigger definition.Trigger
}

// subscription matches a human trigger occurrence of kind with value, made
// on the Change Proposal when onChangeProposal, on the Definition that governs
// the Work Item, on, which it loads when nil. A trigger must reactivate from
// the state of a finished Attempt. One that does not is returned as it is
// declared, but subscribes nothing. A reactivating trigger of a Workflow that
// the default branch cannot run is refused with the reason (governing). A Work
// Item that nobody started subscribes nothing.
func (coordinator *Coordinator) subscription(ctx context.Context, reads integration.Reads, item repository.WorkItem, on *governing, kind, value string, onChangeProposal bool) (subscribed, bool, error) {
	if len(item.Attempts) == 0 {
		return subscribed{}, false, nil
	}
	if on == nil {
		loaded, err := coordinator.governing(ctx, reads, item)
		if err != nil {
			return subscribed{}, false, err
		}
		on = &loaded
	}
	latest := item.Attempts[len(item.Attempts)-1]
	stage, trigger, declared := on.definition.Triggered(kind, value, onChangeProposal)
	return subscribed{governing: *on, stage: stage, trigger: trigger},
		declared && (latest.State == repository.AttemptActive || reactivatesFrom(trigger, latest.State)), nil
}

// reactivatesFrom reports whether trigger starts a new Attempt after an
// Attempt that ended in state (Q12, decision E4 of F2a): after COMPLETED or
// Human Handoff when it names that state, and after the closure of the
// subject cancelled the Attempt when it names any, since the dormant Work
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

// requested reports whether a trigger occurrence already requested an
// activation of the Work Item, or its budget refusal already handed off or
// routed to a handling Stage (M7-Q39).
func requested(item repository.WorkItem, occurrence string) bool {
	if slices.ContainsFunc(item.Events, func(event repository.Event) bool { return event.Occurrence == occurrence }) {
		return true
	}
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

// waiting is the Stage that runs or waits for input in item while what the human
// trigger occurrence requested, or the Stage of on_limit_exhausted in its place, is
// queued behind it, or "", and whether that is dropped when the Change Proposal has a
// new commit by then (engine.startNext).
func waiting(item repository.WorkItem, occurrence string) (stage string, dropped bool) {
	attempt, active := item.ActiveAttempt()
	if !active {
		return "", false
	}
	request, found := requestOf(item, occurrence)
	if !found || request.State != repository.ActivationPending {
		return "", false
	}
	for _, activation := range attempt.Activations {
		if activation.State == repository.ActivationActive {
			return activation.Stage, request.Revision != ""
		}
	}
	return "", false
}

// requestOf is the activation that the human trigger occurrence requested in the
// latest Attempt of item, or the one that its exhausted budget routed to in its place.
func requestOf(item repository.WorkItem, occurrence string) (repository.Activation, bool) {
	routed := ""
	for _, event := range item.Events {
		if event.Occurrence == occurrence {
			routed = event.Activation
		}
	}
	for _, activation := range item.Attempts[len(item.Attempts)-1].Activations {
		if activation.Occurrence == occurrence || routed != "" && activation.ID == routed {
			return activation, true
		}
	}
	return repository.Activation{}, false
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
// effect. An Attempt without a Handoff, which the closure of its subject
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
// carries one, or a queued one does. It is "" otherwise, and for a Change
// Proposal that was replaced, whose Turns fail anyway.
func (coordinator *Coordinator) queueHead(ctx context.Context, reads integration.Reads, item repository.WorkItem, revision bool) (string, error) {
	if len(item.ChangeProposal) == 0 {
		return "", nil
	}
	if attempt, active := item.ActiveAttempt(); !revision && (!active || !slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.State == repository.ActivationPending && activation.Revision != ""
	})) {
		return "", nil
	}
	read, err := reads.ChangeProposal(ctx, item.ChangeProposal)
	if err != nil || read.State == integration.ChangeProposalReplaced {
		return "", err
	}
	return read.Head, nil
}

// newAttempt starts a new Attempt of the Work Item at stage (Q12), the one
// path of every Attempt but the first of a Started Work Item: a start of a
// Workflow by a person (admitStart), a resume from Human Handoff, a
// reactivation from Human Handoff or COMPLETED, the start over of a
// COMPLETED Work Item by the resume trigger, and the restart of a
// dormant Work Item, whose subject was reopened, by its binding, the resume
// trigger, or a reactivating trigger. A stage of "" is the Stage of
// workflow.started, at which a restart without a Human Handoff begins
// (V7 r2 M6). It binds the snapshot of the default branch's Definition of
// the Work Item's Workflow at that time, whose indicators then present
// the Work Item (Q8, decision 7 of the V5 tests), and emits no workflow.started: its one
// activation of the Stage starts at once, with a fresh budget (Q11), on the
// Change Proposal that the Work Item's earlier work opened, which it adopts
// when no outcome verified it yet. The first effects of an Attempt after the
// first release the Work
// Item's Participant retention (V1p r2, V5 r1 D7), so the release takes
// effect only with the Attempt that commits, and retire the clarification
// rounds of the earlier Attempts, so that no answer to one reaches the new
// Attempt (V7 r2 M7). The Attempt clears Dormant. A default branch that
// cannot run the Stage consumes the trigger and reports why on the subject,
// as a binding that does not bind does. A start of another Workflow binds
// the Work Item to it (rebound) in the write that starts the
// Attempt, whose first effect removes the earlier Workflow's binding from
// the subject. An Attempt that keeps the Work Item open after a merge asks the
// provider for that on the open Change Proposal (integration.ActionKeepOpen)
// before it does anything else with it, and goes on when that fails for good.
// A start of a Workflow whose started_by does not list human is
// refused, its binding consumed, unless it restarts a
// Started Work Item in the Workflow it was started into (M7-Q23, Q71, Q77).
// on is the default branch's Definition, or nil to load it.
func (coordinator *Coordinator) newAttempt(ctx context.Context, reads integration.Reads, event humanEvent, item repository.WorkItem, stageName string, on *governing) (admission, error) {
	unbound := ""
	if event.kind == triggerBinding && event.value != item.Workflow {
		unbound, item = item.Workflow, rebound(item, event.value)
	}
	if on == nil {
		current, err := coordinator.defaultBranch(ctx, reads, item.Workflow)
		if err != nil {
			return admission{}, err
		}
		on = &current
	}
	if on.refused != "" {
		return refusing(integration.Refusal{Reason: on.refused}), nil
	}
	set, loaded := on.set, on.definition
	if event.kind == triggerBinding && !loaded.AdmitsHuman() {
		restarts, err := coordinator.restartsStarted(ctx, item.ID, item.Workflow)
		if err != nil {
			return admission{}, err
		}
		if !restarts {
			return refusing(integration.Refusal{Binding: true, Reason: admitsNoHuman(item.Workflow)}), nil
		}
	}
	stage, found := loaded.Activated(definition.EventWorkflowStarted)
	if stageName != "" {
		stage, found = loaded.Stage(stageName)
	}
	if !found && stageName == "" {
		return admission{}, fmt.Errorf("the loaded Workflow `%s` has no Stage that %s activates", item.Workflow, definition.EventWorkflowStarted)
	}
	if !found {
		return refusing(integration.Refusal{
			Reason: fmt.Sprintf("the Workflow `%s` of the default branch at %s has no Stage `%s`.", item.Workflow, set.CommitSHA(), stageName),
		}), nil
	}
	snapshot, err := loaded.Snapshot(set.CommitSHA())
	if err != nil {
		return admission{}, err
	}
	next := item.Clone()
	// A Work Item that this start creates has no number yet, and no Change
	// Proposal either.
	if item.Number != 0 {
		if refusal, refused, err := coordinator.newAttemptChangeProposal(ctx, reads, event, &next, stage, set.CommitSHA()); err != nil {
			return admission{}, err
		} else if refused {
			return refusing(refusal), nil
		}
	}
	// A reactivation by a request whose revision is no longer the Change
	// Proposal's head starts nothing, as a queued one is dropped at dequeue
	// (Q15, V5 r1 D1).
	if event.revision != "" {
		head, err := coordinator.queueHead(ctx, reads, next, true)
		if err != nil {
			return admission{}, err
		}
		if head != "" && head != event.revision {
			coordinator.config.Logger.InfoContext(ctx, "a reactivation by a stale revision started no Attempt",
				"work_item", item.ID, "stage", stage.Name(), "revision", event.revision, "head", head)
			return admission{outcome: consumed}, nil
		}
	}
	// An evaluated Stage, such as github_checks, evaluates a Change
	// Proposal head (Q10): the revision of its trigger, or for a resume the
	// live head, on which a fresh evaluation starts. One that evaluates no
	// Change Proposal, such as a github_checks Stage on the default branch,
	// needs none (M7-Q66).
	evaluated := event.revision
	if stage.Evaluated() && stage.OutcomesVerifyHead() && evaluated == "" {
		if evaluated, err = coordinator.queueHead(ctx, reads, next, true); err != nil {
			return admission{}, err
		}
		if evaluated == "" {
			return refusing(integration.Refusal{
				Reason: fmt.Sprintf("the Work Item has no open Change Proposal for the Stage `%s` to evaluate.", stage.Name()),
			}), nil
		}
	}
	number, now := len(next.Attempts)+1, coordinator.config.Now()
	next.Dormant = false
	next.Attempts = append(next.Attempts, repository.Attempt{
		Number: number, Definition: snapshot.Hash, SourceCommit: snapshot.SourceCommit, State: repository.AttemptActive,
		StageRoles: stageRoles(set, loaded), Started: now,
	})
	trigger := event.trigger()
	if event.kind == triggerResume && item.Attempts[len(item.Attempts)-1].State == repository.AttemptCompleted {
		// A COMPLETED Attempt has nothing to resume: the new one starts
		// over, by workflow.started (Q12, Q28).
		trigger = definition.EventWorkflowStarted
	}
	starting := &engine{item: &next, attempt: number - 1, definition: loaded, stepBudget: coordinator.config.StepBudget, now: now}
	id := starting.activate(stage, trigger, evaluated)
	first := &next.Attempts[number-1].Activations[0]
	first.Revision, first.Occurrence, first.TriggerInput = event.revision, event.delivery, bytes.Clone(event.input)
	first.OnChangeProposal = event.onChangeProposal
	if first.Trigger == triggerResume {
		// A resume restarts the interrupted activation with the inputs its
		// trigger supplied (Q11), never its own.
		first.TriggerInput = restartedTriggerInput(item, stage.Name())
	}
	if unbound != "" {
		starting.enqueue(id, listUnbind, 0, integration.ActionUnbind, unbound)
	}
	if number > 1 {
		if coordinator.config.Retention != nil {
			starting.enqueue(id, listRetention, 0, effectReleaseRetention, "")
		}
		starting.enqueue(id, listRetire, 0, effectRetireRounds, "")
	}
	if !loaded.ClosesOnMerge() && len(next.ChangeProposal) != 0 && coordinator.issueOf(next).ID != 0 {
		starting.enqueue(id, listKeepOpen, 0, integration.ActionKeepOpen, "")
		keepOpen := &next.Effects[len(next.Effects)-1]
		keepOpen.IgnoreFailure = true
		starting.target(keepOpen, true)
	}
	starting.start(0)
	return admission{
		outcome: changed, next: next, stage: stage.Name(), at: now,
		snapshot: repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical},
	}, nil
}

// restartsStarted reports whether a person's start of workflow on the Work
// Item id restarts a Started Work Item in the Workflow a Dispatcher started it
// into, which admitted it then, so no started_by check applies (M7-Q71); any
// other Workflow is admitted as for any Work Item (M7-Q77).
func (coordinator *Coordinator) restartsStarted(ctx context.Context, id, workflow string) (bool, error) {
	link, err := coordinator.config.Repositories.StartedWorkItems.Source(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the source of Work Item %s: %w", id, err)
	}
	return link.Workflow == workflow, nil
}

// restartedTriggerInput is the trigger input of the request that a resume
// of the Stage stage restarts after the latest Attempt of item (Q11). After
// a human trigger's budget refusal while no activation was active, that is
// the refused request, whose input the Human Handoff recorded (engine.refuse).
// Otherwise it is the activation that the Human Handoff interrupted or
// names, when it is of that Stage, as for its triggering event
// (triggeringEvent). A resume of a Stage that no interrupted activation ran
// has none.
func restartedTriggerInput(item repository.WorkItem, stage string) json.RawMessage {
	if len(item.Attempts) == 0 {
		return nil
	}
	latest := item.Attempts[len(item.Attempts)-1]
	if latest.Handoff == nil {
		return nil
	}
	if latest.Handoff.Occurrence != "" && latest.Handoff.Interrupted == "" {
		if latest.Handoff.Stage != stage || latest.Handoff.TriggerInput == "" {
			return nil
		}
		return json.RawMessage(latest.Handoff.TriggerInput)
	}
	restarted := latest.Handoff.Interrupted
	if restarted == "" {
		restarted = latest.Handoff.Activation
	}
	index := slices.IndexFunc(latest.Activations, func(activation repository.Activation) bool { return activation.ID == restarted })
	if index < 0 || latest.Activations[index].Stage != stage {
		return nil
	}
	return bytes.Clone(latest.Activations[index].TriggerInput)
}

// newAttemptChangeProposal settles the Change Proposal of a new Attempt
// whose first activation runs stage (V5 r2 E5, r3 F2, F3, N2), on next, and
// returns why the Attempt cannot start, if it cannot. The first Attempt may find
// one too, when a restored backup lost the earlier ones. The Attempt carries
// the association while its Change Proposal is open; without one it adopts
// the one open Change Proposal of the Work Item's branch that the Work
// Item's work opened (Reads.Branch). No Attempt starts on merged work: an
// associated Change Proposal, or one of the branch, that was merged. A
// review, a push, or a label or command made on the Change Proposal that
// concerns an associated Change Proposal that was closed starts none
// either, reported once per closed Change Proposal, kind of trigger, and
// Attempt that it follows (V5 r4 K3, V7 r2 M11), so a Change Proposal
// closed again after a later Attempt is reported again; and
// neither does a Stage that takes change_proposal, when none is open, if its
// Role cannot open a Change Proposal or an action starts it.
func (coordinator *Coordinator) newAttemptChangeProposal(ctx context.Context, reads integration.Reads, event humanEvent, next *repository.WorkItem, stage definition.Stage, commit string) (integration.Refusal, bool, error) {
	if len(next.ChangeProposal) != 0 {
		carried, err := reads.ChangeProposal(ctx, next.ChangeProposal)
		if err != nil {
			return integration.Refusal{}, false, err
		}
		switch carried.State {
		case integration.ChangeProposalOpen:
			next.ChangeProposalEnd = repository.ChangeProposalEnd{}
		case integration.ChangeProposalMerged:
			return integration.Refusal{Cause: integration.RefusedMerged, ChangeProposal: carried.Number}, true, nil
		case integration.ChangeProposalClosed:
			if event.revision != "" || event.onChangeProposal && event.kind != triggerResume {
				return integration.Refusal{
					Key:   refusalPrefix + fmt.Sprintf("closed-%d-%d-%s", len(next.Attempts), carried.Number, definition.TriggerNoun(event.kind)),
					Cause: integration.RefusedAbandoned, ChangeProposal: carried.Number,
				}, true, nil
			}
			next.ChangeProposal = nil
		case integration.ChangeProposalReplaced:
			next.ChangeProposal = nil
		}
	}
	if len(next.ChangeProposal) == 0 {
		branch, err := reads.Branch(ctx)
		if err != nil {
			return integration.Refusal{}, false, err
		}
		switch {
		case len(branch.Adoptable) != 0:
			associate(next, branch.Adoptable)
		case len(branch.Merged) != 0:
			return integration.Refusal{Cause: integration.RefusedMerged, ChangeProposal: branch.Merged[len(branch.Merged)-1]}, true, nil
		}
	}
	if len(next.ChangeProposal) != 0 || stage.Evaluated() || !stage.RequiresInput(definition.InputChangeProposal) {
		return integration.Refusal{}, false, nil
	}
	if event.kind == definition.TriggerAction {
		return noChangeProposal(stage), true, nil
	}
	_, policy, err := coordinator.profile(ctx, reads, commit, stage.Profile())
	if err != nil {
		return integration.Refusal{}, false, err
	}
	if slices.Contains(policy.MCPTools, "open_pr") {
		return integration.Refusal{}, false, nil
	}
	return integration.Refusal{
		Reason: fmt.Sprintf("the Work Item has no open Change Proposal for the Stage `%s`, whose Role `%s` cannot open one.", stage.Name(), policy.Role),
	}, true, nil
}

// closedRefusal is the refusal of a human trigger that would start an Attempt
// of a Work Item whose subject is closed (Q12, V7 r2 M6), or a Stage of an active
// Attempt that does nothing after the merge (UI-Q55), reported once
// per refused delivery, and, as for a closed Change Proposal, once per kind
// of trigger and Attempt for the reviews and pushes, however many of them
// arrive (V5 r4 K3); a label, command, or resume made on the Change
// Proposal is reported once per delivery, as on the Issue. After a merge, and while
// its actions still run, the merge is the reason, since reopening the subject, if it
// is closed at all, starts nothing (UI-Q55).
func closedRefusal(event humanEvent, item repository.WorkItem) integration.Refusal {
	refusal := integration.Refusal{Cause: integration.RefusedSubjectClosed}
	if closing(item) || merged(item) {
		refusal.Cause = integration.RefusedMerged
	}
	if len(event.changeProposal) != 0 && !event.onChangeProposal {
		refusal.Key = refusalPrefix + fmt.Sprintf("issue-closed-%d-%s", len(item.Attempts), event.kind)
	}
	return refusal
}

// finishingRefusal is the refusal of a new Attempt after latest while a
// Turn that its Human Handoff or the closure of its subject stopped is
// still finishing (V5 r1 D5).
func finishingRefusal(latest repository.Attempt) integration.Refusal {
	return integration.Refusal{Cause: integration.RefusedFinishing, Attempt: latest.Number, Closure: latest.State == repository.AttemptCancelled}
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

// refuse reports through the provider why an event starts no new Attempt
// of the Work Item, once under the refusal's key: by default the refused
// delivery's, so each refused delivery is reported once, or, for a refusal
// that does not change from one delivery to the next, such as that of
// every push to the branch of a closed Change Proposal, its own, so it is
// reported once however many deliveries it refuses (V5 r4 K3). The event is
// consumed after it (applyHuman).
func (coordinator *Coordinator) refuse(ctx context.Context, event humanEvent, item repository.WorkItem, refusal integration.Refusal) (fired, error) {
	if refusal.Key == "" {
		refusal.Key = refusalPrefix + event.delivery
	}
	refusal.Workflow = item.Workflow
	refusal.WorkItem, refusal.Delivery, refusal.Trigger = coordinator.referenceOf(item), event.delivery, event.kind
	if event.kind == triggerBinding {
		refusal.Trigger = integration.TriggerBinding
	}
	report, err := coordinator.config.Provider.Refuse(ctx, refusal)
	if err != nil {
		return ignored, fmt.Errorf("report the refused Attempt: %w", err)
	}
	return consumed, coordinator.recordRefusal(ctx, refusal, report)
}
