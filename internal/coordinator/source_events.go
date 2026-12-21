package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// deliverToSource runs the delivery effect of an event that the Work Item
// item sends to its Source Work Item (engine.deliver, M7-Q24, Q78): the
// event, with its sender named, is received on the source's latest Attempt
// in the source's own write, exactly once by its ID (receive), with the
// sender's Stage: the Stage of the outcome, or of the activation that its
// hook ran on, and none for work_item.closed. The payload of an event that
// on_handoff sends carries the Human Handoff's cause and its detail without
// the deployment's credentials (LL3). A Work Item that no
// Dispatcher started has no source: its event is recorded and logged and
// starts nothing (M7-Q24).
func (coordinator *Coordinator) deliverToSource(ctx context.Context, item repository.WorkItem, effect repository.Effect) error {
	index := slices.IndexFunc(item.Events, func(event repository.Event) bool { return event.ID == effect.Value && event.ToSource })
	if index < 0 {
		return fmt.Errorf("%w: effect %s names no event sent to the Source Work Item", errPermanent, effect.ID)
	}
	sent := item.Events[index]
	link, err := coordinator.config.Repositories.StartedWorkItems.Source(ctx, item.ID)
	if errors.Is(err, repository.ErrNotFound) {
		coordinator.config.Logger.InfoContext(ctx, "an event sent to the Source Work Item starts nothing: no Dispatcher started this Work Item",
			"work_item", item.ID, "event", sent.ID, "name", sent.Name)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the Source Work Item of Work Item %s: %w", item.ID, err)
	}
	var payload eventPayload
	if len(sent.Payload) != 0 {
		if err := json.Unmarshal(sent.Payload, &payload); err != nil {
			return fmt.Errorf("%w: the payload of event %s: %w", errPermanent, sent.ID, err)
		}
	}
	if effectList(effect) == listOnHandoff {
		attempt := item.Attempts[sent.Attempt-1]
		if attempt.Handoff != nil {
			payload.Cause = string(attempt.Handoff.Cause)
		}
		payload.Reason = coordinator.redactedHandoffDetail(attempt)
	}
	name, err := coordinator.config.Provider.NameSubject(item.Subject)
	if err != nil {
		return fmt.Errorf("%w: name the subject of Work Item %s: %w", errPermanent, item.ID, err)
	}
	payload.Sender = &eventSender{Name: name, Workflow: item.Workflow}
	stage := sent.SourceStage
	if sent.Name == definition.EventWorkItemClosed {
		// The closure comes from the Work Item, not from a Stage of it.
		stage = ""
	}
	return coordinator.receive(ctx, link.Source, repository.Event{
		ID: receivedEvent(item.ID, sent.ID), Name: sent.Name, SourceStage: stage, Sender: item.ID, Payload: encodePayload(payload),
	})
}

// deliverClosedStart delivers the built-in work_item.closed of a Started
// Work Item that was never bound, because its subject was closed or is gone
// before its binding (M7-Q78), to its source: it has no Work Item to record
// the event, so its link names the sender, and the event's ID is the
// closure's, so a delivery made again receives nothing more.
func (coordinator *Coordinator) deliverClosedStart(ctx context.Context, link repository.StartedWorkItem) error {
	name, err := coordinator.config.Provider.NameSubject(link.Subject)
	if err != nil {
		return fmt.Errorf("name the subject of the Started Work Item %s: %w", link.Key, err)
	}
	payload := eventPayload{Reason: reasonClosed, Sender: &eventSender{Name: name, Workflow: link.Workflow}}
	return coordinator.receive(ctx, link.Source, repository.Event{
		ID: receivedEvent(link.WorkItem, "closed"), Name: definition.EventWorkItemClosed, Sender: link.WorkItem, Payload: encodePayload(payload),
	})
}

// closeStarted settles CLOSED the link of a Started Work Item whose subject
// was closed, or is gone, before its binding, which records the closure,
// and then reports it to its source (reportClosed, M7-Q78), and returns the
// link. A link that a concurrent binding settled otherwise reports nothing:
// its Work Item's own closure sends the event.
func (coordinator *Coordinator) closeStarted(ctx context.Context, link repository.StartedWorkItem) repository.StartedWorkItem {
	closed := coordinator.settleStarted(ctx, link, repository.StartClosed)
	if closed.Settled != repository.StartClosed {
		return closed
	}
	return coordinator.reportClosed(ctx, closed)
}

// reportClosed delivers work_item.closed of a CLOSED link that has not
// reported its closure to its source and records the report. A failure is
// logged and leaves the link unreported, so the effect worker, which
// finishes every unreported CLOSED link (completeStarted), delivers the
// event again, without reading the subject: the CLOSED settlement already
// recorded the closure, so a subject reopened meanwhile changes nothing.
func (coordinator *Coordinator) reportClosed(ctx context.Context, link repository.StartedWorkItem) repository.StartedWorkItem {
	if link.Settled != repository.StartClosed || link.Reported {
		return link
	}
	if err := coordinator.deliverClosedStart(ctx, link); err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the closure of a Started Work Item that was never bound did not reach its Source Work Item; the effect worker delivers it",
			"work_item", link.WorkItem, "source_work_item", link.Source, "key", link.Key, "name", definition.EventWorkItemClosed, "error", err)
		return link
	}
	reported, err := coordinator.config.Repositories.StartedWorkItems.Report(ctx, link.Source, link.Key)
	if err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the report of a closed Started Work Item was not recorded; the effect worker records it",
			"work_item", link.WorkItem, "source_work_item", link.Source, "key", link.Key, "error", err)
		return link
	}
	return reported
}

// receivedEvent is the ID of the event sent, whose ID is event, that the
// Started Work Item sender sent, among the events of its source, which a
// delivery made again finds there.
func receivedEvent(sender, event string) string { return "from:" + sender + ":" + event }

// receive records event, which a Started Work Item sent, on the latest
// Attempt of its Source Work Item source in one write (engine.receive),
// unless the source already holds it, so a delivery made again changes
// nothing. The queue's head is read as for any change that may dequeue.
func (coordinator *Coordinator) receive(ctx context.Context, source string, event repository.Event) error {
	for range staleRetries {
		stored, err := coordinator.config.Repositories.WorkItems.Get(ctx, source)
		if err != nil {
			return fmt.Errorf("read the Source Work Item %s: %w", source, err)
		}
		if slices.ContainsFunc(stored.Events, func(received repository.Event) bool { return received.ID == event.ID }) {
			return nil
		}
		item := stored.Clone()
		latest := len(item.Attempts) - 1
		restored, err := coordinator.restore(ctx, item.Attempts[latest].Definition)
		if err != nil {
			return err
		}
		head, err := coordinator.queueHead(ctx, item, false)
		if err != nil {
			return err
		}
		changed := &engine{item: &item, attempt: latest, definition: restored, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now(), head: head}
		changed.receive(event)
		saved, err := coordinator.saveChange(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record event %s on the Source Work Item %s: %w", event.ID, source, err)
		}
		coordinator.logChange(ctx, stored, saved)
		return nil
	}
	return fmt.Errorf("record event %s on the Source Work Item %s: %w", event.ID, source, repository.ErrStale)
}
