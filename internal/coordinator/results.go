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
//
// The Turn's Agent Session has an unfinished Turn until its result is
// consumed (turnexecution.ErrSessionBusy), so a continuation in the same
// Session can only be submitted after the acknowledgment: human input
// accepted while the Turn ran then continues the activation that began to
// wait at once (decision 0055). The effect worker continues it as well if
// this consumption stops after the acknowledgment.
func (coordinator *Coordinator) ConsumeResult(ctx context.Context) (bool, error) {
	delivery, claimed, err := coordinator.config.Results.ClaimResult(ctx, coordinator.config.Route, resultConsumer, resultLease)
	if err != nil || !claimed {
		return false, err
	}
	result := delivery.Result()
	requestID := result.RequestID
	if err := coordinator.settle(ctx, result); err != nil {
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
	workItem := workItemOfRequest(requestID)
	if err := coordinator.resume(ctx, workItem); err != nil {
		return true, err
	}
	return true, coordinator.drain(ctx, workItem)
}

// settle ends the activation of a published Turn result's request, or, when
// the Turn declared an outcome that waits for a human answer, keeps the
// activation waiting (decision 0055); then it runs the Work Item's due
// effects. It is idempotent: a settled request only runs the due effects
// again.
//
// An activation can end without an outcome that ends the Attempt: its Turn
// failed or declared nothing, or it declared an outcome without
// ends_attempt that activates no further Stage. The state stays minimal and
// explicit: the activation is ENDED, with the declared outcome if one was
// recorded, and the Attempt stays ACTIVE with no active activation, so
// nothing more runs and a repeated binding label starts no Turn. This is a
// known gap: retrying the activation (V3) and handing the Attempt to a
// human (Human Handoff, V7) resolve it. Until then, an activation that ends
// with no outcome is logged with the cause its Turn's technical result
// records, the only trace of a Turn that failed at Launch or Checkout.
func (coordinator *Coordinator) settle(ctx context.Context, result turnexecution.PublishedResult) error {
	requestID := result.RequestID
	for range staleRetries {
		state, err := coordinator.activation(ctx, workItemOfRequest(requestID), func(activation repository.Activation) bool {
			return Turn{Activation: activation.ID}.requests(requestID)
		})
		if err != nil {
			return err
		}
		_, waiting := state.item.Waiting(state.activation.ID)
		if state.activation.State == repository.ActivationActive && state.activation.TurnRequestID == requestID && !waiting {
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
			changed := engine{item: &item, attempt: state.attempt.Number - 1, definition: state.definition, stepBudget: coordinator.config.StepBudget}
			if declaration != nil && declaration.Waits() {
				changed.wait(index, result.AgentTurnID)
			} else {
				changed.end(index, declaration)
			}
			_, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
			if errors.Is(err, repository.ErrStale) {
				continue
			}
			if err != nil {
				return fmt.Errorf("end activation %s: %w", state.activation.ID, err)
			}
			coordinator.logRefusals(ctx, state.item, item)
			if declaration == nil {
				coordinator.config.Logger.WarnContext(ctx, "an activation ended with no outcome; its Attempt runs no further Stage",
					"work_item", item.ID, "activation", state.activation.ID, "turn_request", requestID, "cause", noOutcomeCause(result.Technical))
			}
		}
		return coordinator.drain(ctx, state.item.ID)
	}
	return fmt.Errorf("end the activation of Turn request %s: %w", requestID, repository.ErrStale)
}

// noOutcomeCause describes why a Turn whose technical result is technical
// declared no outcome.
func noOutcomeCause(technical turnexecution.TechnicalResult) string {
	switch recovery := technical.Recovery; {
	case technical.PrerequisiteConflict:
		return "a launch prerequisite conflicted with existing external state"
	case recovery != nil && recovery.MutationReconciliationExhausted:
		return "recovery stopped the Turn and could not reconcile its mutations: " + recovery.MutationReconciliationDiagnostic
	case recovery != nil && recovery.RuntimeOOM:
		return "recovery stopped the Turn after an out-of-memory kill"
	case recovery != nil:
		return "recovery stopped the Turn"
	case technical.PromptError != "":
		return fmt.Sprintf("the Turn failed (%s): %s", technical.PromptError, technical.PromptDiagnostic)
	}
	return "the Turn declared no outcome"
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
