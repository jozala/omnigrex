package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// resultConsumer names the coordinator's result delivery leases.
const resultConsumer = "configurable-coordinator"

// ConsumeResult consumes at most one published Turn result of the
// coordinator's route: it ends the Turn's activation with the outcome the
// Turn declared (Q5), in one write that also emits the events of its
// actions with the activations they create (Q4), queues its effects (Q14),
// and moves the Attempt to Human Handoff when the Turn declared nothing or
// an event was refused by its Stage's budget (Q11, Q12). It acknowledges
// the result once that write is durable and only then runs the queued
// effects: the Turn's Session is no longer busy with an unconsumed result,
// so a next Turn of the same Participant is submitted at once. A
// consumption that fails before the write is durable releases the result,
// with its cause, for a later retry, and effects that fail to run are left
// to the effect worker; neither is an error of the worker.
func (coordinator *Coordinator) ConsumeResult(ctx context.Context) (bool, error) {
	delivery, claimed, err := coordinator.config.Results.ClaimResult(ctx, coordinator.config.Route, resultConsumer, resultLease)
	if err != nil || !claimed {
		return false, err
	}
	result := delivery.Result()
	requestID := result.RequestID
	workItem, err := coordinator.settle(ctx, result)
	if err != nil {
		err = fmt.Errorf("consume the result of Turn request %s: %w", requestID, err)
		coordinator.config.Logger.WarnContext(ctx, "a Turn result consumption failed; the result is released for a retry",
			"turn_request", requestID, "retry_after", resultRetryDelay, "error", err)
		if releaseErr := delivery.Release(ctx, err, resultRetryDelay); releaseErr != nil {
			return true, errors.Join(err, releaseErr)
		}
		return true, nil
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "settled-" + requestID}); err != nil {
		return true, fmt.Errorf("acknowledge the result of Turn request %s: %w", requestID, err)
	}
	if err := coordinator.drain(ctx, workItem); err != nil {
		// The effects are durable: the effect worker runs them.
		coordinator.config.Logger.WarnContext(ctx, "the effects of a consumed Turn result did not run; the effect worker runs them",
			"turn_request", requestID, "work_item", workItem, "error", err)
	}
	return true, nil
}

// settle ends the activation of a published Turn result's request and
// returns its Work Item. It is idempotent: an ended activation is left as
// it is.
//
// An activation that ends without an agent-declared outcome moves its
// Attempt to Human Handoff with the cause its Turn's technical result
// records (Q12), the only trace of a Turn that failed at Launch or
// Checkout. An activation that declared an outcome without ends_attempt
// that activates no further Stage leaves its Attempt ACTIVE with no active
// activation, so nothing more runs and a repeated binding label starts no
// Turn.
func (coordinator *Coordinator) settle(ctx context.Context, result turnexecution.PublishedResult) (string, error) {
	requestID := result.RequestID
	for range staleRetries {
		state, err := coordinator.activation(ctx, workItemOfRequest(requestID), func(activation repository.Activation) bool {
			return activation.TurnRequestID == requestID
		})
		if err != nil {
			return "", err
		}
		if state.activation.State != repository.ActivationActive {
			return state.item.ID, nil
		}
		var declaration *definition.Declaration
		if state.activation.Outcome != "" {
			recorded, err := declared(state.stage, *state.activation)
			if err != nil {
				return "", err
			}
			declaration = &recorded
		}
		index := slices.IndexFunc(state.attempt.Activations, func(activation repository.Activation) bool { return activation.ID == state.activation.ID })
		item := state.item.Clone()
		(&engine{
			item: &item, attempt: state.attempt.Number - 1, definition: state.definition, stepBudget: coordinator.config.StepBudget,
			now: coordinator.config.Now(),
		}).end(index, declaration, classifyEnding(result.Technical))
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("end activation %s: %w", state.activation.ID, err)
		}
		coordinator.logChange(ctx, state.item, item)
		return item.ID, nil
	}
	return "", fmt.Errorf("end the activation of Turn request %s: %w", requestID, repository.ErrStale)
}
