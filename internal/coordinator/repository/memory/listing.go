package memory

import (
	"bytes"
	"cmp"
	"context"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func (items workItems) List(_ context.Context, filter repository.ListFilter) ([]repository.ListedWorkItem, error) {
	items.store.mutex.Lock()
	defer items.store.mutex.Unlock()
	var found []repository.ListedWorkItem
	for _, item := range items.store.workItems {
		if standingOf(item) == filter.Standing && (filter.Workflow == "" || filter.Workflow == item.Workflow) &&
			(filter.Repository == "" || filter.Repository == item.Repository.Owner+"/"+item.Repository.Name) {
			found = append(found, listed(item))
		}
	}
	slices.SortFunc(found, func(left, right repository.ListedWorkItem) int { return cmp.Compare(right.Number, left.Number) })
	return found, nil
}

func standingOf(item repository.WorkItem) repository.Standing {
	switch {
	case item.Closed:
		return repository.StandingClosed
	case item.Dormant:
		return repository.StandingDormant
	case len(item.Attempts) == 0:
		return repository.StandingNotStarted
	}
	return repository.Standing(item.Attempts[len(item.Attempts)-1].State)
}

// listed is what a list tells of item.
func listed(item repository.WorkItem) repository.ListedWorkItem {
	row := repository.ListedWorkItem{
		Number: item.Number, Repository: item.Repository, Title: item.Texts[len(item.Texts)-1].Title, Workflow: item.Workflow,
		ChangeProposal: bytes.Clone(item.ChangeProposal),
	}
	for _, attempt := range item.Attempts {
		row.Started = attempt.Started
		for _, activation := range attempt.Activations {
			if activation.Checks != nil && !activation.Checks.ProviderHead && slices.Contains(repository.ChecksOutcomes, activation.Outcome) {
				row.ChecksOutcome = activation.Outcome
			}
		}
	}
	attempt, active := item.ActiveAttempt()
	if !active {
		return row
	}
	row.Completing = slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool {
		return effect.Attempt == attempt.Number && effect.Kind == repository.EffectKindCompleteAttempt && effect.State == repository.EffectPending
	})
	for _, state := range []repository.ActivationState{repository.ActivationActive, repository.ActivationPending} {
		index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.State == state })
		if index >= 0 {
			row.ActiveStage = attempt.Activations[index].Stage
			_, row.WaitsForInput = item.Waiting(attempt.Activations[index].ID)
			break
		}
	}
	return row
}
