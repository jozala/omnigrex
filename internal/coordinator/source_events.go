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
	payload.Sender = &eventSender{Name: repository.WorkItemName(item.Number), Workflow: item.Workflow}
	stage := sent.SourceStage
	if sent.Name == definition.EventWorkItemClosed {
		// The closure comes from the Work Item, not from a Stage of it.
		stage = ""
	}
	return coordinator.receive(ctx, link.Source, repository.Event{
		ID: receivedEvent(item.ID, sent.ID), Name: sent.Name, SourceStage: stage, Sender: item.ID, Payload: encodePayload(payload),
	})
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
		head, err := coordinator.queueHead(ctx, coordinator.readsWhenNeeded(ctx, item), item, false)
		if err != nil {
			return err
		}
		changed := &engine{item: &item, attempt: latest, definition: restored, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now(), head: head}
		changed.receive(event)
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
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
