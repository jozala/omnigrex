package coordinator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// present has the Work Item's current states presented again after someone
// changed what presents them, such as removed an indicator
// (integration.TriggerPresentation): the presentation is level-based, so it
// restores what its states show (plan section 3.11, decision 0069). It
// requests the projection job with fresh retries and runs it at once; a
// failed try is retried as any projection is. A trigger of no Work Item
// changes nothing.
func (coordinator *Coordinator) present(ctx context.Context, workItem string) error {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		requestProjection(&item)
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("request the projection of Work Item %s: %w", workItem, err)
		}
		_, err = coordinator.runProjection(ctx, workItem)
		return err
	}
	return fmt.Errorf("request the projection of Work Item %s: %w", workItem, repository.ErrStale)
}

// runProjection claims the Work Item's projection job if it is due, runs
// it, and records its result. It reports whether it claimed the job.
//
// The job projects the Work Item apart from its ordered effect queue, as
// label-only jobs bypass Stage effects (decision 0069), so that a FAILED
// effect never keeps a Human Handoff from being shown on the Issue. A
// projection is level-based and reads the state it projects when it runs,
// so one projection covers every change requested before its claim.
func (coordinator *Coordinator) runProjection(ctx context.Context, workItem string) (bool, error) {
	item, claimed, err := coordinator.claimProjection(ctx, workItem)
	if err != nil || !claimed {
		return false, err
	}
	failure := coordinator.tryClaimed(ctx, "the projection job", item.Projection.ClaimedUntil, func(ctx context.Context) error {
		return coordinator.projectWorkItem(ctx, item)
	})
	return true, coordinator.finishProjection(ctx, workItem, item.Projection, failure)
}

// claimProjection claims the Work Item's projection job when it is due: its
// try is counted and a lease holds it, so a concurrent drain never runs it
// at the same time.
func (coordinator *Coordinator) claimProjection(ctx context.Context, workItem string) (repository.WorkItem, bool, error) {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return repository.WorkItem{}, false, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		now := coordinator.config.Now()
		if !item.Projection.Due(now) {
			return repository.WorkItem{}, false, nil
		}
		item.Projection.Tries++
		item.Projection.ClaimedUntil = now.Add(effectLease)
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return repository.WorkItem{}, false, fmt.Errorf("claim the projection of Work Item %s: %w", workItem, err)
		}
		return saved, true, nil
	}
	return repository.WorkItem{}, false, nil
}

// finishProjection records the result of a claimed projection's try. A
// successful try projected every change requested before its claim. A
// failed one is retried with backoff, until the retries of the latest
// request are exhausted, which is logged; a later change requests the
// projection again with fresh retries. A claim that another drain took over
// after its lease records nothing.
func (coordinator *Coordinator) finishProjection(ctx context.Context, workItem string, claimed repository.Projection, failure error) error {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		projection := &item.Projection
		if !projection.ClaimedUntil.Equal(claimed.ClaimedUntil) {
			return nil
		}
		projection.ClaimedUntil = time.Time{}
		exhausted := false
		switch {
		case failure == nil:
			projection.Projected, projection.LastError = max(projection.Projected, claimed.Requested), ""
		case projection.Requested != claimed.Requested:
			// A later change requested the projection again with fresh
			// retries, due at once.
			projection.LastError = recordedError(failure)
		case projection.Tries >= maxEffectTries:
			projection.Failed, projection.LastError, exhausted = true, recordedError(failure), true
		default:
			projection.NotBefore, projection.LastError = coordinator.config.Now().Add(firstEffectRetry<<(projection.Tries-1)), recordedError(failure)
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the projection of Work Item %s: %w", workItem, err)
		}
		if exhausted {
			coordinator.config.Logger.ErrorContext(ctx, "the projection of a Work Item on its Issue exhausted its retries; the next change of the Work Item projects it again",
				"work_item", workItem, "tries", projection.Tries, "error", projection.LastError)
		}
		return nil
	}
	return fmt.Errorf("record the projection of Work Item %s: %w", workItem, repository.ErrStale)
}

// projectWorkItem asks the provider to present the Work Item's current
// states, level-based (Q19, decision 0069): for every Attempt, its restored
// Definition snapshot, whose indicators present its states (Q8, Q31), its
// active Stages, whether an active activation of the ACTIVE Attempt waits
// for a human answer or the ACTIVE Attempt is idle, and its ending state.
// An earlier Attempt whose snapshot cannot be restored is presented
// without it, so it never blocks the presentation of the latest one. Without a
// Linked Issue nothing shows them, which is logged when there is one to show,
// until the Work Item gets its Issue and is presented again (UI-Q14).
func (coordinator *Coordinator) projectWorkItem(ctx context.Context, item repository.WorkItem) error {
	presentation := integration.Presentation{WorkItem: coordinator.referenceOf(item)}
	latest := len(item.Attempts) - 1
	for index := range item.Attempts {
		presented, err := coordinator.presentedAttempt(ctx, item, index)
		switch {
		case err != nil && index == latest:
			return err
		case err != nil:
			coordinator.config.Logger.WarnContext(ctx, "the indicators an earlier Attempt presented were not read; the presentation leaves them alone",
				"attempt", item.Attempts[index].Number, "error", err)
		}
		presentation.Attempts = append(presentation.Attempts, presented)
	}
	if coordinator.issueOf(item).ID == 0 {
		if len(presentation.Attempts[latest].Shown()) != 0 {
			coordinator.config.Logger.InfoContext(ctx, "skipped the state indicators: "+coordinator.withoutIssue(),
				"work_item", item.ID, "attempt", item.Attempts[latest].Number)
		}
		return nil
	}
	return coordinator.config.Provider.Present(ctx, presentation)
}

// presentedAttempt is the Work Item's Attempt at index as the provider
// presents it: its active Stages, whether an active activation of the
// ACTIVE Attempt waits for a human answer, whether the ACTIVE Attempt is
// idle, with no activation active or queued and no completion pending, its
// ending state, and its restored Definition snapshot. When the snapshot
// cannot be restored, it returns the Attempt without it, not Restored, with
// the error.
func (coordinator *Coordinator) presentedAttempt(ctx context.Context, item repository.WorkItem, index int) (integration.PresentedAttempt, error) {
	attempt := item.Attempts[index]
	presented := integration.PresentedAttempt{
		Completed: attempt.State == repository.AttemptCompleted, HumanHandoff: attempt.State == repository.AttemptHumanHandoff,
		// An Attempt whose ending outcome waits for its actions is
		// completing, not idle (Q28).
		Idle: attempt.State == repository.AttemptActive && !completing(item, attempt.Number),
	}
	for _, activation := range attempt.Activations {
		if activation.State != repository.ActivationEnded {
			presented.Idle = false
		}
		if activation.State != repository.ActivationActive {
			continue
		}
		presented.Active = append(presented.Active, activation.Stage)
		if _, waiting := item.Waiting(activation.ID); waiting && attempt.State == repository.AttemptActive {
			presented.Waiting = true
		}
	}
	restored, err := coordinator.restore(ctx, attempt.Definition)
	if err != nil {
		return presented, err
	}
	presented.Definition, presented.Restored = restored, true
	return presented, nil
}
