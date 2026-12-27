package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type modelCalls struct{ store *store }

func (calls modelCalls) Record(_ context.Context, call repository.ModelCall) error {
	if err := repository.ValidateModelCall(call); err != nil {
		return err
	}
	calls.store.mutex.Lock()
	defer calls.store.mutex.Unlock()
	if _, found := calls.store.workItems[call.WorkItem]; !found {
		return fmt.Errorf("Work Item %s: %w", call.WorkItem, repository.ErrNotFound)
	}
	if !slices.ContainsFunc(calls.store.modelCalls, func(stored repository.ModelCall) bool {
		return stored.Turn == call.Turn && stored.Call == call.Call
	}) {
		calls.store.modelCalls = append(calls.store.modelCalls, call)
	}
	return nil
}

func (calls modelCalls) Sum(_ context.Context, workItems []int64) ([]repository.ModelUsage, error) {
	calls.store.mutex.Lock()
	defer calls.store.mutex.Unlock()
	var sums []repository.ModelUsage
	for _, call := range calls.store.modelCalls {
		number := calls.store.workItems[call.WorkItem].Number
		if !slices.Contains(workItems, number) {
			continue
		}
		index := slices.IndexFunc(sums, func(sum repository.ModelUsage) bool {
			return sum.WorkItem == number && sum.Stage == call.Stage && sum.Model == call.Model
		})
		if index < 0 {
			sums = append(sums, repository.ModelUsage{WorkItem: number, Stage: call.Stage, Model: call.Model, Usage: call.Usage})
			continue
		}
		sums[index].Usage = sums[index].Usage.Plus(call.Usage)
	}
	slices.SortFunc(sums, func(left, right repository.ModelUsage) int {
		return cmp.Or(cmp.Compare(left.WorkItem, right.WorkItem), cmp.Compare(left.Stage, right.Stage), cmp.Compare(left.Model, right.Model))
	})
	return sums, nil
}
