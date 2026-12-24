package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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
// an event was refused by its Stage's budget (Q11, Q12); a Turn that
// declared an outcome which waits for a human answer keeps its activation
// waiting instead (decision 0055). It acknowledges the result once that
// write is durable, and only then continues an answered wait and runs the
// queued effects: the Turn's Session is no longer busy with an unconsumed
// result (turnexecution.ErrSessionBusy), so a next Turn of the same
// Participant, a continuation of the same activation included, is submitted
// at once. Human input accepted while the Turn ran thus continues the
// activation that began to wait at once. A consumption that fails before
// the write is durable releases the result, with its cause, for a later
// retry, and a continuation or effects that fail after it are left to the
// effect worker; neither is an error of the worker.
func (coordinator *Coordinator) ConsumeResult(ctx context.Context) (bool, error) {
	delivery, claimed, err := coordinator.config.Results.ClaimResult(ctx, coordinator.config.Route, resultConsumer, resultLease)
	if err != nil || !claimed {
		return false, err
	}
	requestID := delivery.Result().RequestID
	workItem, consumed, err := coordinator.consume(ctx, delivery)
	if err != nil || !consumed {
		return true, err
	}
	// The Turn ended, so a create_work_item call of it that left its
	// Started Work Item unbound is completed at the effect worker's next
	// run rather than at its next periodic look.
	coordinator.completion.expedite()
	if err := coordinator.expedite(ctx, workItem); err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the Turn submissions of a consumed Turn result were not expedited; the effect worker retries them",
			"turn_request", requestID, "work_item", workItem, "error", err)
	}
	if err := coordinator.resume(ctx, workItem); err != nil {
		// The answer is durable: the effect worker continues the wait.
		coordinator.config.Logger.WarnContext(ctx, "the answered wait of a consumed Turn result did not continue; the effect worker continues it",
			"turn_request", requestID, "work_item", workItem, "error", err)
	}
	if err := coordinator.drain(ctx, workItem); err != nil {
		// The effects are durable: the effect worker runs them.
		coordinator.config.Logger.WarnContext(ctx, "the effects of a consumed Turn result did not run; the effect worker runs them",
			"turn_request", requestID, "work_item", workItem, "error", err)
	}
	return true, nil
}

// consume is one coordinator.consume_result operation: it settles the
// claimed result and acknowledges it once the write is durable, and returns
// its Work Item, or it releases the result, with its cause, for a later
// retry and reports it not consumed. The operation ends with the cause of a
// released consumption.
func (coordinator *Coordinator) consume(ctx context.Context, delivery turnexecution.ResultDelivery) (string, bool, error) {
	ctx, finish := coordinator.startOperation(ctx, operationConsumeResult)
	var failure error
	defer func() { finish(failure) }()
	result := delivery.Result()
	requestID := result.RequestID
	workItem, failure := coordinator.settle(ctx, result)
	if failure != nil {
		failure = fmt.Errorf("consume the result of Turn request %s: %w", requestID, failure)
		coordinator.config.Logger.WarnContext(ctx, "a Turn result consumption failed; the result is released for a retry",
			"turn_request", requestID, "retry_after", resultRetryDelay, "error", failure)
		if releaseErr := delivery.Release(ctx, failure, resultRetryDelay); releaseErr != nil {
			failure = errors.Join(failure, releaseErr)
			return "", false, failure
		}
		return "", false, nil
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "settled-" + requestID}); err != nil {
		failure = fmt.Errorf("acknowledge the result of Turn request %s: %w", requestID, err)
		return "", false, failure
	}
	return workItem, true, nil
}

// settle ends the activation of a published Turn result's request, or, when
// the Turn declared an outcome that waits for a human answer, keeps the
// activation waiting (decision 0055), and returns its Work Item. It is
// idempotent: an ended or waiting activation, or one that runs a later Turn
// request, is left as it is.
//
// An activation whose Turn, a continuation included, ends without an
// agent-declared outcome moves its Attempt to Human Handoff with the cause
// its Turn's technical result records (Q12), the only trace of a Turn that
// failed at Launch or Checkout; a waiting declaration is an outcome, never
// a no-outcome ending. An activation that declared an outcome without ends_attempt
// that activates no further Stage leaves its Attempt ACTIVE with no active
// activation, so nothing more runs and a repeated binding label starts no
// Turn.
func (coordinator *Coordinator) settle(ctx context.Context, result turnexecution.PublishedResult) (string, error) {
	requestID := result.RequestID
	for stale := 0; stale < staleRetries; {
		state, err := coordinator.activation(ctx, workItemOfRequest(requestID), func(activation repository.Activation) bool {
			return Turn{Activation: activation.ID}.requests(requestID)
		})
		if err != nil {
			return "", err
		}
		if state.activation.Stopping && state.activation.TurnRequestID == requestID {
			// The stopped Turn of a handed-off activation finished (V5 r1 D5).
			return state.item.ID, coordinator.finishStopping(ctx, state.item.ID, requestID)
		}
		_, waiting := state.item.Waiting(state.activation.ID)
		if state.activation.State != repository.ActivationActive || state.activation.TurnRequestID != requestID || waiting {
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
		if declaration == nil && !state.activation.Settling && coordinator.retries(result.Technical, requestID) {
			// The Turn failed for an infrastructure cause within the
			// deployment's retry limit (Q11): the activation goes on with
			// the retry, so it is not settling, and human input is still
			// queued for it.
			item := state.item.Clone()
			(&engine{item: &item, attempt: state.attempt.Number - 1, definition: state.definition}).retry(index, submittedFallback(item, state.activation.ID))
			_, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
			if errors.Is(err, repository.ErrStale) {
				stale++
				continue
			}
			if err != nil {
				return "", fmt.Errorf("retry Turn request %s: %w", requestID, err)
			}
			coordinator.config.Logger.WarnContext(ctx, "a Turn failed for an infrastructure cause; its Turn request is retried",
				"work_item", item.ID, "activation", state.activation.ID, "turn_request", requestID,
				"retry", repository.RetryRequest(requestID), "limit", coordinator.config.InfrastructureRetryLimit,
				"cause", classifyEnding(result.Technical).detail)
			return item.ID, nil
		}
		if declaration == nil && !state.activation.Settling {
			// The Turn ended without an outcome: no input is queued for the
			// activation from now on, before it ends (D8).
			settling := state.item.Clone()
			settling.Attempts[state.attempt.Number-1].Activations[index].Settling = true
			_, err := coordinator.config.Repositories.WorkItems.Save(ctx, settling)
			if errors.Is(err, repository.ErrStale) {
				stale++
				continue
			}
			if err != nil {
				return "", fmt.Errorf("record the settling of activation %s: %w", state.activation.ID, err)
			}
			continue
		}
		// A queued request's revision is checked against the live Change
		// Proposal head when it is dequeued (Q15, V5 r1 D1), never against
		// the head the declaration verified, which a human push may have
		// replaced since: the declaration's own events carry that head.
		// Only an outcome that neither waits nor ends the Attempt dequeues
		// a request, so only it reads the head.
		var head string
		if declaration != nil && !declaration.Waits() && !declaration.EndsAttempt {
			if head, err = coordinator.queueHead(ctx, state.item, declaration.Head != ""); err != nil {
				return "", err
			}
		}
		item := state.item.Clone()
		changed := &engine{
			item: &item, attempt: state.attempt.Number - 1, definition: state.definition, stepBudget: coordinator.config.StepBudget,
			now: coordinator.config.Now(), head: head,
		}
		if declaration != nil && declaration.Waits() {
			changed.wait(index, result.AgentTurnID)
		} else {
			changed.end(index, declaration, classifyEnding(result.Technical))
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			stale++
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

// retries reports whether the Turn request requestID, whose Turn ended
// without a declaration with technical, is retried (Q11): its ending is
// TURN_FAILED, an infrastructure cause, and the request is within the
// deployment's retry limit of the request it retries. A launch prerequisite
// conflict, which a frozen-grant mismatch at launch is too, is TURN_FAILED
// but never retried: the conflict is with existing state, so a retry would
// fail the same way. So is a prompt that failed for a subscription
// prerequisite (turnexecution.SubscriptionPromptFailure: an exhausted
// quota, rejected credentials, or a configuration the subscription does
// not allow), which nothing about the Turn changes. Every other cause,
// PROMPT_FAILED included, is no infrastructure failure.
func (coordinator *Coordinator) retries(technical turnexecution.TechnicalResult, requestID string) bool {
	return classifyEnding(technical).cause == repository.HandoffTurnFailed && !technical.PrerequisiteConflict &&
		!turnexecution.SubscriptionPromptFailure(technical.PromptError) &&
		repository.Retries(requestID) < coordinator.config.InfrastructureRetryLimit
}

// submittedFallback is the step budget fallback that the latest Turn
// submission of an activation recorded, which its retry requests again.
func submittedFallback(item repository.WorkItem, activation string) string {
	for index := len(item.Effects) - 1; index >= 0; index-- {
		if effect := item.Effects[index]; effect.Activation == activation && effect.Kind == effectSubmitTurn {
			return effect.Value
		}
	}
	return ""
}

// expedite makes the Work Item's pending Turn submissions that wait for a
// retry due at once, once a consumed result freed the Session they need: an
// effect worker may have tried one while the result was saved but not yet
// acknowledged, when the Session was still busy with it
// (turnexecution.ErrSessionBusy), so a chained Turn of the same Participant
// starts without waiting for its retry (V3 carry-over 4).
//
// A residual race remains: a worker that claimed the submission before this
// runs and is told the Session is busy schedules its retry after
// expedite read the effect, so that one retry still waits its delay. It
// costs time, never correctness: the retry submits the same request.
func (coordinator *Coordinator) expedite(ctx context.Context, workItem string) error {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		now, expedited := coordinator.config.Now(), false
		for index := range item.Effects {
			effect := &item.Effects[index]
			if effect.State == repository.EffectPending && effect.Kind == effectSubmitTurn && effect.NotBefore.After(now) && !effect.ClaimedUntil.After(now) {
				effect.NotBefore, expedited = time.Time{}, true
			}
		}
		if !expedited {
			return nil
		}
		if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, item); errors.Is(err, repository.ErrStale) {
			continue
		} else if err != nil {
			return fmt.Errorf("expedite the Turn submissions of Work Item %s: %w", workItem, err)
		}
		return nil
	}
	return fmt.Errorf("expedite the Turn submissions of Work Item %s: %w", workItem, repository.ErrStale)
}
