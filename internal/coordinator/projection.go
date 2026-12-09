package coordinator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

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

// projectWorkItem projects the Work Item's latest Attempt on its Issue,
// level-based (Q19, decision 0069), in every state of the Attempt: while a
// Stage with a status label is active, the Issue has that label and no
// other Stage status label of the Definition, whoever added it; with no
// active Stage it has none; it has the waiting label only while an active
// activation of the ACTIVE Attempt waits for a human answer (decision
// 0069), which is no Stage status label; it has the COMPLETED label (Q28)
// only once the Attempt is COMPLETED and the Human Handoff label (Q12) only
// once it is in Human Handoff, of the repository's GitHub settings at the
// Attempt's commit, so a later Attempt clears the label of an earlier one
// and no two of the three coexist. Labels are matched as GitHub names them,
// in any case.
//
// The labels an earlier Attempt projected stay managed under the names its
// own snapshot and settings gave them (V3 carry-over 3), so a new Attempt
// removes them though the default branch renamed them since; a label the
// latest Definition names otherwise, such as a trigger label, is left
// alone.
func (coordinator *Coordinator) projectWorkItem(ctx context.Context, item repository.WorkItem) error {
	attempt := item.Attempts[len(item.Attempts)-1]
	restored, err := coordinator.restore(ctx, attempt.Definition)
	if err != nil {
		return err
	}
	var desired labelNames
	for _, activation := range attempt.Activations {
		if activation.State != repository.ActivationActive {
			continue
		}
		if stage, found := restored.Stage(activation.Stage); found && stage.StatusLabel() != "" {
			desired = append(desired, stage.StatusLabel())
		}
		if _, waiting := item.Waiting(activation.ID); waiting && attempt.State == repository.AttemptActive {
			desired = append(desired, githubsettings.WaitingLabel)
		}
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return err
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return err
	}
	issue := issueOf{coordinator: coordinator, credential: credential, reference: reference}
	completed, handoff, err := coordinator.attemptLabels(ctx, credential, reference.Repository, attempt)
	if err != nil {
		return err
	}
	managed := append(labelNames(restored.StatusLabels()), githubsettings.WaitingLabel, completed, handoff)
	earlier := coordinator.earlierProjectedLabels(ctx, credential, reference.Repository, item.Attempts[:len(item.Attempts)-1])
	named := labelNames(restored.Labels())
	for _, label := range earlier {
		_, current := managed.find(label)
		_, other := named.find(label)
		if !current && !other {
			managed = append(managed, label)
		}
	}
	switch attempt.State {
	case repository.AttemptCompleted:
		desired = append(desired, completed)
	case repository.AttemptHumanHandoff:
		desired = append(desired, handoff)
	}
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	// The managed labels are distinct in any case: Stage status labels
	// are (Q19), the binding rejects a Definition that names a projected
	// label of the settings, and neither may name the waiting label.
	for _, label := range managed {
		_, wanted := desired.find(label)
		name, found := present.find(label)
		switch {
		case wanted && !found:
			if err := issue.add(ctx, label); err != nil {
				return err
			}
		case !wanted && found:
			if err := issue.remove(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// attemptLabels returns the COMPLETED and Human Handoff labels of an
// Attempt: those recorded with it, or, for an Attempt that recorded none,
// those of the GitHub settings at its commit.
func (coordinator *Coordinator) attemptLabels(ctx context.Context, credential string, repository Repository, attempt repository.Attempt) (string, string, error) {
	if attempt.CompletedLabel != "" && attempt.HandoffLabel != "" {
		return attempt.CompletedLabel, attempt.HandoffLabel, nil
	}
	settings, err := coordinator.settings(ctx, credential, repository, attempt.SourceCommit)
	if err != nil {
		return "", "", err
	}
	return settings.CompletedLabel, settings.HumanHandoffLabel, nil
}

// earlierProjectedLabels returns the labels that earlier Attempts may have
// projected, under the names of each Attempt's own snapshot and recorded
// labels: its Stage status labels and its COMPLETED and Human Handoff
// labels. An earlier Attempt whose labels cannot be read is skipped, so it
// never blocks the projection of the latest one.
func (coordinator *Coordinator) earlierProjectedLabels(ctx context.Context, credential string, repository Repository, attempts []repository.Attempt) labelNames {
	var labels labelNames
	add := func(label string) {
		if _, found := labels.find(label); !found {
			labels = append(labels, label)
		}
	}
	for _, attempt := range attempts {
		restored, err := coordinator.restore(ctx, attempt.Definition)
		if err == nil {
			for _, label := range restored.StatusLabels() {
				add(label)
			}
		}
		completed, handoff, labelsErr := coordinator.attemptLabels(ctx, credential, repository, attempt)
		if err != nil || labelsErr != nil {
			coordinator.config.Logger.WarnContext(ctx, "the labels an earlier Attempt projected were not read; the projection leaves them alone",
				"attempt", attempt.Number, "error", errors.Join(err, labelsErr))
			if labelsErr != nil {
				continue
			}
		}
		add(completed)
		add(handoff)
	}
	return labels
}
