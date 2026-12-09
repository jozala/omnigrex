package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// resume continues the waiting activations of a Work Item whose
// collaboration holds accepted human input that no Turn of the activation's
// Participant received yet (decision 0055): the wait ends with that input
// as its answers, and the activation continues with its next Turn request,
// whose submission queues after the projection that removes the waiting
// label. The webhook intake admits the input; the effect worker and the
// result consumption resume the activation, so an answer accepted while the
// asking Turn still ran continues it as soon as the Turn settles. Only an
// ACTIVE activation of the ACTIVE Attempt resumes (repository.WorkItem
// Resumable); resuming a Work Item without one, or whose waiting activation
// has no admitted input, changes nothing. A resumption that succeeds, by
// any path, forgets the Work Item's backoff in the effect worker (D7), so
// its next answered wait continues at once.
func (coordinator *Coordinator) resume(ctx context.Context, workItem string) error {
	if err := coordinator.continueWaits(ctx, workItem); err != nil {
		return err
	}
	coordinator.resumptions.succeed(workItem)
	return nil
}

// continueWaits continues the answered waits of a Work Item (resume).
func (coordinator *Coordinator) continueWaits(ctx context.Context, workItem string) error {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		attempt, active := item.ActiveAttempt()
		if !active || !slices.ContainsFunc(attempt.Activations, item.Resumable) {
			return nil
		}
		state, err := coordinator.config.Repositories.Collaboration.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read the collaboration of Work Item %s: %w", workItem, err)
		}
		next := item.Clone()
		attemptIndex := len(next.Attempts) - 1
		resumed := false
		for index, activation := range attempt.Activations {
			if !item.Resumable(activation) {
				continue
			}
			var answers []repository.Answer
			for _, input := range state.Inputs {
				if input.ParticipantID == activation.Participant && (input.DeliveredTo == "" || input.DeliveryPending) {
					answers = append(answers, repository.Answer{Reference: input.Reference, Source: input.Source.ID})
				}
			}
			if len(answers) == 0 {
				continue
			}
			restored, err := coordinator.restore(ctx, attempt.Definition)
			if err != nil {
				return err
			}
			(&engine{item: &next, attempt: attemptIndex, definition: restored, stepBudget: coordinator.config.StepBudget}).resume(index, answers)
			resumed = true
		}
		if !resumed {
			return nil
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, next)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("continue the waiting activations of Work Item %s: %w", workItem, err)
		}
		return nil
	}
	return fmt.Errorf("continue the waiting activations of Work Item %s: %w", workItem, repository.ErrStale)
}
