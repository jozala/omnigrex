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
// Turn declared (Q5), in one write that also completes the Attempt when that
// outcome ends it (Q28), emits the events of its actions with the
// activations they create (Q4), and queues its effects (Q14). It then runs
// the queued effects, which submit the next Stage's Turn, and only then
// acknowledges the result. A consumption that fails releases the result,
// with its cause, for a later retry; that is no error of the worker.
func (coordinator *Coordinator) ConsumeResult(ctx context.Context) (bool, error) {
	delivery, claimed, err := coordinator.config.Results.ClaimResult(ctx, coordinator.config.Route, resultConsumer, resultLease)
	if err != nil || !claimed {
		return false, err
	}
	requestID := delivery.Result().RequestID
	if err := coordinator.settle(ctx, requestID); err != nil {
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
	return true, nil
}

// settle ends the activation of a Turn request and runs the Work Item's due
// effects. It is idempotent: an ended activation only runs the due effects
// again.
//
// An activation can end without an outcome that ends the Attempt: its Turn
// failed or declared nothing, or it declared an outcome without
// ends_attempt that activates no further Stage. The state stays minimal and
// explicit: the activation is ENDED, with the declared outcome if one was
// recorded, and the Attempt stays ACTIVE with no active activation, so
// nothing more runs and a repeated binding label starts no Turn. This is a
// known gap: retrying the activation (V3) and handing the Attempt to a
// human (Human Handoff, V7) resolve it.
func (coordinator *Coordinator) settle(ctx context.Context, requestID string) error {
	for range staleRetries {
		state, err := coordinator.activation(ctx, workItemOfRequest(requestID), func(activation repository.Activation) bool {
			return activation.TurnRequestID == requestID
		})
		if err != nil {
			return err
		}
		if state.activation.State == repository.ActivationActive {
			var declaration *definition.Declaration
			if state.activation.Outcome != "" {
				recorded, err := declared(state.stage, *state.activation)
				if err != nil {
					return err
				}
				declaration = &recorded
			}
			index := slices.IndexFunc(state.attempt.Activations, func(activation repository.Activation) bool { return activation.ID == state.activation.ID })
			item := state.item.Clone()
			engine{
				item: &item, attempt: state.attempt.Number - 1, definition: state.definition, stepBudget: coordinator.config.StepBudget,
			}.end(index, declaration)
			_, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
			if errors.Is(err, repository.ErrStale) {
				continue
			}
			if err != nil {
				return fmt.Errorf("end activation %s: %w", state.activation.ID, err)
			}
			coordinator.logRefusals(ctx, state.item, item)
		}
		return coordinator.drain(ctx, state.item.ID)
	}
	return fmt.Errorf("end the activation of Turn request %s: %w", requestID, repository.ErrStale)
}

// logRefusals reports the activations that the change from before to after
// refused, which the refused events record durably.
func (coordinator *Coordinator) logRefusals(ctx context.Context, before, after repository.WorkItem) {
	for _, event := range after.Events[len(before.Events):] {
		if event.Refusal != "" {
			coordinator.config.Logger.WarnContext(ctx, "an emitted event activated no Stage",
				"work_item", after.ID, "event", event.ID, "name", event.Name, "refusal", string(event.Refusal))
		}
	}
}
