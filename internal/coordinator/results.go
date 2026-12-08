package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// resultConsumer names the coordinator's result delivery leases.
const resultConsumer = "configurable-coordinator"

// ConsumeResult consumes at most one published Turn result of the
// coordinator's route: it ends the Turn's activation with the outcome the
// Turn declared, completes the Attempt when that outcome ends it (Q28),
// projects the Work Item on the Issue, and only then acknowledges the
// result. A failed consumption releases the result for a later retry and is
// returned.
func (coordinator *Coordinator) ConsumeResult(ctx context.Context) (bool, error) {
	delivery, claimed, err := coordinator.config.Results.ClaimResult(ctx, coordinator.config.Route, resultConsumer, resultLease)
	if err != nil || !claimed {
		return false, err
	}
	requestID := delivery.Result().RequestID
	if err := coordinator.settle(ctx, requestID); err != nil {
		err = fmt.Errorf("consume the result of Turn request %s: %w", requestID, err)
		if releaseErr := delivery.Release(ctx, err, resultRetryDelay); releaseErr != nil {
			return true, errors.Join(err, releaseErr)
		}
		return true, err
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "settled-" + requestID}); err != nil {
		return true, fmt.Errorf("acknowledge the result of Turn request %s: %w", requestID, err)
	}
	return true, nil
}

// settle ends the activation of a Turn request and projects its Work Item.
// It is idempotent: an ended activation is only projected again.
//
// An activation can end without an outcome that ends the Attempt: its Turn
// failed or declared nothing, or it declared an outcome without
// ends_attempt. V1 keeps that state minimal and explicit: the activation is
// ENDED, with the declared outcome if one was recorded, and the Attempt stays
// ACTIVE with no active activation, so nothing is projected and a repeated
// binding label starts no Turn. This is a known gap: retrying the activation
// (V3) and handing the Attempt to a human (Human Handoff, V7) resolve it.
func (coordinator *Coordinator) settle(ctx context.Context, requestID string) error {
	for range staleRetries {
		state, err := coordinator.activation(ctx, workItemOfRequest(requestID), func(activation repository.Activation) bool {
			return activation.TurnRequestID == requestID
		})
		if err != nil {
			return err
		}
		item := state.item
		if state.activation.State == repository.ActivationActive {
			state.activation.State = repository.ActivationEnded
			if state.activation.Outcome != "" {
				declaration, err := declared(state.stage, *state.activation)
				if err != nil {
					return err
				}
				if declaration.EndsAttempt {
					state.attempt.State = repository.AttemptCompleted
				}
			}
			item, err = coordinator.config.Repositories.WorkItems.Save(ctx, state.item)
			if errors.Is(err, repository.ErrStale) {
				continue
			}
			if err != nil {
				return fmt.Errorf("end activation %s: %w", state.activation.ID, err)
			}
		}
		return coordinator.project(ctx, item)
	}
	return fmt.Errorf("end the activation of Turn request %s: %w", requestID, repository.ErrStale)
}

// project projects the Work Item on its Issue, level-based (Q19): the
// Developer App labels the Issue omnigrex:completed once its latest Attempt
// is COMPLETED.
func (coordinator *Coordinator) project(ctx context.Context, item repository.WorkItem) error {
	if len(item.Attempts) == 0 || item.Attempts[len(item.Attempts)-1].State != repository.AttemptCompleted {
		return nil
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return err
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return err
	}
	github := coordinator.config.GitHub
	owner, name, number := reference.Repository.Owner, reference.Repository.Name, int(reference.Issue.Number)
	labels, err := github.ListIssueLabels(ctx, credential, owner, name, number)
	if err != nil {
		return fmt.Errorf("read the Issue labels: %w", err)
	}
	if slices.ContainsFunc(labels, func(label githubapi.Label) bool { return label.Name == CompletedLabel }) {
		return nil
	}
	if _, err := github.AddIssueLabels(ctx, credential, owner, name, number, []string{CompletedLabel}); err != nil {
		return fmt.Errorf("project COMPLETED on the Issue: %w", err)
	}
	return nil
}
