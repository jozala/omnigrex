package memory

import (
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
		if (filter.Standing == "" || filter.Standing == repository.StandingOf(item)) && (filter.Workflow == "" || filter.Workflow == item.Workflow) &&
			(filter.Repository == "" || filter.Repository == item.Repository.Owner+"/"+item.Repository.Name) {
			found = append(found, repository.Listed(item))
		}
	}
	slices.SortFunc(found, func(left, right repository.ListedWorkItem) int { return cmp.Compare(right.Number, left.Number) })
	return found, nil
}
